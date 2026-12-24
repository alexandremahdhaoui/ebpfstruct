/*
 * Copyright 2025 Alexandre Mahdhaoui
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */
package ebpfstruct

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/alexandremahdhaoui/ebpfstruct/internal/util"

	"github.com/cilium/ebpf"
)

type Map[K comparable, V any] interface {
	Done() <-chan struct{}
	BatchUpdate(kv map[K]V) error
	BatchDelete([]K) error
	Set(newMap map[K]V) error
	SetAndDeferSwitchover(newMap map[K]V) (func(), error)
}

type kernelMap interface {
	BatchUpdate(keys, values any, opts *ebpf.BatchOptions) (int, error)
	BatchDelete(keys any, opts *ebpf.BatchOptions) (int, error)
	Put(key, value any) error
	Delete(key any) error
	NextKey(key, nextKeyOut any) error
}

type kernelVariable interface {
	Set(value any) error
}

type bpfMap[K comparable, V any] struct {
	a, b               kernelMap
	aLen, bLen         kernelVariable
	activePointer      kernelVariable
	activePointerCache uint8
	doneCh             <-chan struct{}
}

func NewMap[K comparable, V any](
	a, b *ebpf.Map,
	aLen, bLen *ebpf.Variable,
	activePointer *ebpf.Variable,
	doneCh <-chan struct{},
) (Map[K, V], error) {
	if util.AnyPtrIsNil(a, b, aLen, bLen, activePointer) {
		return nil, ErrEBPFObjectsMustNotBeNil
	}

	return &bpfMap[K, V]{
		a:                  a,
		b:                  b,
		aLen:               aLen,
		bLen:               bLen,
		activePointer:      activePointer,
		activePointerCache: 0,
		doneCh:             doneCh,
	}, nil
}

func (m *bpfMap[K, V]) Done() <-chan struct{} {
	return m.doneCh
}

func (m *bpfMap[K, V]) BatchUpdate(kv map[K]V) error {
	keys, values := make([]K, len(kv)), make([]V, len(kv))
	i := 0
	for k, v := range kv {
		keys[i] = k
		values[i] = v
		i++
	}
	active := m.getActiveMap()
	if _, err := active.BatchUpdate(keys, values, nil); err != nil {
		if !errors.Is(err, ebpf.ErrNotSupported) {
			return err
		}
		for j, k := range keys {
			if err := active.Put(k, values[j]); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *bpfMap[K, V]) BatchDelete(keys []K) error {
	active := m.getActiveMap()
	if _, err := active.BatchDelete(keys, nil); err != nil {
		if !errors.Is(err, ebpf.ErrNotSupported) {
			return err
		}
		for _, k := range keys {
			if err := active.Delete(k); err != nil && !errors.Is(err, ebpf.ErrKeyNotExist) {
				return err
			}
		}
	}
	return nil
}

func (m *bpfMap[K, V]) Set(newMap map[K]V) error {
	if err := m.set(newMap); err != nil {
		return err
	}

	if err := m.switchover(); err != nil {
		return err
	}

	return nil
}

func (m *bpfMap[K, V]) SetAndDeferSwitchover(newMap map[K]V) (func(), error) {
	if err := m.set(newMap); err != nil {
		return nil, err
	}

	return sync.OnceFunc(func() {
		var err error
		for i := range deferableSwitchoverMaxTries {
			if err = m.switchover(); err != nil {
				time.Sleep(time.Duration(i) * deferableSwitchoverTimeout)
				continue
			}
			return
		}
		slog.Error("cannot perform differable switchover", "err", err.Error())
		panic("CRITICAL ERROR")
	}), nil
}

func (m *bpfMap[K, V]) set(newMap map[K]V) error {
	passiveMap := m.getPassiveMap()

	keys := make([]K, 0, len(newMap))
	values := make([]V, 0, len(newMap))
	for k, v := range newMap {
		keys = append(keys, k)
		values = append(values, v)
	}

	storedKeys, err := keysOf[K](passiveMap)
	if err != nil {
		return err
	}
	toDelete := slices.DeleteFunc(storedKeys, func(k K) bool {
		_, isWanted := newMap[k]
		return isWanted
	})

	if len(toDelete) > 0 {
		if _, err := passiveMap.BatchDelete(toDelete, nil); err != nil {
			if !errors.Is(err, ebpf.ErrNotSupported) {
				return err
			}
			for _, k := range toDelete {
				if err := passiveMap.Delete(k); err != nil && !errors.Is(err, ebpf.ErrKeyNotExist) {
					return err
				}
			}
		}
	}

	if len(keys) > 0 {
		if _, err := passiveMap.BatchUpdate(keys, values, nil); err != nil {
			if !errors.Is(err, ebpf.ErrNotSupported) {
				return err
			}
			for i, k := range keys {
				if err := passiveMap.Put(k, values[i]); err != nil {
					return err
				}
			}
		}
	}

	return m.setPassiveLen(uint32(len(newMap)))
}

func keysOf[K comparable](stored kernelMap) ([]K, error) {
	var (
		keys     []K
		previous any
	)
	for {
		var key K
		err := stored.NextKey(previous, &key)
		if errors.Is(err, ebpf.ErrKeyNotExist) {
			return keys, nil
		}
		if err != nil {
			return nil, fmt.Errorf("listing the keys of the passive map: %w", err)
		}
		keys = append(keys, key)
		previous = key
	}
}

func (m *bpfMap[K, V]) switchover() error {
	newActive := 1 - m.activePointerCache
	if err := m.activePointer.Set(newActive); err != nil {
		return err
	}
	m.activePointerCache = newActive
	return nil
}

func (m *bpfMap[K, V]) getActiveMap() kernelMap {
	if m.activePointerCache == 0 {
		return m.a
	}
	return m.b
}

func (m *bpfMap[K, V]) getPassiveMap() kernelMap {
	if m.activePointerCache == 0 {
		return m.b
	}
	return m.a
}

func (m *bpfMap[K, V]) setPassiveLen(newLen uint32) error {
	if m.activePointerCache == 0 {
		if err := m.bLen.Set(newLen); err != nil {
			return err
		}
		return nil
	}
	if err := m.aLen.Set(newLen); err != nil {
		return err
	}
	return nil
}
