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

package controllers_test

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	openshellv1 "github.com/NVIDIA/OpenShell/sdk/go/openshell/v1"
	dw "github.com/devfile/api/v2/pkg/apis/workspaces/v1alpha2"
	"github.com/devfile/api/v2/pkg/attributes"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	k8sErrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/pointer"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	controllerv1alpha1 "github.com/devfile/devworkspace-operator/apis/controller/v1alpha1"
	workspacecontroller "github.com/devfile/devworkspace-operator/controllers/workspace"
	"github.com/devfile/devworkspace-operator/controllers/workspace/internal/testutil"
	"github.com/devfile/devworkspace-operator/pkg/common"
	"github.com/devfile/devworkspace-operator/pkg/conditions"
	"github.com/devfile/devworkspace-operator/pkg/config"
	"github.com/devfile/devworkspace-operator/pkg/constants"
	"github.com/devfile/devworkspace-operator/pkg/httpfactory"
	"github.com/devfile/devworkspace-operator/pkg/openshell"
)

const (
	openShellTestGatewayAddress = "gateway.openshell.svc:8080"
	openShellTestMainURL        = "https://web.sandbox.example.test/"
)

// setOpenShellTestConfig sets the global operator configuration for a test.
func setOpenShellTestConfig(gatewayConfigured bool) {
	cfg := &controllerv1alpha1.OperatorConfiguration{
		Workspace: &controllerv1alpha1.WorkspaceConfig{},
		Routing: &controllerv1alpha1.RoutingConfig{
			ClusterHostSuffix: "test-environment-cluster-suffix",
		},
	}
	if gatewayConfigured {
		cfg.OpenShell = &controllerv1alpha1.OpenShellConfig{
			GatewayAddress: openShellTestGatewayAddress,
			OIDC: &controllerv1alpha1.OpenShellOIDCConfig{
				Issuer:           "https://issuer.example.test",
				ClientID:         "devworkspace-operator",
				ClientSecretName: "openshell-client",
			},
		}
	}
	config.SetGlobalConfigForTesting(cfg)
}

func currentDevWorkspace() (*dw.DevWorkspace, error) {
	devworkspace := &dw.DevWorkspace{}
	err := k8sClient.Get(ctx, namespacedName(devWorkspaceName, testNamespace), devworkspace)
	return devworkspace, err
}

// currentDevWorkspaceMessage returns the status message of the DevWorkspace.
func currentDevWorkspaceMessage() (string, error) {
	devworkspace, err := currentDevWorkspace()
	if err != nil {
		return "", err
	}
	return devworkspace.Status.Message, nil
}

// currentDevWorkspaceWarnings returns the messages of all warning conditions of
// the DevWorkspace, one per line.
func currentDevWorkspaceWarnings() (string, error) {
	devworkspace, err := currentDevWorkspace()
	if err != nil {
		return "", err
	}
	var warnings []string
	for _, condition := range devworkspace.Status.Conditions {
		if condition.Type == conditions.DevWorkspaceWarning {
			warnings = append(warnings, condition.Message)
		}
	}
	return strings.Join(warnings, "\n"), nil
}

// setOpenShellTestProgressTimeout changes the progress timeout in the global
// configuration.
func setOpenShellTestProgressTimeout(progressTimeout string) {
	cfg := config.GetGlobalConfig().DeepCopy()
	cfg.Workspace.ProgressTimeout = progressTimeout
	config.SetGlobalConfigForTesting(cfg)
}

// removeOpenShellNameAnnotations removes the annotations that record the names
// of the sandbox, and applies mutate in the same update when it is not nil.
func removeOpenShellNameAnnotations(mutate func(*dw.DevWorkspace)) {
	Eventually(func() error {
		devworkspace, err := currentDevWorkspace()
		if err != nil {
			return err
		}
		delete(devworkspace.Annotations, constants.OpenShellSandboxAnnotation)
		delete(devworkspace.Annotations, constants.OpenShellWorkspaceAnnotation)
		if mutate != nil {
			mutate(devworkspace)
		}
		return k8sClient.Update(ctx, devworkspace)
	}, timeout, interval).Should(Succeed())
}

// touchDevWorkspace changes an annotation on the DevWorkspace so that it is
// reconciled now instead of when its requeue interval ends.
func touchDevWorkspace() {
	Eventually(func() error {
		devworkspace, err := currentDevWorkspace()
		if err != nil {
			return err
		}
		if devworkspace.Annotations == nil {
			devworkspace.Annotations = map[string]string{}
		}
		devworkspace.Annotations["test.devfile.io/touched-at"] = strconv.FormatInt(time.Now().UnixNano(), 10)
		return k8sClient.Update(ctx, devworkspace)
	}, timeout, interval).Should(Succeed(), "Touch DevWorkspace to trigger a reconcile")
}

// ageDevWorkspaceConditions moves the transition time of every condition of the
// DevWorkspace back, as if the conditions had been set that much earlier.
func ageDevWorkspaceConditions(age time.Duration) {
	Eventually(func() error {
		devworkspace, err := currentDevWorkspace()
		if err != nil {
			return err
		}
		for i := range devworkspace.Status.Conditions {
			condition := &devworkspace.Status.Conditions[i]
			condition.LastTransitionTime = metav1.NewTime(condition.LastTransitionTime.Add(-age))
		}
		return k8sClient.Status().Update(ctx, devworkspace)
	}, timeout, interval).Should(Succeed(), "Move the condition times of the DevWorkspace back")
}

func setDevWorkspaceStarted(started bool) {
	Eventually(func() error {
		devworkspace, err := currentDevWorkspace()
		if err != nil {
			return err
		}
		devworkspace.Spec.Started = started
		return k8sClient.Update(ctx, devworkspace)
	}, timeout, interval).Should(Succeed(), "Update DevWorkspace to have .spec.started = %t", started)
}

func expectDevWorkspacePhase(phase dw.DevWorkspacePhase) *dw.DevWorkspace {
	var devworkspace *dw.DevWorkspace
	Eventually(func() (dw.DevWorkspacePhase, error) {
		var err error
		devworkspace, err = currentDevWorkspace()
		if err != nil {
			return "", err
		}
		GinkgoWriter.Printf("Waiting for DevWorkspace to enter %s phase -- Phase: %s, Message %s\n", phase, devworkspace.Status.Phase, devworkspace.Status.Message)
		return devworkspace.Status.Phase, nil
	}, timeout, interval).Should(Equal(phase), "DevWorkspace did not enter the %s phase before timeout", phase)
	return devworkspace
}

// expectSandbox waits for the DevWorkspace's sandbox to exist on the gateway.
func expectSandbox(workspaceID string) *openshellv1.Sandbox {
	var sandbox *openshellv1.Sandbox
	Eventually(func() error {
		var err error
		sandbox, err = openShellGateway.fake().Sandboxes().Get(ctx, testNamespace, openshell.SandboxName(workspaceID))
		return err
	}, timeout, interval).Should(Succeed(), "A sandbox named after the DevWorkspace ID should exist in the OpenShell workspace named after the namespace")
	return sandbox
}

// setSandboxPhase makes the gateway report the sandbox in the given phase.
func setSandboxPhase(workspaceID string, phase openshellv1.SandboxPhase, mutate func(sandbox *openshellv1.Sandbox)) {
	sandbox, err := openShellGateway.fake().Sandboxes().Get(ctx, testNamespace, openshell.SandboxName(workspaceID))
	Expect(err).NotTo(HaveOccurred())
	sandbox.Status.Phase = phase
	if mutate != nil {
		mutate(sandbox)
	}
	// AddSandbox replaces the stored sandbox.
	openShellGateway.fake().AddSandbox(testNamespace, sandbox)
}

func sandboxPhase(workspaceID string) (openshellv1.SandboxPhase, error) {
	sandbox, err := openShellGateway.fake().Sandboxes().Get(ctx, testNamespace, openshell.SandboxName(workspaceID))
	if err != nil {
		return "", err
	}
	return sandbox.Status.Phase, nil
}

// createRunningOpenShellDevWorkspace creates the DevWorkspace, makes the
// gateway report its sandbox as ready, and waits for it to be running.
func createRunningOpenShellDevWorkspace() *dw.DevWorkspace {
	createDevWorkspace(devWorkspaceName, "openshell-devworkspace.yaml")
	workspaceID := getExistingDevWorkspace(devWorkspaceName).Status.DevWorkspaceId
	expectSandbox(workspaceID)
	setSandboxPhase(workspaceID, openshellv1.SandboxReady, nil)
	touchDevWorkspace()
	return expectDevWorkspacePhase(dw.DevWorkspaceStatusRunning)
}

func workspaceObjectCounts() map[string]int {
	counts := map[string]int{}
	inNamespace := client.InNamespace(testNamespace)

	deployments := &appsv1.DeploymentList{}
	Expect(k8sClient.List(ctx, deployments, inNamespace)).To(Succeed())
	counts["Deployment"] = len(deployments.Items)

	services := &corev1.ServiceList{}
	Expect(k8sClient.List(ctx, services, inNamespace)).To(Succeed())
	counts["Service"] = len(services.Items)

	pvcs := &corev1.PersistentVolumeClaimList{}
	Expect(k8sClient.List(ctx, pvcs, inNamespace)).To(Succeed())
	counts["PersistentVolumeClaim"] = len(pvcs.Items)

	routings := &controllerv1alpha1.DevWorkspaceRoutingList{}
	Expect(k8sClient.List(ctx, routings, inNamespace)).To(Succeed())
	counts["DevWorkspaceRouting"] = len(routings.Items)

	serviceAccounts := &corev1.ServiceAccountList{}
	Expect(k8sClient.List(ctx, serviceAccounts, inNamespace)).To(Succeed())
	counts["ServiceAccount"] = len(serviceAccounts.Items)

	return counts
}

var _ = Describe("DevWorkspace Controller with the openshell workload kind", func() {
	BeforeEach(func() {
		openShellGateway.reset()
		setOpenShellTestConfig(true)
	})

	AfterEach(func() {
		// Let the DevWorkspace go even when the test left the gateway failing.
		openShellGateway.setError(nil)
		openShellGateway.setOnCall(nil)
		deleteDevWorkspace(devWorkspaceName)
		config.SetGlobalConfigForTesting(testControllerCfg)
	})

	Context("Starting", func() {
		It("Creates a sandbox and no Kubernetes workload, and reports it as running", func() {
			openShellGateway.setServiceURLs(map[string]string{
				"web":     openShellTestMainURL,
				"metrics": "https://metrics.sandbox.example.test/",
			})

			By("Recording what is on the DevWorkspace when the gateway is called")
			var hookMutex sync.Mutex
			var callsBeforeNamesRecorded []string
			openShellGateway.setOnCall(func(name string) {
				devworkspace := &dw.DevWorkspace{}
				err := k8sClient.Get(ctx, namespacedName(devWorkspaceName, testNamespace), devworkspace)
				recorded := err == nil &&
					controllerutil.ContainsFinalizer(devworkspace, constants.OpenShellCleanupFinalizer) &&
					devworkspace.Annotations[constants.OpenShellWorkspaceAnnotation] != "" &&
					devworkspace.Annotations[constants.OpenShellSandboxAnnotation] != ""
				if !recorded {
					hookMutex.Lock()
					defer hookMutex.Unlock()
					callsBeforeNamesRecorded = append(callsBeforeNamesRecorded, name)
				}
			})

			countsBefore := workspaceObjectCounts()
			createDevWorkspace(devWorkspaceName, "openshell-devworkspace.yaml")
			workspaceID := getExistingDevWorkspace(devWorkspaceName).Status.DevWorkspaceId

			By("Checking the finalizer and the names are recorded on the DevWorkspace")
			Eventually(func() (bool, error) {
				devworkspace, err := currentDevWorkspace()
				if err != nil {
					return false, err
				}
				return controllerutil.ContainsFinalizer(devworkspace, constants.OpenShellCleanupFinalizer) &&
					devworkspace.Annotations[constants.OpenShellWorkspaceAnnotation] == testNamespace &&
					devworkspace.Annotations[constants.OpenShellSandboxAnnotation] == openshell.SandboxName(workspaceID), nil
			}, timeout, interval).Should(BeTrue(), "DevWorkspace should have the OpenShell finalizer and both annotations")

			By("Checking the OpenShell workspace and the sandbox are created")
			sandbox := expectSandbox(workspaceID)
			_, err := openShellGateway.fake().Workspaces().Get(ctx, testNamespace)
			Expect(err).NotTo(HaveOccurred(), "An OpenShell workspace named after the namespace should exist")
			Expect(sandbox.Labels).To(HaveKeyWithValue(constants.DevWorkspaceIDLabel, workspaceID))
			Expect(sandbox.Name).To(Equal(strings.TrimPrefix(workspaceID, "workspace")), "The sandbox name should be the DevWorkspace ID without its prefix")
			Expect(len(sandbox.Name)).To(BeNumerically("<=", openshell.MaxSandboxNameLength))
			Expect(sandbox.Labels).To(HaveKeyWithValue(constants.DevWorkspaceNameLabel, devWorkspaceName))
			Expect(sandbox.Labels).To(HaveKeyWithValue(constants.DevWorkspaceCreatorLabel, "test-creator-uid"), "The sandbox should have the creator label of the DevWorkspace")
			Expect(sandbox.Labels).To(HaveKeyWithValue("controller.devfile.io/devworkspace_namespace", testNamespace))
			Expect(sandbox.Spec.Template).NotTo(BeNil())
			Expect(sandbox.Spec.Template.Image).To(Equal("quay.io/example/agent:latest"))
			Expect(sandbox.Spec.Command).To(HaveLen(6), "The command should be wrapped to clone projects")
			Expect(sandbox.Spec.Command[:2]).To(Equal([]string{"sh", "-c"}))
			Expect(sandbox.Spec.Command[2]).To(ContainSubstring(
				"clone_project '/sandbox/web-nodejs-sample' 'https://github.com/che-samples/web-nodejs-sample.git' 'origin' ''"))
			Expect(sandbox.Spec.Command[3:]).To(Equal([]string{"--", "sleep", "infinity"}))
			Expect(sandbox.Spec.Environment).To(HaveKeyWithValue("PROJECTS_ROOT", "/sandbox"))
			Expect(sandbox.Spec.Environment).To(HaveKeyWithValue("PROJECT_SOURCE", "/sandbox/web-nodejs-sample"))

			By("Checking the DevWorkspace is starting while the sandbox is provisioning")
			var devworkspace *dw.DevWorkspace
			Eventually(func() (string, error) {
				var err error
				devworkspace, err = currentDevWorkspace()
				if err != nil {
					return "", err
				}
				condition := conditions.GetConditionByType(devworkspace.Status.Conditions, conditions.SandboxReady)
				if condition == nil {
					return "", nil
				}
				return fmt.Sprintf("%s/%s", condition.Status, condition.Message), nil
			}, timeout, interval).Should(Equal("False/Waiting for the OpenShell sandbox: Provisioning"))
			Expect(devworkspace.Status.Phase).To(Equal(dw.DevWorkspaceStatusStarting))

			By("Making the gateway report the sandbox as ready")
			setSandboxPhase(workspaceID, openshellv1.SandboxReady, nil)
			touchDevWorkspace()
			devworkspace = expectDevWorkspacePhase(dw.DevWorkspaceStatusRunning)
			Expect(devworkspace.Status.MainUrl).To(Equal(openShellTestMainURL), "The main URL should be the URL of the endpoint with the main type")
			Expect(devworkspace.Status.Message).To(Equal(openShellTestMainURL + " (1 warnings)"))
			sandboxReady := conditions.GetConditionByType(devworkspace.Status.Conditions, conditions.SandboxReady)
			Expect(sandboxReady).NotTo(BeNil())
			Expect(sandboxReady.Status).To(Equal(corev1.ConditionTrue))
			Expect(openShellGateway.callCount("Services.Get")).To(BeNumerically(">", 0), "The main URL of an existing sandbox should be read from its service")

			By("Checking the project that cannot be cloned is reported as a warning")
			var warnings []string
			for _, condition := range devworkspace.Status.Conditions {
				if condition.Type == conditions.DevWorkspaceWarning {
					warnings = append(warnings, condition.Message)
				}
			}
			Expect(warnings).To(ConsistOf(
				`Not cloned into the OpenShell sandbox: project "archive": zip projects are not supported by the openshell workload kind`))

			By("Checking exactly one sandbox was created")
			Expect(openShellGateway.callCount("Sandboxes.Create")).To(Equal(1))
			sandboxes, err := openShellGateway.fake().Sandboxes().ListAll(ctx, testNamespace)
			Expect(err).NotTo(HaveOccurred())
			Expect(sandboxes).To(HaveLen(1))

			By("Checking no Kubernetes workload was created for the DevWorkspace")
			Expect(workspaceObjectCounts()).To(Equal(countsBefore))
			deployment := &appsv1.Deployment{}
			err = k8sClient.Get(ctx, namespacedName(common.DeploymentName(workspaceID), testNamespace), deployment)
			Expect(k8sErrors.IsNotFound(err)).To(BeTrue(), "No Deployment should exist for the DevWorkspace")
			routing := &controllerv1alpha1.DevWorkspaceRouting{}
			err = k8sClient.Get(ctx, namespacedName(common.DevWorkspaceRoutingName(workspaceID), testNamespace), routing)
			Expect(k8sErrors.IsNotFound(err)).To(BeTrue(), "No DevWorkspaceRouting should exist for the DevWorkspace")

			By("Checking the gateway was never called before the names were recorded")
			hookMutex.Lock()
			defer hookMutex.Unlock()
			Expect(callsBeforeNamesRecorded).To(BeEmpty())
		})

		It("Fails when no gateway is configured", func() {
			setOpenShellTestConfig(false)
			createDevWorkspace(devWorkspaceName, "openshell-devworkspace.yaml")

			devworkspace := expectDevWorkspacePhase(dw.DevWorkspaceStatusFailed)
			Expect(devworkspace.Status.Message).To(Equal("No OpenShell gateway is configured in the global DevWorkspaceOperatorConfig"))
			Expect(openShellGateway.callCount("")).To(BeZero(), "The gateway should never be called")
		})

		It("Fails when the flattened devfile has two containers", func() {
			createDevWorkspace(devWorkspaceName, "openshell-devworkspace-two-containers.yaml")

			devworkspace := expectDevWorkspacePhase(dw.DevWorkspaceStatusFailed)
			Expect(devworkspace.Status.Message).To(ContainSubstring("Devfile is not supported by the openshell workload kind: it has 2 container components"))
			Expect(openShellGateway.callCount("")).To(BeZero(), "The gateway should never be called")
		})

		It("Fails when the sandbox is in the Error phase", func() {
			createDevWorkspace(devWorkspaceName, "openshell-devworkspace.yaml")
			workspaceID := getExistingDevWorkspace(devWorkspaceName).Status.DevWorkspaceId
			expectSandbox(workspaceID)

			setSandboxPhase(workspaceID, openshellv1.SandboxError, func(sandbox *openshellv1.Sandbox) {
				sandbox.Status.Conditions = []openshellv1.SandboxCondition{
					{Type: "Ready", Status: "False", Reason: "ImagePullFailed", Message: "image quay.io/example/agent:latest not found"},
				}
			})
			touchDevWorkspace()

			devworkspace := expectDevWorkspacePhase(dw.DevWorkspaceStatusFailed)
			Expect(devworkspace.Status.Message).To(ContainSubstring("OpenShell sandbox failed: ImagePullFailed: image quay.io/example/agent:latest not found"))
			failedStart := conditions.GetConditionByType(devworkspace.Status.Conditions, dw.DevWorkspaceFailedStart)
			Expect(failedStart).NotTo(BeNil())
			Expect(failedStart.Reason).To(Equal("BadRequest"), "A reason that is not about the infrastructure is a bad request")
			Expect(devworkspace.Spec.Started).To(BeFalse(), "A failed DevWorkspace should be stopped")
			Expect(sandboxPhase(workspaceID)).To(Equal(openshellv1.SandboxStopped), "The failed sandbox should be stopped, not deleted")
		})

		It("Leaves a failed sandbox in place for the progress timeout when the debug-start annotation is set", func() {
			setOpenShellTestProgressTimeout("30s")
			devworkspace := createRunningOpenShellDevWorkspace()
			workspaceID := devworkspace.Status.DevWorkspaceId
			Eventually(func() error {
				devworkspace, err := currentDevWorkspace()
				if err != nil {
					return err
				}
				if devworkspace.Annotations == nil {
					devworkspace.Annotations = map[string]string{}
				}
				devworkspace.Annotations[constants.DevWorkspaceDebugStartAnnotation] = "true"
				return k8sClient.Update(ctx, devworkspace)
			}, timeout, interval).Should(Succeed())

			By("Failing the sandbox")
			setSandboxPhase(workspaceID, openshellv1.SandboxError, nil)
			touchDevWorkspace()
			expectDevWorkspacePhase("Failing")

			By("Checking the sandbox is not stopped by later reconciles")
			for i := 0; i < 2; i++ {
				touchDevWorkspace()
				Consistently(func() (bool, error) {
					devworkspace, err := currentDevWorkspace()
					if err != nil {
						return false, err
					}
					return devworkspace.Spec.Started, nil
				}, "1s", interval).Should(BeTrue())
			}
			Expect(openShellGateway.callCount("Sandboxes.Stop")).To(BeZero())

			By("Letting the progress timeout pass since the failure")
			ageDevWorkspaceConditions(time.Hour)
			touchDevWorkspace()
			devworkspace = expectDevWorkspacePhase(dw.DevWorkspaceStatusFailed)
			Expect(devworkspace.Spec.Started).To(BeFalse(), "A failed DevWorkspace should be stopped")
			Expect(sandboxPhase(workspaceID)).To(Equal(openshellv1.SandboxStopped))
		})

		It("Fails with the infrastructure reason when the sandbox failed because of the cluster", func() {
			createDevWorkspace(devWorkspaceName, "openshell-devworkspace.yaml")
			workspaceID := getExistingDevWorkspace(devWorkspaceName).Status.DevWorkspaceId
			expectSandbox(workspaceID)

			setSandboxPhase(workspaceID, openshellv1.SandboxError, func(sandbox *openshellv1.Sandbox) {
				sandbox.Status.Conditions = []openshellv1.SandboxCondition{
					{Type: "Ready", Status: "False", Reason: "Unschedulable", Message: "0/3 nodes are available"},
				}
			})
			touchDevWorkspace()

			devworkspace := expectDevWorkspacePhase(dw.DevWorkspaceStatusFailed)
			Expect(devworkspace.Status.Message).To(ContainSubstring("OpenShell sandbox failed: Unschedulable: 0/3 nodes are available"))
			failedStart := conditions.GetConditionByType(devworkspace.Status.Conditions, dw.DevWorkspaceFailedStart)
			Expect(failedStart).NotTo(BeNil())
			Expect(failedStart.Reason).To(Equal("InfrastructureFailure"))
		})

		It("Fails when the sandbox process has exited", func() {
			createDevWorkspace(devWorkspaceName, "openshell-devworkspace.yaml")
			workspaceID := getExistingDevWorkspace(devWorkspaceName).Status.DevWorkspaceId
			expectSandbox(workspaceID)

			setSandboxPhase(workspaceID, openshellv1.SandboxCompleted, func(sandbox *openshellv1.Sandbox) {
				sandbox.Status.ExitCode = pointer.Int32(3)
			})
			touchDevWorkspace()

			devworkspace := expectDevWorkspacePhase(dw.DevWorkspaceStatusFailed)
			Expect(devworkspace.Status.Message).To(Equal("Sandbox process exited with exit code 3"))
		})

		It("Fails a DevWorkspace whose sandbox is not ready within the progress timeout", func() {
			createDevWorkspace(devWorkspaceName, "openshell-devworkspace.yaml")
			devworkspace := expectDevWorkspacePhase(dw.DevWorkspaceStatusStarting)
			workspaceID := devworkspace.Status.DevWorkspaceId
			Expect(workspaceID).NotTo(BeEmpty())
			expectSandbox(workspaceID)

			By("Changing the message of the SandboxReady condition, which must not begin the timeout again")
			openShellGateway.setError(&openshellv1.StatusError{Code: openshellv1.ErrorUnavailable, Message: "connection refused"})
			touchDevWorkspace()
			Eventually(currentDevWorkspaceMessage, timeout, interval).Should(ContainSubstring("Unavailable: connection refused"))
			openShellGateway.setError(nil)
			touchDevWorkspace()
			Eventually(currentDevWorkspaceMessage, timeout, interval).Should(ContainSubstring("Waiting for the OpenShell sandbox: Provisioning"))

			By("Shortening the progress timeout while the sandbox is still provisioning")
			setOpenShellTestProgressTimeout("1s")
			touchDevWorkspace()

			By("Checking the DevWorkspace fails and is stopped")
			devworkspace = expectDevWorkspacePhase(dw.DevWorkspaceStatusFailed)
			Expect(devworkspace.Status.Message).To(ContainSubstring("OpenShell sandbox was not ready after 1s"))
			Expect(devworkspace.Status.Message).To(ContainSubstring("check that the image exists and can be pulled"))
			Expect(devworkspace.Spec.Started).To(BeFalse(), "A failed DevWorkspace should be stopped")
		})

		It("Does not fail a DevWorkspace whose sandbox is found ready after the progress timeout", func() {
			setOpenShellTestProgressTimeout("30s")
			createDevWorkspace(devWorkspaceName, "openshell-devworkspace.yaml")
			devworkspace := expectDevWorkspacePhase(dw.DevWorkspaceStatusStarting)
			workspaceID := devworkspace.Status.DevWorkspaceId
			expectSandbox(workspaceID)

			By("Making the sandbox ready once the DevWorkspace has been starting for longer than the timeout")
			setSandboxPhase(workspaceID, openshellv1.SandboxReady, nil)
			ageDevWorkspaceConditions(time.Hour)
			touchDevWorkspace()

			devworkspace = expectDevWorkspacePhase(dw.DevWorkspaceStatusRunning)
			Expect(devworkspace.Spec.Started).To(BeTrue(), "The DevWorkspace should not be stopped")
			Expect(conditions.GetConditionByType(devworkspace.Status.Conditions, dw.DevWorkspaceFailedStart)).To(BeNil())
		})

		It("Gives the sandbox the configured default resources and limits it to the configured caps", func() {
			cfg := config.GetGlobalConfig().DeepCopy()
			cfg.Workspace.DefaultContainerResources = &corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m")},
			}
			cfg.Workspace.ContainerResourceCaps = &corev1.ResourceRequirements{
				Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("256Mi")},
			}
			config.SetGlobalConfigForTesting(cfg)

			createDevWorkspace(devWorkspaceName, "openshell-devworkspace.yaml")
			workspaceID := getExistingDevWorkspace(devWorkspaceName).Status.DevWorkspaceId
			resources := expectSandbox(workspaceID).Spec.Template.Resources
			Expect(resources["limits"]).To(HaveKeyWithValue("memory", "256Mi"), "The devfile asks for 512Mi, which is more than the cap")
			Expect(resources["requests"]).To(HaveKeyWithValue("cpu", "100m"), "The devfile sets no CPU request, so the default applies")
		})

		It("Creates the sandbox from the configured default template when the DevWorkspace has no components", func() {
			cfg := config.GetGlobalConfig().DeepCopy()
			cfg.Workspace.DefaultTemplate = &dw.DevWorkspaceTemplateSpecContent{
				Components: []dw.Component{{
					Name: "default-tools",
					ComponentUnion: dw.ComponentUnion{Container: &dw.ContainerComponent{
						Container: dw.Container{Image: "quay.io/example/default-tools:latest"},
					}},
				}},
			}
			config.SetGlobalConfigForTesting(cfg)

			createDevWorkspace(devWorkspaceName, "openshell-devworkspace-no-components.yaml")
			workspaceID := getExistingDevWorkspace(devWorkspaceName).Status.DevWorkspaceId
			Expect(expectSandbox(workspaceID).Spec.Template.Image).To(Equal("quay.io/example/default-tools:latest"))

			devworkspace, err := currentDevWorkspace()
			Expect(err).NotTo(HaveOccurred())
			Expect(devworkspace.Spec.Template.Components).To(BeEmpty(), "The DevWorkspace itself should not be changed")
		})

		It("Reports a ready sandbox as running, with a warning, when the gateway refuses to tell the URL of its endpoint", func() {
			openShellGateway.setCallError("Services.Get", &openshellv1.StatusError{Code: openshellv1.ErrorPermissionDenied, Message: "services are not allowed"})
			createDevWorkspace(devWorkspaceName, "openshell-devworkspace.yaml")
			workspaceID := getExistingDevWorkspace(devWorkspaceName).Status.DevWorkspaceId
			expectSandbox(workspaceID)
			setSandboxPhase(workspaceID, openshellv1.SandboxReady, nil)
			touchDevWorkspace()

			devworkspace := expectDevWorkspacePhase(dw.DevWorkspaceStatusRunning)
			Expect(devworkspace.Spec.Started).To(BeTrue(), "The DevWorkspace should not be stopped")
			Eventually(currentDevWorkspaceWarnings, timeout, interval).Should(And(
				ContainSubstring("Failed to get the URL of endpoint web"),
				ContainSubstring("PermissionDenied: services are not allowed")))

			By("Letting the gateway tell the URL")
			openShellGateway.setCallError("Services.Get", nil)
			openShellGateway.setServiceURLs(map[string]string{"web": openShellTestMainURL})
			touchDevWorkspace()
			Eventually(func() (string, error) {
				devworkspace, err := currentDevWorkspace()
				if err != nil {
					return "", err
				}
				return devworkspace.Status.MainUrl, nil
			}, timeout, interval).Should(Equal(openShellTestMainURL))
		})

		It("Reports a ready sandbox as running, with a warning, while the gateway cannot be asked for the URL of its endpoint", func() {
			setOpenShellTestProgressTimeout("30s")
			openShellGateway.setCallError("Services.Get", &openshellv1.StatusError{Code: openshellv1.ErrorUnavailable, Message: "services are restarting"})
			createDevWorkspace(devWorkspaceName, "openshell-devworkspace.yaml")
			workspaceID := getExistingDevWorkspace(devWorkspaceName).Status.DevWorkspaceId
			expectSandbox(workspaceID)
			setSandboxPhase(workspaceID, openshellv1.SandboxReady, nil)
			ageDevWorkspaceConditions(time.Hour)
			touchDevWorkspace()

			devworkspace := expectDevWorkspacePhase(dw.DevWorkspaceStatusRunning)
			Expect(devworkspace.Spec.Started).To(BeTrue(), "The DevWorkspace should not be stopped")
			Eventually(currentDevWorkspaceWarnings, timeout, interval).Should(And(
				ContainSubstring("Failed to get the URL of endpoint web"),
				ContainSubstring("services are restarting")))
		})

		It("Does not report a running DevWorkspace as ready while its stopped sandbox cannot be started", func() {
			devworkspace := createRunningOpenShellDevWorkspace()
			workspaceID := devworkspace.Status.DevWorkspaceId

			openShellGateway.setCallError("Sandboxes.Start", &openshellv1.StatusError{Code: openshellv1.ErrorUnavailable, Message: "compute driver is restarting"})
			setSandboxPhase(workspaceID, openshellv1.SandboxStopped, nil)
			touchDevWorkspace()

			Eventually(func() (string, error) {
				devworkspace, err := currentDevWorkspace()
				if err != nil {
					return "", err
				}
				ready := conditions.GetConditionByType(devworkspace.Status.Conditions, conditions.SandboxReady)
				if ready == nil {
					return "", nil
				}
				return string(ready.Status) + " " + ready.Message, nil
			}, timeout, interval).Should(And(
				HavePrefix("False OpenShell sandbox is stopped"),
				ContainSubstring("compute driver is restarting")))
			devworkspace, err := currentDevWorkspace()
			Expect(err).NotTo(HaveOccurred())
			Expect(devworkspace.Status.Phase).NotTo(Equal(dw.DevWorkspaceStatusRunning))
			Expect(currentDevWorkspaceWarnings()).NotTo(ContainSubstring("cannot be checked"))

			By("Letting the gateway start the sandbox")
			openShellGateway.setCallError("Sandboxes.Start", nil)
			touchDevWorkspace()
			Eventually(func() (openshellv1.SandboxPhase, error) { return sandboxPhase(workspaceID) }, timeout, interval).ShouldNot(Equal(openshellv1.SandboxStopped))
		})

		It("Keeps a running DevWorkspace running, with a warning, while its sandbox is in a phase that is not known", func() {
			setOpenShellTestProgressTimeout("30s")
			devworkspace := createRunningOpenShellDevWorkspace()
			workspaceID := devworkspace.Status.DevWorkspaceId

			setSandboxPhase(workspaceID, openshellv1.SandboxPhase("Hibernating"), nil)
			touchDevWorkspace()
			Eventually(currentDevWorkspaceWarnings, timeout, interval).Should(ContainSubstring(`OpenShell sandbox is in phase "Hibernating"`))

			By("Checking the DevWorkspace is not failed once the progress timeout has passed")
			ageDevWorkspaceConditions(time.Hour)
			touchDevWorkspace()
			Consistently(func() (dw.DevWorkspacePhase, error) {
				devworkspace, err := currentDevWorkspace()
				if err != nil {
					return "", err
				}
				return devworkspace.Status.Phase, nil
			}, "2s", interval).Should(Equal(dw.DevWorkspaceStatusRunning))
			devworkspace, err := currentDevWorkspace()
			Expect(err).NotTo(HaveOccurred())
			Expect(devworkspace.Spec.Started).To(BeTrue(), "The DevWorkspace should not be stopped")
		})

		It("Warns that restricted access is not enforced", func() {
			createRunningOpenShellDevWorkspace()
			Expect(currentDevWorkspaceWarnings()).NotTo(ContainSubstring("restricted-access"))

			Eventually(func() error {
				devworkspace, err := currentDevWorkspace()
				if err != nil {
					return err
				}
				if devworkspace.Annotations == nil {
					devworkspace.Annotations = map[string]string{}
				}
				devworkspace.Annotations[constants.DevWorkspaceRestrictedAccessAnnotation] = "true"
				return k8sClient.Update(ctx, devworkspace)
			}, timeout, interval).Should(Succeed())

			Eventually(currentDevWorkspaceWarnings, timeout, interval).Should(ContainSubstring(
				"Annotation controller.devfile.io/restricted-access is not enforced for the openshell workload kind"))
			expectDevWorkspacePhase(dw.DevWorkspaceStatusRunning)
		})

		It("Does not blame the image when the gateway could not be used until the progress timeout", func() {
			setOpenShellTestProgressTimeout("30s")
			openShellGateway.setError(&openshellv1.StatusError{Code: openshellv1.ErrorUnauthenticated, Message: "token expired"})
			createDevWorkspace(devWorkspaceName, "openshell-devworkspace.yaml")
			Eventually(currentDevWorkspaceMessage, timeout, interval).Should(ContainSubstring("token expired"))
			ageDevWorkspaceConditions(time.Minute)
			touchDevWorkspace()
			Eventually(currentDevWorkspaceMessage, timeout, interval).Should(ContainSubstring("OpenShell sandbox was not ready after 30s"))

			By("Checking the DevWorkspace is stopped once the gateway can be asked about the sandbox")
			openShellGateway.setError(nil)
			touchDevWorkspace()
			devworkspace := expectDevWorkspacePhase(dw.DevWorkspaceStatusFailed)
			Expect(devworkspace.Status.Message).To(ContainSubstring("OpenShell sandbox was not ready after 30s"))
			Expect(devworkspace.Status.Message).To(ContainSubstring("token expired"))
			Expect(devworkspace.Status.Message).NotTo(ContainSubstring("image"))
		})

		It("Keeps a running DevWorkspace running, with a warning, while the gateway cannot be reached", func() {
			devworkspace := createRunningOpenShellDevWorkspace()
			workspaceID := devworkspace.Status.DevWorkspaceId
			mainURL := devworkspace.Status.MainUrl

			By("Making the gateway unreachable for longer than the progress timeout")
			openShellGateway.setError(&openshellv1.StatusError{Code: openshellv1.ErrorUnavailable, Message: "connection refused"})
			touchDevWorkspace()
			Eventually(currentDevWorkspaceWarnings, timeout, interval).Should(ContainSubstring("The OpenShell sandbox cannot be checked"))
			ageDevWorkspaceConditions(time.Hour)

			By("Checking the DevWorkspace is neither failed nor stopped by later reconciles")
			for i := 0; i < 3; i++ {
				touchDevWorkspace()
				Consistently(func() (dw.DevWorkspacePhase, error) {
					devworkspace, err := currentDevWorkspace()
					if err != nil {
						return "", err
					}
					return devworkspace.Status.Phase, nil
				}, "1s", interval).Should(Equal(dw.DevWorkspaceStatusRunning))
			}
			devworkspace, err := currentDevWorkspace()
			Expect(err).NotTo(HaveOccurred())
			Expect(devworkspace.Spec.Started).To(BeTrue(), "The DevWorkspace should not be stopped")
			Expect(devworkspace.Status.MainUrl).To(Equal(mainURL))
			Expect(currentDevWorkspaceWarnings()).To(And(
				ContainSubstring("The OpenShell sandbox cannot be checked"),
				ContainSubstring("Unavailable: connection refused")))

			By("Making the gateway reachable again")
			openShellGateway.setError(nil)
			touchDevWorkspace()
			Eventually(currentDevWorkspaceWarnings, timeout, interval).ShouldNot(ContainSubstring("cannot be checked"), "The warning should go away")
			expectDevWorkspacePhase(dw.DevWorkspaceStatusRunning)
			Expect(sandboxPhase(workspaceID)).To(Equal(openshellv1.SandboxReady))
			Expect(openShellGateway.callCount("Sandboxes.Stop")).To(BeZero(), "The sandbox should never be stopped")
		})

		It("Keeps a running DevWorkspace running, with a warning, while the gateway refuses to tell about the sandbox", func() {
			devworkspace := createRunningOpenShellDevWorkspace()
			workspaceID := devworkspace.Status.DevWorkspaceId

			By("Making the gateway refuse every call")
			openShellGateway.setError(&openshellv1.StatusError{Code: openshellv1.ErrorPermissionDenied, Message: "role mapping removed"})
			touchDevWorkspace()
			Eventually(currentDevWorkspaceWarnings, timeout, interval).Should(And(
				ContainSubstring("The OpenShell sandbox cannot be checked"),
				ContainSubstring("PermissionDenied: role mapping removed")))

			By("Checking the DevWorkspace is neither failed nor stopped by later reconciles")
			for i := 0; i < 3; i++ {
				touchDevWorkspace()
				Consistently(func() (dw.DevWorkspacePhase, error) {
					devworkspace, err := currentDevWorkspace()
					if err != nil {
						return "", err
					}
					return devworkspace.Status.Phase, nil
				}, "1s", interval).Should(Equal(dw.DevWorkspaceStatusRunning))
			}
			devworkspace, err := currentDevWorkspace()
			Expect(err).NotTo(HaveOccurred())
			Expect(devworkspace.Spec.Started).To(BeTrue(), "The DevWorkspace should not be stopped")

			By("Letting the gateway answer again")
			openShellGateway.setError(nil)
			touchDevWorkspace()
			Eventually(currentDevWorkspaceWarnings, timeout, interval).ShouldNot(ContainSubstring("cannot be checked"), "The warning should go away")
			expectDevWorkspacePhase(dw.DevWorkspaceStatusRunning)
			Expect(sandboxPhase(workspaceID)).To(Equal(openshellv1.SandboxReady))
			Expect(openShellGateway.callCount("Sandboxes.Stop")).To(BeZero(), "The sandbox should never be stopped")
		})

		It("Keeps a running DevWorkspace running, with a warning, while its devfile cannot be resolved", func() {
			devworkspace := createRunningOpenShellDevWorkspace()
			workspaceID := devworkspace.Status.DevWorkspaceId

			setParent := func(parent *dw.Parent) {
				Eventually(func() error {
					devworkspace, err := currentDevWorkspace()
					if err != nil {
						return err
					}
					devworkspace.Spec.Template.Parent = parent
					return k8sClient.Update(ctx, devworkspace)
				}, timeout, interval).Should(Succeed())
			}

			By("Adding a parent that cannot be resolved")
			parent := &dw.Parent{}
			parent.Kubernetes = &dw.KubernetesCustomResourceImportReference{Name: "does-not-exist"}
			setParent(parent)
			Eventually(currentDevWorkspaceWarnings, timeout, interval).Should(And(
				ContainSubstring("The OpenShell sandbox cannot be checked"),
				ContainSubstring("Error processing devfile")))

			By("Checking the DevWorkspace is neither failed nor stopped by later reconciles")
			for i := 0; i < 3; i++ {
				touchDevWorkspace()
				Consistently(func() (dw.DevWorkspacePhase, error) {
					devworkspace, err := currentDevWorkspace()
					if err != nil {
						return "", err
					}
					return devworkspace.Status.Phase, nil
				}, "1s", interval).Should(Equal(dw.DevWorkspaceStatusRunning))
			}
			devworkspace, err := currentDevWorkspace()
			Expect(err).NotTo(HaveOccurred())
			Expect(devworkspace.Spec.Started).To(BeTrue(), "The DevWorkspace should not be stopped")

			By("Removing the parent")
			setParent(nil)
			Eventually(currentDevWorkspaceWarnings, timeout, interval).ShouldNot(ContainSubstring("cannot be checked"), "The warning should go away")
			expectDevWorkspacePhase(dw.DevWorkspaceStatusRunning)
			Expect(sandboxPhase(workspaceID)).To(Equal(openshellv1.SandboxReady))
			Expect(openShellGateway.callCount("Sandboxes.Stop")).To(BeZero(), "The sandbox should never be stopped")
		})

		It("Keeps a running DevWorkspace running, with a warning, while the gateway client cannot be set up", func() {
			devworkspace := createRunningOpenShellDevWorkspace()
			workspaceID := devworkspace.Status.DevWorkspaceId

			By("Making the gateway client fail for longer than the progress timeout")
			openShellGateway.setClientError(errors.New("failed to read the CA bundle of the OpenShell gateway"))
			touchDevWorkspace()
			Eventually(currentDevWorkspaceWarnings, timeout, interval).Should(And(
				ContainSubstring("The OpenShell sandbox cannot be checked: Failed to set up the OpenShell gateway client"),
				ContainSubstring("failed to read the CA bundle")))
			ageDevWorkspaceConditions(time.Hour)
			for i := 0; i < 3; i++ {
				touchDevWorkspace()
				Consistently(func() (dw.DevWorkspacePhase, error) {
					devworkspace, err := currentDevWorkspace()
					if err != nil {
						return "", err
					}
					return devworkspace.Status.Phase, nil
				}, "1s", interval).Should(Equal(dw.DevWorkspaceStatusRunning))
			}
			devworkspace, err := currentDevWorkspace()
			Expect(err).NotTo(HaveOccurred())
			Expect(devworkspace.Spec.Started).To(BeTrue(), "The DevWorkspace should not be stopped")

			By("Letting the gateway client be set up again")
			openShellGateway.setClientError(nil)
			touchDevWorkspace()
			Eventually(currentDevWorkspaceWarnings, timeout, interval).ShouldNot(ContainSubstring("cannot be checked"), "The warning should go away")
			expectDevWorkspacePhase(dw.DevWorkspaceStatusRunning)
			Expect(sandboxPhase(workspaceID)).To(Equal(openshellv1.SandboxReady))
			Expect(openShellGateway.callCount("Sandboxes.Stop")).To(BeZero(), "The sandbox should never be stopped")
		})

		It("Keeps a DevWorkspace starting while the gateway client cannot be set up, and fails it after the progress timeout", func() {
			openShellGateway.setClientError(errors.New("failed to read the CA bundle of the OpenShell gateway"))
			createDevWorkspace(devWorkspaceName, "openshell-devworkspace.yaml")

			Eventually(currentDevWorkspaceMessage, timeout, interval).Should(ContainSubstring("Failed to set up the OpenShell gateway client: failed to read the CA bundle"))
			Consistently(func() (dw.DevWorkspacePhase, error) {
				devworkspace, err := currentDevWorkspace()
				if err != nil {
					return "", err
				}
				return devworkspace.Status.Phase, nil
			}, "2s", interval).Should(Equal(dw.DevWorkspaceStatusStarting))

			ageDevWorkspaceConditions(time.Hour)
			touchDevWorkspace()
			devworkspace := expectDevWorkspacePhase(dw.DevWorkspaceStatusFailed)
			Expect(devworkspace.Status.Message).To(ContainSubstring("Failed to set up the OpenShell gateway client"))
			Expect(openShellGateway.callCount("")).To(BeZero(), "The gateway should never be called")
		})

		It("Fails a running DevWorkspace whose sandbox stops being ready for longer than the progress timeout", func() {
			devworkspace := createRunningOpenShellDevWorkspace()
			workspaceID := devworkspace.Status.DevWorkspaceId

			By("Making the gateway report the sandbox as not ready")
			setSandboxPhase(workspaceID, openshellv1.SandboxProvisioning, nil)
			touchDevWorkspace()
			expectDevWorkspacePhase(dw.DevWorkspaceStatusStarting)

			By("Moving that moment back by more than the progress timeout")
			ageDevWorkspaceConditions(time.Hour)
			touchDevWorkspace()

			devworkspace = expectDevWorkspacePhase(dw.DevWorkspaceStatusFailed)
			Expect(devworkspace.Status.Message).To(ContainSubstring("OpenShell sandbox stopped being ready and did not become ready again within"))
			Expect(devworkspace.Spec.Started).To(BeFalse(), "A failed DevWorkspace should be stopped")
		})

		It("Gives up on a gateway call that is not answered, and tries again", func() {
			previous := workspacecontroller.SetOpenShellGatewayTimeoutForTesting(300 * time.Millisecond)
			DeferCleanup(func() { workspacecontroller.SetOpenShellGatewayTimeoutForTesting(previous) })
			openShellGateway.setHang(true)
			createDevWorkspace(devWorkspaceName, "openshell-devworkspace.yaml")

			Eventually(currentDevWorkspaceMessage, timeout, interval).Should(ContainSubstring("DeadlineExceeded"))
			devworkspace := expectDevWorkspacePhase(dw.DevWorkspaceStatusStarting)
			workspaceID := devworkspace.Status.DevWorkspaceId

			By("Checking the DevWorkspace starts once the gateway answers")
			openShellGateway.setHang(false)
			touchDevWorkspace()
			expectSandbox(workspaceID)
			setSandboxPhase(workspaceID, openshellv1.SandboxReady, nil)
			touchDevWorkspace()
			expectDevWorkspacePhase(dw.DevWorkspaceStatusRunning)
		})

		It("Fails when a sandbox with its name was not created for the DevWorkspace, and leaves that sandbox alone", func() {
			devworkspace := createRunningOpenShellDevWorkspace()
			workspaceID := devworkspace.Status.DevWorkspaceId

			setSandboxPhase(workspaceID, openshellv1.SandboxReady, func(sandbox *openshellv1.Sandbox) {
				sandbox.Labels[constants.DevWorkspaceIDLabel] = "workspace-of-somebody-else"
			})
			touchDevWorkspace()

			devworkspace = expectDevWorkspacePhase(dw.DevWorkspaceStatusFailed)
			Expect(devworkspace.Status.Message).To(ContainSubstring("was not created for this DevWorkspace"))
			Expect(openShellGateway.callCount("Sandboxes.Stop")).To(BeZero())

			Expect(k8sClient.Delete(ctx, devworkspace)).To(Succeed())
			Eventually(func() bool {
				_, err := currentDevWorkspace()
				return k8sErrors.IsNotFound(err)
			}, timeout, interval).Should(BeTrue())
			Expect(sandboxPhase(workspaceID)).To(Equal(openshellv1.SandboxReady), "The sandbox should be neither stopped nor deleted")
			Expect(openShellGateway.callCount("Sandboxes.Delete")).To(BeZero())
		})

		It("Warns when the devfile was changed after the sandbox was created", func() {
			devworkspace := createRunningOpenShellDevWorkspace()
			workspaceID := devworkspace.Status.DevWorkspaceId
			Expect(currentDevWorkspaceWarnings()).NotTo(ContainSubstring("was changed after"))

			Eventually(func() error {
				devworkspace, err := currentDevWorkspace()
				if err != nil {
					return err
				}
				devworkspace.Spec.Template.Components[0].Container.Image = "quay.io/example/agent:fixed"
				return k8sClient.Update(ctx, devworkspace)
			}, timeout, interval).Should(Succeed())

			Eventually(currentDevWorkspaceWarnings, timeout, interval).Should(ContainSubstring("The devfile was changed after the OpenShell sandbox was created"))
			expectDevWorkspacePhase(dw.DevWorkspaceStatusRunning)
			Expect(expectSandbox(workspaceID).Spec.Template.Image).To(Equal("quay.io/example/agent:latest"), "The sandbox is not updated")
			Expect(openShellGateway.callCount("Sandboxes.Create")).To(Equal(1))
		})

		It("Keeps the main URL of the endpoint the sandbox was created with when the devfile is changed", func() {
			openShellGateway.setServiceURLs(map[string]string{"web": openShellTestMainURL})
			devworkspace := createRunningOpenShellDevWorkspace()
			workspaceID := devworkspace.Status.DevWorkspaceId
			Expect(devworkspace.Status.MainUrl).To(Equal(openShellTestMainURL))
			Expect(expectSandbox(workspaceID).Labels).To(HaveKeyWithValue("controller.devfile.io/devworkspace_main_endpoint", "web"))

			By("Renaming the main endpoint in the devfile")
			Eventually(func() error {
				devworkspace, err := currentDevWorkspace()
				if err != nil {
					return err
				}
				endpoints := devworkspace.Spec.Template.Components[0].Container.Endpoints
				for i := range endpoints {
					if endpoints[i].Name == "web" {
						endpoints[i].Name = "renamed"
					}
				}
				return k8sClient.Update(ctx, devworkspace)
			}, timeout, interval).Should(Succeed())

			Eventually(currentDevWorkspaceWarnings, timeout, interval).Should(ContainSubstring("The devfile was changed after the OpenShell sandbox was created"))
			Consistently(func() (string, error) {
				devworkspace, err := currentDevWorkspace()
				if err != nil {
					return "", err
				}
				return devworkspace.Status.MainUrl, nil
			}, "2s", interval).Should(Equal(openShellTestMainURL))
			Expect(currentDevWorkspaceWarnings()).NotTo(ContainSubstring("is not exposed"))
			expectDevWorkspacePhase(dw.DevWorkspaceStatusRunning)
		})

		It("Retries without failing while the gateway is unavailable", func() {
			openShellGateway.setError(&openshellv1.StatusError{Code: openshellv1.ErrorUnavailable, Message: "connection refused"})
			createDevWorkspace(devWorkspaceName, "openshell-devworkspace.yaml")

			By("Checking the DevWorkspace keeps starting and reports the gateway error")
			Eventually(func() (string, error) {
				devworkspace, err := currentDevWorkspace()
				if err != nil {
					return "", err
				}
				return devworkspace.Status.Message, nil
			}, timeout, interval).Should(ContainSubstring("Unavailable: connection refused"))
			Consistently(func() (dw.DevWorkspacePhase, error) {
				devworkspace, err := currentDevWorkspace()
				if err != nil {
					return "", err
				}
				return devworkspace.Status.Phase, nil
			}, 2*time.Second, interval).Should(Equal(dw.DevWorkspaceStatusStarting))
			devworkspace, err := currentDevWorkspace()
			Expect(err).NotTo(HaveOccurred())
			Expect(devworkspace.Spec.Started).To(BeTrue())
			Expect(controllerutil.ContainsFinalizer(devworkspace, constants.OpenShellCleanupFinalizer)).To(BeTrue(),
				"The finalizer should be recorded before the gateway is called")

			By("Checking the DevWorkspace starts once the gateway is back")
			openShellGateway.setError(nil)
			touchDevWorkspace()
			workspaceID := devworkspace.Status.DevWorkspaceId
			expectSandbox(workspaceID)
			setSandboxPhase(workspaceID, openshellv1.SandboxReady, nil)
			touchDevWorkspace()
			expectDevWorkspacePhase(dw.DevWorkspaceStatusRunning)
		})

		It("Reports a gateway error it does not know, and retries", func() {
			openShellGateway.setError(&openshellv1.StatusError{Code: openshellv1.ErrorInternal, Message: "secrets is forbidden"})
			createDevWorkspace(devWorkspaceName, "openshell-devworkspace.yaml")
			Eventually(currentDevWorkspaceMessage, timeout, interval).Should(ContainSubstring("secrets is forbidden"))
			devworkspace := expectDevWorkspacePhase(dw.DevWorkspaceStatusStarting)
			workspaceID := devworkspace.Status.DevWorkspaceId

			By("Checking the DevWorkspace starts once the gateway works")
			openShellGateway.setError(nil)
			touchDevWorkspace()
			expectSandbox(workspaceID)
			setSandboxPhase(workspaceID, openshellv1.SandboxReady, nil)
			touchDevWorkspace()
			expectDevWorkspacePhase(dw.DevWorkspaceStatusRunning)
		})

		It("Fails when the operator may not create the OpenShell workspace", func() {
			openShellGateway.setWorkspaceCreateError(&openshellv1.StatusError{Code: openshellv1.ErrorPermissionDenied, Message: "workspace creation is restricted"})
			createDevWorkspace(devWorkspaceName, "openshell-devworkspace.yaml")

			devworkspace := expectDevWorkspacePhase(dw.DevWorkspaceStatusFailed)
			Expect(devworkspace.Status.Message).To(ContainSubstring(
				fmt.Sprintf("The operator may not create OpenShell workspace %s; ask an administrator to create it", testNamespace)))
			Expect(openShellGateway.callCount("Sandboxes.Create")).To(BeZero())
		})
	})

	for _, rejected := range []struct{ description, namespace, problem string }{
		{
			description: "whose name is too long for an OpenShell workspace",
			namespace:   "devworkspace-test-long-name",
			problem:     "its name has 27 characters, and the OpenShell workspace that is named after it can have at most 19",
		},
		{
			description: "whose name has consecutive hyphens",
			namespace:   "devworkspace--test",
			problem:     "its name has consecutive hyphens, which the name of the OpenShell workspace that is named after it cannot have",
		},
	} {
		Context("In a namespace "+rejected.description, func() {
			rejectedNamespace, problem := rejected.namespace, rejected.problem

			newDevWorkspace := func() *dw.DevWorkspace {
				devworkspace := &dw.DevWorkspace{}
				Expect(loadObjectFromFile(devWorkspaceName, devworkspace, "openshell-devworkspace.yaml")).To(Succeed())
				devworkspace.Namespace = rejectedNamespace
				return devworkspace
			}
			current := func() (*dw.DevWorkspace, error) {
				devworkspace := &dw.DevWorkspace{}
				err := k8sClient.Get(ctx, namespacedName(devWorkspaceName, rejectedNamespace), devworkspace)
				return devworkspace, err
			}
			expectGone := func() {
				Eventually(func() bool {
					_, err := current()
					return k8sErrors.IsNotFound(err)
				}, timeout, interval).Should(BeTrue(), "DevWorkspace should be deleted without the gateway being asked")
			}

			BeforeEach(func() {
				namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: rejectedNamespace}}
				if err := k8sClient.Create(ctx, namespace); err != nil {
					Expect(k8sErrors.IsAlreadyExists(err)).To(BeTrue(), "unexpected error: %v", err)
				}
			})

			AfterEach(func() {
				devworkspace, err := current()
				if k8sErrors.IsNotFound(err) {
					return
				}
				Expect(err).NotTo(HaveOccurred())
				devworkspace.Finalizers = nil
				Expect(k8sClient.Update(ctx, devworkspace)).To(Succeed())
				if err := k8sClient.Delete(ctx, devworkspace); err != nil {
					Expect(k8sErrors.IsNotFound(err)).To(BeTrue(), "unexpected error: %v", err)
				}
				expectGone()
			})

			It("Fails the DevWorkspace without calling the gateway, and lets it be deleted", func() {
				Expect(k8sClient.Create(ctx, newDevWorkspace())).To(Succeed())

				var devworkspace *dw.DevWorkspace
				Eventually(func() (dw.DevWorkspacePhase, error) {
					var err error
					devworkspace, err = current()
					return devworkspace.Status.Phase, err
				}, timeout, interval).Should(Equal(dw.DevWorkspaceStatusFailed))
				Expect(devworkspace.Status.Message).To(ContainSubstring(fmt.Sprintf(
					"Namespace %s cannot be used with the openshell workload kind: %s", rejectedNamespace, problem)))
				Expect(devworkspace.Finalizers).NotTo(ContainElement(constants.OpenShellCleanupFinalizer))
				Expect(devworkspace.Annotations).NotTo(HaveKey(constants.OpenShellSandboxAnnotation))

				Expect(k8sClient.Delete(ctx, devworkspace)).To(Succeed())
				expectGone()
				Expect(openShellGateway.callCount("")).To(BeZero())
			})

			It("Lets go of a DevWorkspace that already has the cleanup finalizer", func() {
				// As left behind by an operator that did not check the name.
				devworkspace := newDevWorkspace()
				devworkspace.Spec.Started = false
				devworkspace.Finalizers = []string{constants.OpenShellCleanupFinalizer}
				Expect(k8sClient.Create(ctx, devworkspace)).To(Succeed())
				Eventually(func() (string, error) {
					devworkspace, err := current()
					return devworkspace.Status.DevWorkspaceId, err
				}, timeout, interval).ShouldNot(BeEmpty())

				openShellGateway.setError(&openshellv1.StatusError{Code: openshellv1.ErrorInvalidArgument, Message: "workspace name is not valid"})
				Expect(k8sClient.Delete(ctx, devworkspace)).To(Succeed())
				expectGone()
			})
		})
	}

	Context("Stopping and restarting", func() {
		It("Stops the sandbox and starts the same sandbox again", func() {
			devworkspace := createRunningOpenShellDevWorkspace()
			workspaceID := devworkspace.Status.DevWorkspaceId
			createdSandbox := expectSandbox(workspaceID)

			By("Setting .spec.started to false")
			setDevWorkspaceStarted(false)
			devworkspace = expectDevWorkspacePhase(dw.DevWorkspaceStatusStopped)
			Expect(devworkspace.Status.Message).To(Equal("Stopped"))
			startedCondition := conditions.GetConditionByType(devworkspace.Status.Conditions, conditions.Started)
			Expect(startedCondition).NotTo(BeNil())
			Expect(startedCondition.Status).To(Equal(corev1.ConditionFalse))
			Expect(startedCondition.Message).To(Equal("Workspace is stopped"))
			Expect(openShellGateway.callCount("Sandboxes.Stop")).To(Equal(1))
			Expect(sandboxPhase(workspaceID)).To(Equal(openshellv1.SandboxStopped), "The sandbox should be stopped, not deleted")
			Expect(controllerutil.ContainsFinalizer(devworkspace, constants.OpenShellCleanupFinalizer)).To(BeTrue())

			By("Setting .spec.started to true again")
			setDevWorkspaceStarted(true)
			expectDevWorkspacePhase(dw.DevWorkspaceStatusRunning)
			Expect(openShellGateway.callCount("Sandboxes.Start")).To(Equal(1))
			Expect(openShellGateway.callCount("Sandboxes.Create")).To(Equal(1), "The sandbox should be started, not created again")
			restartedSandbox := expectSandbox(workspaceID)
			Expect(restartedSandbox.CreatedAt).To(Equal(createdSandbox.CreatedAt), "The same sandbox should be running")
			Expect(restartedSandbox.Status.Phase).To(Equal(openshellv1.SandboxReady))
		})

		It("Keeps trying to stop a sandbox that the gateway refused to stop", func() {
			devworkspace := createRunningOpenShellDevWorkspace()
			workspaceID := devworkspace.Status.DevWorkspaceId

			By("Stopping the DevWorkspace while the gateway refuses every call")
			openShellGateway.setError(&openshellv1.StatusError{Code: openshellv1.ErrorPermissionDenied, Message: "role mapping removed"})
			setDevWorkspaceStarted(false)
			expectDevWorkspacePhase(dw.DevWorkspaceStatusFailed)
			Eventually(currentDevWorkspaceWarnings, timeout, interval).Should(And(
				ContainSubstring("The OpenShell sandbox could not be stopped and may be running"),
				ContainSubstring("PermissionDenied: role mapping removed")))
			Expect(sandboxPhase(workspaceID)).To(Equal(openshellv1.SandboxReady))
			startedMessage := func() (string, error) {
				devworkspace, err := currentDevWorkspace()
				if err != nil {
					return "", err
				}
				started := conditions.GetConditionByType(devworkspace.Status.Conditions, conditions.Started)
				if started == nil {
					return "", nil
				}
				return started.Message, nil
			}
			Expect(startedMessage()).To(Equal("Workspace failed, and its OpenShell sandbox could not be stopped"))

			By("Checking the status does not say the workspace was stopped while the gateway client cannot be set up")
			openShellGateway.setClientError(errors.New("ConfigMap with the gateway CA not found"))
			touchDevWorkspace()
			Eventually(currentDevWorkspaceWarnings, timeout, interval).Should(ContainSubstring("can be neither stopped nor checked, and may be running"))
			Expect(startedMessage()).To(Equal("Workspace failed, and its OpenShell sandbox could not be stopped"))
			openShellGateway.setClientError(nil)

			By("Letting the gateway answer again, without touching the DevWorkspace")
			openShellGateway.setError(nil)
			Eventually(func() (openshellv1.SandboxPhase, error) {
				return sandboxPhase(workspaceID)
			}, "45s", interval).Should(Equal(openshellv1.SandboxStopped), "Stopping should be tried again on its own")
			Eventually(currentDevWorkspaceWarnings, timeout, interval).ShouldNot(ContainSubstring("could not be stopped"))
		})

		It("Stops the sandbox when the annotations that name it were removed", func() {
			devworkspace := createRunningOpenShellDevWorkspace()
			workspaceID := devworkspace.Status.DevWorkspaceId

			removeOpenShellNameAnnotations(func(devworkspace *dw.DevWorkspace) { devworkspace.Spec.Started = false })
			expectDevWorkspacePhase(dw.DevWorkspaceStatusStopped)
			Expect(sandboxPhase(workspaceID)).To(Equal(openshellv1.SandboxStopped))
		})

		It("Does not say that a sandbox is stopped while no gateway is configured", func() {
			devworkspace := createRunningOpenShellDevWorkspace()
			workspaceID := devworkspace.Status.DevWorkspaceId

			By("Removing the gateway from the configuration of a running DevWorkspace")
			setOpenShellTestConfig(false)
			touchDevWorkspace()
			Eventually(currentDevWorkspaceWarnings, timeout, interval).Should(And(
				ContainSubstring("The OpenShell sandbox cannot be checked"),
				ContainSubstring("no OpenShell gateway is configured")))
			Consistently(func() (dw.DevWorkspacePhase, error) {
				devworkspace, err := currentDevWorkspace()
				if err != nil {
					return "", err
				}
				return devworkspace.Status.Phase, nil
			}, "2s", interval).Should(Equal(dw.DevWorkspaceStatusRunning))

			By("Stopping the DevWorkspace while there is no gateway to stop the sandbox")
			setDevWorkspaceStarted(false)
			Eventually(currentDevWorkspaceWarnings, timeout, interval).Should(ContainSubstring("can be neither stopped nor checked, and may be running"))
			Consistently(func() (dw.DevWorkspacePhase, error) {
				devworkspace, err := currentDevWorkspace()
				if err != nil {
					return "", err
				}
				return devworkspace.Status.Phase, nil
			}, "2s", interval).ShouldNot(Or(Equal(dw.DevWorkspaceStatusFailed), Equal(dw.DevWorkspaceStatusStopped)))
			Expect(sandboxPhase(workspaceID)).To(Equal(openshellv1.SandboxReady))

			By("Configuring the gateway again")
			setOpenShellTestConfig(true)
			touchDevWorkspace()
			expectDevWorkspacePhase(dw.DevWorkspaceStatusStopped)
			Expect(sandboxPhase(workspaceID)).To(Equal(openshellv1.SandboxStopped))
		})

		It("Keeps a stopped DevWorkspace stopped while no gateway is configured", func() {
			createRunningOpenShellDevWorkspace()
			setDevWorkspaceStarted(false)
			expectDevWorkspacePhase(dw.DevWorkspaceStatusStopped)

			setOpenShellTestConfig(false)
			touchDevWorkspace()
			Eventually(currentDevWorkspaceWarnings, timeout, interval).Should(ContainSubstring("can be neither stopped nor checked"))
			Consistently(func() (dw.DevWorkspacePhase, error) {
				devworkspace, err := currentDevWorkspace()
				if err != nil {
					return "", err
				}
				return devworkspace.Status.Phase, nil
			}, "2s", interval).Should(Equal(dw.DevWorkspaceStatusStopped))
		})

		It("Reports a DevWorkspace that was never started as stopped, without creating anything", func() {
			devworkspace := &dw.DevWorkspace{}
			Expect(loadObjectFromFile(devWorkspaceName, devworkspace, "openshell-devworkspace.yaml")).To(Succeed())
			devworkspace.Spec.Started = false
			Expect(k8sClient.Create(ctx, devworkspace)).To(Succeed())

			devworkspace = expectDevWorkspacePhase(dw.DevWorkspaceStatusStopped)
			Expect(controllerutil.ContainsFinalizer(devworkspace, constants.OpenShellCleanupFinalizer)).To(BeFalse())
			Expect(openShellGateway.callCount("")).To(BeZero(), "The gateway should never be called")
		})
	})

	Context("Deleting", func() {
		It("Deletes the sandbox, then lets the DevWorkspace go", func() {
			devworkspace := createRunningOpenShellDevWorkspace()
			workspaceID := devworkspace.Status.DevWorkspaceId

			Expect(k8sClient.Delete(ctx, devworkspace)).To(Succeed())
			Eventually(func() bool {
				_, err := currentDevWorkspace()
				return k8sErrors.IsNotFound(err)
			}, timeout, interval).Should(BeTrue(), "DevWorkspace should be deleted once its sandbox is gone")

			_, err := openShellGateway.fake().Sandboxes().Get(ctx, testNamespace, openshell.SandboxName(workspaceID))
			Expect(openshellv1.IsNotFound(err)).To(BeTrue(), "The sandbox should be deleted")
			Expect(openShellGateway.callCount("Sandboxes.Delete")).To(BeNumerically(">", 0))
			_, err = openShellGateway.fake().Workspaces().Get(ctx, testNamespace)
			Expect(err).NotTo(HaveOccurred(), "The OpenShell workspace should never be deleted")
			Expect(openShellGateway.callCount("Workspaces.Delete")).To(BeZero())
		})

		It("Lets the DevWorkspace go when the gateway does not accept the names of its sandbox", func() {
			// A naming rule of the gateway that the operator does not know.
			devworkspace := createRunningOpenShellDevWorkspace()
			openShellGateway.setCallError("Sandboxes.Get", &openshellv1.StatusError{Code: openshellv1.ErrorInvalidArgument, Message: "workspace name is not valid"})

			Expect(k8sClient.Delete(ctx, devworkspace)).To(Succeed())
			Eventually(func() bool {
				_, err := currentDevWorkspace()
				return k8sErrors.IsNotFound(err)
			}, timeout, interval).Should(BeTrue(), "DevWorkspace should be deleted: no sandbox can have names that the gateway does not accept")
			Expect(openShellGateway.callCount("Sandboxes.Delete")).To(BeZero())
		})

		It("Deletes the sandbox when the annotations that name it were removed", func() {
			devworkspace := createRunningOpenShellDevWorkspace()
			workspaceID := devworkspace.Status.DevWorkspaceId
			setDevWorkspaceStarted(false)
			expectDevWorkspacePhase(dw.DevWorkspaceStatusStopped)

			removeOpenShellNameAnnotations(nil)
			devworkspace, err := currentDevWorkspace()
			Expect(err).NotTo(HaveOccurred())
			Expect(devworkspace.Annotations).NotTo(HaveKey(constants.OpenShellSandboxAnnotation))
			Expect(k8sClient.Delete(ctx, devworkspace)).To(Succeed())
			Eventually(func() bool {
				_, err := currentDevWorkspace()
				return k8sErrors.IsNotFound(err)
			}, timeout, interval).Should(BeTrue(), "DevWorkspace should be deleted once its sandbox is gone")

			_, err = openShellGateway.fake().Sandboxes().Get(ctx, testNamespace, openshell.SandboxName(workspaceID))
			Expect(openshellv1.IsNotFound(err)).To(BeTrue(), "The sandbox should be deleted")
		})

		It("Keeps the DevWorkspace while the gateway is down, until the skip annotation is set", func() {
			devworkspace := createRunningOpenShellDevWorkspace()
			workspaceID := devworkspace.Status.DevWorkspaceId

			By("Deleting the DevWorkspace while the gateway is unavailable")
			openShellGateway.setError(&openshellv1.StatusError{Code: openshellv1.ErrorUnavailable, Message: "connection refused"})
			Expect(k8sClient.Delete(ctx, devworkspace)).To(Succeed())

			Eventually(func() (string, error) {
				devworkspace, err := currentDevWorkspace()
				if err != nil {
					return "", err
				}
				return devworkspace.Status.Message, nil
			}, timeout, interval).Should(And(
				ContainSubstring(constants.OpenShellSkipCleanupAnnotation),
				ContainSubstring(openShellTestGatewayAddress),
				ContainSubstring("Unavailable: connection refused"),
			))
			Consistently(func() error {
				_, err := currentDevWorkspace()
				return err
			}, 2*time.Second, interval).Should(Succeed(), "DevWorkspace should stay while its sandbox cannot be deleted")
			devworkspace, err := currentDevWorkspace()
			Expect(err).NotTo(HaveOccurred())
			Expect(controllerutil.ContainsFinalizer(devworkspace, constants.OpenShellCleanupFinalizer)).To(BeTrue())

			By("Setting the skip annotation")
			Eventually(func() error {
				devworkspace, err := currentDevWorkspace()
				if err != nil {
					return err
				}
				devworkspace.Annotations[constants.OpenShellSkipCleanupAnnotation] = "true"
				return k8sClient.Update(ctx, devworkspace)
			}, timeout, interval).Should(Succeed())
			Eventually(func() bool {
				_, err := currentDevWorkspace()
				return k8sErrors.IsNotFound(err)
			}, timeout, interval).Should(BeTrue(), "DevWorkspace should be deleted once the skip annotation is set")

			_, err = openShellGateway.fake().Sandboxes().Get(ctx, testNamespace, openshell.SandboxName(workspaceID))
			Expect(err).NotTo(HaveOccurred(), "The sandbox is left behind when cleanup is skipped")
		})

		It("Keeps the DevWorkspace while no gateway is configured", func() {
			devworkspace := createRunningOpenShellDevWorkspace()

			setOpenShellTestConfig(false)
			Expect(k8sClient.Delete(ctx, devworkspace)).To(Succeed())

			Eventually(func() (string, error) {
				devworkspace, err := currentDevWorkspace()
				if err != nil {
					return "", err
				}
				return devworkspace.Status.Message, nil
			}, timeout, interval).Should(And(
				ContainSubstring("no OpenShell gateway is configured in the global DevWorkspaceOperatorConfig"),
				ContainSubstring(constants.OpenShellSkipCleanupAnnotation),
			))

			By("Configuring the gateway again")
			setOpenShellTestConfig(true)
			touchDevWorkspace()
			Eventually(func() bool {
				_, err := currentDevWorkspace()
				return k8sErrors.IsNotFound(err)
			}, timeout, interval).Should(BeTrue(), "DevWorkspace should be deleted once the gateway is configured")
		})
	})
})

var _ = Describe("The main endpoint of a DevWorkspace with the openshell workload kind", func() {
	mainAttribute := func() attributes.Attributes {
		return attributes.Attributes{}.PutString(string(controllerv1alpha1.TypeEndpointAttribute), string(controllerv1alpha1.MainEndpointType))
	}
	template := func(endpoints ...dw.Endpoint) *dw.DevWorkspaceTemplateSpec {
		template := &dw.DevWorkspaceTemplateSpec{}
		template.Components = []dw.Component{{
			Name:           "tools",
			ComponentUnion: dw.ComponentUnion{Container: &dw.ContainerComponent{Endpoints: endpoints}},
		}}
		return template
	}

	It("Is the first endpoint that is exposed", func() {
		Expect(workspacecontroller.OpenShellMainEndpointForTesting(template(
			dw.Endpoint{Name: "metrics", TargetPort: 9090, Exposure: dw.NoneEndpointExposure},
			dw.Endpoint{Name: "web", TargetPort: 8080},
			dw.Endpoint{Name: "api", TargetPort: 8081},
		))).To(Equal("web"))
	})

	It("Is the exposed endpoint with the main type, and never one that is not exposed", func() {
		Expect(workspacecontroller.OpenShellMainEndpointForTesting(template(
			dw.Endpoint{Name: "private", TargetPort: 9090, Exposure: dw.NoneEndpointExposure, Attributes: mainAttribute()},
			dw.Endpoint{Name: "web", TargetPort: 8080},
			dw.Endpoint{Name: "ide", TargetPort: 3000, Attributes: mainAttribute()},
		))).To(Equal("ide"))
	})

	It("Is empty when no endpoint is exposed", func() {
		Expect(workspacecontroller.OpenShellMainEndpointForTesting(template(
			dw.Endpoint{Name: "metrics", TargetPort: 9090, Exposure: dw.NoneEndpointExposure},
		))).To(BeEmpty())
	})
})

var _ = Describe("DevWorkspace Controller without the openshell workload kind", func() {
	const testURL = "test-url"

	BeforeEach(func() {
		openShellGateway.reset()
		// The gateway is configured and the feature is on, so that only the missing attribute keeps
		// the DevWorkspace on the Deployment path.
		setOpenShellTestConfig(true)
		httpfactory.SetupHttpClientsForTesting(&http.Client{
			Transport: &testutil.TestRoundTripper{
				Data: map[string]testutil.TestResponse{
					fmt.Sprintf("%s/healthz", testURL): {
						StatusCode: http.StatusOK,
					},
				},
			},
		})
	})

	AfterEach(func() {
		deleteDevWorkspace(devWorkspaceName)
		httpfactory.SetupHttpClientsForTesting(getBasicTestHttpClient())
		config.SetGlobalConfigForTesting(testControllerCfg)
	})

	It("Still runs as a Deployment and never calls the gateway", func() {
		createStartedDevWorkspace(devWorkspaceName, "test-devworkspace.yaml")
		devworkspace := getExistingDevWorkspace(devWorkspaceName)

		deployment := &appsv1.Deployment{}
		Expect(k8sClient.Get(ctx, namespacedName(common.DeploymentName(devworkspace.Status.DevWorkspaceId), testNamespace), deployment)).To(Succeed())

		Expect(controllerutil.ContainsFinalizer(devworkspace, constants.OpenShellCleanupFinalizer)).To(BeFalse())
		Expect(devworkspace.Annotations).NotTo(HaveKey(constants.OpenShellSandboxAnnotation))
		Expect(devworkspace.Annotations).NotTo(HaveKey(constants.OpenShellWorkspaceAnnotation))
		Expect(conditions.GetConditionByType(devworkspace.Status.Conditions, conditions.SandboxReady)).To(BeNil())
		Expect(openShellGateway.callCount("")).To(BeZero(), "The gateway should never be called")
	})
})
