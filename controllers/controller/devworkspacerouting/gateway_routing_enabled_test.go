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

package devworkspacerouting

import (
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"

	controllerv1alpha1 "github.com/devfile/devworkspace-operator/apis/controller/v1alpha1"
	"github.com/devfile/devworkspace-operator/controllers/controller/devworkspacerouting/solvers"
	"github.com/devfile/devworkspace-operator/pkg/infrastructure"
)

// cheLikeSolverGetter mirrors che-operator's CheRouterGetter, which supports only the "che" routing class
// (its isSupported is `routingClass == "che"`). It stands in for any consumer that embeds this reconciler
// without a gateway-api solver.
type cheLikeSolverGetter struct{}

func (cheLikeSolverGetter) SetupControllerManager(*builder.Builder) error { return nil }
func (cheLikeSolverGetter) HasSolver(routingClass controllerv1alpha1.DevWorkspaceRoutingClass) bool {
	return routingClass == "che"
}
func (cheLikeSolverGetter) GetSolver(client.Client, controllerv1alpha1.DevWorkspaceRoutingClass) (solvers.RoutingSolver, error) {
	return nil, solvers.RoutingNotSupported
}

// TestGatewayAPIRoutingEnabled locks in option B1: HTTPRoute watch/sync is enabled only when the Gateway
// API CRD is served AND this operator's solver set supports the gateway-api routing class. In particular a
// che-like consumer (no gateway-api solver) must not enable it even on a cluster that serves the CRD, so it
// is not forced to register gwapiv1 in its scheme or grant httproutes RBAC.
func TestGatewayAPIRoutingEnabled(t *testing.T) {
	infrastructure.InitializeForTesting(infrastructure.Kubernetes)
	// The Gateway API installed flag is global; other tests in this package rely on its current value, so
	// capture it and restore exactly that on exit to keep this test state-neutral.
	prevInstalled := infrastructure.IsGatewayAPIInstalled()
	defer infrastructure.SetGatewayAPIInstalledForTesting(prevInstalled)

	cases := []struct {
		name             string
		gatewayInstalled bool
		solverGetter     solvers.RoutingSolverGetter
		want             bool
	}{
		{
			name:             "CRD installed and gateway-api solver supported",
			gatewayInstalled: true,
			solverGetter:     &solvers.SolverGetter{},
			want:             true,
		},
		{
			name:             "CRD installed but solver does not support gateway-api (che-like consumer)",
			gatewayInstalled: true,
			solverGetter:     cheLikeSolverGetter{},
			want:             false,
		},
		{
			name:             "CRD not installed but gateway-api solver supported",
			gatewayInstalled: false,
			solverGetter:     &solvers.SolverGetter{},
			want:             false,
		},
		{
			name:             "CRD not installed and solver does not support gateway-api",
			gatewayInstalled: false,
			solverGetter:     cheLikeSolverGetter{},
			want:             false,
		},
		{
			name:             "nil solver getter is treated as not enabled",
			gatewayInstalled: true,
			solverGetter:     nil,
			want:             false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			infrastructure.SetGatewayAPIInstalledForTesting(tc.gatewayInstalled)
			r := &DevWorkspaceRoutingReconciler{SolverGetter: tc.solverGetter}
			if got := r.gatewayAPIRoutingEnabled(); got != tc.want {
				t.Errorf("gatewayAPIRoutingEnabled() = %v, want %v", got, tc.want)
			}
		})
	}
}
