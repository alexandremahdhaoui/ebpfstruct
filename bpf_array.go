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
	"log/slog"
	"sync"
	"time"

	"github.com/alexandremahdhaoui/ebpfstruct/internal/util"

	"github.com/alexandremahdhaoui/tooling/pkg/flaterrors"
	"github.com/cilium/ebpf"
)

const (
	deferableSwitchoverMaxTries = 3
	deferableSwitchoverTimeout  = 5 * time.Millisecond
)

var (
	ErrEBPFObjectsMustNotBeNil = errors.New("ebpf objects must not be nil")
	ErrCreatingNewArray        = errors.New("creating new array")
)

type Array[T any] interface {
	Done() <-chan struct{}
	Set(values []T) error
	SetAndDeferSwitchover(values []T) (func(), error)
}

func NewArray[T any](
	a, b *ebpf.Map,
	aLen, bLen *ebpf.Variable,
	activePointer *ebpf.Variable,
	doneCh <-chan struct{},
) (Array[T], error) {
	if util.AnyPtrIsNil(a, b, aLen, bLen, activePointer) {
		return nil, flaterrors.Join(ErrEBPFObjectsMustNotBeNil, ErrCreatingNewArray)
	}

	return &bpfArray[T]{
		a:                  a,
		b:                  b,
		aLenCache:          0,
		bLenCache:          0,
		aLen:               aLen,
		bLen:               bLen,
		activePointer:      activePointer,
		activePointerCache: 0,
		doneCh:             doneCh,
	}, nil
}

type bpfArray[T any] struct {
	a, b                 kernelMap
	aLen, bLen           kernelVariable
	aLenCache, bLenCache uint32
	activePointer        kernelVariable
	activePointerCache   uint8
	doneCh               <-chan struct{}
}

func (arr *bpfArray[T]) Done() <-chan struct{} {
	return arr.doneCh
}

func (arr *bpfArray[T]) Set(values []T) error {
	if err := arr.set(values); err != nil {
		return err
	}

	if err := arr.switchover(); err != nil {
		return err
	}

	return nil
}

func (arr *bpfArray[T]) SetAndDeferSwitchover(values []T) (func(), error) {
	if err := arr.set(values); err != nil {
		return nil, err
	}

	return sync.OnceFunc(func() {
		var err error
		for i := range deferableSwitchoverMaxTries {
			if err = arr.switchover(); err != nil {
				time.Sleep(time.Duration(i) * deferableSwitchoverTimeout)
				continue
			}
			return
		}
		slog.Error("cannot perform differable switchover", "err", err.Error())
		panic("CRITICAL ERROR")
	}), nil
}

func (arr *bpfArray[T]) set(values []T) error {
	keys := make([]uint32, len(values))
	for i := range len(values) {
		keys[i] = uint32(i)
	}

	passiveMap := arr.getPassiveMap()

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

	oldLen := arr.getPassiveLenFromCache()
	newLen := uint32(len(values))

	if oldLen > newLen {
		keys := make([]uint32, 0, oldLen-newLen)
		zeroValues := make([]T, 0, oldLen-newLen)
		for i := newLen; i < oldLen; i++ {
			keys = append(keys, i)
			zeroValues = append(zeroValues, *new(T))
		}

		if _, err := passiveMap.BatchUpdate(keys, zeroValues, nil); err != nil {
			if !errors.Is(err, ebpf.ErrNotSupported) {
				return err
			}
			for i, k := range keys {
				if err := passiveMap.Put(k, zeroValues[i]); err != nil {
					return err
				}
			}
		}
	}

	if err := arr.setPassiveLen(newLen); err != nil {
		return err
	}

	return nil
}

func (arr *bpfArray[T]) switchover() error {
	newActive := 1 - arr.activePointerCache
	if err := arr.activePointer.Set(newActive); err != nil {
		return err
	}
	arr.activePointerCache = newActive
	return nil
}

func (arr *bpfArray[T]) getPassiveMap() kernelMap {
	if arr.activePointerCache == 0 {
		return arr.b
	}
	return arr.a
}

func (arr *bpfArray[T]) getPassiveLenFromCache() uint32 {
	if arr.activePointerCache == 0 {
		return arr.bLenCache
	}
	return arr.aLenCache
}

func (arr *bpfArray[T]) setPassiveLen(newLen uint32) error {
	if arr.activePointerCache == 0 {
		if err := arr.bLen.Set(newLen); err != nil {
			return err
		}
		arr.bLenCache = newLen
		return nil
	}
	if err := arr.aLen.Set(newLen); err != nil {
		return err
	}
	arr.aLenCache = newLen
	return nil
}
