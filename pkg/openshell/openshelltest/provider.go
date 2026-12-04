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

// Package openshelltest provides test doubles for the openshell package. It is
// kept apart from that package so that the SDK's in-memory fake is not linked
// into the controller binary.
package openshelltest

import (
	"context"
	"net/http"

	openshellv1 "github.com/NVIDIA/OpenShell/sdk/go/openshell/v1"
	openshellfake "github.com/NVIDIA/OpenShell/sdk/go/openshell/v1/fake"

	"github.com/devfile/devworkspace-operator/apis/controller/v1alpha1"
	"github.com/devfile/devworkspace-operator/pkg/openshell"
)

// FakeClientProvider is an openshell.ClientProvider backed by the SDK's
// in-memory fake instead of a gateway.
type FakeClientProvider struct {
	// Client is the fake that Get returns. Tests use it to seed and inspect
	// gateway state.
	Client *openshellfake.Client
}

var _ openshell.ClientProvider = (*FakeClientProvider)(nil)

// NewFakeClientProvider returns a provider whose Get always returns the same
// in-memory fake client. The fake accepts the SDK's ClientOption values, for
// example to seed health results.
func NewFakeClientProvider(opts ...openshellfake.ClientOption) *FakeClientProvider {
	return &FakeClientProvider{Client: openshellfake.NewClient(opts...)}
}

// Get returns the fake client. As with the real provider, a nil cfg or an
// empty gateway address returns openshell.ErrNotConfigured; the rest of cfg is
// not validated and nothing is read from the cluster.
func (p *FakeClientProvider) Get(_ context.Context, cfg *v1alpha1.OpenShellConfig, _ *http.Client) (openshellv1.ClientInterface, error) {
	if cfg == nil || cfg.GatewayAddress == "" {
		return nil, openshell.ErrNotConfigured
	}
	return p.Client, nil
}

// Close closes the fake client.
func (p *FakeClientProvider) Close() error {
	return p.Client.Close()
}
