// Copyright (c) 2019-2025 Red Hat, Inc.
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

package devworkspacerouting_test

import (
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	routeV1 "github.com/openshift/api/route/v1"
	crclient "sigs.k8s.io/controller-runtime/pkg/client"
	gwapiv1 "sigs.k8s.io/gateway-api/apis/v1"

	controllerv1alpha1 "github.com/devfile/devworkspace-operator/apis/controller/v1alpha1"
	"github.com/devfile/devworkspace-operator/pkg/common"
	"github.com/devfile/devworkspace-operator/pkg/constants"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	k8sErrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/pointer"
)

const (
	timeout  = 10 * time.Second
	interval = 250 * time.Millisecond

	testNamespace           = "devworkspace-test"
	devWorkspaceRoutingName = "test-devworkspacerouting"
	testWorkspaceID         = "test-id"
	testMachineName         = "test-machine-name"

	exposedEndPointName      = "test-endpoint"
	exposedTargetPort        = 7777
	discoverableEndpointName = "discoverable-endpoint"
	discoverableTargetPort   = 7979
	nonExposedEndpointName   = "non-exposed-endpoint"
	nonExposedTargetPort     = 8989

	endpointAnnotationKey   = "endpoint-annotation-key"
	endpointAnnotationValue = "endpoint-annotation-value"
)

var (
	ExpectedLabels = map[string]string{constants.DevWorkspaceIDLabel: testWorkspaceID}
)

func createDWR(workspaceID string, name string) *controllerv1alpha1.DevWorkspaceRouting {
	mainAttributes := controllerv1alpha1.Attributes{}
	mainAttributes.PutString("type", "main")
	discoverableAttributes := controllerv1alpha1.Attributes{}
	discoverableAttributes.PutBoolean(string(controllerv1alpha1.DiscoverableAttribute), true)
	annotations := map[string]string{endpointAnnotationKey: endpointAnnotationValue}

	exposedEndpoint := controllerv1alpha1.Endpoint{
		Name:        exposedEndPointName,
		Exposure:    controllerv1alpha1.PublicEndpointExposure,
		Attributes:  mainAttributes,
		TargetPort:  exposedTargetPort,
		Annotations: annotations,
	}
	nonExposedEndpoint := controllerv1alpha1.Endpoint{
		Name:       nonExposedEndpointName,
		Exposure:   controllerv1alpha1.NoneEndpointExposure,
		TargetPort: nonExposedTargetPort,
	}
	discoverableEndpoint := controllerv1alpha1.Endpoint{
		Name:        discoverableEndpointName,
		Exposure:    controllerv1alpha1.PublicEndpointExposure,
		Attributes:  discoverableAttributes,
		TargetPort:  discoverableTargetPort,
		Annotations: annotations,
	}
	machineEndpointsMap := map[string]controllerv1alpha1.EndpointList{
		testMachineName: {
			exposedEndpoint,
			nonExposedEndpoint,
			discoverableEndpoint,
		},
	}

	dwr := &controllerv1alpha1.DevWorkspaceRouting{
		Spec: controllerv1alpha1.DevWorkspaceRoutingSpec{
			DevWorkspaceId: workspaceID,
			RoutingClass:   controllerv1alpha1.DevWorkspaceRoutingBasic,
			Endpoints:      machineEndpointsMap,
			PodSelector: map[string]string{
				constants.DevWorkspaceIDLabel: workspaceID,
			},
		},
	}

	dwr.SetName(name)
	dwr.SetNamespace(testNamespace)

	Expect(k8sClient.Create(ctx, dwr)).Should(Succeed())
	return dwr
}

func getExistingDevWorkspaceRouting(name string) *controllerv1alpha1.DevWorkspaceRouting {
	By(fmt.Sprintf("Getting existing DevWorkspaceRouting %s", name))
	dwr := &controllerv1alpha1.DevWorkspaceRouting{}
	dwrNamespacedName := namespacedName(devWorkspaceRoutingName, testNamespace)
	Eventually(func() (string, error) {
		if err := k8sClient.Get(ctx, dwrNamespacedName, dwr); err != nil {
			return "", err
		}
		return dwr.Spec.DevWorkspaceId, nil
	}, timeout, interval).Should(Not(BeEmpty()), "DevWorkspaceRouting should exist in cluster")
	return dwr
}

func getReadyDevWorkspaceRouting(name string) *controllerv1alpha1.DevWorkspaceRouting {
	dwr := getExistingDevWorkspaceRouting(name)
	dwrNamespacedName := namespacedName(devWorkspaceRoutingName, testNamespace)
	Eventually(func() (controllerv1alpha1.DevWorkspaceRoutingPhase, error) {
		if err := k8sClient.Get(ctx, dwrNamespacedName, dwr); err != nil {
			return "", err
		}
		return controllerv1alpha1.DevWorkspaceRoutingPhase(dwr.Status.Phase), nil
	}, timeout, interval).Should(Equal(controllerv1alpha1.RoutingReady), "Ready DevWorkspaceRouting should exist in cluster")
	return dwr
}

func deleteService(serviceName string, namespace string) {
	createdService := &corev1.Service{}
	serviceNamespacedName := namespacedName(serviceName, namespace)
	Eventually(func() bool {
		err := k8sClient.Get(ctx, serviceNamespacedName, createdService)
		return err == nil
	}, timeout, interval).Should(BeTrue(), "Service should exist in cluster")
	deleteObject(createdService)
}

func deleteRoute(endpointName string, namespace string) {
	createdRoute := routeV1.Route{}
	routeNamespacedName := namespacedName(common.RouteName(testWorkspaceID, endpointName), namespace)
	Eventually(func() bool {
		err := k8sClient.Get(ctx, routeNamespacedName, &createdRoute)
		return err == nil
	}, timeout, interval).Should(BeTrue(), "Route should exist in cluster")
	deleteObject(&createdRoute)
}

func deleteIngress(endpointName string, namespace string) {
	createdIngress := networkingv1.Ingress{}
	ingressNamespacedName := namespacedName(common.RouteName(testWorkspaceID, endpointName), namespace)
	Eventually(func() bool {
		err := k8sClient.Get(ctx, ingressNamespacedName, &createdIngress)
		return err == nil
	}, timeout, interval).Should(BeTrue(), "Ingress should exist in cluster")
	deleteObject(&createdIngress)
}

func redirectRouteName(endpointName string) string {
	return common.RouteName(testWorkspaceID, endpointName) + "-http-redirect"
}

func deleteHTTPRoute(endpointName string, namespace string, isRedirect bool) {
	createdHTTPRoute := gwapiv1.HTTPRoute{}
	routeName := common.RouteName(testWorkspaceID, endpointName)
	if isRedirect {
		routeName = redirectRouteName(endpointName)
	}
	httpRouteNamespacedName := namespacedName(routeName, namespace)
	if err := k8sClient.Get(ctx, httpRouteNamespacedName, &createdHTTPRoute); err != nil {
		Expect(k8sErrors.IsNotFound(err)).Should(BeTrue(), "unexpected error fetching HTTPRoute %s", routeName)
		return
	}
	deleteObject(&createdHTTPRoute)
}

// markBackendHTTPRouteAccepted simulates a Gateway controller programming the backend HTTPRoute for the
// given endpoint by setting Accepted and ResolvedRefs conditions on its status. envtest has no Gateway
// controller, so without this the route never reports accepted and the workspace never becomes ready.
func markBackendHTTPRouteAccepted(endpointName string) {
	httpRoute := &gwapiv1.HTTPRoute{}
	nn := namespacedName(common.RouteName(testWorkspaceID, endpointName), testNamespace)
	Eventually(func() error {
		return k8sClient.Get(ctx, nn, httpRoute)
	}, timeout, interval).Should(Succeed(), "backend HTTPRoute %s should exist before marking it accepted", endpointName)

	httpRoute.Status.Parents = []gwapiv1.RouteParentStatus{{
		ParentRef:      httpRoute.Spec.ParentRefs[0],
		ControllerName: gwapiv1.GatewayController("example.com/test-gateway-controller"),
		Conditions: []metav1.Condition{
			{
				Type:               string(gwapiv1.RouteConditionAccepted),
				Status:             metav1.ConditionTrue,
				Reason:             string(gwapiv1.RouteReasonAccepted),
				LastTransitionTime: metav1.Now(),
				ObservedGeneration: httpRoute.Generation,
			},
			{
				Type:               string(gwapiv1.RouteConditionResolvedRefs),
				Status:             metav1.ConditionTrue,
				Reason:             string(gwapiv1.RouteReasonResolvedRefs),
				LastTransitionTime: metav1.Now(),
				ObservedGeneration: httpRoute.Generation,
			},
		},
	}}
	Expect(k8sClient.Status().Update(ctx, httpRoute)).Should(Succeed(), "should be able to set accepted status on backend HTTPRoute %s", endpointName)
}

func deleteDevWorkspaceRouting(name string) {
	dwrNN := namespacedName(name, testNamespace)
	dwr := &controllerv1alpha1.DevWorkspaceRouting{}
	dwr.Name = name
	dwr.Namespace = testNamespace
	// Do nothing if already deleted
	err := k8sClient.Delete(ctx, dwr)
	if k8sErrors.IsNotFound(err) {
		return
	}
	Expect(err).Should(BeNil())

	Eventually(func() bool {
		err := k8sClient.Get(ctx, dwrNN, dwr)
		return err != nil && k8sErrors.IsNotFound(err)
	}, 10*time.Second, 250*time.Millisecond).Should(BeTrue(), "DevWorkspaceRouting not deleted after timeout")
}

func devWorkspaceRoutingOwnerRef(dwr *controllerv1alpha1.DevWorkspaceRouting) metav1.OwnerReference {
	return metav1.OwnerReference{
		APIVersion:         "controller.devfile.io/v1alpha1",
		Kind:               "DevWorkspaceRouting",
		Name:               dwr.Name,
		UID:                dwr.UID,
		Controller:         pointer.BoolPtr(true),
		BlockOwnerDeletion: pointer.BoolPtr(true),
	}
}

func deleteObject(obj crclient.Object) {
	Expect(k8sClient.Delete(ctx, obj)).Should(Succeed())
	Eventually(func() bool {
		err := k8sClient.Get(ctx, namespacedName(obj.GetName(), obj.GetNamespace()), obj)
		return k8sErrors.IsNotFound(err)
	}, 10*time.Second, 250*time.Millisecond).Should(BeTrue(), "Deleting %s with name %s", obj.GetObjectKind(), obj.GetName())
}

func namespacedName(name, namespace string) types.NamespacedName {
	return types.NamespacedName{
		Name:      name,
		Namespace: namespace,
	}
}
