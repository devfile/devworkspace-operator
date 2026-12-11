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

package openshelltest

import (
	"context"
	"testing"

	openshellv1 "github.com/NVIDIA/OpenShell/sdk/go/openshell/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devfile/devworkspace-operator/apis/controller/v1alpha1"
	"github.com/devfile/devworkspace-operator/pkg/openshell"
)

func TestFakeClientProviderReturnsErrNotConfigured(t *testing.T) {
	provider := NewFakeClientProvider()
	defer provider.Close() //nolint:errcheck

	for _, cfg := range []*v1alpha1.OpenShellConfig{nil, {}} {
		client, err := provider.Get(context.Background(), cfg, nil)
		assert.ErrorIs(t, err, openshell.ErrNotConfigured)
		assert.Nil(t, client)
	}
}

func TestFakeClientProviderReturnsUsableFakeClient(t *testing.T) {
	provider := NewFakeClientProvider()
	defer provider.Close() //nolint:errcheck
	ctx := context.Background()
	cfg := &v1alpha1.OpenShellConfig{GatewayAddress: "gateway.invalid:443"}

	client, err := provider.Get(ctx, cfg, nil)
	require.NoError(t, err)
	again, err := provider.Get(ctx, cfg, nil)
	require.NoError(t, err)
	assert.Same(t, client, again)

	spec := &openshellv1.SandboxSpec{Template: &openshellv1.SandboxTemplate{Image: "quay.io/example/image:latest"}}
	_, err = client.Sandboxes().Create(ctx, "default", "test-sandbox", spec, nil)
	require.NoError(t, err)

	// What the provider's client created is visible through the exposed fake.
	sandbox, err := provider.Client.Sandboxes().Get(ctx, "default", "test-sandbox")
	require.NoError(t, err)
	assert.Equal(t, "test-sandbox", sandbox.Name)
}
