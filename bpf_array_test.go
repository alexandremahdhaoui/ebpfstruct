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
	"slices"
	"testing"

	"github.com/cilium/ebpf"
)

type memoryArray struct {
	kernelMap
	slots          []string
	batchSupported bool
}

func (m *memoryArray) BatchUpdate(keys, values any, _ *ebpf.BatchOptions) (int, error) {
	if !m.batchSupported {
		return 0, ebpf.ErrNotSupported
	}
	for i, key := range keys.([]uint32) {
		m.slots[key] = values.([]string)[i]
	}
	return len(keys.([]uint32)), nil
}

func (m *memoryArray) Put(key, value any) error {
	m.slots[key.(uint32)] = value.(string)
	return nil
}

func TestTheActiveArrayStaysUnchangedUntilTheSwitchover(t *testing.T) {
	for name, batchSupported := range map[string]bool{
		"the kernel supports batches":          true,
		"the kernel supports only single keys": false,
	} {
		t.Run(name, func(t *testing.T) {
			a := &memoryArray{slots: make([]string, 3), batchSupported: batchSupported}
			b := &memoryArray{slots: make([]string, 3), batchSupported: batchSupported}
			activePointer := &memoryVariable{value: uint8(0)}
			aLen, bLen := &memoryVariable{}, &memoryVariable{}
			backends := &bpfArray[string]{a: a, b: b, aLen: aLen, bLen: bLen, activePointer: activePointer}
			active := func() (*memoryArray, *memoryVariable) {
				if activePointer.value == uint8(0) {
					return a, aLen
				}
				return b, bLen
			}

			if err := backends.Set([]string{"first", "second", "third"}); err != nil {
				t.Fatal(err)
			}
			for _, values := range [][]string{{"fourth"}, {"fifth", "sixth"}, {}} {
				slots, length := active()
				slotsBefore, lengthBefore := slices.Clone(slots.slots), length.value
				switchover, err := backends.SetAndDeferSwitchover(values)
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(slots.slots, slotsBefore) || length.value != lengthBefore {
					t.Errorf("before the switchover to %q the active array changed from %q to %q", values, slotsBefore, slots.slots)
				}

				switchover()
				slots, length = active()
				if !slices.Equal(slots.slots[:len(values)], values) || length.value != uint32(len(values)) {
					t.Errorf("after the switchover the active array holds %q with the length %v and not %q", slots.slots, length.value, values)
				}
			}
		})
	}
}

func TestASwitchoverClearsEverySlotBehindTheNewValues(t *testing.T) {
	const slotCount = 6
	for name, batchSupported := range map[string]bool{
		"the kernel supports batches":          true,
		"the kernel supports only single keys": false,
	} {
		t.Run(name, func(t *testing.T) {
			a := &memoryArray{slots: make([]string, slotCount), batchSupported: batchSupported}
			b := &memoryArray{slots: make([]string, slotCount), batchSupported: batchSupported}
			activePointer := &memoryVariable{value: uint8(0)}
			backends := &bpfArray[string]{
				a: a, b: b,
				aLen: &memoryVariable{}, bLen: &memoryVariable{},
				activePointer: activePointer,
			}

			for step, values := range [][]string{
				{"v", "w", "x", "y", "z"},
				{"v", "w", "x"},
				{"v", "w"},
				{"v"},
				{},
				{"v", "w", "x", "y", "z", "last"},
				{"v"},
				{"v", "w"},
			} {
				switchover, err := backends.SetAndDeferSwitchover(values)
				if err != nil {
					t.Fatalf("change %d: %v", step, err)
				}
				switchover()

				active := b
				if activePointer.value == uint8(0) {
					active = a
				}
				expected := make([]string, slotCount)
				copy(expected, values)
				if !slices.Equal(active.slots, expected) {
					t.Errorf("change %d: the active array holds %q and not %q", step, active.slots, expected)
				}
			}
		})
	}
}
