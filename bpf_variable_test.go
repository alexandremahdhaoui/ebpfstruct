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
	"testing"

	"github.com/cilium/ebpf"
)

func TestTheVariableTellsWhenItsKernelProgramIsClosed(t *testing.T) {
	programIsClosed := make(chan struct{})
	variable, err := NewVariable[uint8](&ebpf.Variable{}, programIsClosed)
	if err != nil {
		t.Fatal(err)
	}

	select {
	case <-variable.Done():
		t.Fatal("the variable is done before the program is closed")
	default:
	}
	close(programIsClosed)
	select {
	case <-variable.Done():
	default:
		t.Fatal("the variable is not done after the program is closed")
	}
}
