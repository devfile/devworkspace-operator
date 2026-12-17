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

package solvers

import (
	"context"
	"fmt"
	"strings"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gwapiv1 "sigs.k8s.io/gateway-api/apis/v1"

	controllerv1alpha1 "github.com/devfile/devworkspace-operator/apis/controller/v1alpha1"
	"github.com/devfile/devworkspace-operator/pkg/common"
	"github.com/devfile/devworkspace-operator/pkg/config"
	"github.com/devfile/devworkspace-operator/pkg/constants"
)

// httpRouteRequestTimeout bounds a single request/response on the backend HTTPRoute. It is a request
// timeout, not an idle timeout, and is set to 10h so long-running interactive workspace sessions
// (terminals, port-forwarded dev servers, streamed logs) are not cut off mid-request. Note that
// HTTPRoute rules[].timeouts requires Gateway API >= v1.1 (standard channel); on an older HTTPRoute CRD
// the API server silently drops the field.
const httpRouteRequestTimeout = gwapiv1.Duration("10h")

// GatewayAPISolver exposes endpoints using Kubernetes Gateway API HTTPRoutes
// HTTPRoutes are attached to a Gateway specified in the operator configuration
type GatewayAPISolver struct {
	client client.Client
}

var _ RoutingSolver = (*GatewayAPISolver)(nil)

// NewGatewayAPISolver creates a new GatewayAPISolver with the provided dependencies
func NewGatewayAPISolver(client client.Client) *GatewayAPISolver {
	return &GatewayAPISolver{
		client: client,
	}
}

func (s *GatewayAPISolver) FinalizerRequired(*controllerv1alpha1.DevWorkspaceRouting) bool {
	return false
}

func (s *GatewayAPISolver) Finalize(*controllerv1alpha1.DevWorkspaceRouting) error {
	return nil
}

func (s *GatewayAPISolver) GetSpecObjects(ctx context.Context, routing *controllerv1alpha1.DevWorkspaceRouting, workspaceMeta DevWorkspaceMetadata) (RoutingObjects, error) {
	routingObjects := RoutingObjects{}

	// Validate Gateway reference is configured
	globalConfig := config.GetGlobalConfig()
	if globalConfig.Routing == nil || globalConfig.Routing.GatewayRef == nil {
		return routingObjects, &RoutingInvalid{"gateway-api routing requires .config.routing.gatewayRef to be set in operator config"}
	}

	// Validate cluster host suffix
	routingSuffix := globalConfig.Routing.ClusterHostSuffix
	if routingSuffix == "" {
		return routingObjects, &RoutingInvalid{"gateway-api routing requires .config.routing.clusterHostSuffix to be set in operator config"}
	}

	spec := routing.Spec

	// Create Services (same as basic solver - HTTPRoutes route to Services)
	services := getServicesForEndpoints(spec.Endpoints, workspaceMeta)
	discoverableServices, err := GetDiscoverableServicesForEndpoints(ctx, spec.Endpoints, workspaceMeta, s.client)
	if err != nil {
		return RoutingObjects{}, err
	}
	services = append(services, discoverableServices...)
	routingObjects.Services = services

	// Create HTTPRoutes for Gateway API
	httpRoutes := s.getHTTPRoutesForSpec(globalConfig.Routing.GatewayRef, routing.Namespace, routingSuffix, spec.Endpoints, workspaceMeta)
	routingObjects.HTTPRoutes = httpRoutes

	return routingObjects, nil
}

func (s *GatewayAPISolver) getHTTPRoutesForSpec(
	gatewayRef *controllerv1alpha1.GatewayReference,
	routingNamespace string,
	clusterHostSuffix string,
	endpoints map[string]controllerv1alpha1.EndpointList,
	workspaceMeta DevWorkspaceMetadata,
) []gwapiv1.HTTPRoute {
	var httpRoutes []gwapiv1.HTTPRoute

	// Determine Gateway namespace - use same namespace as routing if not specified
	gatewayNamespace := routingNamespace
	if gatewayRef.Namespace != nil {
		gatewayNamespace = *gatewayRef.Namespace
	}

	for _, machineEndpoints := range endpoints {
		for _, endpoint := range machineEndpoints {
			if endpoint.Exposure != controllerv1alpha1.PublicEndpointExposure {
				continue
			}

			// Gateway API HTTPRoutes can only carry HTTP-family traffic; tcp/udp endpoints cannot be
			// fronted by an HTTPRoute, so skip them rather than generating routes that never match.
			if !endpointProtocolIsHTTP(endpoint.Protocol) {
				continue
			}

			// Generate hostname using common naming function
			endpointName := common.EndpointName(endpoint.Name)
			hostname := common.EndpointHostname(clusterHostSuffix, workspaceMeta.DevWorkspaceId, endpointName, endpoint.TargetPort)

			// Create HTTP -> HTTPS redirect route (port 80)
			httpRedirectRoute := s.createHTTPRedirectRoute(
				gatewayRef,
				gatewayNamespace,
				hostname,
				endpoint,
				endpointName,
				workspaceMeta,
			)
			httpRoutes = append(httpRoutes, httpRedirectRoute)

			// Create HTTPS backend route (port 443)
			httpsRoute := s.createHTTPSBackendRoute(
				gatewayRef,
				gatewayNamespace,
				hostname,
				endpoint,
				endpointName,
				workspaceMeta,
			)
			httpRoutes = append(httpRoutes, httpsRoute)
		}
	}

	return httpRoutes
}

// buildGatewayParentRef constructs a ParentReference to the configured Gateway. When listenerName is
// set, it targets that specific Gateway listener via SectionName (the recommended way to select a
// listener); otherwise it falls back to selecting the listener by fallbackPort.
//
// Generated by Claude Opus 4.8
func buildGatewayParentRef(gatewayRef *controllerv1alpha1.GatewayReference, gatewayNamespace string, listenerName *string, fallbackPort gwapiv1.PortNumber) gwapiv1.ParentReference {
	group := gwapiv1.Group(gwapiv1.GroupVersion.Group)
	kind := gwapiv1.Kind("Gateway")
	namespace := gwapiv1.Namespace(gatewayNamespace)

	parentRef := gwapiv1.ParentReference{
		Group:     &group,
		Kind:      &kind,
		Namespace: &namespace,
		Name:      gwapiv1.ObjectName(gatewayRef.Name),
	}

	if listenerName != nil && *listenerName != "" {
		sectionName := gwapiv1.SectionName(*listenerName)
		parentRef.SectionName = &sectionName
	} else {
		port := fallbackPort
		parentRef.Port = &port
	}

	return parentRef
}

// gatewayManagedAnnotationPrefix identifies annotations the operator owns on generated HTTPRoutes.
const gatewayManagedAnnotationPrefix = "controller.devfile.io/"

// endpointProtocolIsHTTP reports whether an endpoint speaks an HTTP-family protocol that can be exposed
// through a Gateway API HTTPRoute. tcp/udp endpoints cannot. An unset protocol is treated as http to
// match the API's default.
//
// Generated by Claude Opus 4.8
func endpointProtocolIsHTTP(protocol controllerv1alpha1.EndpointProtocol) bool {
	switch protocol {
	case "", "http", "https", "ws", "wss":
		return true
	default:
		return false
	}
}

// buildHTTPRouteAnnotations copies the endpoint's annotations onto a generated HTTPRoute, dropping any
// that carry the operator's controller.devfile.io/ prefix so user-supplied endpoint annotations cannot
// clobber the annotations the operator sets and relies on, then stamps the endpoint-name and
// route-type markers.
//
// Generated by Claude Opus 4.8
func buildHTTPRouteAnnotations(endpoint controllerv1alpha1.Endpoint, routeType string) map[string]string {
	annotations := map[string]string{}
	for k, v := range endpoint.Annotations {
		if strings.HasPrefix(k, gatewayManagedAnnotationPrefix) {
			continue
		}
		annotations[k] = v
	}
	annotations[constants.DevWorkspaceEndpointNameAnnotation] = endpoint.Name
	annotations[constants.DevWorkspaceEndpointRouteTypeAnnotation] = routeType
	return annotations
}

func (s *GatewayAPISolver) createHTTPRedirectRoute(
	gatewayRef *controllerv1alpha1.GatewayReference,
	gatewayNamespace string,
	hostname string,
	endpoint controllerv1alpha1.Endpoint,
	endpointName string,
	workspaceMeta DevWorkspaceMetadata,
) gwapiv1.HTTPRoute {
	routeName := fmt.Sprintf("%s-http-redirect", common.RouteName(workspaceMeta.DevWorkspaceId, endpointName))

	httpsScheme := "https"
	statusCode := 301

	pathPrefix := gwapiv1.PathMatchPathPrefix
	pathValue := "/"

	parentRef := buildGatewayParentRef(gatewayRef, gatewayNamespace, gatewayRef.HTTPListenerName, 80)

	annotations := buildHTTPRouteAnnotations(endpoint, constants.DevWorkspaceRouteTypeRedirect)

	return gwapiv1.HTTPRoute{
		ObjectMeta: metav1.ObjectMeta{
			Name:      routeName,
			Namespace: workspaceMeta.Namespace,
			Labels: map[string]string{
				constants.DevWorkspaceIDLabel: workspaceMeta.DevWorkspaceId,
			},
			Annotations: annotations,
		},
		Spec: gwapiv1.HTTPRouteSpec{
			CommonRouteSpec: gwapiv1.CommonRouteSpec{
				ParentRefs: []gwapiv1.ParentReference{parentRef},
			},
			Hostnames: []gwapiv1.Hostname{gwapiv1.Hostname(hostname)},
			Rules: []gwapiv1.HTTPRouteRule{
				{
					Matches: []gwapiv1.HTTPRouteMatch{
						{
							Path: &gwapiv1.HTTPPathMatch{
								Type:  &pathPrefix,
								Value: &pathValue,
							},
						},
					},
					Filters: []gwapiv1.HTTPRouteFilter{
						{
							Type: gwapiv1.HTTPRouteFilterRequestRedirect,
							RequestRedirect: &gwapiv1.HTTPRequestRedirectFilter{
								Scheme:     &httpsScheme,
								StatusCode: &statusCode,
							},
						},
					},
				},
			},
		},
	}
}

func (s *GatewayAPISolver) createHTTPSBackendRoute(
	gatewayRef *controllerv1alpha1.GatewayReference,
	gatewayNamespace string,
	hostname string,
	endpoint controllerv1alpha1.Endpoint,
	endpointName string,
	workspaceMeta DevWorkspaceMetadata,
) gwapiv1.HTTPRoute {
	routeName := common.RouteName(workspaceMeta.DevWorkspaceId, endpointName)

	pathPrefix := gwapiv1.PathMatchPathPrefix
	pathValue := "/"

	requestTimeout := httpRouteRequestTimeout

	parentRef := buildGatewayParentRef(gatewayRef, gatewayNamespace, gatewayRef.HTTPSListenerName, 443)
	servicePort := gwapiv1.PortNumber(endpoint.TargetPort)

	annotations := buildHTTPRouteAnnotations(endpoint, constants.DevWorkspaceRouteTypeBackend)

	return gwapiv1.HTTPRoute{
		ObjectMeta: metav1.ObjectMeta{
			Name:      routeName,
			Namespace: workspaceMeta.Namespace,
			Labels: map[string]string{
				constants.DevWorkspaceIDLabel: workspaceMeta.DevWorkspaceId,
			},
			Annotations: annotations,
		},
		Spec: gwapiv1.HTTPRouteSpec{
			CommonRouteSpec: gwapiv1.CommonRouteSpec{
				ParentRefs: []gwapiv1.ParentReference{parentRef},
			},
			Hostnames: []gwapiv1.Hostname{gwapiv1.Hostname(hostname)},
			Rules: []gwapiv1.HTTPRouteRule{
				{
					Matches: []gwapiv1.HTTPRouteMatch{
						{
							Path: &gwapiv1.HTTPPathMatch{
								Type:  &pathPrefix,
								Value: &pathValue,
							},
						},
					},
					BackendRefs: []gwapiv1.HTTPBackendRef{
						{
							BackendRef: gwapiv1.BackendRef{
								BackendObjectReference: gwapiv1.BackendObjectReference{
									Name: gwapiv1.ObjectName(common.ServiceName(workspaceMeta.DevWorkspaceId)),
									Port: &servicePort,
								},
							},
						},
					},
					Timeouts: &gwapiv1.HTTPRouteTimeouts{
						Request: &requestTimeout,
					},
				},
			},
		},
	}
}

func (s *GatewayAPISolver) GetExposedEndpoints(
	endpoints map[string]controllerv1alpha1.EndpointList,
	routingObj RoutingObjects) (exposedEndpoints map[string]controllerv1alpha1.ExposedEndpointList, ready bool, err error) {

	// For Gateway API, we can construct URLs immediately from HTTPRoutes
	// Similar to how Ingresses work - the URL is determined by the hostname in the HTTPRoute spec
	return getExposedEndpointsFromHTTPRoutes(endpoints, routingObj)
}

// getExposedEndpointsFromHTTPRoutes extracts endpoint URLs from the backend HTTPRoutes. An endpoint is
// reported ready only once its backend HTTPRoute has been accepted and its backendRefs resolved by the
// Gateway controller; until then the URL would resolve to a route the Gateway has not programmed.
func getExposedEndpointsFromHTTPRoutes(
	endpoints map[string]controllerv1alpha1.EndpointList,
	routingObj RoutingObjects) (exposedEndpoints map[string]controllerv1alpha1.ExposedEndpointList, ready bool, err error) {

	exposedEndpoints = map[string]controllerv1alpha1.ExposedEndpointList{}
	ready = true

	for componentName, endpointList := range endpoints {
		for _, endpoint := range endpointList {
			if endpoint.Exposure != controllerv1alpha1.PublicEndpointExposure {
				continue
			}
			// tcp/udp endpoints are not exposed through HTTPRoutes; there is nothing to report for them.
			if !endpointProtocolIsHTTP(endpoint.Protocol) {
				continue
			}

			// Match the endpoint to its backend HTTPRoute (not the HTTP->HTTPS redirect route) via the
			// endpoint-name and route-type markers set when the routes were generated.
			var url string
			backendRoute := findBackendHTTPRoute(endpoint.Name, routingObj.HTTPRoutes)
			if backendRoute != nil && len(backendRoute.Spec.Hostnames) > 0 && httpRouteAcceptedByGateway(backendRoute) {
				hostname := string(backendRoute.Spec.Hostnames[0])
				// The gateway-api class always terminates TLS at the Gateway and redirects HTTP to HTTPS
				// (see createHTTPRedirectRoute / createHTTPSBackendRoute), so every exposed endpoint is
				// reachable only over https/wss regardless of the endpoint's own secure flag. Force the
				// secure scheme when reporting the URL so it matches what actually serves traffic.
				secureEndpoint := endpoint
				secureEndpoint.Secure = true
				url, err = getURLForEndpoint(secureEndpoint, hostname, "", true)
				if err != nil {
					return nil, false, err
				}
			}

			if url == "" {
				ready = false
			}

			exposedEndpoints[componentName] = append(exposedEndpoints[componentName],
				controllerv1alpha1.ExposedEndpoint{
					Name:       endpoint.Name,
					Url:        url,
					Attributes: endpoint.Attributes,
				})
		}
	}

	return exposedEndpoints, ready, nil
}

// findBackendHTTPRoute returns the backend HTTPRoute generated for the named endpoint, or nil if none is
// present. The HTTP->HTTPS redirect route is skipped via the route-type marker annotation.
func findBackendHTTPRoute(endpointName string, httpRoutes []gwapiv1.HTTPRoute) *gwapiv1.HTTPRoute {
	for i := range httpRoutes {
		route := &httpRoutes[i]
		if route.Annotations[constants.DevWorkspaceEndpointNameAnnotation] != endpointName {
			continue
		}
		if route.Annotations[constants.DevWorkspaceEndpointRouteTypeAnnotation] != constants.DevWorkspaceRouteTypeBackend {
			continue
		}
		return route
	}
	return nil
}

// httpRouteAcceptedByGateway reports whether at least one parent Gateway has both Accepted the HTTPRoute
// and ResolvedRefs for its backends, for the current spec. Before the Gateway controller programs the
// route, the hostname does not actually serve the workspace, so the endpoint must not be reported ready.
// The conditions must also reflect the current generation (ObservedGeneration >= metadata.generation);
// otherwise a stale Accepted condition left over from a previous spec would report ready prematurely.
//
// Generated by Claude Opus 4.8
func httpRouteAcceptedByGateway(httpRoute *gwapiv1.HTTPRoute) bool {
	generation := httpRoute.Generation
	for _, parent := range httpRoute.Status.Parents {
		if conditionCurrentAndTrue(parent.Conditions, string(gwapiv1.RouteConditionAccepted), generation) &&
			conditionCurrentAndTrue(parent.Conditions, string(gwapiv1.RouteConditionResolvedRefs), generation) {
			return true
		}
	}
	return false
}

// conditionCurrentAndTrue reports whether the named condition is present, True, and was observed for the
// current (or a newer) object generation.
func conditionCurrentAndTrue(conditions []metav1.Condition, conditionType string, generation int64) bool {
	condition := apimeta.FindStatusCondition(conditions, conditionType)
	return condition != nil && condition.Status == metav1.ConditionTrue && condition.ObservedGeneration >= generation
}
