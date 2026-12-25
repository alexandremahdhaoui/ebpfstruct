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
	"errors"
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/cilium/ebpf"
)

var errOfTheKernel = errors.New("the kernel refused the call")

type kernelCalls struct {
	untilFailure int
	readByPacket func()
}

func (c *kernelCalls) failsNow() bool {
	if c.readByPacket != nil {
		c.readByPacket()
	}
	c.untilFailure--
	return c.untilFailure == 0
}

type failingMap struct {
	kernelMap
	calls *kernelCalls
}

func firstHalf(values any) any {
	all := reflect.ValueOf(values)
	return all.Slice(0, all.Len()/2).Interface()
}

func (m *failingMap) BatchUpdate(keys, values any, options *ebpf.BatchOptions) (int, error) {
	if m.calls.failsNow() {
		count, _ := m.kernelMap.BatchUpdate(firstHalf(keys), firstHalf(values), options)
		return count, errOfTheKernel
	}
	return m.kernelMap.BatchUpdate(keys, values, options)
}

func (m *failingMap) BatchDelete(keys any, options *ebpf.BatchOptions) (int, error) {
	if m.calls.failsNow() {
		count, _ := m.kernelMap.BatchDelete(firstHalf(keys), options)
		return count, errOfTheKernel
	}
	return m.kernelMap.BatchDelete(keys, options)
}

func (m *failingMap) Put(key, value any) error {
	if m.calls.failsNow() {
		return errOfTheKernel
	}
	return m.kernelMap.Put(key, value)
}

func (m *failingMap) Delete(key any) error {
	if m.calls.failsNow() {
		return errOfTheKernel
	}
	return m.kernelMap.Delete(key)
}

func (m *failingMap) NextKey(key, nextKeyOut any) error {
	if m.calls.failsNow() {
		return errOfTheKernel
	}
	return m.kernelMap.NextKey(key, nextKeyOut)
}

type failingVariable struct {
	kernelVariable
	calls *kernelCalls
}

func (v *failingVariable) Set(value any) error {
	if v.calls.failsNow() {
		return errOfTheKernel
	}
	return v.kernelVariable.Set(value)
}

func failAtEachCall(t *testing.T, run func(t *testing.T, batchSupported bool, failingCall int) (failed bool)) {
	t.Helper()
	for _, batchSupported := range []bool{true, false} {
		failingCall := 1
		for run(t, batchSupported, failingCall) {
			failingCall++
		}
		if failingCall < 4 {
			t.Errorf("only %d calls failed", failingCall-1)
		}
	}
}

func TestARepeatedSetOfAMapEndsInTheWantedEntriesAfterAFailureAtAnyCall(t *testing.T) {
	first := map[string]uint32{"a": 1, "b": 2, "c": 3, "d": 4}
	failed := map[string]uint32{"c": 5, "e": 6, "f": 7, "g": 8}

	for _, repeated := range []map[string]uint32{failed, {"h": 9}, {}} {
		failAtEachCall(t, func(t *testing.T, batchSupported bool, failingCall int) bool {
			t.Helper()
			a := &memoryMap{entries: map[string]uint32{}, batchSupported: batchSupported}
			b := &memoryMap{entries: map[string]uint32{}, batchSupported: batchSupported}
			aLen, bLen, activePointer := &memoryVariable{}, &memoryVariable{}, &memoryVariable{value: uint8(0)}
			calls := &kernelCalls{}
			sessions := &bpfMap[string, uint32]{
				a: &failingMap{a, calls}, b: &failingMap{b, calls},
				aLen: &failingVariable{aLen, calls}, bLen: &failingVariable{bLen, calls},
				activePointer: &failingVariable{activePointer, calls},
			}
			for range 2 {
				if err := sessions.Set(first); err != nil {
					t.Fatal(err)
				}
			}

			calls.readByPacket = func() {
				if activePointer.value == uint8(0) && !maps.Equal(a.entries, first) {
					t.Fatalf("around a failure at call %d with batches %t a packet reads %v before the switchover and not %v",
						failingCall, batchSupported, a.entries, first)
				}
			}
			calls.untilFailure = failingCall
			err := sessions.Set(failed)
			calls.untilFailure = 0

			if err := sessions.Set(repeated); err != nil {
				t.Fatalf("the repetition after a failure at call %d failed: %v", failingCall, err)
			}
			active, length := a, aLen
			if activePointer.value == uint8(1) {
				active, length = b, bLen
			}
			if !maps.Equal(active.entries, repeated) || length.value != uint32(len(repeated)) {
				t.Errorf("after a failure at call %d with batches %t the active map holds %v with the length %v and not %v",
					failingCall, batchSupported, active.entries, length.value, repeated)
			}
			return err != nil
		})
	}
}

func TestARepeatedSetOfAnArrayEndsInTheWantedValuesAfterAFailureAtAnyCall(t *testing.T) {
	first := []string{"a", "b", "c"}
	failed := []string{"d", "e", "f", "g", "h", "i"}

	for _, firstContent := range [][]string{first, {"a", "b", "c", "d", "e", "f", "g"}} {
		for _, repeated := range [][]string{failed, {"j"}, {}} {
			failAtEachCall(t, func(t *testing.T, batchSupported bool, failingCall int) bool {
				t.Helper()
				a := &memoryArray{slots: make([]string, 8), batchSupported: batchSupported}
				b := &memoryArray{slots: make([]string, 8), batchSupported: batchSupported}
				aLen, bLen, activePointer := &memoryVariable{}, &memoryVariable{}, &memoryVariable{value: uint8(0)}
				calls := &kernelCalls{}
				backends := &bpfArray[string]{
					a: &failingMap{a, calls}, b: &failingMap{b, calls},
					aLen: &failingVariable{aLen, calls}, bLen: &failingVariable{bLen, calls},
					activePointer: &failingVariable{activePointer, calls},
				}
				for range 2 {
					if err := backends.Set(firstContent); err != nil {
						t.Fatal(err)
					}
				}
				slotsBefore := slices.Clone(a.slots)

				calls.readByPacket = func() {
					if activePointer.value == uint8(0) && !slices.Equal(a.slots, slotsBefore) {
						t.Fatalf("around a failure at call %d with batches %t a packet reads %q before the switchover and not %q",
							failingCall, batchSupported, a.slots, slotsBefore)
					}
				}
				calls.untilFailure = failingCall
				err := backends.Set(failed)
				calls.untilFailure = 0

				if err := backends.Set(repeated); err != nil {
					t.Fatalf("the repetition after a failure at call %d failed: %v", failingCall, err)
				}
				active, length := a, aLen
				if activePointer.value == uint8(1) {
					active, length = b, bLen
				}
				wanted := make([]string, 8)
				copy(wanted, repeated)
				if !slices.Equal(active.slots, wanted) || length.value != uint32(len(repeated)) {
					t.Errorf("after a failure at call %d with batches %t the active array holds %q with the length %v and not %q",
						failingCall, batchSupported, active.slots, length.value, wanted)
				}
				return err != nil
			})
		}
	}
}

func TestARepeatedSetOfAVariableEndsInTheWantedValueAfterAFailure(t *testing.T) {
	stored, calls := &memoryVariable{value: "first"}, &kernelCalls{untilFailure: 1}
	variable := &bpfVariable[string]{obj: &failingVariable{stored, calls}}

	if err := variable.Set("failed"); !errors.Is(err, errOfTheKernel) || stored.value != "first" {
		t.Fatalf("the failed call answered %v and stored %v", err, stored.value)
	}
	if err := variable.Set("wanted"); err != nil || stored.value != "wanted" {
		t.Errorf("the repeated call answered %v and stored %v", err, stored.value)
	}
}
