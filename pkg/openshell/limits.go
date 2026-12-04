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

// The gateway has a rule for the length of each of the two names below. They
// are separate rules that have the same value today, so a change of one does
// not change the other.
const (
	// MaxWorkspaceNameLength is the longest OpenShell workspace name the
	// gateway accepts. A longer name is rejected with InvalidArgument. The
	// OpenShell workspace of a DevWorkspace is named after its namespace, so
	// this is also the longest namespace a DevWorkspace with the openshell
	// workload kind can be in.
	MaxWorkspaceNameLength = 19

	// MaxSandboxNameLength is the longest sandbox name the gateway accepts. A
	// longer name is rejected with InvalidArgument.
	MaxSandboxNameLength = 19
)

// WorkspaceNameTooLong reports whether the gateway rejects name as the name of
// an OpenShell workspace because of its length.
func WorkspaceNameTooLong(name string) bool {
	return len(name) > MaxWorkspaceNameLength
}
