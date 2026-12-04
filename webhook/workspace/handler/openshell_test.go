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

package handler

import (
	"context"
	"encoding/json"
	"testing"

	dwv1 "github.com/devfile/api/v2/pkg/apis/workspaces/v1alpha1"
	dwv2 "github.com/devfile/api/v2/pkg/apis/workspaces/v1alpha2"
	"github.com/devfile/api/v2/pkg/attributes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admission/v1"
	authnv1 "k8s.io/api/authentication/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	controllerv1alpha1 "github.com/devfile/devworkspace-operator/apis/controller/v1alpha1"
	"github.com/devfile/devworkspace-operator/pkg/config"
	"github.com/devfile/devworkspace-operator/pkg/constants"
)

const testOpenShellWorkspaceID = "workspace0123456789abcdef"

func buildCreateRequest(t *testing.T, wksp *dwv2.DevWorkspace) admission.Request {
	t.Helper()

	raw, err := json.Marshal(wksp)
	require.NoError(t, err)

	gvk := dwv2.SchemeGroupVersion.WithKind("DevWorkspace")
	return admission.Request{
		AdmissionRequest: admissionv1.AdmissionRequest{
			UID:       "test-uid",
			Namespace: wksp.Namespace,
			Operation: admissionv1.Create,
			Kind:      metav1.GroupVersionKind{Group: gvk.Group, Version: gvk.Version, Kind: gvk.Kind},
			Resource:  metav1.GroupVersionResource{Group: gvk.Group, Version: gvk.Version, Resource: "devworkspaces"},
			UserInfo:  authnv1.UserInfo{UID: "test-user-uid", Username: "test-user"},
			Object:    runtime.RawExtension{Raw: raw},
		},
	}
}

func containerComponent(name string) dwv2.Component {
	return dwv2.Component{
		Name: name,
		ComponentUnion: dwv2.ComponentUnion{
			Container: &dwv2.ContainerComponent{
				Container: dwv2.Container{Image: "quay.io/example/" + name + ":latest"},
			},
		},
	}
}

// workloadKindWorkspace returns a DevWorkspace with the given container
// components. An empty kind leaves the workload-kind attribute unset.
func workloadKindWorkspace(kind string, componentNames ...string) *dwv2.DevWorkspace {
	wksp := &dwv2.DevWorkspace{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-workspace",
			Namespace: "test-namespace",
			Labels:    map[string]string{constants.DevWorkspaceCreatorLabel: "test-user-uid"},
		},
		Spec: dwv2.DevWorkspaceSpec{Started: true},
	}
	for _, name := range componentNames {
		wksp.Spec.Template.Components = append(wksp.Spec.Template.Components, containerComponent(name))
	}
	if kind != "" {
		wksp.Spec.Template.Attributes = attributes.Attributes{}
		wksp.Spec.Template.Attributes.PutString(constants.WorkloadKindAttribute, kind)
	}
	return wksp
}

func withID(wksp *dwv2.DevWorkspace) *dwv2.DevWorkspace {
	wksp.Status.DevWorkspaceId = testOpenShellWorkspaceID
	return wksp
}

func TestWorkloadKindOnCreate(t *testing.T) {
	withParent := workloadKindWorkspace(constants.WorkloadKindOpenShell, "one", "two")
	withParent.Spec.Template.Parent = &dwv2.Parent{
		ImportReference: dwv2.ImportReference{
			ImportReferenceUnion: dwv2.ImportReferenceUnion{
				Kubernetes: &dwv2.KubernetesCustomResourceImportReference{Name: "missing-parent"},
			},
		},
	}
	// The parent does not exist in this test, so the DevWorkspace is created
	// stopped; a stopped DevWorkspace is admitted unresolved.
	withParent.Spec.Started = false

	withContribution := workloadKindWorkspace(constants.WorkloadKindOpenShell, "one", "two")
	withContribution.Spec.Contributions = []dwv2.ComponentContribution{{
		Name: "contribution",
		PluginComponent: dwv2.PluginComponent{
			ImportReference: dwv2.ImportReference{
				ImportReferenceUnion: dwv2.ImportReferenceUnion{
					Kubernetes: &dwv2.KubernetesCustomResourceImportReference{Name: "missing-contribution"},
				},
			},
		},
	}}
	withContribution.Spec.Started = false

	withPlugin := workloadKindWorkspace(constants.WorkloadKindOpenShell)
	withPlugin.Spec.Template.Components = []dwv2.Component{{
		Name: "editor",
		ComponentUnion: dwv2.ComponentUnion{Plugin: &dwv2.PluginComponent{
			ImportReference: dwv2.ImportReference{
				ImportReferenceUnion: dwv2.ImportReferenceUnion{
					Kubernetes: &dwv2.KubernetesCustomResourceImportReference{Name: "missing-plugin"},
				},
			},
		}},
	}}
	withPlugin.Spec.Started = false

	longNamespace := workloadKindWorkspace(constants.WorkloadKindOpenShell, "tools")
	longNamespace.Namespace = "averylongusername-che"
	longNamespaceDeployment := workloadKindWorkspace("", "tools")
	longNamespaceDeployment.Namespace = "averylongusername-che"
	hyphensNamespace := workloadKindWorkspace(constants.WorkloadKindOpenShell, "tools")
	hyphensNamespace.Namespace = "user--che"
	hyphensNamespaceDeployment := workloadKindWorkspace("", "tools")
	hyphensNamespaceDeployment.Namespace = "user--che"

	nonString := workloadKindWorkspace("", "tools")
	nonString.Spec.Template.Attributes = attributes.Attributes{
		constants.WorkloadKindAttribute: apiextensionsv1.JSON{Raw: []byte(`{"kind":"openshell"}`)},
	}

	imageFromVariable := workloadKindWorkspace(constants.WorkloadKindOpenShell, "tools")
	imageFromVariable.Spec.Template.Variables = map[string]string{"agentImage": "quay.io/example/agent:latest"}
	imageFromVariable.Spec.Template.Components[0].Container.Image = "{{agentImage}}"

	imageFromUnknownVariable := workloadKindWorkspace(constants.WorkloadKindOpenShell, "tools")
	imageFromUnknownVariable.Spec.Template.Components[0].Container.Image = "{{agentImage}}"

	tests := []struct {
		name          string
		workspace     *dwv2.DevWorkspace
		allowed       bool
		deniedMessage string
	}{
		{
			name:      "no attribute is admitted",
			workspace: workloadKindWorkspace("", "tools", "sidecar"),
			allowed:   true,
		},
		{
			name:      "deployment is admitted",
			workspace: workloadKindWorkspace(constants.WorkloadKindDeployment, "tools", "sidecar"),
			allowed:   true,
		},
		{
			name:      "openshell with one container is admitted",
			workspace: workloadKindWorkspace(constants.WorkloadKindOpenShell, "tools"),
			allowed:   true,
		},
		{
			name:          "unknown value is denied with the allowed values",
			workspace:     workloadKindWorkspace("pod", "tools"),
			deniedMessage: `invalid value "pod" for attribute controller.devfile.io/workload-kind: allowed values are "deployment" and "openshell"`,
		},
		{
			name:          "non-string value is denied",
			workspace:     nonString,
			deniedMessage: `attribute controller.devfile.io/workload-kind must be a string`,
		},
		{
			name:          "openshell with two containers is denied",
			workspace:     workloadKindWorkspace(constants.WorkloadKindOpenShell, "one", "two"),
			deniedMessage: "devfile is not supported by the openshell workload kind: it has 2 container components",
		},
		{
			name:          "openshell with no components is denied",
			workspace:     workloadKindWorkspace(constants.WorkloadKindOpenShell),
			deniedMessage: "devfile is not supported by the openshell workload kind: it has no container component",
		},
		{
			name:      "openshell with an image from a devfile variable is admitted",
			workspace: imageFromVariable,
			allowed:   true,
		},
		{
			name:          "openshell with an image from a variable that is not defined is denied",
			workspace:     imageFromUnknownVariable,
			deniedMessage: "devfile is not supported by the openshell workload kind",
		},
		{
			name:          "openshell in a namespace whose name is too long for an OpenShell workspace is denied",
			workspace:     longNamespace,
			deniedMessage: "namespace averylongusername-che cannot be used with the openshell workload kind: its name has 21 characters",
		},
		{
			name:      "deployment in a namespace with a long name is admitted",
			workspace: longNamespaceDeployment,
			allowed:   true,
		},
		{
			name:          "openshell in a namespace whose name has consecutive hyphens is denied",
			workspace:     hyphensNamespace,
			deniedMessage: "namespace user--che cannot be used with the openshell workload kind: its name has consecutive hyphens",
		},
		{
			name:      "deployment in a namespace whose name has consecutive hyphens is admitted",
			workspace: hyphensNamespaceDeployment,
			allowed:   true,
		},
		{
			name:      "openshell with a parent skips the shape check",
			workspace: withParent,
			allowed:   true,
		},
		{
			name:      "openshell with a plugin component skips the shape check",
			workspace: withPlugin,
			allowed:   true,
		},
		{
			name:      "openshell with contributions skips the shape check",
			workspace: withContribution,
			allowed:   true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := newTestWebhookHandler(t)
			resp := handler.MutateWorkspaceV1alpha2OnCreate(context.Background(), buildCreateRequest(t, tt.workspace))
			if tt.allowed {
				assert.True(t, resp.Allowed, "expected the DevWorkspace to be admitted, got: %v", resp.Result)
				return
			}
			require.False(t, resp.Allowed)
			assert.Contains(t, resp.Result.Message, tt.deniedMessage)
		})
	}
}

func TestWorkloadKindOnUpdate(t *testing.T) {
	stopped := func(wksp *dwv2.DevWorkspace) *dwv2.DevWorkspace {
		wksp.Spec.Started = false
		return wksp
	}
	withFinalizer := func(wksp *dwv2.DevWorkspace) *dwv2.DevWorkspace {
		wksp.Finalizers = append(wksp.Finalizers, constants.OpenShellCleanupFinalizer)
		return wksp
	}

	tests := []struct {
		name          string
		oldWorkspace  *dwv2.DevWorkspace
		newWorkspace  *dwv2.DevWorkspace
		allowed       bool
		deniedMessage string
	}{
		{
			name:         "no attribute on either side is admitted",
			oldWorkspace: withID(workloadKindWorkspace("", "tools", "sidecar")),
			newWorkspace: withID(workloadKindWorkspace("", "tools", "sidecar", "another")),
			allowed:      true,
		},
		{
			name:          "unknown value is denied",
			oldWorkspace:  workloadKindWorkspace("", "tools"),
			newWorkspace:  workloadKindWorkspace("pod", "tools"),
			deniedMessage: `invalid value "pod" for attribute controller.devfile.io/workload-kind`,
		},
		{
			name:          "unsupported shape is denied",
			oldWorkspace:  withID(workloadKindWorkspace(constants.WorkloadKindOpenShell, "one")),
			newWorkspace:  withID(workloadKindWorkspace(constants.WorkloadKindOpenShell, "one", "two")),
			deniedMessage: "devfile is not supported by the openshell workload kind: it has 2 container components",
		},
		{
			name:         "the kind can change before the DevWorkspace has an ID",
			oldWorkspace: workloadKindWorkspace("", "tools"),
			newWorkspace: workloadKindWorkspace(constants.WorkloadKindOpenShell, "tools"),
			allowed:      true,
		},
		{
			name:          "adding the attribute is denied once the ID is set",
			oldWorkspace:  withID(workloadKindWorkspace("", "tools")),
			newWorkspace:  withID(workloadKindWorkspace(constants.WorkloadKindOpenShell, "tools")),
			deniedMessage: `attribute controller.devfile.io/workload-kind cannot be changed once the DevWorkspace has been created: it is "deployment" and cannot become "openshell"`,
		},
		{
			name:          "removing the attribute is denied once the ID is set",
			oldWorkspace:  withID(workloadKindWorkspace(constants.WorkloadKindOpenShell, "tools")),
			newWorkspace:  withID(workloadKindWorkspace("", "tools")),
			deniedMessage: `it is "openshell" and cannot become "deployment"`,
		},
		{
			name:          "changing the value is denied once the ID is set",
			oldWorkspace:  withID(workloadKindWorkspace(constants.WorkloadKindDeployment, "tools")),
			newWorkspace:  withID(workloadKindWorkspace(constants.WorkloadKindOpenShell, "tools")),
			deniedMessage: `cannot be changed once the DevWorkspace has been created`,
		},
		{
			name:         "a missing attribute and deployment are the same value",
			oldWorkspace: withID(workloadKindWorkspace("", "tools")),
			newWorkspace: withID(workloadKindWorkspace(constants.WorkloadKindDeployment, "tools")),
			allowed:      true,
		},
		{
			name:         "an unchanged template is not checked again when stopping",
			oldWorkspace: withID(workloadKindWorkspace(constants.WorkloadKindOpenShell, "one", "two")),
			newWorkspace: stopped(withID(workloadKindWorkspace(constants.WorkloadKindOpenShell, "one", "two"))),
			allowed:      true,
		},
		{
			name:         "an unchanged template is not checked again when metadata changes",
			oldWorkspace: withFinalizer(withID(workloadKindWorkspace(constants.WorkloadKindOpenShell, "one", "two"))),
			newWorkspace: withID(workloadKindWorkspace(constants.WorkloadKindOpenShell, "one", "two")),
			allowed:      true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := newTestWebhookHandler(t)
			req := buildUpdateRequest(t, tt.oldWorkspace, tt.newWorkspace)
			resp := handler.MutateWorkspaceV1alpha2OnUpdate(context.Background(), req)
			if tt.allowed {
				assert.True(t, resp.Allowed, "expected the update to be admitted, got: %v", resp.Result)
				return
			}
			require.False(t, resp.Allowed)
			assert.Contains(t, resp.Result.Message, tt.deniedMessage)
		})
	}
}

// A DevWorkspace without components gets the default template of the operator
// configuration from the controller, so its shape is not judged at admission.
func TestWorkloadKindWithDefaultTemplate(t *testing.T) {
	handler := newTestWebhookHandler(t)
	config.SetGlobalConfigForTesting(&controllerv1alpha1.OperatorConfiguration{
		Workspace: &controllerv1alpha1.WorkspaceConfig{
			DefaultTemplate: &dwv2.DevWorkspaceTemplateSpecContent{
				Components: []dwv2.Component{containerComponent("default-tools")},
			},
		},
	})
	t.Cleanup(func() { config.SetGlobalConfigForTesting(&controllerv1alpha1.OperatorConfiguration{}) })

	resp := handler.MutateWorkspaceV1alpha2OnCreate(context.Background(),
		buildCreateRequest(t, workloadKindWorkspace(constants.WorkloadKindOpenShell)))
	assert.True(t, resp.Allowed, "expected the DevWorkspace to be admitted, got: %v", resp.Result)
}

// Before a DevWorkspace has an ID its workload kind can still be changed, so
// the namespace is checked then too.
func TestWorkloadKindOnUpdateInNamespaceWithLongName(t *testing.T) {
	oldWksp := workloadKindWorkspace("", "tools")
	oldWksp.Namespace = "averylongusername-che"
	newWksp := workloadKindWorkspace(constants.WorkloadKindOpenShell, "tools")
	newWksp.Namespace = oldWksp.Namespace

	handler := newTestWebhookHandler(t)
	resp := handler.MutateWorkspaceV1alpha2OnUpdate(context.Background(), buildUpdateRequest(t, oldWksp, newWksp))
	require.False(t, resp.Allowed)
	assert.Contains(t, resp.Result.Message, "namespace averylongusername-che cannot be used with the openshell workload kind")
}

// A DevWorkspace without the attribute must get the same admission response as
// it did before the workload kind existed: the same patches, and no denial.
func TestWorkloadKindLeavesOtherDevWorkspacesUnchanged(t *testing.T) {
	handler := newTestWebhookHandler(t)

	created := workloadKindWorkspace("", "tools", "sidecar")
	created.Labels = nil
	createResp := handler.MutateWorkspaceV1alpha2OnCreate(context.Background(), buildCreateRequest(t, created))
	require.True(t, createResp.Allowed)
	var patchedPaths []string
	for _, patch := range createResp.Patches {
		patchedPaths = append(patchedPaths, patch.Path)
	}
	assert.ElementsMatch(t, []string{"/metadata/labels", "/metadata/annotations"}, patchedPaths,
		"only the creator label and the validated-resources annotation should be patched")

	oldWksp := withID(workloadKindWorkspace("", "tools", "sidecar"))
	newWksp := withID(workloadKindWorkspace("", "tools", "sidecar"))
	newWksp.Spec.Started = false
	updateResp := handler.MutateWorkspaceV1alpha2OnUpdate(context.Background(), buildUpdateRequest(t, oldWksp, newWksp))
	assert.True(t, updateResp.Allowed)
	assert.Empty(t, updateResp.Warnings)
}

// A v1alpha1 template has no attributes, so the API server drops workload-kind
// when a DevWorkspace is updated through that version.
func TestV1alpha1UpdateOfOpenShellWorkspace(t *testing.T) {
	update := func(finalizers ...string) admission.Response {
		oldWksp := &dwv1.DevWorkspace{
			ObjectMeta: metav1.ObjectMeta{
				Name:       "test-workspace",
				Namespace:  "test-namespace",
				Labels:     map[string]string{constants.DevWorkspaceCreatorLabel: "test-user-uid"},
				Finalizers: finalizers,
			},
		}
		newWksp := oldWksp.DeepCopy()
		newWksp.Labels["example.com/label"] = "value"

		scheme := runtime.NewScheme()
		require.NoError(t, dwv1.AddToScheme(scheme))
		oldRaw, err := json.Marshal(oldWksp)
		require.NoError(t, err)
		newRaw, err := json.Marshal(newWksp)
		require.NoError(t, err)

		handler := &WebhookHandler{Decoder: admission.NewDecoder(scheme)}
		return handler.MutateWorkspaceV1alpha1OnUpdate(context.Background(), admission.Request{
			AdmissionRequest: admissionv1.AdmissionRequest{
				Operation: admissionv1.Update,
				UserInfo:  authnv1.UserInfo{UID: "test-user-uid"},
				Object:    runtime.RawExtension{Raw: newRaw},
				OldObject: runtime.RawExtension{Raw: oldRaw},
			},
		})
	}

	denied := update(constants.OpenShellCleanupFinalizer)
	assert.False(t, denied.Allowed)
	assert.Contains(t, denied.Result.Message, "cannot be updated through API version v1alpha1")

	assert.True(t, update().Allowed, "Other DevWorkspaces can still be updated through v1alpha1")
}
