/*
 * Copyright 2026 Alexandre Mahdhaoui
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
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/cilium/ebpf"
)

type memoryMap struct {
	entries        map[string]uint32
	batchSupported bool
}

func (m *memoryMap) BatchUpdate(keys, values any, _ *ebpf.BatchOptions) (int, error) {
	if !m.batchSupported {
		return 0, ebpf.ErrNotSupported
	}
	for i, key := range keys.([]string) {
		m.entries[key] = values.([]uint32)[i]
	}
	return len(keys.([]string)), nil
}

func (m *memoryMap) BatchDelete(keys any, _ *ebpf.BatchOptions) (int, error) {
	if !m.batchSupported {
		return 0, ebpf.ErrNotSupported
	}
	for i, key := range keys.([]string) {
		if err := m.Delete(key); err != nil {
			return i, err
		}
	}
	return len(keys.([]string)), nil
}

func (m *memoryMap) Put(key, value any) error {
	m.entries[key.(string)] = value.(uint32)
	return nil
}

func (m *memoryMap) Delete(key any) error {
	if _, exists := m.entries[key.(string)]; !exists {
		return ebpf.ErrKeyNotExist
	}
	delete(m.entries, key.(string))
	return nil
}

func (m *memoryMap) NextKey(key, nextKeyOut any) error {
	keys := slices.Sorted(maps.Keys(m.entries))
	next := 0
	if key != nil {
		next = slices.Index(keys, key.(string)) + 1
	}
	if next == len(keys) {
		return ebpf.ErrKeyNotExist
	}
	*nextKeyOut.(*string) = keys[next]
	return nil
}

type memoryVariable struct{ value any }

func (v *memoryVariable) Set(value any) error {
	v.value = value
	return nil
}

type mapThatLosesAKeyAfterItsListing struct {
	*memoryMap
	lostKey string
}

func (m *mapThatLosesAKeyAfterItsListing) NextKey(key, nextKeyOut any) error {
	err := m.memoryMap.NextKey(key, nextKeyOut)
	if err != nil {
		delete(m.entries, m.lostKey)
	}
	return err
}

func TestADeletionRemovesTheOtherKeysWhenOneKeyIsAlreadyMissing(t *testing.T) {
	for name, batchSupported := range map[string]bool{
		"the kernel supports batches":          true,
		"the kernel supports only single keys": false,
	} {
		t.Run("deletion of keys, "+name, func(t *testing.T) {
			active := &memoryMap{entries: map[string]uint32{"kept": 1, "ended": 2}, batchSupported: batchSupported}
			sessions := &bpfMap[string, uint32]{a: active}

			if err := sessions.BatchDelete([]string{"missing", "ended"}); err != nil {
				t.Fatal(err)
			}
			if expected := map[string]uint32{"kept": 1}; !maps.Equal(active.entries, expected) {
				t.Errorf("the active map holds %v and not %v", active.entries, expected)
			}
		})
		t.Run("replacement of all entries, "+name, func(t *testing.T) {
			passive := &memoryMap{entries: map[string]uint32{"ended": 1, "late": 2}, batchSupported: batchSupported}
			sessions := &bpfMap[string, uint32]{
				a: &memoryMap{}, b: &mapThatLosesAKeyAfterItsListing{memoryMap: passive, lostKey: "ended"},
				aLen: &memoryVariable{}, bLen: &memoryVariable{}, activePointer: &memoryVariable{},
			}

			if err := sessions.Set(map[string]uint32{"new": 3}); err != nil {
				t.Fatal(err)
			}
			if expected := map[string]uint32{"new": 3}; !maps.Equal(passive.entries, expected) {
				t.Errorf("the new active map holds %v and not %v", passive.entries, expected)
			}
		})
	}
}

func TestASwitchoverActivatesExactlyTheNewEntries(t *testing.T) {
	for name, batchSupported := range map[string]bool{
		"the kernel supports batches":          true,
		"the kernel supports only single keys": false,
	} {
		t.Run(name, func(t *testing.T) {
			a := &memoryMap{entries: map[string]uint32{}, batchSupported: batchSupported}
			b := &memoryMap{entries: map[string]uint32{}, batchSupported: batchSupported}
			activePointer := &memoryVariable{value: uint8(0)}
			sessions := &bpfMap[string, uint32]{
				a: a, b: b,
				aLen: &memoryVariable{}, bLen: &memoryVariable{},
				activePointer: activePointer,
			}
			active := func() *memoryMap {
				if activePointer.value == uint8(0) {
					return a
				}
				return b
			}

			for step, change := range []struct {
				writtenByTheKernelProgram map[string]uint32
				next                      map[string]uint32
			}{
				{writtenByTheKernelProgram: map[string]uint32{"known": 2, "unknown": 1}, next: map[string]uint32{"known": 1}},
				{next: map[string]uint32{}},
				{next: map[string]uint32{"other": 0}},
				{writtenByTheKernelProgram: map[string]uint32{"late": 0}, next: map[string]uint32{}},
				{next: map[string]uint32{"other": 1}},
			} {
				maps.Copy(active().entries, change.writtenByTheKernelProgram)
				switchover, err := sessions.SetAndDeferSwitchover(change.next)
				if err != nil {
					t.Fatalf("change %d: %v", step, err)
				}
				switchover()
				if !reflect.DeepEqual(active().entries, change.next) {
					t.Errorf("change %d: the active map holds %v and not %v", step, active().entries, change.next)
				}
			}
		})
	}
}
