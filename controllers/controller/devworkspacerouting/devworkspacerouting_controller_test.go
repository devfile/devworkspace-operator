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

package devworkspacerouting_test

import (
	"context"
	"fmt"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	routeV1 "github.com/openshift/api/route/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	k8sErrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	gwapiv1 "sigs.k8s.io/gateway-api/apis/v1"

	controllerv1alpha1 "github.com/devfile/devworkspace-operator/apis/controller/v1alpha1"
	"github.com/devfile/devworkspace-operator/controllers/controller/devworkspacerouting"
	"github.com/devfile/devworkspace-operator/controllers/controller/devworkspacerouting/solvers"
	"github.com/devfile/devworkspace-operator/pkg/common"
	"github.com/devfile/devworkspace-operator/pkg/config"
	"github.com/devfile/devworkspace-operator/pkg/constants"
	"github.com/devfile/devworkspace-operator/pkg/infrastructure"
)

func TestReconcileMarksDuplicateEndpointRoutingFailed(t *testing.T) {
	infrastructure.InitializeForTesting(infrastructure.Kubernetes)
	g := NewWithT(t)
	scheme := runtime.NewScheme()
	g.Expect(corev1.AddToScheme(scheme)).To(Succeed())
	g.Expect(controllerv1alpha1.AddToScheme(scheme)).To(Succeed())
	routing := &controllerv1alpha1.DevWorkspaceRouting{
		ObjectMeta: metav1.ObjectMeta{Name: "duplicate-endpoints", Namespace: "test-namespace"},
		Spec: controllerv1alpha1.DevWorkspaceRoutingSpec{
			DevWorkspaceId: "workspace-id",
			RoutingClass:   controllerv1alpha1.DevWorkspaceRoutingCluster,
			PodSelector:    map[string]string{constants.DevWorkspaceIDLabel: "workspace-id"},
			Endpoints: map[string]controllerv1alpha1.EndpointList{
				"machine1": {{
					Name:       "my--endpoint",
					TargetPort: 5000,
					Exposure:   controllerv1alpha1.InternalEndpointExposure,
					Attributes: controllerv1alpha1.Attributes{}.
						PutBoolean(string(controllerv1alpha1.DiscoverableAttribute), true),
				}},
				"machine2": {{
					Name:       "my-endpoint",
					TargetPort: 6000,
					Exposure:   controllerv1alpha1.InternalEndpointExposure,
					Attributes: controllerv1alpha1.Attributes{}.
						PutBoolean(string(controllerv1alpha1.DiscoverableAttribute), true),
				}},
			},
		},
	}
	fakeClient := fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(&controllerv1alpha1.DevWorkspaceRouting{}).WithObjects(routing).Build()
	reconciler := &devworkspacerouting.DevWorkspaceRoutingReconciler{
		Client:           fakeClient,
		NonCachingClient: fakeClient,
		Log:              ctrl.Log,
		Scheme:           scheme,
		SolverGetter:     &solvers.SolverGetter{},
	}
	testCtx := context.Background()
	key := client.ObjectKeyFromObject(routing)
	result, err := reconciler.Reconcile(testCtx, ctrl.Request{NamespacedName: key})
	g.Expect(err).To(Succeed())
	g.Expect(result).To(Equal(ctrl.Result{}))
	stored := &controllerv1alpha1.DevWorkspaceRouting{}
	g.Expect(fakeClient.Get(testCtx, key, stored)).To(Succeed())
	g.Expect(stored.Status.Phase).To(Equal(controllerv1alpha1.RoutingFailed))
	g.Expect(stored.Status.Message).To(ContainSubstring("discoverable endpoints 'my--endpoint' and 'my-endpoint' both normalize to Service name 'my-endpoint'"))
	services := &corev1.ServiceList{}
	g.Expect(fakeClient.List(testCtx, services)).To(Succeed())
	g.Expect(services.Items).To(BeEmpty())
}

var _ = Describe("DevWorkspaceRouting Controller", func() {
	Context("Basic DevWorkspaceRouting Tests", func() {
		It("Gets Ready Status on OpenShift", func() {
			By("Setting infrastructure to OpenShift")
			infrastructure.InitializeForTesting(infrastructure.OpenShiftv4)

			By("Creating a new DevWorkspaceRouting object")
			dwrNamespacedName := namespacedName(devWorkspaceRoutingName, testNamespace)
			createdDWR := createDWR(testWorkspaceID, devWorkspaceRoutingName)
			Eventually(func() bool {
				err := k8sClient.Get(ctx, dwrNamespacedName, createdDWR)
				return err == nil
			}, timeout, interval).Should(BeTrue(), "DevWorkspaceRouting should exist in cluster")

			By("Checking DevWorkspaceRouting Status is updated to Ready")
			Eventually(func() (phase controllerv1alpha1.DevWorkspaceRoutingPhase, err error) {
				if err := k8sClient.Get(ctx, dwrNamespacedName, createdDWR); err != nil {
					return "", err
				}
				return createdDWR.Status.Phase, nil
			}, timeout, interval).Should(Equal(controllerv1alpha1.RoutingReady), "DevWorkspaceRouting should have Ready phase")

			Expect(createdDWR.Status.Message).ShouldNot(BeNil(), "Status message should be set for preparing DevWorkspaceRoutings")
			Expect(createdDWR.Status.Message).Should(Equal("DevWorkspaceRouting prepared"), "Status message should indicate that the DevWorkspaceRouting is prepared")

			deleteDevWorkspaceRouting(devWorkspaceRoutingName)
			deleteService(common.ServiceName(testWorkspaceID), testNamespace)
			deleteService(common.EndpointName(discoverableEndpointName), testNamespace)
			deleteRoute(exposedEndPointName, testNamespace)
			deleteRoute(discoverableEndpointName, testNamespace)
		})

		It("Gets Ready Status on Kubernetes", func() {
			By("Setting infrastructure to Kubernetes")
			infrastructure.InitializeForTesting(infrastructure.Kubernetes)

			By("Creating a new DevWorkspaceRouting object")
			dwrNamespacedName := namespacedName(devWorkspaceRoutingName, testNamespace)
			createdDWR := createDWR(testWorkspaceID, devWorkspaceRoutingName)
			Eventually(func() bool {
				err := k8sClient.Get(ctx, dwrNamespacedName, createdDWR)
				return err == nil
			}, timeout, interval).Should(BeTrue(), "DevWorkspaceRouting should exist in cluster")

			By("Checking DevWorkspaceRouting Status is updated to Ready")
			Eventually(func() (phase controllerv1alpha1.DevWorkspaceRoutingPhase, err error) {
				if err := k8sClient.Get(ctx, dwrNamespacedName, createdDWR); err != nil {
					return "", err
				}
				return createdDWR.Status.Phase, nil
			}, timeout, interval).Should(Equal(controllerv1alpha1.RoutingReady), "DevWorkspaceRouting should have Ready phase")
			Expect(createdDWR.Status.Message).ShouldNot(BeNil(), "Status message should be set for preparing DevWorkspaceRoutings")
			Expect(createdDWR.Status.Message).Should(Equal("DevWorkspaceRouting prepared"), "Status message should indicate that the DevWorkspaceRouting is prepared")

			deleteDevWorkspaceRouting(devWorkspaceRoutingName)
			deleteService(common.ServiceName(testWorkspaceID), testNamespace)
			deleteService(common.EndpointName(discoverableEndpointName), testNamespace)
			deleteIngress(exposedEndPointName, testNamespace)
			deleteIngress(discoverableEndpointName, testNamespace)
		})

		Context("Kubernetes - DevWorkspaceRouting Objects creation", func() {
			BeforeEach(func() {
				infrastructure.InitializeForTesting(infrastructure.Kubernetes)
				createDWR(testWorkspaceID, devWorkspaceRoutingName)
			})

			AfterEach(func() {
				deleteDevWorkspaceRouting(devWorkspaceRoutingName)
				deleteService(common.ServiceName(testWorkspaceID), testNamespace)
				deleteService(common.EndpointName(discoverableEndpointName), testNamespace)
				deleteIngress(exposedEndPointName, testNamespace)
				deleteIngress(discoverableEndpointName, testNamespace)
			})
			It("Creates services", func() {
				createdDWR := getExistingDevWorkspaceRouting(devWorkspaceRoutingName)

				By("Checking single service is created for all exposed endpoints ")
				createdService := &corev1.Service{}
				serviceNamespacedName := namespacedName(common.ServiceName(testWorkspaceID), testNamespace)
				Eventually(func() bool {
					err := k8sClient.Get(ctx, serviceNamespacedName, createdService)
					return err == nil
				}, timeout, interval).Should(BeTrue(), "Service should exist in cluster")
				Expect(createdService.Spec.Selector).Should(Equal(createdDWR.Spec.PodSelector), "Service should have pod selector from DevWorkspace metadata")
				Expect(createdService.Labels).Should(Equal(ExpectedLabels), "Service should contain DevWorkspace ID label")
				expectedOwnerReference := devWorkspaceRoutingOwnerRef(createdDWR)
				Expect(createdService.OwnerReferences).Should(ContainElement(expectedOwnerReference), "Service should be owned by DevWorkspaceRouting")

				By("Checking service has expected ports")
				var expectedServicePorts []corev1.ServicePort
				expectedServicePorts = append(expectedServicePorts, corev1.ServicePort{
					Name:       common.EndpointName(exposedEndPointName),
					Protocol:   corev1.ProtocolTCP,
					Port:       int32(exposedTargetPort),
					TargetPort: intstr.FromInt(exposedTargetPort),
				})

				expectedServicePorts = append(expectedServicePorts, corev1.ServicePort{
					Name:       common.EndpointName(discoverableEndpointName),
					Protocol:   corev1.ProtocolTCP,
					Port:       int32(discoverableTargetPort),
					TargetPort: intstr.FromInt(discoverableTargetPort),
				})

				Expect(len(createdService.Spec.Ports)).Should(Equal(2), fmt.Sprintf("Only two ports should be exposed: %s and %s. The remaining endpoint in the DevWorkspaceRouting spec has None exposure.", exposedEndPointName, discoverableEndpointName))
				Expect(createdService.Spec.Ports).Should(Equal(expectedServicePorts), "Service should contain expected ports")

				By("Checking service is created for discoverable endpoint")
				discoverableEndpointService := &corev1.Service{}
				discoverableEndpointServiceNamespacedName := namespacedName(common.EndpointName(discoverableEndpointName), testNamespace)
				Eventually(func() bool {
					err := k8sClient.Get(ctx, discoverableEndpointServiceNamespacedName, discoverableEndpointService)
					return err == nil
				}, timeout, interval).Should(BeTrue(), "Service for discoverable endpoint should exist in cluster")
				Expect(len(discoverableEndpointService.Spec.Ports)).Should(Equal(1), "Service for discoverable endpoint should only have a single port")
				Expect(discoverableEndpointService.Spec.Ports[0].Port).Should(Equal(int32(discoverableTargetPort)))
				Expect(discoverableEndpointService.Spec.Ports[0].TargetPort).Should(Equal(intstr.FromInt(discoverableTargetPort)))
				Expect(discoverableEndpointService.ObjectMeta.Annotations).Should(HaveKeyWithValue(constants.DevWorkspaceDiscoverableServiceAnnotation, "true"), "Service type should have discoverable service annotation")

				By("Checking service is not created for non-exposed endpoint")
				nonExposedService := &corev1.Service{}
				nonExposedServiceNamespacedName := namespacedName(common.RouteName(testWorkspaceID, nonExposedEndpointName), testNamespace)
				Eventually(func() bool {
					err := k8sClient.Get(ctx, nonExposedServiceNamespacedName, nonExposedService)
					return k8sErrors.IsNotFound(err)
				}, timeout, interval).Should(BeTrue(), "Route for non-exposed endpoint should not exist in cluster")
			})

			It("Creates ingress", func() {
				createdDWR := getExistingDevWorkspaceRouting(devWorkspaceRoutingName)

				By("Checking ingress is created")
				createdIngress := networkingv1.Ingress{}
				ingressNamespacedName := namespacedName(common.RouteName(testWorkspaceID, exposedEndPointName), testNamespace)
				Eventually(func() bool {
					err := k8sClient.Get(ctx, ingressNamespacedName, &createdIngress)
					return err == nil
				}, timeout, interval).Should(BeTrue(), "Ingress should exist in cluster")

				Expect(createdIngress.Labels).Should(Equal(ExpectedLabels), "Ingress should contain DevWorkspace ID label")
				expectedOwnerReference := devWorkspaceRoutingOwnerRef(createdDWR)
				Expect(createdIngress.OwnerReferences).Should(ContainElement(expectedOwnerReference), "Ingress should be owned by DevWorkspaceRouting")
				Expect(createdIngress.ObjectMeta.Annotations).Should(HaveKeyWithValue(constants.DevWorkspaceEndpointNameAnnotation, exposedEndPointName), "Ingress should have endpoint name annotation")
				Expect(createdIngress.ObjectMeta.Annotations).Should(HaveKeyWithValue(endpointAnnotationKey, endpointAnnotationValue), "Ingress should have annotation from endpoint")

				By("Checking ingress points to service")
				createdService := &corev1.Service{}
				serviceNamespacedName := namespacedName(common.ServiceName(testWorkspaceID), testNamespace)
				Eventually(func() bool {
					err := k8sClient.Get(ctx, serviceNamespacedName, createdService)
					return err == nil
				}, timeout, interval).Should(BeTrue(), "Service should exist in cluster")

				var targetPorts []intstr.IntOrString
				var ports []int32
				for _, servicePort := range createdService.Spec.Ports {
					targetPorts = append(targetPorts, servicePort.TargetPort)
					ports = append(ports, servicePort.Port)
				}
				Expect(len(createdIngress.Spec.Rules)).Should(Equal(1), "Expected only a single rule for the ingress")
				ingressRule := createdIngress.Spec.Rules[0]
				Expect(ingressRule.HTTP.Paths[0].Backend.Service.Name).Should(Equal(createdService.Name), "Ingress backend service name should be service name")
				Expect(ports).Should(ContainElement(ingressRule.HTTP.Paths[0].Backend.Service.Port.Number), "Ingress backend service port should be in service ports")
				Expect(targetPorts).Should(ContainElement(intstr.FromInt(int(ingressRule.HTTP.Paths[0].Backend.Service.Port.Number))), "Ingress backend service port should be service target ports")

				By("Checking ingress is created for discoverable endpoint")
				discoverableEndpointIngress := networkingv1.Ingress{}
				discoverableEndpointIngressNN := namespacedName(common.RouteName(testWorkspaceID, discoverableEndpointName), testNamespace)
				Eventually(func() bool {
					err := k8sClient.Get(ctx, discoverableEndpointIngressNN, &discoverableEndpointIngress)
					return err == nil
				}, timeout, interval).Should(BeTrue(), "Ingress should exist in cluster")
				Expect(discoverableEndpointIngress.Labels).Should(Equal(ExpectedLabels), "Ingress should contain DevWorkspace ID label")
				Expect(discoverableEndpointIngress.OwnerReferences).Should(ContainElement(expectedOwnerReference), "Ingress should be owned by DevWorkspaceRouting")
				Expect(discoverableEndpointIngress.ObjectMeta.Annotations).Should(HaveKeyWithValue(constants.DevWorkspaceEndpointNameAnnotation, discoverableEndpointName), "Ingress should have endpoint name annotation")
				Expect(discoverableEndpointIngress.ObjectMeta.Annotations).Should(HaveKeyWithValue(endpointAnnotationKey, endpointAnnotationValue), "Ingress should have annotation from endpoint")

				By("Checking ingress for discoverable endpoint points to service")
				Expect(len(discoverableEndpointIngress.Spec.Rules)).Should(Equal(1), "Expected only a single rule for the ingress")
				ingressRule = createdIngress.Spec.Rules[0]
				Expect(ingressRule.HTTP.Paths[0].Backend.Service.Name).Should(Equal(createdService.Name), "Ingress backend service name should be service name")
				Expect(ports).Should(ContainElement(ingressRule.HTTP.Paths[0].Backend.Service.Port.Number), "Ingress backend service port should be in service ports")
				Expect(targetPorts).Should(ContainElement(intstr.FromInt(int(ingressRule.HTTP.Paths[0].Backend.Service.Port.Number))), "Ingress backend service port should be service target ports")

				By("Checking ingress is not created for non-exposed endpoint")
				nonExposedIngress := networkingv1.Ingress{}
				nonExposedIngressNamespacedName := namespacedName(common.RouteName(testWorkspaceID, nonExposedEndpointName), testNamespace)
				Eventually(func() bool {
					err := k8sClient.Get(ctx, nonExposedIngressNamespacedName, &nonExposedIngress)
					return k8sErrors.IsNotFound(err)
				}, timeout, interval).Should(BeTrue(), "Ingress for non-exposed endpoint should not exist in cluster")
			})

		})

		Context("OpenShift - DevWorkspaceRouting Objects creation", func() {

			BeforeEach(func() {
				infrastructure.InitializeForTesting(infrastructure.OpenShiftv4)
				createDWR(testWorkspaceID, devWorkspaceRoutingName)
			})

			AfterEach(func() {
				deleteDevWorkspaceRouting(devWorkspaceRoutingName)
				deleteService(common.ServiceName(testWorkspaceID), testNamespace)
				deleteService(common.EndpointName(discoverableEndpointName), testNamespace)
				deleteRoute(exposedEndPointName, testNamespace)
				deleteRoute(discoverableEndpointName, testNamespace)
			})
			It("Creates services", func() {
				createdDWR := getExistingDevWorkspaceRouting(devWorkspaceRoutingName)

				By("Checking single service for all exposed endpoints is created")
				createdService := &corev1.Service{}
				serviceNamespacedName := namespacedName(common.ServiceName(testWorkspaceID), testNamespace)
				Eventually(func() bool {
					err := k8sClient.Get(ctx, serviceNamespacedName, createdService)
					return err == nil
				}, timeout, interval).Should(BeTrue(), "Service should exist in cluster")
				Expect(createdService.Spec.Selector).Should(Equal(createdDWR.Spec.PodSelector), "Service should have pod selector from DevWorkspaceRouting")
				Expect(createdService.Labels).Should(Equal(ExpectedLabels), "Service should contain DevWorkspace ID label")
				expectedOwnerReference := devWorkspaceRoutingOwnerRef(createdDWR)
				Expect(createdService.OwnerReferences).Should(ContainElement(expectedOwnerReference), "Service should be owned by DevWorkspaceRouting")

				By("Checking service has expected ports")
				var expectedServicePorts []corev1.ServicePort
				expectedServicePorts = append(expectedServicePorts, corev1.ServicePort{
					Name:       common.EndpointName(exposedEndPointName),
					Protocol:   corev1.ProtocolTCP,
					Port:       int32(exposedTargetPort),
					TargetPort: intstr.FromInt(exposedTargetPort),
				})

				expectedServicePorts = append(expectedServicePorts, corev1.ServicePort{
					Name:       common.EndpointName(discoverableEndpointName),
					Protocol:   corev1.ProtocolTCP,
					Port:       int32(discoverableTargetPort),
					TargetPort: intstr.FromInt(discoverableTargetPort),
				})
				Expect(createdService.Spec.Ports).Should(Equal(expectedServicePorts), "Service should contain expected ports")

				By("Checking service is created for discoverable endpoint")
				discoverableEndpointService := &corev1.Service{}
				discoverableEndpointServiceNamespacedName := namespacedName(common.EndpointName(discoverableEndpointName), testNamespace)
				Eventually(func() bool {
					err := k8sClient.Get(ctx, discoverableEndpointServiceNamespacedName, discoverableEndpointService)
					return err == nil
				}, timeout, interval).Should(BeTrue(), "Service for discoverable endpoint should exist in cluster")
				Expect(len(discoverableEndpointService.Spec.Ports)).Should(Equal(1), "Service for discoverable endpoint should only have a single port")
				Expect(discoverableEndpointService.Spec.Ports[0].Port).Should(Equal(int32(discoverableTargetPort)))
				Expect(discoverableEndpointService.Spec.Ports[0].TargetPort).Should(Equal(intstr.FromInt(discoverableTargetPort)))
				Expect(discoverableEndpointService.ObjectMeta.Annotations).Should(HaveKeyWithValue(constants.DevWorkspaceDiscoverableServiceAnnotation, "true"), "Service type should have discoverable service annotation")

				By("Checking service is not created for non-exposed endpoint")
				nonExposedService := &corev1.Service{}
				nonExposedServiceNamespacedName := namespacedName(common.RouteName(testWorkspaceID, nonExposedEndpointName), testNamespace)
				Eventually(func() bool {
					err := k8sClient.Get(ctx, nonExposedServiceNamespacedName, nonExposedService)
					return k8sErrors.IsNotFound(err)
				}, timeout, interval).Should(BeTrue(), "Route for non-exposed endpoint should not exist in cluster")
			})

			It("Creates route", func() {
				createdDWR := getExistingDevWorkspaceRouting(devWorkspaceRoutingName)

				By("Checking route is created")
				createdRoute := routeV1.Route{}
				routeNamespacedName := namespacedName(common.RouteName(testWorkspaceID, exposedEndPointName), testNamespace)
				Eventually(func() error {
					err := k8sClient.Get(ctx, routeNamespacedName, &createdRoute)
					return err
				}, timeout, interval).Should(BeNil(), "Route should exist in cluster")

				Expect(createdRoute.Labels).Should(Equal(ExpectedLabels), "Route should contain DevWorkspace ID label")
				expectedOwnerReference := devWorkspaceRoutingOwnerRef(createdDWR)
				Expect(createdRoute.OwnerReferences).Should(ContainElement(expectedOwnerReference), "Route should be owned by DevWorkspaceRouting")
				Expect(createdRoute.ObjectMeta.Annotations).Should(HaveKeyWithValue(constants.DevWorkspaceEndpointNameAnnotation, exposedEndPointName), "Route should have endpoint name annotation")
				Expect(createdRoute.ObjectMeta.Annotations).Should(HaveKeyWithValue(endpointAnnotationKey, endpointAnnotationValue), "Route should have annotation from endpoint")

				By("Checking route points to service")
				createdService := &corev1.Service{}
				serviceNamespacedName := namespacedName(common.ServiceName(testWorkspaceID), testNamespace)
				Eventually(func() bool {
					err := k8sClient.Get(ctx, serviceNamespacedName, createdService)
					return err == nil
				}, timeout, interval).Should(BeTrue(), "Service should exist in cluster")

				var targetPorts []intstr.IntOrString
				var ports []int32
				for _, servicePort := range createdService.Spec.Ports {
					targetPorts = append(targetPorts, servicePort.TargetPort)
					ports = append(ports, servicePort.Port)
				}
				Expect(targetPorts).Should(ContainElement(createdRoute.Spec.Port.TargetPort), "Route target port should be in service target ports")
				Expect(ports).Should(ContainElement(createdRoute.Spec.Port.TargetPort.IntVal), "Route target port should be in service ports")
				Expect(createdRoute.Spec.To.Name).Should(Equal(createdService.Name), "Route target reference should be service name")

				By("Checking route is created for discoverable endpoint")
				discoverableRoute := routeV1.Route{}
				dsicoverableRouteNamespacedName := namespacedName(common.RouteName(testWorkspaceID, discoverableEndpointName), testNamespace)
				Eventually(func() error {
					err := k8sClient.Get(ctx, dsicoverableRouteNamespacedName, &discoverableRoute)
					return err
				}, timeout, interval).Should(BeNil(), "Route should exist in cluster")
				Expect(discoverableRoute.Labels).Should(Equal(ExpectedLabels), "Route should contain DevWorkspace ID label")
				Expect(discoverableRoute.OwnerReferences).Should(ContainElement(expectedOwnerReference), "Route should be owned by DevWorkspaceRouting")
				Expect(discoverableRoute.ObjectMeta.Annotations).Should(HaveKeyWithValue(constants.DevWorkspaceEndpointNameAnnotation, discoverableEndpointName), "Route should have endpoint name annotation")
				Expect(discoverableRoute.ObjectMeta.Annotations).Should(HaveKeyWithValue(endpointAnnotationKey, endpointAnnotationValue), "Route should have annotation from endpoint")

				By("Checking route for discoverable endpoint points to service")
				Expect(targetPorts).Should(ContainElement(discoverableRoute.Spec.Port.TargetPort), "Route target port should be in service target ports")
				Expect(ports).Should(ContainElement(discoverableRoute.Spec.Port.TargetPort.IntVal), "Route target port should be in service ports")
				Expect(discoverableRoute.Spec.To.Name).Should(Equal(createdService.Name), "Route target reference should be service name")

				By("Checking route is not created for non-exposed endpoint")
				nonExposedRoute := routeV1.Route{}
				nonExposedRouteNamespacedName := namespacedName(common.RouteName(testWorkspaceID, nonExposedEndpointName), testNamespace)
				Eventually(func() bool {
					err := k8sClient.Get(ctx, nonExposedRouteNamespacedName, &nonExposedRoute)
					return k8sErrors.IsNotFound(err)
				}, timeout, interval).Should(BeTrue(), "Route for non-exposed endpoint should not exist in cluster")
			})
		})

		Context("Gateway API - DevWorkspaceRouting Objects creation", func() {
			gatewayName := "test-gateway"
			gatewayNamespace := testNamespace
			const addedEndpointName = "added-endpoint"
			const addedTargetPort = 6060

			BeforeEach(func() {
				infrastructure.InitializeForTesting(infrastructure.Kubernetes)
				// Configure operator with Gateway API settings
				gatewayRefNamespace := gatewayNamespace
				dwoc := testControllerCfg.DeepCopy()
				dwoc.Routing = &controllerv1alpha1.RoutingConfig{
					ClusterHostSuffix:   "test-environment-cluster-suffix",
					DefaultRoutingClass: string(controllerv1alpha1.DevWorkspaceRoutingGatewayAPI),
					GatewayRef: &controllerv1alpha1.GatewayReference{
						Name:      gatewayName,
						Namespace: &gatewayRefNamespace,
					},
				}
				config.SetGlobalConfigForTesting(dwoc)

				// Create DevWorkspaceRouting with gateway-api routing class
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
						DevWorkspaceId: testWorkspaceID,
						RoutingClass:   controllerv1alpha1.DevWorkspaceRoutingGatewayAPI,
						Endpoints:      machineEndpointsMap,
						PodSelector: map[string]string{
							constants.DevWorkspaceIDLabel: testWorkspaceID,
						},
					},
				}

				dwr.SetName(devWorkspaceRoutingName)
				dwr.SetNamespace(testNamespace)

				Expect(k8sClient.Create(ctx, dwr)).Should(Succeed())
			})

			AfterEach(func() {
				config.SetGlobalConfigForTesting(testControllerCfg)
				deleteDevWorkspaceRouting(devWorkspaceRoutingName)
				deleteService(common.ServiceName(testWorkspaceID), testNamespace)
				deleteService(common.EndpointName(discoverableEndpointName), testNamespace)
				deleteHTTPRoute(exposedEndPointName, testNamespace, false)
				deleteHTTPRoute(exposedEndPointName, testNamespace, true)
				deleteHTTPRoute(discoverableEndpointName, testNamespace, false)
				deleteHTTPRoute(discoverableEndpointName, testNamespace, true)
				// The mutation test adds an extra endpoint; clean its routes too (no-op when absent).
				deleteHTTPRoute(addedEndpointName, testNamespace, false)
				deleteHTTPRoute(addedEndpointName, testNamespace, true)
			})

			It("Gets Ready Status with Gateway API", func() {
				By("Simulating the Gateway controller accepting the backend HTTPRoutes")
				markBackendHTTPRouteAccepted(exposedEndPointName)
				markBackendHTTPRouteAccepted(discoverableEndpointName)

				By("Checking DevWorkspaceRouting Status is updated to Ready")
				dwrNamespacedName := namespacedName(devWorkspaceRoutingName, testNamespace)
				createdDWR := &controllerv1alpha1.DevWorkspaceRouting{}
				Eventually(func() (phase controllerv1alpha1.DevWorkspaceRoutingPhase, err error) {
					if err := k8sClient.Get(ctx, dwrNamespacedName, createdDWR); err != nil {
						return "", err
					}
					return createdDWR.Status.Phase, nil
				}, timeout, interval).Should(Equal(controllerv1alpha1.RoutingReady), "DevWorkspaceRouting should have Ready phase")
				Expect(createdDWR.Status.Message).ShouldNot(BeNil(), "Status message should be set for preparing DevWorkspaceRoutings")
				Expect(createdDWR.Status.Message).Should(Equal("DevWorkspaceRouting prepared"), "Status message should indicate that the DevWorkspaceRouting is prepared")

				By("Checking ExposedEndpoints has the exact expected URLs and attributes")
				mainAttributes := controllerv1alpha1.Attributes{}
				mainAttributes.PutString("type", "main")
				discoverableAttributes := controllerv1alpha1.Attributes{}
				discoverableAttributes.PutBoolean(string(controllerv1alpha1.DiscoverableAttribute), true)
				exposedHost := common.EndpointHostname("test-environment-cluster-suffix", testWorkspaceID, common.EndpointName(exposedEndPointName), exposedTargetPort)
				discoverableHost := common.EndpointHostname("test-environment-cluster-suffix", testWorkspaceID, common.EndpointName(discoverableEndpointName), discoverableTargetPort)

				Expect(createdDWR.Status.ExposedEndpoints).Should(HaveLen(1), "exposed endpoints should be grouped under the single machine")
				Expect(createdDWR.Status.ExposedEndpoints[testMachineName]).Should(Equal(controllerv1alpha1.ExposedEndpointList{
					{Name: exposedEndPointName, Url: "https://" + exposedHost, Attributes: mainAttributes},
					{Name: discoverableEndpointName, Url: "https://" + discoverableHost, Attributes: discoverableAttributes},
				}), "ExposedEndpoints should have exact https URLs and attributes for each public endpoint (and omit the non-exposed endpoint)")
			})

			It("Creates services", func() {
				createdDWR := getExistingDevWorkspaceRouting(devWorkspaceRoutingName)

				By("Checking single service is created for all exposed endpoints")
				createdService := &corev1.Service{}
				serviceNamespacedName := namespacedName(common.ServiceName(testWorkspaceID), testNamespace)
				Eventually(func() bool {
					err := k8sClient.Get(ctx, serviceNamespacedName, createdService)
					return err == nil
				}, timeout, interval).Should(BeTrue(), "Service should exist in cluster")
				Expect(createdService.Spec.Selector).Should(Equal(createdDWR.Spec.PodSelector), "Service should have pod selector from DevWorkspace metadata")
				Expect(createdService.Labels).Should(Equal(ExpectedLabels), "Service should contain DevWorkspace ID label")
				expectedOwnerReference := devWorkspaceRoutingOwnerRef(createdDWR)
				Expect(createdService.OwnerReferences).Should(ContainElement(expectedOwnerReference), "Service should be owned by DevWorkspaceRouting")

				By("Checking service has expected ports")
				var expectedServicePorts []corev1.ServicePort
				expectedServicePorts = append(expectedServicePorts, corev1.ServicePort{
					Name:       common.EndpointName(exposedEndPointName),
					Protocol:   corev1.ProtocolTCP,
					Port:       int32(exposedTargetPort),
					TargetPort: intstr.FromInt(exposedTargetPort),
				})

				expectedServicePorts = append(expectedServicePorts, corev1.ServicePort{
					Name:       common.EndpointName(discoverableEndpointName),
					Protocol:   corev1.ProtocolTCP,
					Port:       int32(discoverableTargetPort),
					TargetPort: intstr.FromInt(discoverableTargetPort),
				})

				Expect(len(createdService.Spec.Ports)).Should(Equal(2), fmt.Sprintf("Only two ports should be exposed: %s and %s", exposedEndPointName, discoverableEndpointName))
				Expect(createdService.Spec.Ports).Should(Equal(expectedServicePorts), "Service should contain expected ports")

				By("Checking service is created for discoverable endpoint")
				discoverableEndpointService := &corev1.Service{}
				discoverableEndpointServiceNamespacedName := namespacedName(common.EndpointName(discoverableEndpointName), testNamespace)
				Eventually(func() bool {
					err := k8sClient.Get(ctx, discoverableEndpointServiceNamespacedName, discoverableEndpointService)
					return err == nil
				}, timeout, interval).Should(BeTrue(), "Service for discoverable endpoint should exist in cluster")
				Expect(len(discoverableEndpointService.Spec.Ports)).Should(Equal(1), "Service for discoverable endpoint should only have a single port")
				Expect(discoverableEndpointService.Spec.Ports[0].Port).Should(Equal(int32(discoverableTargetPort)))
				Expect(discoverableEndpointService.Spec.Ports[0].TargetPort).Should(Equal(intstr.FromInt(discoverableTargetPort)))
				Expect(discoverableEndpointService.ObjectMeta.Annotations).Should(HaveKeyWithValue(constants.DevWorkspaceDiscoverableServiceAnnotation, "true"), "Service type should have discoverable service annotation")
			})

			It("Creates HTTPRoutes", func() {
				createdDWR := getExistingDevWorkspaceRouting(devWorkspaceRoutingName)

				By("Checking HTTPS HTTPRoute is created for exposed endpoint")
				createdHTTPRoute := gwapiv1.HTTPRoute{}
				httpRouteNamespacedName := namespacedName(common.RouteName(testWorkspaceID, exposedEndPointName), testNamespace)
				Eventually(func() bool {
					err := k8sClient.Get(ctx, httpRouteNamespacedName, &createdHTTPRoute)
					return err == nil
				}, timeout, interval).Should(BeTrue(), "HTTPRoute should exist in cluster")

				Expect(createdHTTPRoute.Labels).Should(Equal(ExpectedLabels), "HTTPRoute should contain DevWorkspace ID label")
				expectedOwnerReference := devWorkspaceRoutingOwnerRef(createdDWR)
				Expect(createdHTTPRoute.OwnerReferences).Should(ContainElement(expectedOwnerReference), "HTTPRoute should be owned by DevWorkspaceRouting")
				Expect(createdHTTPRoute.ObjectMeta.Annotations).Should(HaveKeyWithValue(constants.DevWorkspaceEndpointNameAnnotation, exposedEndPointName), "HTTPRoute should have endpoint name annotation")
				Expect(createdHTTPRoute.ObjectMeta.Annotations).Should(HaveKeyWithValue(endpointAnnotationKey, endpointAnnotationValue), "HTTPRoute should have annotation from endpoint")

				By("Checking HTTPRoute has correct hostnames")
				expectedHostname := common.EndpointHostname("test-environment-cluster-suffix", testWorkspaceID, common.EndpointName(exposedEndPointName), exposedTargetPort)
				Expect(createdHTTPRoute.Spec.Hostnames).Should(ContainElement(gwapiv1.Hostname(expectedHostname)), "HTTPRoute should have expected hostname")

				By("Checking HTTPRoute has correct ParentRefs pointing to Gateway")
				Expect(len(createdHTTPRoute.Spec.ParentRefs)).Should(Equal(1), "HTTPRoute should have one parent reference")
				parentRef := createdHTTPRoute.Spec.ParentRefs[0]
				Expect(string(parentRef.Name)).Should(Equal(gatewayName), "HTTPRoute should reference the configured Gateway")
				Expect(parentRef.Namespace).ShouldNot(BeNil(), "HTTPRoute parent reference should set the Gateway namespace")
				Expect(*parentRef.Namespace).Should(Equal(gwapiv1.Namespace(gatewayNamespace)), "HTTPRoute should reference Gateway in correct namespace")
				Expect(parentRef.Port).ShouldNot(BeNil(), "HTTPRoute parent reference should set the Gateway listener port")
				Expect(*parentRef.Port).Should(Equal(gwapiv1.PortNumber(443)), "HTTPS HTTPRoute should reference port 443")

				By("Checking HTTPRoute points to service backend")
				createdService := &corev1.Service{}
				serviceNamespacedName := namespacedName(common.ServiceName(testWorkspaceID), testNamespace)
				Eventually(func() bool {
					err := k8sClient.Get(ctx, serviceNamespacedName, createdService)
					return err == nil
				}, timeout, interval).Should(BeTrue(), "Service should exist in cluster")

				Expect(len(createdHTTPRoute.Spec.Rules)).Should(BeNumerically(">", 0), "HTTPRoute should have at least one rule")
				rule := createdHTTPRoute.Spec.Rules[0]
				Expect(len(rule.BackendRefs)).Should(Equal(1), "HTTPRoute rule should have one backend reference")
				backendRef := rule.BackendRefs[0]
				Expect(string(backendRef.Name)).Should(Equal(createdService.Name), "HTTPRoute backend should reference the service")
				Expect(backendRef.Port).ShouldNot(BeNil(), "HTTPRoute backend reference should set the port")
				Expect(*backendRef.Port).Should(Equal(gwapiv1.PortNumber(exposedTargetPort)), "HTTPRoute backend port should match endpoint target port")

				By("Checking HTTP redirect HTTPRoute is created")
				httpRedirectRoute := gwapiv1.HTTPRoute{}
				httpRedirectRouteNamespacedName := namespacedName(redirectRouteName(exposedEndPointName), testNamespace)
				Eventually(func() bool {
					err := k8sClient.Get(ctx, httpRedirectRouteNamespacedName, &httpRedirectRoute)
					return err == nil
				}, timeout, interval).Should(BeTrue(), "HTTP redirect HTTPRoute should exist in cluster")

				Expect(httpRedirectRoute.Labels).Should(Equal(ExpectedLabels), "HTTP redirect HTTPRoute should contain DevWorkspace ID label")
				Expect(httpRedirectRoute.OwnerReferences).Should(ContainElement(expectedOwnerReference), "HTTP redirect HTTPRoute should be owned by DevWorkspaceRouting")
				Expect(httpRedirectRoute.Spec.Hostnames).Should(ContainElement(gwapiv1.Hostname(expectedHostname)), "HTTP redirect HTTPRoute should have expected hostname")
				Expect(len(httpRedirectRoute.Spec.ParentRefs)).Should(Equal(1), "HTTP redirect HTTPRoute should have one parent reference")
				httpParentRef := httpRedirectRoute.Spec.ParentRefs[0]
				Expect(httpParentRef.Port).ShouldNot(BeNil(), "HTTP redirect parent reference should set the port")
				Expect(*httpParentRef.Port).Should(Equal(gwapiv1.PortNumber(80)), "HTTP redirect HTTPRoute should reference port 80")

				By("Checking HTTP redirect HTTPRoute has redirect filter")
				Expect(len(httpRedirectRoute.Spec.Rules)).Should(BeNumerically(">", 0), "HTTP redirect HTTPRoute should have at least one rule")
				httpRule := httpRedirectRoute.Spec.Rules[0]
				Expect(len(httpRule.Filters)).Should(BeNumerically(">", 0), "HTTP redirect rule should have filters")
				var hasRedirectFilter bool
				for _, filter := range httpRule.Filters {
					if filter.Type == gwapiv1.HTTPRouteFilterRequestRedirect {
						hasRedirectFilter = true
						Expect(filter.RequestRedirect).ShouldNot(BeNil(), "Redirect filter should have RequestRedirect configuration")
						Expect(filter.RequestRedirect.Scheme).ShouldNot(BeNil(), "Redirect filter should set scheme")
						Expect(*filter.RequestRedirect.Scheme).Should(Equal("https"), "Redirect should be to HTTPS")
						Expect(filter.RequestRedirect.StatusCode).ShouldNot(BeNil(), "Redirect filter should set status code")
						Expect(*filter.RequestRedirect.StatusCode).Should(Equal(301), "Redirect should use 301 status code")
					}
				}
				Expect(hasRedirectFilter).Should(BeTrue(), "HTTP redirect HTTPRoute should have a redirect filter")

				By("Checking HTTPRoutes are created for discoverable endpoint")
				discoverableHTTPRoute := gwapiv1.HTTPRoute{}
				discoverableHTTPRouteNN := namespacedName(common.RouteName(testWorkspaceID, discoverableEndpointName), testNamespace)
				Eventually(func() bool {
					err := k8sClient.Get(ctx, discoverableHTTPRouteNN, &discoverableHTTPRoute)
					return err == nil
				}, timeout, interval).Should(BeTrue(), "HTTPRoute for discoverable endpoint should exist in cluster")
				Expect(discoverableHTTPRoute.Labels).Should(Equal(ExpectedLabels), "Discoverable HTTPRoute should contain DevWorkspace ID label")
				Expect(discoverableHTTPRoute.OwnerReferences).Should(ContainElement(expectedOwnerReference), "Discoverable HTTPRoute should be owned by DevWorkspaceRouting")
				Expect(discoverableHTTPRoute.ObjectMeta.Annotations).Should(HaveKeyWithValue(constants.DevWorkspaceEndpointNameAnnotation, discoverableEndpointName), "Discoverable HTTPRoute should have endpoint name annotation")

				By("Checking HTTPRoute is not created for non-exposed endpoint")
				nonExposedHTTPRoute := gwapiv1.HTTPRoute{}
				nonExposedHTTPRouteNamespacedName := namespacedName(common.RouteName(testWorkspaceID, nonExposedEndpointName), testNamespace)
				Eventually(func() bool {
					err := k8sClient.Get(ctx, nonExposedHTTPRouteNamespacedName, &nonExposedHTTPRoute)
					return k8sErrors.IsNotFound(err)
				}, timeout, interval).Should(BeTrue(), "HTTPRoute for non-exposed endpoint should not exist in cluster")
			})

			It("Reconciles spec changes by adding and removing HTTPRoutes", func() {
				By("Waiting for the initial backend HTTPRoute to exist")
				initialBackendNN := namespacedName(common.RouteName(testWorkspaceID, exposedEndPointName), testNamespace)
				Eventually(func() error {
					return k8sClient.Get(ctx, initialBackendNN, &gwapiv1.HTTPRoute{})
				}, timeout, interval).Should(Succeed(), "initial backend HTTPRoute should exist")

				By("Adding a new public endpoint to the DevWorkspaceRouting spec")
				Eventually(func() error {
					dwr := &controllerv1alpha1.DevWorkspaceRouting{}
					if err := k8sClient.Get(ctx, namespacedName(devWorkspaceRoutingName, testNamespace), dwr); err != nil {
						return err
					}
					dwr.Spec.Endpoints[testMachineName] = append(dwr.Spec.Endpoints[testMachineName], controllerv1alpha1.Endpoint{
						Name:       addedEndpointName,
						Exposure:   controllerv1alpha1.PublicEndpointExposure,
						TargetPort: addedTargetPort,
					})
					return k8sClient.Update(ctx, dwr)
				}, timeout, interval).Should(Succeed(), "should be able to add an endpoint to the routing spec")

				By("Checking backend and redirect HTTPRoutes are created for the added endpoint")
				addedBackendNN := namespacedName(common.RouteName(testWorkspaceID, addedEndpointName), testNamespace)
				Eventually(func() error {
					return k8sClient.Get(ctx, addedBackendNN, &gwapiv1.HTTPRoute{})
				}, timeout, interval).Should(Succeed(), "a backend HTTPRoute should be created for the added endpoint")
				addedRedirectNN := namespacedName(redirectRouteName(addedEndpointName), testNamespace)
				Eventually(func() error {
					return k8sClient.Get(ctx, addedRedirectNN, &gwapiv1.HTTPRoute{})
				}, timeout, interval).Should(Succeed(), "a redirect HTTPRoute should be created for the added endpoint")

				By("Removing the added endpoint again")
				Eventually(func() error {
					dwr := &controllerv1alpha1.DevWorkspaceRouting{}
					if err := k8sClient.Get(ctx, namespacedName(devWorkspaceRoutingName, testNamespace), dwr); err != nil {
						return err
					}
					kept := controllerv1alpha1.EndpointList{}
					for _, ep := range dwr.Spec.Endpoints[testMachineName] {
						if ep.Name != addedEndpointName {
							kept = append(kept, ep)
						}
					}
					dwr.Spec.Endpoints[testMachineName] = kept
					return k8sClient.Update(ctx, dwr)
				}, timeout, interval).Should(Succeed(), "should be able to remove the added endpoint")

				By("Checking the added endpoint's HTTPRoutes are deleted and the original remains")
				Eventually(func() bool {
					err := k8sClient.Get(ctx, addedBackendNN, &gwapiv1.HTTPRoute{})
					return k8sErrors.IsNotFound(err)
				}, timeout, interval).Should(BeTrue(), "backend HTTPRoute for the removed endpoint should be deleted")
				Eventually(func() bool {
					err := k8sClient.Get(ctx, addedRedirectNN, &gwapiv1.HTTPRoute{})
					return k8sErrors.IsNotFound(err)
				}, timeout, interval).Should(BeTrue(), "redirect HTTPRoute for the removed endpoint should be deleted")
				Expect(k8sClient.Get(ctx, initialBackendNN, &gwapiv1.HTTPRoute{})).Should(Succeed(), "the original endpoint's HTTPRoute should remain")
			})
		})
	})

	Context("Failure cases", func() {
		BeforeEach(func() {
			config.SetGlobalConfigForTesting(testControllerCfg)
			infrastructure.InitializeForTesting(infrastructure.Kubernetes)
			createDWR(testWorkspaceID, devWorkspaceRoutingName)
			getReadyDevWorkspaceRouting(testWorkspaceID)
		})

		AfterEach(func() {
			config.SetGlobalConfigForTesting(testControllerCfg)
			deleteDevWorkspaceRouting(devWorkspaceRoutingName)
			deleteService(common.ServiceName(testWorkspaceID), testNamespace)
			deleteService(common.EndpointName(discoverableEndpointName), testNamespace)
			deleteIngress(exposedEndPointName, testNamespace)
			deleteIngress(discoverableEndpointName, testNamespace)
		})
		It("Fails DevWorkspaceRouting with no routing class", func() {
			By("Creating DevWorkspaceRouting with no routing class")
			mainAttributes := controllerv1alpha1.Attributes{}
			mainAttributes.PutString("type", "main")
			machineEndpointsMap := map[string]controllerv1alpha1.EndpointList{
				testMachineName: {
					controllerv1alpha1.Endpoint{
						Name:       exposedEndPointName,
						Exposure:   controllerv1alpha1.PublicEndpointExposure,
						Attributes: mainAttributes,
						TargetPort: exposedTargetPort,
					},
				},
			}

			dwr := &controllerv1alpha1.DevWorkspaceRouting{
				Spec: controllerv1alpha1.DevWorkspaceRoutingSpec{
					DevWorkspaceId: testWorkspaceID,
					RoutingClass:   "",
					Endpoints:      machineEndpointsMap,
					PodSelector: map[string]string{
						constants.DevWorkspaceIDLabel: testWorkspaceID,
					},
				},
			}
			// Choose a unique name because a DWR will have already been created in the BeforeEach,
			// causing a conflict if we try reusing the same name
			dwrName := "dwr-with-no-routing-class"
			dwr.SetName(dwrName)
			dwr.SetNamespace(testNamespace)
			Expect(k8sClient.Create(ctx, dwr)).Should(Succeed())

			By("Checking that the DevWorkspaceRouting's has the failed status")
			dwrNamespacedName := namespacedName(dwrName, testNamespace)
			createdDWR := &controllerv1alpha1.DevWorkspaceRouting{}
			Eventually(func() (bool, error) {
				err := k8sClient.Get(ctx, dwrNamespacedName, createdDWR)
				if err != nil {
					return false, err
				}
				return createdDWR.Status.Phase == controllerv1alpha1.RoutingFailed, nil
			}, timeout, interval).Should(BeTrue(), "DevWorkspaceRouting should be in failed phase")

			Expect(createdDWR.Status.Message).Should(Equal("DevWorkspaceRouting requires field routingClass to be set"),
				"DevWorkspaceRouting status message should indicate that the routingClass must be set")

			// Manual cleanup since we specified a DWR name that is different than what is specified in the AfterEach
			// No ingresses or services owned by the DWR-with-no-routing-class will be created, as it entered the failed phase early
			deleteDevWorkspaceRouting(dwrName)
		})

		It("Fails DevWorkspaceRouting when routing class removed", func() {
			By("Removing DevWorkspaceRouting's routing class")
			Eventually(func() error {
				createdDWR := getReadyDevWorkspaceRouting(devWorkspaceRoutingName)
				createdDWR.Spec.RoutingClass = ""
				return k8sClient.Update(ctx, createdDWR)
			}, timeout, interval).Should(Succeed(), "DevWorkspaceRouting routing class should be updated on cluster")

			By("Checking that the DevWorkspaceRouting's has the failed status")
			dwrNamespacedName := namespacedName(devWorkspaceRoutingName, testNamespace)
			updatedDWR := &controllerv1alpha1.DevWorkspaceRouting{}
			Eventually(func() (bool, error) {
				err := k8sClient.Get(ctx, dwrNamespacedName, updatedDWR)
				if err != nil {
					return false, err
				}
				return updatedDWR.Status.Phase == controllerv1alpha1.RoutingFailed, nil
			}, timeout, interval).Should(BeTrue(), "DevWorkspaceRouting should be in failed phase")

			Expect(updatedDWR.Status.Message).Should(Equal("DevWorkspaceRouting requires field routingClass to be set"),
				"DevWorkspaceRouting status message should indicate that the routingClass must be set")

		})

		It("Fails DevWorkspaceRouting with cluster-tls routing class on Kubernetes", func() {
			By("Setting cluster-tls DevWorkspaceRouting's routing class")
			Eventually(func() error {
				createdDWR := getReadyDevWorkspaceRouting(devWorkspaceRoutingName)
				createdDWR.Spec.RoutingClass = "cluster-tls"
				return k8sClient.Update(ctx, createdDWR)
			}, timeout, interval).Should(Succeed(), "DevWorkspaceRouting routing class should be updated on cluster")

			By("Checking that the DevWorkspaceRouting's has the failed status")
			dwrNamespacedName := namespacedName(devWorkspaceRoutingName, testNamespace)
			updatedDWR := &controllerv1alpha1.DevWorkspaceRouting{}
			Eventually(func() (bool, error) {
				err := k8sClient.Get(ctx, dwrNamespacedName, updatedDWR)
				if err != nil {
					return false, err
				}
				return updatedDWR.Status.Phase == controllerv1alpha1.RoutingFailed, nil
			}, timeout, interval).Should(BeTrue(), "DevWorkspaceRouting should be in failed phase")
		})

		It("Fails DevWorkspaceRouting when cluster host suffix missing on Kubernetes", func() {
			By("Removing cluster host suffix from DevWorkspace Operator Configuration")
			dwoc := testControllerCfg.DeepCopy()
			dwoc.Routing = &controllerv1alpha1.RoutingConfig{
				ClusterHostSuffix: "",
			}
			config.SetGlobalConfigForTesting(dwoc)

			By("Triggering a reconcile")
			Eventually(func() error {
				createdDWR := getReadyDevWorkspaceRouting(devWorkspaceRoutingName)
				createdDWR.Annotations = make(map[string]string)
				createdDWR.Annotations["test"] = "test"
				return k8sClient.Update(ctx, createdDWR)
			}, timeout, interval).Should(Succeed(), "DevWorkspaceRouting annotations should be updated on cluster")

			By("Checking that the DevWorkspaceRouting's has the failed status")
			dwrNamespacedName := namespacedName(devWorkspaceRoutingName, testNamespace)
			updatedDWR := &controllerv1alpha1.DevWorkspaceRouting{}
			Eventually(func() (controllerv1alpha1.DevWorkspaceRoutingPhase, error) {
				err := k8sClient.Get(ctx, dwrNamespacedName, updatedDWR)
				if err != nil {
					return "", err
				}
				return updatedDWR.Status.Phase, nil
			}, timeout, interval).Should(Equal(controllerv1alpha1.RoutingFailed), "DevWorkspaceRouting should be in failed phase")
		})

		It("Fails DevWorkspaceRouting with gateway-api routing class when Gateway API not installed", func() {
			By("Setting Gateway API as not installed")
			infrastructure.SetGatewayAPIInstalledForTesting(false)
			defer infrastructure.SetGatewayAPIInstalledForTesting(true)

			By("Updating DevWorkspaceRouting to use gateway-api routing class")
			Eventually(func() error {
				createdDWR := getReadyDevWorkspaceRouting(devWorkspaceRoutingName)
				createdDWR.Spec.RoutingClass = controllerv1alpha1.DevWorkspaceRoutingGatewayAPI
				return k8sClient.Update(ctx, createdDWR)
			}, timeout, interval).Should(Succeed(), "DevWorkspaceRouting routing class should be updated on cluster")

			By("Checking that the DevWorkspaceRouting has the failed status")
			dwrNamespacedName := namespacedName(devWorkspaceRoutingName, testNamespace)
			updatedDWR := &controllerv1alpha1.DevWorkspaceRouting{}
			Eventually(func() (bool, error) {
				err := k8sClient.Get(ctx, dwrNamespacedName, updatedDWR)
				if err != nil {
					return false, err
				}
				return updatedDWR.Status.Phase == controllerv1alpha1.RoutingFailed, nil
			}, timeout, interval).Should(BeTrue(), "DevWorkspaceRouting should be in failed phase")
			Expect(updatedDWR.Status.Message).Should(ContainSubstring("requires Gateway API CRDs to be installed"),
				"failure message should identify the missing Gateway API CRDs as the cause")
		})

		It("Fails DevWorkspaceRouting with gateway-api routing class when gatewayRef not configured", func() {
			By("Configuring operator without gatewayRef")
			dwoc := testControllerCfg.DeepCopy()
			dwoc.Routing = &controllerv1alpha1.RoutingConfig{
				ClusterHostSuffix:   "test-environment-cluster-suffix",
				DefaultRoutingClass: string(controllerv1alpha1.DevWorkspaceRoutingGatewayAPI),
			}
			config.SetGlobalConfigForTesting(dwoc)

			By("Updating DevWorkspaceRouting to use gateway-api routing class")
			Eventually(func() error {
				createdDWR := getReadyDevWorkspaceRouting(devWorkspaceRoutingName)
				createdDWR.Spec.RoutingClass = controllerv1alpha1.DevWorkspaceRoutingGatewayAPI
				return k8sClient.Update(ctx, createdDWR)
			}, timeout, interval).Should(Succeed(), "DevWorkspaceRouting routing class should be updated on cluster")

			By("Checking that the DevWorkspaceRouting has the failed status")
			dwrNamespacedName := namespacedName(devWorkspaceRoutingName, testNamespace)
			updatedDWR := &controllerv1alpha1.DevWorkspaceRouting{}
			Eventually(func() (bool, error) {
				err := k8sClient.Get(ctx, dwrNamespacedName, updatedDWR)
				if err != nil {
					return false, err
				}
				return updatedDWR.Status.Phase == controllerv1alpha1.RoutingFailed, nil
			}, timeout, interval).Should(BeTrue(), "DevWorkspaceRouting should be in failed phase")
			Expect(updatedDWR.Status.Message).Should(ContainSubstring("gatewayRef to be set"),
				"failure message should identify the missing gatewayRef as the cause")
		})
	})
})
