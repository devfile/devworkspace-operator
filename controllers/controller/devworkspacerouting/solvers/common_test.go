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

package solvers

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	controllerv1alpha1 "github.com/devfile/devworkspace-operator/apis/controller/v1alpha1"
	"github.com/devfile/devworkspace-operator/pkg/constants"
)

func TestGetDiscoverableServicesForEndpoints(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = controllerv1alpha1.AddToScheme(scheme)

	discoverableEndpoint := controllerv1alpha1.Endpoint{
		Name:       "test-endpoint",
		TargetPort: 8080,
		Exposure:   controllerv1alpha1.PublicEndpointExposure,
		Attributes: controllerv1alpha1.Attributes{}.
			PutBoolean(string(controllerv1alpha1.DiscoverableAttribute), true),
	}
	endpoints := map[string]controllerv1alpha1.EndpointList{
		"machine1": {discoverableEndpoint},
	}

	meta := DevWorkspaceMetadata{
		DevWorkspaceId:         "current-workspace-id",
		DevWorkspaceName:       "current-workspace",
		DevWorkspaceRoutingUID: "current-routing-uid",
		Namespace:              "test-namespace",
	}

	controller := true
	currentLabels := map[string]string{
		constants.DevWorkspaceIDLabel:   "current-workspace-id",
		constants.DevWorkspaceNameLabel: "current-workspace",
	}

	tests := []struct {
		name          string
		existing      []runtime.Object
		expectErr     bool
		expectErrType error
		expectMsg     string
	}{
		{
			name:      "No existing service",
			existing:  []runtime.Object{},
			expectErr: false,
		},
		{
			name: "Existing service with different owner in same namespace",
			existing: []runtime.Object{
				&corev1.Service{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-endpoint",
						Namespace: "test-namespace",
						Labels: map[string]string{
							constants.DevWorkspaceIDLabel:   "other-workspace-id",
							constants.DevWorkspaceNameLabel: "other-workspace",
						},
					},
				},
			},
			expectErr:     true,
			expectErrType: &ServiceConflictError{},
			expectMsg:     "discoverable endpoint 'test-endpoint' is already in use by workspace 'other-workspace'",
		},
		{
			name: "Existing service with same owner (reconciliation)",
			existing: []runtime.Object{
				&corev1.Service{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-endpoint",
						Namespace: "test-namespace",
						Labels: map[string]string{
							constants.DevWorkspaceIDLabel:   "current-workspace-id",
							constants.DevWorkspaceNameLabel: "current-workspace",
						},
					},
				},
			},
			expectErr: false,
		},
		{
			name: "Service with same name in different namespace (should not conflict)",
			existing: []runtime.Object{
				&corev1.Service{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-endpoint",
						Namespace: "other-namespace",
						Labels: map[string]string{
							constants.DevWorkspaceIDLabel:   "other-workspace-id",
							constants.DevWorkspaceNameLabel: "other-workspace",
						},
					},
				},
			},
			expectErr: false,
		},
		{
			name: "Service without workspace ID label",
			existing: []runtime.Object{
				&corev1.Service{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-endpoint",
						Namespace: "test-namespace",
						Labels:    map[string]string{},
					},
				},
			},
			expectErr:     true,
			expectErrType: &ServiceConflictError{},
		},
		{
			name: "Service with this workspace's labels controlled by a stale DevWorkspaceRouting",
			existing: []runtime.Object{
				&corev1.Service{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-endpoint",
						Namespace: "test-namespace",
						Labels:    currentLabels,
						OwnerReferences: []metav1.OwnerReference{
							{
								APIVersion: "controller.devfile.io/v1alpha1",
								Kind:       "DevWorkspaceRouting",
								Name:       "stale-routing",
								UID:        "stale-routing-uid",
								Controller: &controller,
							},
						},
					},
				},
			},
			expectErr:     true,
			expectErrType: &ServiceConflictError{},
		},
		{
			name: "Service with this workspace's labels controlled by this routing (reconciliation)",
			existing: []runtime.Object{
				&corev1.Service{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-endpoint",
						Namespace: "test-namespace",
						Labels:    currentLabels,
						OwnerReferences: []metav1.OwnerReference{
							{
								APIVersion: "controller.devfile.io/v1alpha1",
								Kind:       "DevWorkspaceRouting",
								Name:       "current-routing",
								UID:        "current-routing-uid",
								Controller: &controller,
							},
						},
					},
				},
			},
			expectErr: false,
		},
		{
			name: "Service with this workspace's labels controlled by a non-routing controller",
			existing: []runtime.Object{
				&corev1.Service{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-endpoint",
						Namespace: "test-namespace",
						Labels:    currentLabels,
						OwnerReferences: []metav1.OwnerReference{
							{
								APIVersion: "apps/v1",
								Kind:       "Deployment",
								Name:       "foreign-deployment",
								UID:        "foreign-deployment-uid",
								Controller: &controller,
							},
						},
					},
				},
			},
			expectErr:     true,
			expectErrType: &ServiceConflictError{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(tt.existing...).Build()
			_, err := GetDiscoverableServicesForEndpoints(context.Background(), endpoints, meta, fakeClient)

			if tt.expectErr {
				assert.Error(t, err, "Expected an error but got none")
				if tt.expectErrType != nil {
					assert.IsType(t, tt.expectErrType, err, "Error is of unexpected type")
				}
				if tt.expectMsg != "" {
					assert.Contains(t, err.Error(), tt.expectMsg)
				}
			} else {
				assert.NoError(t, err, "Got unexpected error")
			}
		})
	}
}

func TestGetDiscoverableServicesForEndpoints_MultipleEndpoints(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = controllerv1alpha1.AddToScheme(scheme)

	endpoints := map[string]controllerv1alpha1.EndpointList{
		"machine1": {
			{
				Name:       "postgresql",
				TargetPort: 5432,
				Exposure:   controllerv1alpha1.InternalEndpointExposure,
				Attributes: controllerv1alpha1.Attributes{}.
					PutBoolean(string(controllerv1alpha1.DiscoverableAttribute), true),
			},
			{
				Name:       "redis",
				TargetPort: 6379,
				Exposure:   controllerv1alpha1.InternalEndpointExposure,
				Attributes: controllerv1alpha1.Attributes{}.
					PutBoolean(string(controllerv1alpha1.DiscoverableAttribute), true),
			},
			{
				Name:       "http",
				TargetPort: 8080,
				Exposure:   controllerv1alpha1.PublicEndpointExposure,
				// Not discoverable
			},
		},
	}

	meta := DevWorkspaceMetadata{
		DevWorkspaceId:   "current-workspace-id",
		DevWorkspaceName: "current-workspace",
		Namespace:        "test-namespace",
		PodSelector: map[string]string{
			constants.DevWorkspaceIDLabel: "current-workspace",
		},
	}

	t.Run("Multiple discoverable endpoints without conflicts", func(t *testing.T) {
		fakeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
		services, err := GetDiscoverableServicesForEndpoints(context.Background(), endpoints, meta, fakeClient)
		assert.NoError(t, err)
		assert.Len(t, services, 2, "Should create 2 discoverable services (postgresql and redis, not http)")

		serviceNames := make(map[string]bool)
		for _, svc := range services {
			serviceNames[svc.Name] = true
		}
		assert.True(t, serviceNames["postgresql"], "Should have postgresql service")
		assert.True(t, serviceNames["redis"], "Should have redis service")
		assert.False(t, serviceNames["http"], "Should not have http service (not discoverable)")
	})

	t.Run("Conflict on one of multiple endpoints", func(t *testing.T) {
		existingService := &corev1.Service{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "postgresql",
				Namespace: "test-namespace",
				Labels: map[string]string{
					constants.DevWorkspaceIDLabel:   "other-workspace-id",
					constants.DevWorkspaceNameLabel: "other-workspace",
				},
			},
		}
		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(existingService).Build()
		_, err := GetDiscoverableServicesForEndpoints(context.Background(), endpoints, meta, fakeClient)
		assert.Error(t, err, "Should error when one endpoint conflicts")
		assert.IsType(t, &ServiceConflictError{}, err)
		assert.Contains(t, err.Error(), "postgresql")
	})
}

// Two containers in the same workspace can declare discoverable endpoints named "my--endpoint" and "my-endpoint".
// These distinct, CRD-valid names pass devfilevalidation.ValidateComponents' raw-name uniqueness check but
// collide after common.EndpointName collapses repeated hyphens to the same Service name.
func TestGetDiscoverableServicesForEndpoints_SameWorkspaceDuplicateName(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = controllerv1alpha1.AddToScheme(scheme)

	// Two different containers ("machine1", "machine2") each expose their own discoverable endpoint with a
	// different raw name, but both sanitize to the same Service name - and they target different ports.
	endpoints := map[string]controllerv1alpha1.EndpointList{
		"machine1": {
			{
				Name:       "my--endpoint",
				TargetPort: 5000,
				Exposure:   controllerv1alpha1.PublicEndpointExposure,
				Attributes: controllerv1alpha1.Attributes{}.
					PutBoolean(string(controllerv1alpha1.DiscoverableAttribute), true),
			},
		},
		"machine2": {
			{
				Name:       "my-endpoint",
				TargetPort: 6000,
				Exposure:   controllerv1alpha1.PublicEndpointExposure,
				Attributes: controllerv1alpha1.Attributes{}.
					PutBoolean(string(controllerv1alpha1.DiscoverableAttribute), true),
			},
		},
	}

	meta := DevWorkspaceMetadata{
		DevWorkspaceId:   "current-workspace-id",
		DevWorkspaceName: "current-workspace",
		Namespace:        "test-namespace",
	}

	fakeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
	services, err := GetDiscoverableServicesForEndpoints(context.Background(), endpoints, meta, fakeClient)

	assert.Error(t, err, "Expected a conflict error for two same-workspace endpoints sharing a Service name")
	duplicateErr, ok := err.(*DuplicateEndpointError)
	if !assert.True(t, ok, "Error should be a DuplicateEndpointError") {
		return
	}
	assert.Equal(t, "my-endpoint", duplicateErr.EndpointName)
	assert.EqualError(t, duplicateErr, "discoverable endpoints 'my--endpoint' and 'my-endpoint' both normalize to Service name 'my-endpoint'")
	assert.Nil(t, services, "Expected no services to be produced on conflict")
}

// Generated by Codex.
func TestGetDiscoverableServicesForEndpoints_DuplicateNameOrderIsStable(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = controllerv1alpha1.AddToScheme(scheme)

	discoverableEndpoint := func(name string) controllerv1alpha1.Endpoint {
		return controllerv1alpha1.Endpoint{
			Name:       name,
			TargetPort: 5000,
			Exposure:   controllerv1alpha1.PublicEndpointExposure,
			Attributes: controllerv1alpha1.Attributes{}.
				PutBoolean(string(controllerv1alpha1.DiscoverableAttribute), true),
		}
	}
	endpoints := map[string]controllerv1alpha1.EndpointList{
		"machine1": {discoverableEndpoint("my-endpoint")},
		"machine2": {discoverableEndpoint("my--endpoint")},
		"machine3": {discoverableEndpoint("other-endpoint")},
		"machine4": {discoverableEndpoint("other--endpoint")},
	}
	meta := DevWorkspaceMetadata{
		DevWorkspaceId:   "current-workspace-id",
		DevWorkspaceName: "current-workspace",
		Namespace:        "test-namespace",
	}
	fakeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
	const wantError = "discoverable endpoints 'my-endpoint' and 'my--endpoint' both normalize to Service name 'my-endpoint'"

	for range 32 {
		services, err := GetDiscoverableServicesForEndpoints(context.Background(), endpoints, meta, fakeClient)
		duplicateErr, ok := err.(*DuplicateEndpointError)
		if !assert.True(t, ok, "Error should be a DuplicateEndpointError") {
			return
		}
		assert.Equal(t, "my--endpoint", duplicateErr.EndpointName)
		assert.EqualError(t, duplicateErr, wantError)
		assert.Nil(t, services, "Expected no services to be produced on conflict")
	}
}
