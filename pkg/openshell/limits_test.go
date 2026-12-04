//
// Copyright (c) 2019-2026 Red Hat, Inc.
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//

package openshell

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestWorkspaceNameProblem(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		problem string
	}{
		{name: "short name", input: "user-che"},
		{name: "name of the longest length", input: strings.Repeat("a", MaxWorkspaceNameLength)},
		{name: "single hyphens", input: "a-b-c-d"},
		{
			name:    "one character too long",
			input:   strings.Repeat("a", MaxWorkspaceNameLength+1),
			problem: "its name has 20 characters, and the OpenShell workspace that is named after it can have at most 19",
		},
		{
			name:    "consecutive hyphens",
			input:   "user--che",
			problem: "its name has consecutive hyphens, which the name of the OpenShell workspace that is named after it cannot have",
		},
		{
			name:    "too long is reported before consecutive hyphens",
			input:   "averylongusername--che",
			problem: "its name has 22 characters, and the OpenShell workspace that is named after it can have at most 19",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.problem, WorkspaceNameProblem(tt.input))
		})
	}
}
