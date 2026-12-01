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

// Package openshell is the controller's entry point to the OpenShell Go SDK.
//
// The SDK is an optional dependency: it is compiled into the controller, but
// nothing connects to an OpenShell Gateway unless NewClient is called.
package openshell

import (
	openshellv1 "github.com/NVIDIA/OpenShell/sdk/go/openshell/v1"
)

// NewClient returns a client for the OpenShell Gateway described by cfg.
// Creating a client does not contact the gateway; connection and
// authentication errors surface on the first request.
func NewClient(cfg openshellv1.Config) (openshellv1.ClientInterface, error) {
	client, err := openshellv1.NewClient(cfg)
	if err != nil {
		return nil, err
	}
	return client, nil
}
