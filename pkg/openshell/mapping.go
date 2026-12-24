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
	"errors"
	"fmt"
	"sort"
	"strings"

	openshellv1 "github.com/NVIDIA/OpenShell/sdk/go/openshell/v1"
	dw "github.com/devfile/api/v2/pkg/apis/workspaces/v1alpha2"

	"github.com/devfile/devworkspace-operator/pkg/constants"
	devfileConstants "github.com/devfile/devworkspace-operator/pkg/library/constants"
)

const (
	// SandboxProjectsRoot is the directory an OpenShell sandbox keeps projects
	// in. PROJECTS_ROOT points to it, and so does PROJECT_SOURCE unless
	// ProjectSource returns the directory of a project.
	SandboxProjectsRoot = "/sandbox"

	resourceLimits   = "limits"
	resourceRequests = "requests"
	resourceCPU      = "cpu"
	resourceMemory   = "memory"

	maxPort = 65535

	// reservedEnvPrefix starts the names of the environment variables that the
	// gateway sets in a sandbox itself. It answers a request that sets one with
	// InvalidArgument.
	reservedEnvPrefix = "OPENSHELL_"

	// defaultSourceMapping is the value the DevWorkspace API gives sourceMapping
	// when the devfile does not set it.
	defaultSourceMapping = "/projects"
)

// SandboxRequest is everything needed to create a sandbox for a DevWorkspace.
type SandboxRequest struct {
	Spec             *openshellv1.SandboxSpec
	ServiceExposures []openshellv1.ServiceExposure
	// Dropped lists devfile fields that have no OpenShell equivalent, sorted.
	Dropped []string
}

// ErrUnsupportedDevfile wraps every reason a devfile cannot run as a sandbox.
var ErrUnsupportedDevfile = errors.New("devfile is not supported by the openshell workload kind")

// ToSandboxRequest maps a flattened devfile to the arguments of the SDK's
// Sandboxes().Create. It is a pure function: it reads no cluster or global
// state and returns equal results for equal input.
//
// The devfile must have exactly one container component, no component of
// another kind except volume components, and no apply commands; anything else
// returns an error wrapping ErrUnsupportedDevfile. So do a container that sets
// args without a command, an endpoint with internal exposure, and an exposed
// endpoint with the tcp or udp protocol, because a sandbox cannot give them the
// meaning they have in a Deployment, and an environment variable whose name
// starts with OPENSHELL_, because the gateway does not create a sandbox that
// sets one.
//
// A volume component is dropped, as the volume mounts are. A container without
// a command maps to a sandbox without one, which runs the default process of a
// sandbox and not the entrypoint of the image. Fields that have no OpenShell
// equivalent do not fail the mapping and are listed in SandboxRequest.Dropped
// instead. Projects are not mapped.
//
// runtimeClassName is used as is; the caller resolves it from the DevWorkspace
// attribute or the operator configuration.
func ToSandboxRequest(template *dw.DevWorkspaceTemplateSpec, runtimeClassName string) (*SandboxRequest, error) {
	if template == nil {
		return nil, unsupported("it has no container component")
	}

	component, err := singleContainerComponent(template.Components)
	if err != nil {
		return nil, err
	}
	for _, cmd := range template.Commands {
		if cmd.Apply != nil {
			return nil, unsupported("command %q is an apply command", cmd.Id)
		}
	}

	container := component.Container.Container
	if err := checkImage(component.Name, container.Image); err != nil {
		return nil, err
	}
	for _, envVar := range container.Env {
		if strings.HasPrefix(envVar.Name, reservedEnvPrefix) {
			return nil, unsupported("component %q sets environment variable %q: the gateway keeps names that start with %s "+
				"for itself and does not create a sandbox that sets one", component.Name, envVar.Name, reservedEnvPrefix)
		}
	}
	if len(container.Command) == 0 && len(container.Args) > 0 {
		return nil, unsupported("component %q sets args without a command: a sandbox would run the args "+
			"as the command instead of passing them to the image's entrypoint; set command as well", component.Name)
	}

	exposures, err := serviceExposures(component)
	if err != nil {
		return nil, err
	}

	spec := &openshellv1.SandboxSpec{
		Environment: environment(container),
		Command:     command(container),
		Template: &openshellv1.SandboxTemplate{
			Image:            container.Image,
			RuntimeClassName: runtimeClassName,
			Resources:        resources(container),
		},
	}

	return &SandboxRequest{
		Spec:             spec,
		ServiceExposures: exposures,
		Dropped:          dropped(template, component),
	}, nil
}

func unsupported(format string, args ...interface{}) error {
	return fmt.Errorf("%w: %s", ErrUnsupportedDevfile, fmt.Sprintf(format, args...))
}

// checkImage rejects an image that no container runtime can parse as an image
// reference: an empty one, and one with a character that no reference
// contains, such as a space or an unfilled <placeholder>. A sandbox with such
// an image never starts, and the gateway does not say why. This is not a full
// parse of the reference; whether the image exists is not checked either.
func checkImage(componentName, image string) error {
	if image == "" {
		return unsupported("component %q has no image", componentName)
	}
	for _, r := range image {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		// The brackets are those of a registry given as an IPv6 address.
		case strings.ContainsRune("._-/:@[]", r):
		default:
			return unsupported("component %q has image %q, which is not a valid image reference: "+
				"it contains %q", componentName, image, string(r))
		}
	}
	return nil
}

// singleContainerComponent returns the only container component of a devfile.
// Volume components are passed over, and any other kind is an error.
func singleContainerComponent(components []dw.Component) (*dw.Component, error) {
	var containers []*dw.Component
	for i := range components {
		component := &components[i]
		if component.Volume != nil {
			continue
		}
		if component.Container == nil {
			return nil, unsupported("component %q is neither a container nor a volume component", component.Name)
		}
		containers = append(containers, component)
	}
	switch len(containers) {
	case 0:
		return nil, unsupported("it has no container component")
	case 1:
		return containers[0], nil
	default:
		return nil, unsupported("it has %d container components (%q and %q are the first two), but only one is supported",
			len(containers), containers[0].Name, containers[1].Name)
	}
}

// environment returns the container's environment as a name to value map.
// PROJECTS_ROOT and PROJECT_SOURCE are fixed and override the devfile. Projects
// are not mapped here, so PROJECT_SOURCE is the projects root; see ProjectSource.
func environment(container dw.Container) map[string]string {
	env := make(map[string]string, len(container.Env)+2)
	for _, envVar := range container.Env {
		env[envVar.Name] = envVar.Value
	}
	env[devfileConstants.ProjectsRootEnvVar] = SandboxProjectsRoot
	env[devfileConstants.ProjectsSourceEnvVar] = SandboxProjectsRoot
	return env
}

// command returns the container's command followed by its args. The caller
// rejects args without a command: Kubernetes passes those to the image's
// entrypoint, which a sandbox command would replace.
func command(container dw.Container) []string {
	if len(container.Command) == 0 && len(container.Args) == 0 {
		return nil
	}
	result := make([]string, 0, len(container.Command)+len(container.Args))
	result = append(result, container.Command...)
	result = append(result, container.Args...)
	return result
}

// resources returns the container's limits and requests in the shape the SDK
// passes to the gateway as a protobuf Struct, so the nested maps have to be
// map[string]any. It returns nil when the devfile sets none.
func resources(container dw.Container) map[string]any {
	result := map[string]any{}
	if limits := resourceList(container.CpuLimit, container.MemoryLimit); limits != nil {
		result[resourceLimits] = limits
	}
	if requests := resourceList(container.CpuRequest, container.MemoryRequest); requests != nil {
		result[resourceRequests] = requests
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

func resourceList(cpu, memory string) map[string]any {
	list := map[string]any{}
	if cpu != "" {
		list[resourceCPU] = cpu
	}
	if memory != "" {
		list[resourceMemory] = memory
	}
	if len(list) == 0 {
		return nil
	}
	return list
}

// serviceExposures returns one exposure per endpoint that is to be exposed, in
// devfile order. The authorization mode is left unset, which the SDK sends as
// its default.
//
// An exposure publishes the port through the gateway. Endpoints with exposure
// none are therefore skipped, as the routing solvers skip them. Endpoints with
// internal exposure are rejected: a gateway exposure cannot be limited to the
// cluster, and exposing them anyway would widen what the devfile asks for.
// Endpoints with the tcp or udp protocol are rejected as well: an exposure is
// an HTTP service that the gateway proxies, so the URL of such an endpoint
// would not work.
func serviceExposures(component *dw.Component) ([]openshellv1.ServiceExposure, error) {
	// Nil, not an empty slice, when no endpoint is exposed.
	var exposures []openshellv1.ServiceExposure
	for _, endpoint := range component.Container.Endpoints {
		switch endpoint.Exposure {
		case dw.NoneEndpointExposure:
			continue
		case dw.InternalEndpointExposure:
			return nil, unsupported("endpoint %q of component %q has exposure %q: a sandbox service is exposed "+
				"through the OpenShell gateway and cannot be limited to the cluster; use exposure %q to "+
				"expose it or %q to keep it private", endpoint.Name, component.Name,
				dw.InternalEndpointExposure, dw.PublicEndpointExposure, dw.NoneEndpointExposure)
		}
		switch endpoint.Protocol {
		case dw.TCPEndpointProtocol, dw.UDPEndpointProtocol:
			return nil, unsupported("endpoint %q of component %q has protocol %q: the OpenShell gateway only "+
				"exposes HTTP services; use exposure %q to keep the port private", endpoint.Name, component.Name,
				endpoint.Protocol, dw.NoneEndpointExposure)
		}
		if endpoint.TargetPort < 1 || endpoint.TargetPort > maxPort {
			return nil, unsupported("endpoint %q of component %q has invalid target port %d",
				endpoint.Name, component.Name, endpoint.TargetPort)
		}
		exposures = append(exposures, openshellv1.ServiceExposure{
			Service:    endpoint.Name,
			TargetPort: uint32(endpoint.TargetPort),
		})
	}
	return exposures, nil
}

// dropped lists, sorted, the devfile fields that are set but have no OpenShell
// equivalent.
func dropped(template *dw.DevWorkspaceTemplateSpec, component *dw.Component) []string {
	var result []string
	prefix := fmt.Sprintf("components[%s]", component.Name)

	if template.Attributes.Exists(constants.PodOverridesAttribute) {
		result = append(result, fmt.Sprintf("attributes[%s]", constants.PodOverridesAttribute))
	}
	if component.Attributes.Exists(constants.PodOverridesAttribute) {
		result = append(result, fmt.Sprintf("%s.attributes[%s]", prefix, constants.PodOverridesAttribute))
	}
	if template.Attributes.Exists(constants.WorkspaceEnvAttribute) {
		result = append(result, fmt.Sprintf("attributes[%s]", constants.WorkspaceEnvAttribute))
	}
	if component.Attributes.Exists(constants.WorkspaceEnvAttribute) {
		result = append(result, fmt.Sprintf("%s.attributes[%s]", prefix, constants.WorkspaceEnvAttribute))
	}
	if component.Attributes.Exists(constants.ContainerOverridesAttribute) {
		result = append(result, fmt.Sprintf("%s.attributes[%s]", prefix, constants.ContainerOverridesAttribute))
	}
	// The sandbox gets its own values for these two, whatever the devfile sets.
	for _, envVar := range component.Container.Env {
		if envVar.Name == devfileConstants.ProjectsRootEnvVar || envVar.Name == devfileConstants.ProjectsSourceEnvVar {
			result = append(result, fmt.Sprintf("%s.container.env[%s]", prefix, envVar.Name))
		}
	}
	if len(component.Container.VolumeMounts) > 0 {
		result = append(result, prefix+".container.volumeMounts")
	}
	// A sandbox has no source volume, and the caller may clone the projects into
	// it whatever this field says. Only false asks for something else than that.
	if mountSources := component.Container.MountSources; mountSources != nil && !*mountSources {
		result = append(result, prefix+".container.mountSources")
	}
	if component.Container.Annotation != nil {
		result = append(result, prefix+".container.annotation")
	}
	// The API server sets the default on a container that has no sourceMapping,
	// so the default does not say that the devfile asks for it.
	if sourceMapping := component.Container.SourceMapping; sourceMapping != "" && sourceMapping != defaultSourceMapping {
		result = append(result, prefix+".container.sourceMapping")
	}
	for _, other := range template.Components {
		if other.Volume != nil {
			result = append(result, fmt.Sprintf("components[%s].volume", other.Name))
		}
	}
	for _, endpoint := range component.Container.Endpoints {
		// An endpoint that is not exposed has no URL these fields could apply to.
		if endpoint.Exposure == dw.NoneEndpointExposure {
			continue
		}
		endpointPrefix := fmt.Sprintf("%s.container.endpoints[%s]", prefix, endpoint.Name)
		if endpoint.Path != "" {
			result = append(result, endpointPrefix+".path")
		}
		// The API server sets http on an endpoint that has no protocol, so http
		// does not say that the devfile asks for it.
		if endpoint.Protocol != "" && endpoint.Protocol != dw.HTTPEndpointProtocol {
			result = append(result, endpointPrefix+".protocol")
		}
		if len(endpoint.Annotations) > 0 {
			result = append(result, endpointPrefix+".annotation")
		}
		if endpoint.Secure != nil && *endpoint.Secure {
			result = append(result, endpointPrefix+".secure")
		}
	}
	// Apply commands are rejected before this. The others are not run by the
	// operator in a Deployment either, but there an editor reads them from the
	// DevWorkspace and runs them, and a sandbox has no editor.
	if len(template.Commands) > 0 {
		result = append(result, "commands")
	}
	if template.Events != nil && hasEvents(template.Events) {
		result = append(result, "events")
	}
	if len(template.DependentProjects) > 0 {
		result = append(result, "dependentProjects")
	}

	sort.Strings(result)
	return result
}

func hasEvents(events *dw.Events) bool {
	return len(events.PreStart) > 0 || len(events.PostStart) > 0 || len(events.PreStop) > 0 || len(events.PostStop) > 0
}
