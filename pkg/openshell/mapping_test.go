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
	"testing"

	openshellv1 "github.com/NVIDIA/OpenShell/sdk/go/openshell/v1"
	dw "github.com/devfile/api/v2/pkg/apis/workspaces/v1alpha2"
	"github.com/devfile/api/v2/pkg/attributes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apiext "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/utils/pointer"

	"github.com/devfile/devworkspace-operator/pkg/constants"
)

const testImage = "quay.io/example/tools:latest"

// defaultEnvironment is what every sandbox gets regardless of the devfile.
func defaultEnvironment() map[string]string {
	return map[string]string{
		"PROJECTS_ROOT":  "/sandbox",
		"PROJECT_SOURCE": "/sandbox",
	}
}

func containerComponent(name string, container dw.ContainerComponent) dw.Component {
	return dw.Component{
		Name:           name,
		ComponentUnion: dw.ComponentUnion{Container: &container},
	}
}

func templateWith(components ...dw.Component) *dw.DevWorkspaceTemplateSpec {
	return &dw.DevWorkspaceTemplateSpec{
		DevWorkspaceTemplateSpecContent: dw.DevWorkspaceTemplateSpecContent{Components: components},
	}
}

func templateWithContainer(container dw.ContainerComponent) *dw.DevWorkspaceTemplateSpec {
	return templateWith(containerComponent("tools", container))
}

func jsonAttribute(key, value string) attributes.Attributes {
	return attributes.Attributes{key: apiext.JSON{Raw: []byte(value)}}
}

func TestToSandboxRequestMapsFields(t *testing.T) {
	tests := []struct {
		name             string
		template         *dw.DevWorkspaceTemplateSpec
		runtimeClassName string
		expected         *SandboxRequest
	}{
		{
			name:     "image",
			template: templateWithContainer(dw.ContainerComponent{Container: dw.Container{Image: testImage}}),
			expected: &SandboxRequest{
				Spec: &openshellv1.SandboxSpec{
					Environment: defaultEnvironment(),
					Template:    &openshellv1.SandboxTemplate{Image: testImage},
				},
			},
		},
		{
			name: "image without a digest is not rejected",
			template: templateWithContainer(dw.ContainerComponent{
				Container: dw.Container{Image: "registry.example.com/tools"},
			}),
			expected: &SandboxRequest{
				Spec: &openshellv1.SandboxSpec{
					Environment: defaultEnvironment(),
					Template:    &openshellv1.SandboxTemplate{Image: "registry.example.com/tools"},
				},
			},
		},
		{
			name: "env",
			template: templateWithContainer(dw.ContainerComponent{Container: dw.Container{
				Image: testImage,
				Env: []dw.EnvVar{
					{Name: "FOO", Value: "bar"},
					{Name: "EMPTY", Value: ""},
				},
			}}),
			expected: &SandboxRequest{
				Spec: &openshellv1.SandboxSpec{
					Environment: map[string]string{
						"FOO":            "bar",
						"EMPTY":          "",
						"PROJECTS_ROOT":  "/sandbox",
						"PROJECT_SOURCE": "/sandbox",
					},
					Template: &openshellv1.SandboxTemplate{Image: testImage},
				},
			},
		},
		{
			name: "fixed project env overrides the devfile",
			template: templateWithContainer(dw.ContainerComponent{Container: dw.Container{
				Image: testImage,
				Env: []dw.EnvVar{
					{Name: "PROJECTS_ROOT", Value: "/projects"},
					{Name: "PROJECT_SOURCE", Value: "/projects/my-project"},
				},
			}}),
			expected: &SandboxRequest{
				Spec: &openshellv1.SandboxSpec{
					Environment: defaultEnvironment(),
					Template:    &openshellv1.SandboxTemplate{Image: testImage},
				},
				Dropped: []string{
					"components[tools].container.env[PROJECTS_ROOT]",
					"components[tools].container.env[PROJECT_SOURCE]",
				},
			},
		},
		{
			name: "command and args are concatenated in that order",
			template: templateWithContainer(dw.ContainerComponent{Container: dw.Container{
				Image:   testImage,
				Command: []string{"/bin/sh", "-c"},
				Args:    []string{"tail -f /dev/null"},
			}}),
			expected: &SandboxRequest{
				Spec: &openshellv1.SandboxSpec{
					Environment: defaultEnvironment(),
					Command:     []string{"/bin/sh", "-c", "tail -f /dev/null"},
					Template:    &openshellv1.SandboxTemplate{Image: testImage},
				},
			},
		},
		{
			name: "command only",
			template: templateWithContainer(dw.ContainerComponent{Container: dw.Container{
				Image:   testImage,
				Command: []string{"sleep", "infinity"},
			}}),
			expected: &SandboxRequest{
				Spec: &openshellv1.SandboxSpec{
					Environment: defaultEnvironment(),
					Command:     []string{"sleep", "infinity"},
					Template:    &openshellv1.SandboxTemplate{Image: testImage},
				},
			},
		},
		{
			name: "memory and cpu limits",
			template: templateWithContainer(dw.ContainerComponent{Container: dw.Container{
				Image:       testImage,
				MemoryLimit: "4Gi",
				CpuLimit:    "2",
			}}),
			expected: &SandboxRequest{
				Spec: &openshellv1.SandboxSpec{
					Environment: defaultEnvironment(),
					Template: &openshellv1.SandboxTemplate{
						Image: testImage,
						Resources: map[string]any{
							"limits": map[string]any{"cpu": "2", "memory": "4Gi"},
						},
					},
				},
			},
		},
		{
			name: "memory and cpu requests",
			template: templateWithContainer(dw.ContainerComponent{Container: dw.Container{
				Image:         testImage,
				MemoryRequest: "512Mi",
				CpuRequest:    "250m",
			}}),
			expected: &SandboxRequest{
				Spec: &openshellv1.SandboxSpec{
					Environment: defaultEnvironment(),
					Template: &openshellv1.SandboxTemplate{
						Image: testImage,
						Resources: map[string]any{
							"requests": map[string]any{"cpu": "250m", "memory": "512Mi"},
						},
					},
				},
			},
		},
		{
			name: "limits and requests, partially set",
			template: templateWithContainer(dw.ContainerComponent{Container: dw.Container{
				Image:       testImage,
				MemoryLimit: "4Gi",
				CpuRequest:  "250m",
			}}),
			expected: &SandboxRequest{
				Spec: &openshellv1.SandboxSpec{
					Environment: defaultEnvironment(),
					Template: &openshellv1.SandboxTemplate{
						Image: testImage,
						Resources: map[string]any{
							"limits":   map[string]any{"memory": "4Gi"},
							"requests": map[string]any{"cpu": "250m"},
						},
					},
				},
			},
		},
		{
			name:             "runtime class name",
			template:         templateWithContainer(dw.ContainerComponent{Container: dw.Container{Image: testImage}}),
			runtimeClassName: "kata",
			expected: &SandboxRequest{
				Spec: &openshellv1.SandboxSpec{
					Environment: defaultEnvironment(),
					Template:    &openshellv1.SandboxTemplate{Image: testImage, RuntimeClassName: "kata"},
				},
			},
		},
		{
			name: "endpoints become service exposures in devfile order",
			template: templateWithContainer(dw.ContainerComponent{
				Container: dw.Container{Image: testImage},
				Endpoints: []dw.Endpoint{
					{Name: "web", TargetPort: 8080},
					{Name: "debug", TargetPort: 5005, Exposure: dw.PublicEndpointExposure},
				},
			}),
			expected: &SandboxRequest{
				Spec: &openshellv1.SandboxSpec{
					Environment: defaultEnvironment(),
					Template:    &openshellv1.SandboxTemplate{Image: testImage},
				},
				ServiceExposures: []openshellv1.ServiceExposure{
					{Service: "web", TargetPort: 8080},
					{Service: "debug", TargetPort: 5005},
				},
			},
		},
		{
			name: "endpoints with exposure none are not exposed",
			template: templateWithContainer(dw.ContainerComponent{
				Container: dw.Container{Image: testImage},
				Endpoints: []dw.Endpoint{
					{Name: "web", TargetPort: 8080},
					{Name: "metrics", TargetPort: 9090, Path: "/metrics", Exposure: dw.NoneEndpointExposure},
					{Name: "unset-port", Exposure: dw.NoneEndpointExposure},
				},
			}),
			expected: &SandboxRequest{
				Spec: &openshellv1.SandboxSpec{
					Environment: defaultEnvironment(),
					Template:    &openshellv1.SandboxTemplate{Image: testImage},
				},
				ServiceExposures: []openshellv1.ServiceExposure{{Service: "web", TargetPort: 8080}},
			},
		},
		{
			name: "only endpoints with exposure none",
			template: templateWithContainer(dw.ContainerComponent{
				Container: dw.Container{Image: testImage},
				Endpoints: []dw.Endpoint{{Name: "metrics", TargetPort: 9090, Exposure: dw.NoneEndpointExposure}},
			}),
			expected: &SandboxRequest{
				Spec: &openshellv1.SandboxSpec{
					Environment: defaultEnvironment(),
					Template:    &openshellv1.SandboxTemplate{Image: testImage},
				},
			},
		},
		{
			name: "endpoint path is dropped",
			template: templateWithContainer(dw.ContainerComponent{
				Container: dw.Container{Image: testImage},
				Endpoints: []dw.Endpoint{{Name: "web", TargetPort: 8080, Path: "/app"}},
			}),
			expected: &SandboxRequest{
				Spec: &openshellv1.SandboxSpec{
					Environment: defaultEnvironment(),
					Template:    &openshellv1.SandboxTemplate{Image: testImage},
				},
				ServiceExposures: []openshellv1.ServiceExposure{{Service: "web", TargetPort: 8080}},
				Dropped:          []string{"components[tools].container.endpoints[web].path"},
			},
		},
		{
			name: "projects are left alone",
			template: func() *dw.DevWorkspaceTemplateSpec {
				template := templateWithContainer(dw.ContainerComponent{Container: dw.Container{Image: testImage}})
				template.Projects = []dw.Project{{Name: "my-project"}}
				return template
			}(),
			expected: &SandboxRequest{
				Spec: &openshellv1.SandboxSpec{
					Environment: defaultEnvironment(),
					Template:    &openshellv1.SandboxTemplate{Image: testImage},
				},
			},
		},
		{
			name: "exec commands are accepted and reported",
			template: func() *dw.DevWorkspaceTemplateSpec {
				template := templateWithContainer(dw.ContainerComponent{Container: dw.Container{Image: testImage}})
				template.Commands = []dw.Command{{
					Id:           "build",
					CommandUnion: dw.CommandUnion{Exec: &dw.ExecCommand{Component: "tools", CommandLine: "make"}},
				}}
				return template
			}(),
			expected: &SandboxRequest{
				Spec: &openshellv1.SandboxSpec{
					Environment: defaultEnvironment(),
					Template:    &openshellv1.SandboxTemplate{Image: testImage},
				},
				Dropped: []string{"commands"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			actual, err := ToSandboxRequest(tt.template, tt.runtimeClassName)
			require.NoError(t, err)
			assert.Equal(t, tt.expected, actual)
		})
	}
}

func TestToSandboxRequestRejectsUnsupportedDevfiles(t *testing.T) {
	container := containerComponent("tools", dw.ContainerComponent{Container: dw.Container{Image: testImage}})
	tests := []struct {
		name          string
		template      *dw.DevWorkspaceTemplateSpec
		expectedError string
	}{
		{
			name:          "nil template",
			template:      nil,
			expectedError: "it has no container component",
		},
		{
			name:          "no components",
			template:      templateWith(),
			expectedError: "it has no container component",
		},
		{
			name: "more than one container component",
			template: templateWith(
				container,
				containerComponent("sidecar", dw.ContainerComponent{Container: dw.Container{Image: testImage}}),
			),
			expectedError: `it has 2 container components ("tools" and "sidecar" are the first two)`,
		},
		{
			name: "kubernetes component",
			template: templateWith(container, dw.Component{
				Name:           "manifests",
				ComponentUnion: dw.ComponentUnion{Kubernetes: &dw.KubernetesComponent{}},
			}),
			expectedError: `component "manifests" is neither a container nor a volume component`,
		},
		{
			name: "openshift component",
			template: templateWith(container, dw.Component{
				Name:           "templates",
				ComponentUnion: dw.ComponentUnion{Openshift: &dw.OpenshiftComponent{}},
			}),
			expectedError: `component "templates" is neither a container nor a volume component`,
		},
		{
			name: "image component",
			template: templateWith(container, dw.Component{
				Name:           "builder",
				ComponentUnion: dw.ComponentUnion{Image: &dw.ImageComponent{}},
			}),
			expectedError: `component "builder" is neither a container nor a volume component`,
		},
		{
			name: "plugin component",
			template: templateWith(container, dw.Component{
				Name:           "editor",
				ComponentUnion: dw.ComponentUnion{Plugin: &dw.PluginComponent{}},
			}),
			expectedError: `component "editor" is neither a container nor a volume component`,
		},
		{
			name: "only a volume component",
			template: templateWith(dw.Component{
				Name:           "projects",
				ComponentUnion: dw.ComponentUnion{Volume: &dw.VolumeComponent{}},
			}),
			expectedError: `it has no container component`,
		},
		{
			name:          "no image",
			template:      templateWithContainer(dw.ContainerComponent{Container: dw.Container{}}),
			expectedError: `component "tools" has no image`,
		},
		{
			name: "image that is an unfilled placeholder",
			template: templateWithContainer(dw.ContainerComponent{Container: dw.Container{
				Image: "<image with sh and git>",
			}}),
			expectedError: `component "tools" has image "<image with sh and git>", which is not a valid image reference: it contains "<"`,
		},
		{
			name: "image with a space",
			template: templateWithContainer(dw.ContainerComponent{Container: dw.Container{
				Image: "quay.io/example/tools :latest",
			}}),
			expectedError: `which is not a valid image reference: it contains " "`,
		},
		{
			name: "args without a command",
			template: templateWithContainer(dw.ContainerComponent{Container: dw.Container{
				Image: testImage,
				Args:  []string{"--verbose"},
			}}),
			expectedError: `component "tools" sets args without a command`,
		},
		{
			name: "endpoint with internal exposure",
			template: templateWithContainer(dw.ContainerComponent{
				Container: dw.Container{Image: testImage},
				Endpoints: []dw.Endpoint{
					{Name: "web", TargetPort: 8080},
					{Name: "debug", TargetPort: 5005, Exposure: dw.InternalEndpointExposure},
				},
			}),
			expectedError: `endpoint "debug" of component "tools" has exposure "internal"`,
		},
		{
			name: "exposed endpoint with the tcp protocol",
			template: templateWithContainer(dw.ContainerComponent{
				Container: dw.Container{Image: testImage},
				Endpoints: []dw.Endpoint{
					{Name: "web", TargetPort: 8080},
					{Name: "db", TargetPort: 5432, Protocol: dw.TCPEndpointProtocol},
				},
			}),
			expectedError: `endpoint "db" of component "tools" has protocol "tcp"`,
		},
		{
			name: "exposed endpoint with the udp protocol",
			template: templateWithContainer(dw.ContainerComponent{
				Container: dw.Container{Image: testImage},
				Endpoints: []dw.Endpoint{{Name: "dns", TargetPort: 5353, Protocol: dw.UDPEndpointProtocol}},
			}),
			expectedError: `endpoint "dns" of component "tools" has protocol "udp"`,
		},
		{
			name: "environment variable with a reserved name",
			template: templateWithContainer(dw.ContainerComponent{
				Container: dw.Container{Image: testImage, Env: []dw.EnvVar{
					{Name: "PLAIN", Value: "kept"},
					{Name: "OPENSHELL_LOG_LEVEL", Value: "debug"},
				}},
			}),
			expectedError: `component "tools" sets environment variable "OPENSHELL_LOG_LEVEL"`,
		},
		{
			name: "apply command",
			template: func() *dw.DevWorkspaceTemplateSpec {
				template := templateWith(container)
				template.Commands = []dw.Command{
					{Id: "build", CommandUnion: dw.CommandUnion{Exec: &dw.ExecCommand{Component: "tools"}}},
					{Id: "deploy", CommandUnion: dw.CommandUnion{Apply: &dw.ApplyCommand{Component: "tools"}}},
				}
				return template
			}(),
			expectedError: `command "deploy" is an apply command`,
		},
		{
			name: "endpoint port out of range",
			template: templateWithContainer(dw.ContainerComponent{
				Container: dw.Container{Image: testImage},
				Endpoints: []dw.Endpoint{{Name: "web", TargetPort: 70000}},
			}),
			expectedError: `endpoint "web" of component "tools" has invalid target port 70000`,
		},
		{
			name: "endpoint port unset",
			template: templateWithContainer(dw.ContainerComponent{
				Container: dw.Container{Image: testImage},
				Endpoints: []dw.Endpoint{{Name: "web"}},
			}),
			expectedError: `endpoint "web" of component "tools" has invalid target port 0`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			actual, err := ToSandboxRequest(tt.template, "")
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrUnsupportedDevfile)
			assert.Contains(t, err.Error(), tt.expectedError)
			assert.Nil(t, actual)
		})
	}
}

func TestToSandboxRequestAcceptsAnIPv6Registry(t *testing.T) {
	image := "[2001:db8::1]:5000/team/tools:latest"
	request, err := ToSandboxRequest(templateWithContainer(dw.ContainerComponent{Container: dw.Container{Image: image}}), "")
	require.NoError(t, err)
	assert.Equal(t, image, request.Spec.Template.Image)
}

func TestToSandboxRequestRecordsDroppedFields(t *testing.T) {
	tests := []struct {
		name     string
		mutate   func(template *dw.DevWorkspaceTemplateSpec)
		expected []string
	}{
		{
			name:     "nothing dropped",
			mutate:   func(template *dw.DevWorkspaceTemplateSpec) {},
			expected: nil,
		},
		{
			name: "volumeMounts",
			mutate: func(template *dw.DevWorkspaceTemplateSpec) {
				template.Components[0].Container.VolumeMounts = []dw.VolumeMount{{Name: "cache", Path: "/cache"}}
			},
			expected: []string{"components[tools].container.volumeMounts"},
		},
		{
			name: "PROJECTS_ROOT and PROJECT_SOURCE set by the devfile",
			mutate: func(template *dw.DevWorkspaceTemplateSpec) {
				template.Components[0].Container.Env = []dw.EnvVar{
					{Name: "PROJECT_SOURCE", Value: "/projects/app"},
					{Name: "OTHER", Value: "kept"},
					{Name: "PROJECTS_ROOT", Value: "/projects"},
				}
			},
			expected: []string{
				"components[tools].container.env[PROJECTS_ROOT]",
				"components[tools].container.env[PROJECT_SOURCE]",
			},
		},
		{
			name: "exec commands",
			mutate: func(template *dw.DevWorkspaceTemplateSpec) {
				template.Commands = []dw.Command{{
					Id:           "build",
					CommandUnion: dw.CommandUnion{Exec: &dw.ExecCommand{Component: "tools", CommandLine: "make"}},
				}}
			},
			expected: []string{"commands"},
		},
		{
			name: "mountSources true",
			mutate: func(template *dw.DevWorkspaceTemplateSpec) {
				template.Components[0].Container.MountSources = pointer.Bool(true)
			},
			expected: nil,
		},
		{
			name: "mountSources false",
			mutate: func(template *dw.DevWorkspaceTemplateSpec) {
				template.Components[0].Container.MountSources = pointer.Bool(false)
			},
			expected: []string{"components[tools].container.mountSources"},
		},
		{
			name: "endpoint paths",
			mutate: func(template *dw.DevWorkspaceTemplateSpec) {
				template.Components[0].Container.Endpoints = []dw.Endpoint{
					{Name: "web", TargetPort: 8080, Path: "/app"},
					{Name: "plain", TargetPort: 8081},
					{Name: "api", TargetPort: 8082, Path: "/v1"},
				}
			},
			expected: []string{
				"components[tools].container.endpoints[api].path",
				"components[tools].container.endpoints[web].path",
			},
		},
		{
			name: "endpoint protocols and annotations",
			mutate: func(template *dw.DevWorkspaceTemplateSpec) {
				template.Components[0].Container.Endpoints = []dw.Endpoint{
					{Name: "web", TargetPort: 8080, Protocol: dw.HTTPEndpointProtocol},
					{Name: "api", TargetPort: 8081, Protocol: dw.HTTPSEndpointProtocol},
					{Name: "docs", TargetPort: 8082, Annotations: map[string]string{"example.com/key": "value"}},
					{Name: "private", TargetPort: 8083, Exposure: dw.NoneEndpointExposure, Protocol: dw.TCPEndpointProtocol,
						Annotations: map[string]string{"example.com/key": "value"}},
				}
			},
			expected: []string{
				"components[tools].container.endpoints[api].protocol",
				"components[tools].container.endpoints[docs].annotation",
			},
		},
		{
			name: "container annotation and secure endpoints",
			mutate: func(template *dw.DevWorkspaceTemplateSpec) {
				template.Components[0].Container.Annotation = &dw.Annotation{Deployment: map[string]string{"example.com/key": "value"}}
				template.Components[0].Container.Endpoints = []dw.Endpoint{
					{Name: "web", TargetPort: 8080, Secure: pointer.Bool(true)},
					{Name: "api", TargetPort: 8081, Secure: pointer.Bool(false)},
					{Name: "private", TargetPort: 8082, Exposure: dw.NoneEndpointExposure, Secure: pointer.Bool(true)},
				}
			},
			expected: []string{
				"components[tools].container.annotation",
				"components[tools].container.endpoints[web].secure",
			},
		},
		{
			name: "sourceMapping",
			mutate: func(template *dw.DevWorkspaceTemplateSpec) {
				template.Components[0].Container.SourceMapping = "/home/user/src"
			},
			expected: []string{"components[tools].container.sourceMapping"},
		},
		{
			name: "default sourceMapping",
			mutate: func(template *dw.DevWorkspaceTemplateSpec) {
				template.Components[0].Container.SourceMapping = "/projects"
			},
			expected: nil,
		},
		{
			name: "volume components",
			mutate: func(template *dw.DevWorkspaceTemplateSpec) {
				template.Components = append(template.Components,
					dw.Component{Name: "cache", ComponentUnion: dw.ComponentUnion{Volume: &dw.VolumeComponent{}}},
					dw.Component{Name: "data", ComponentUnion: dw.ComponentUnion{Volume: &dw.VolumeComponent{}}},
				)
				template.Components[0].Container.VolumeMounts = []dw.VolumeMount{{Name: "cache", Path: "/cache"}}
			},
			expected: []string{
				"components[cache].volume",
				"components[data].volume",
				"components[tools].container.volumeMounts",
			},
		},
		{
			name: "pod-overrides on the workspace",
			mutate: func(template *dw.DevWorkspaceTemplateSpec) {
				template.Attributes = jsonAttribute(constants.PodOverridesAttribute, `{"spec":{"hostNetwork":true}}`)
			},
			expected: []string{"attributes[pod-overrides]"},
		},
		{
			name: "pod-overrides on the component",
			mutate: func(template *dw.DevWorkspaceTemplateSpec) {
				template.Components[0].Attributes = jsonAttribute(constants.PodOverridesAttribute, `{"spec":{"hostNetwork":true}}`)
			},
			expected: []string{"components[tools].attributes[pod-overrides]"},
		},
		{
			name: "workspaceEnv on the workspace",
			mutate: func(template *dw.DevWorkspaceTemplateSpec) {
				template.Attributes = jsonAttribute(constants.WorkspaceEnvAttribute, `[{"name":"FOO","value":"bar"}]`)
			},
			expected: []string{"attributes[workspaceEnv]"},
		},
		{
			name: "workspaceEnv on the component",
			mutate: func(template *dw.DevWorkspaceTemplateSpec) {
				template.Components[0].Attributes = jsonAttribute(constants.WorkspaceEnvAttribute, `[{"name":"FOO","value":"bar"}]`)
			},
			expected: []string{"components[tools].attributes[workspaceEnv]"},
		},
		{
			name: "container-overrides",
			mutate: func(template *dw.DevWorkspaceTemplateSpec) {
				template.Components[0].Attributes = jsonAttribute(constants.ContainerOverridesAttribute, `{"securityContext":{"runAsUser":1000}}`)
			},
			expected: []string{"components[tools].attributes[container-overrides]"},
		},
		{
			name: "events",
			mutate: func(template *dw.DevWorkspaceTemplateSpec) {
				template.Events = &dw.Events{DevWorkspaceEvents: dw.DevWorkspaceEvents{PostStart: []string{"build"}}}
			},
			expected: []string{"events"},
		},
		{
			name: "empty events are not reported",
			mutate: func(template *dw.DevWorkspaceTemplateSpec) {
				template.Events = &dw.Events{}
			},
			expected: nil,
		},
		{
			name: "dependentProjects",
			mutate: func(template *dw.DevWorkspaceTemplateSpec) {
				template.DependentProjects = []dw.Project{{Name: "library"}}
			},
			expected: []string{"dependentProjects"},
		},
		{
			name: "everything, sorted",
			mutate: func(template *dw.DevWorkspaceTemplateSpec) {
				template.Attributes = jsonAttribute(constants.PodOverridesAttribute, `{}`)
				template.Events = &dw.Events{DevWorkspaceEvents: dw.DevWorkspaceEvents{PreStop: []string{"cleanup"}}}
				template.DependentProjects = []dw.Project{{Name: "library"}}
				component := &template.Components[0]
				component.Attributes = jsonAttribute(constants.ContainerOverridesAttribute, `{}`)
				component.Container.VolumeMounts = []dw.VolumeMount{{Name: "cache"}}
				component.Container.MountSources = pointer.Bool(false)
				component.Container.Endpoints = []dw.Endpoint{{Name: "web", TargetPort: 8080, Path: "/app"}}
			},
			expected: []string{
				"attributes[pod-overrides]",
				"components[tools].attributes[container-overrides]",
				"components[tools].container.endpoints[web].path",
				"components[tools].container.mountSources",
				"components[tools].container.volumeMounts",
				"dependentProjects",
				"events",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			template := templateWithContainer(dw.ContainerComponent{Container: dw.Container{Image: testImage}})
			tt.mutate(template)
			actual, err := ToSandboxRequest(template, "")
			require.NoError(t, err, "dropped fields must not fail the mapping")
			assert.Equal(t, tt.expected, actual.Dropped)
			assert.IsNonDecreasing(t, actual.Dropped)
		})
	}
}

func TestToSandboxRequestIsDeterministicAndDoesNotModifyInput(t *testing.T) {
	template := templateWithContainer(dw.ContainerComponent{
		Container: dw.Container{
			Image:         testImage,
			Env:           []dw.EnvVar{{Name: "B", Value: "2"}, {Name: "A", Value: "1"}},
			Command:       []string{"/bin/sh"},
			Args:          []string{"-c", "sleep infinity"},
			MemoryLimit:   "4Gi",
			CpuLimit:      "2",
			MemoryRequest: "1Gi",
			CpuRequest:    "500m",
			VolumeMounts:  []dw.VolumeMount{{Name: "cache"}},
			MountSources:  pointer.Bool(true),
		},
		Endpoints: []dw.Endpoint{
			{Name: "web", TargetPort: 8080, Path: "/app"},
			{Name: "api", TargetPort: 8081, Path: "/v1"},
		},
	})
	template.Attributes = jsonAttribute(constants.PodOverridesAttribute, `{}`)
	template.DependentProjects = []dw.Project{{Name: "library"}}
	original := template.DeepCopy()

	first, err := ToSandboxRequest(template, "kata")
	require.NoError(t, err)
	second, err := ToSandboxRequest(template, "kata")
	require.NoError(t, err)

	assert.Equal(t, first, second, "two calls on the same input should return equal results")
	assert.Equal(t, original, template, "the input should not be modified")

	// The result must not alias the input.
	first.Spec.Command[0] = "changed"
	assert.Equal(t, "/bin/sh", template.Components[0].Container.Command[0])
}
