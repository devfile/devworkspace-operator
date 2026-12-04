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
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSandboxNameOfGeneratedID(t *testing.T) {
	assert.Equal(t, "d144da91ff9545f8", SandboxName("workspaced144da91ff9545f8"),
		"a generated ID should lose only its prefix")
}

func TestSandboxNameOfOverriddenID(t *testing.T) {
	hexName := regexp.MustCompile(`^[0-9a-f]{16}$`)
	ids := []string{
		"my-workspace",
		"a",
		"d144da91ff9545f8",
		"workspace",
		"workspaceD144DA91FF9545F8",
		"workspaced144da91ff9545f8-extra",
		"Not_A.Valid/Name!",
		strings.Repeat("long", 40),
	}
	names := map[string]string{}
	for _, id := range ids {
		name := SandboxName(id)
		assert.Regexp(t, hexName, name, "ID %q", id)
		assert.NotContains(t, id, name, "the name of an overridden ID %q should come from its hash", id)
		assert.Equal(t, name, SandboxName(id), "the name of ID %q should be stable", id)
		if other, ok := names[name]; ok {
			t.Errorf("IDs %q and %q have the same sandbox name %q", id, other, name)
		}
		names[name] = id
	}
}

func TestSandboxNameFitsTheGatewayLimit(t *testing.T) {
	for _, id := range []string{"workspaced144da91ff9545f8", "custom", strings.Repeat("x", 300), ""} {
		assert.LessOrEqual(t, len(SandboxName(id)), MaxSandboxNameLength, "ID %q", id)
	}
}
