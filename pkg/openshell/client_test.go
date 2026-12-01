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
	"context"
	"testing"

	openshellv1 "github.com/NVIDIA/OpenShell/sdk/go/openshell/v1"
	openshellfake "github.com/NVIDIA/OpenShell/sdk/go/openshell/v1/fake"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewClientDoesNotContactGateway(t *testing.T) {
	// Nothing listens on this address. Creating and closing a client must still
	// succeed, since the connection is only established on the first request.
	client, err := NewClient(openshellv1.Config{Address: "http://127.0.0.1:1"})
	require.NoError(t, err)
	require.NotNil(t, client)
	assert.NoError(t, client.Close())
}

func TestNewClientRejectsEmptyAddress(t *testing.T) {
	client, err := NewClient(openshellv1.Config{})
	assert.True(t, openshellv1.IsInvalidArgument(err), "expected an InvalidArgument error, got: %v", err)
	assert.Nil(t, client)
}

// The SDK's in-memory fake is what controller tests use in place of a gateway.
// This checks that it is usable through the same interface NewClient returns.
func TestFakeClientSupportsSandboxLifecycle(t *testing.T) {
	var client openshellv1.ClientInterface = openshellfake.NewClient()
	defer client.Close() //nolint:errcheck

	ctx := context.Background()
	spec := &openshellv1.SandboxSpec{Template: &openshellv1.SandboxTemplate{Image: "quay.io/example/image:latest"}}

	created, err := client.Sandboxes().Create(ctx, "default", "test-sandbox", spec, nil)
	require.NoError(t, err)
	assert.Equal(t, "test-sandbox", created.Name)

	stopped, err := client.Sandboxes().Stop(ctx, "default", "test-sandbox")
	require.NoError(t, err)
	assert.Equal(t, openshellv1.SandboxStopped, stopped.Status.Phase)

	_, err = client.Sandboxes().Delete(ctx, "default", "test-sandbox")
	require.NoError(t, err)

	_, err = client.Sandboxes().Get(ctx, "default", "test-sandbox")
	assert.True(t, openshellv1.IsNotFound(err), "expected a NotFound error, got: %v", err)
}
