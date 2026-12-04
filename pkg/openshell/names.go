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
	"crypto/sha256"
	"encoding/hex"
	"regexp"
)

// MaxSandboxNameLength is the longest sandbox name the OpenShell Gateway
// accepts. A longer name is rejected with InvalidArgument.
const MaxSandboxNameLength = 19

// sandboxNameLength is the length of every name SandboxName returns.
const sandboxNameLength = 16

// generatedDevWorkspaceID matches a DevWorkspace ID the operator generated:
// "workspace" followed by 16 hexadecimal digits of the DevWorkspace's UID.
var generatedDevWorkspaceID = regexp.MustCompile(`^workspace([0-9a-f]{16})$`)

// SandboxName returns the name of the sandbox of the DevWorkspace with the
// given ID. The ID itself cannot be used: it is longer than
// MaxSandboxNameLength.
//
// For an ID the operator generated, the name is the ID without its "workspace"
// prefix, so that the sandbox is easy to match to its DevWorkspace. Any other
// ID was set by the user with the DevWorkspace ID override attribute and may
// have any length and characters, so the name is derived from its hash.
//
// The name depends only on the ID, so it is the same on every reconcile, and
// two DevWorkspaces get the same name only if a hash prefix collides with
// another ID's hexadecimal digits.
func SandboxName(devworkspaceID string) string {
	if match := generatedDevWorkspaceID.FindStringSubmatch(devworkspaceID); match != nil {
		return match[1]
	}
	sum := sha256.Sum256([]byte(devworkspaceID))
	return hex.EncodeToString(sum[:])[:sandboxNameLength]
}
