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

package controllers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	openshellv1 "github.com/NVIDIA/OpenShell/sdk/go/openshell/v1"
	dw "github.com/devfile/api/v2/pkg/apis/workspaces/v1alpha2"
	devfilevalidation "github.com/devfile/api/v2/pkg/validation"
	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	k8sErrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	controllerv1alpha1 "github.com/devfile/devworkspace-operator/apis/controller/v1alpha1"
	"github.com/devfile/devworkspace-operator/controllers/workspace/metrics"
	"github.com/devfile/devworkspace-operator/pkg/common"
	"github.com/devfile/devworkspace-operator/pkg/conditions"
	wkspConfig "github.com/devfile/devworkspace-operator/pkg/config"
	"github.com/devfile/devworkspace-operator/pkg/constants"
	"github.com/devfile/devworkspace-operator/pkg/dwerrors"
	"github.com/devfile/devworkspace-operator/pkg/httpfactory"
	devfileConstants "github.com/devfile/devworkspace-operator/pkg/library/constants"
	"github.com/devfile/devworkspace-operator/pkg/library/flatten"
	"github.com/devfile/devworkspace-operator/pkg/library/projects"
	"github.com/devfile/devworkspace-operator/pkg/openshell"
)

const (
	// openShellProgressRequeueInterval is how long to wait before looking at a
	// sandbox that is changing phase again.
	openShellProgressRequeueInterval = 5 * time.Second
	// openShellRunningRequeueInterval is how often a running sandbox is looked
	// at again. The gateway is not watched, so this is how drift is noticed.
	openShellRunningRequeueInterval = time.Minute
	// openShellRetryRequeueInterval is how long to wait after a gateway error
	// that may go away on its own.
	openShellRetryRequeueInterval = 10 * time.Second
	// openShellFinalizeRetryRequeueInterval is how long to wait before trying
	// again to delete a sandbox that could not be deleted.
	openShellFinalizeRetryRequeueInterval = 30 * time.Second

	// openShellCreatedByLabel marks the OpenShell workspaces the operator
	// created.
	openShellCreatedByLabel = "app.kubernetes.io/created-by"
	// openShellNamespaceLabel is the sandbox label that holds the namespace of
	// the DevWorkspace the sandbox belongs to.
	openShellNamespaceLabel = "controller.devfile.io/devworkspace_namespace"

	// openShellTemplateHashLabel is the sandbox label that holds a hash of the
	// DevWorkspace's template and contributions as they were when the sandbox
	// was created.
	openShellTemplateHashLabel = "controller.devfile.io/devworkspace_template_hash"

	// openShellMainEndpointLabel is the sandbox label that holds the name of the
	// endpoint whose URL is the workspace's main URL, as chosen when the sandbox
	// was created. A sandbox without endpoints does not have it.
	openShellMainEndpointLabel = "controller.devfile.io/devworkspace_main_endpoint"

	openShellNotConfiguredMessage     = "no OpenShell gateway is configured in the global DevWorkspaceOperatorConfig"
	openShellClientSetupFailedMessage = "Failed to set up the OpenShell gateway client"
)

// openShellGatewayTimeout bounds the gateway calls of one reconcile. The SDK
// sets no deadline of its own, so without it a gateway that accepts a
// connection and never answers would hold a reconcile worker forever. It is a
// variable so that tests can shorten it.
var openShellGatewayTimeout = 30 * time.Second

// isOpenShellWorkload returns true when the DevWorkspace asks to run as an
// OpenShell sandbox.
func isOpenShellWorkload(workspace *common.DevWorkspaceWithConfig) bool {
	return workspace.Spec.Template.Attributes.GetString(constants.WorkloadKindAttribute, nil) == constants.WorkloadKindOpenShell
}

// reconcileOpenShell is the whole reconcile of a DevWorkspace with the
// openshell workload kind, once it has an ID and is not being deleted. It
// creates no Kubernetes workload: the sandbox is created, started and stopped
// through the OpenShell Gateway, and its spec is fixed when it is created.
func (r *DevWorkspaceReconciler) reconcileOpenShell(ctx context.Context, workspace *common.DevWorkspaceWithConfig, reqLogger logr.Logger, reconcileStatus *currentStatus) (reconcileResult reconcile.Result, err error) {
	// Stop failed workspaces, as is done for Deployment-based ones.
	if workspace.Status.Phase == devworkspacePhaseFailing && workspace.Spec.Started {
		patch := []byte(`{"spec":{"started": false}}`)
		if err := r.Client.Patch(ctx, workspace.DevWorkspace, client.RawPatch(types.MergePatchType, patch)); err != nil {
			return reconcile.Result{}, err
		}
		return reconcile.Result{Requeue: true}, nil
	}

	// Only the gateway calls use this context: the calls to the cluster keep the reconcile's own.
	gatewayCtx, cancel := context.WithTimeout(ctx, openShellGatewayTimeout)
	defer cancel()

	// A started workspace handles clientErr further down, once its status is set up.
	gateway, clientErr := r.openShellClient(gatewayCtx)
	notConfigured := errors.Is(clientErr, openshell.ErrNotConfigured)

	if !workspace.Spec.Started {
		r.removeStartedAtFromCluster(ctx, workspace, reqLogger)
		switch {
		case notConfigured:
			return r.stopOpenShellWithoutGateway(ctx, workspace, openShellNotConfiguredMessage, reqLogger, reconcileStatus)
		case clientErr != nil:
			msg := fmt.Sprintf("%s: %s", openShellClientSetupFailedMessage, clientErr)
			return r.stopOpenShellWithoutGateway(ctx, workspace, msg, reqLogger, reconcileStatus)
		}
		return r.stopOpenShell(gatewayCtx, workspace, gateway, reqLogger, reconcileStatus)
	}

	// If this is the first reconcile for a starting workspace, mark it as starting now, the same way
	// and for the same reason as for Deployment-based workspaces.
	if workspace.Status.Phase != dw.DevWorkspaceStatusStarting && workspace.Status.Phase != dw.DevWorkspaceStatusRunning {
		workspace.Status.Phase = dw.DevWorkspaceStatusStarting
		workspace.Status.Message = "Initializing DevWorkspace"
		workspace.Status.Conditions = []dw.DevWorkspaceCondition{
			{
				Type:               conditions.Started,
				Status:             corev1.ConditionTrue,
				LastTransitionTime: metav1.Time{Time: clock.Now()},
				Message:            "DevWorkspace is starting",
			},
		}
		err = r.Status().Update(ctx, workspace.DevWorkspace)
		if err == nil {
			metrics.WorkspaceStarted(workspace, reqLogger)
		}
		return reconcile.Result{}, err
	}

	reconcileStatus.phase = dw.DevWorkspaceStatusStarting
	reconcileStatus.setConditionTrue(conditions.Started, "DevWorkspace is starting")
	clusterWorkspace := &common.DevWorkspaceWithConfig{}
	clusterWorkspace.DevWorkspace = workspace.DevWorkspace.DeepCopy()
	clusterWorkspace.Config = workspace.Config

	defer func() {
		// Only check for a timeout when the reconcile itself did not fail, so that its error is kept.
		if err == nil {
			if timeoutErr := checkForOpenShellStartTimeout(clusterWorkspace); timeoutErr != nil {
				reconcileResult = r.failWorkspace(workspace, timeoutErr.Error(), metrics.ReasonInfrastructureFailure, reqLogger, reconcileStatus)
			}
		}
		if reconcileStatus.phase == dw.DevWorkspaceStatusRunning {
			// Deferred so that it runs after the status and metrics are updated, as the
			// started and running metrics are not updated once this annotation exists.
			defer r.syncStartedAtToCluster(ctx, clusterWorkspace, reqLogger)
		}
		reconcileResult, err = r.updateWorkspaceStatus(clusterWorkspace, reqLogger, reconcileStatus, reconcileResult, err)
	}()

	switch {
	case notConfigured && workspace.Status.Phase != dw.DevWorkspaceStatusRunning:
		// A workspace cannot start without a gateway, and nothing tells that one will be configured.
		return r.failWorkspace(workspace, openShellNotConfiguredMessage, metrics.ReasonBadRequest, reqLogger, reconcileStatus), nil
	case notConfigured:
		// The sandbox of a running workspace does not stop because the configuration was removed.
		retryErr := &dwerrors.RetryError{Message: openShellNotConfiguredMessage, RequeueAfter: openShellRetryRequeueInterval}
		return r.handleOpenShellStartError(workspace, retryErr, reqLogger, reconcileStatus)
	case clientErr != nil:
		// For example the ConfigMap with the gateway's CA could not be read. This says nothing
		// about the sandbox, so it is handled as a gateway that cannot be reached.
		retryErr := &dwerrors.RetryError{Err: clientErr, Message: openShellClientSetupFailedMessage, RequeueAfter: openShellRetryRequeueInterval}
		return r.handleOpenShellStartError(workspace, retryErr, reqLogger, reconcileStatus)
	}

	flattenHelpers := flatten.ResolverTools{
		WorkspaceNamespace:          workspace.Namespace,
		Context:                     ctx,
		K8sClient:                   r.Client,
		HttpClient:                  httpfactory.HttpFactory.GetHttpClient(ctx, workspace.Config.Routing),
		DefaultResourceRequirements: workspace.Config.Workspace.DefaultContainerResources,
	}
	template, variableWarnings, err := flatten.ResolveDevWorkspace(workspace.Spec.Template.DeepCopy(), workspace.Spec.Contributions, flattenHelpers)
	if err != nil {
		return r.failWorkspace(workspace, fmt.Sprintf("Error processing devfile: %s", err), metrics.ReasonBadRequest, reqLogger, reconcileStatus), nil
	}
	if variableWarnings != nil {
		reconcileStatus.addWarning(flatten.FormatVariablesWarning(variableWarnings))
	}
	reconcileStatus.setConditionTrue(conditions.DevWorkspaceResolved, "Resolved plugins and parents from DevWorkspace")

	if template.Components != nil {
		if componentErrors := devfilevalidation.ValidateComponents(template.Components); componentErrors != nil {
			return r.failWorkspace(workspace, componentErrors.Error(), metrics.ReasonBadRequest, reqLogger, reconcileStatus), nil
		}
	}
	if err := projects.ValidateAllProjects(template); err != nil {
		return r.failWorkspace(workspace, fmt.Sprintf("Invalid devfile: %s", err), metrics.ReasonBadRequest, reqLogger, reconcileStatus), nil
	}

	request, err := openshell.ToSandboxRequest(template, openShellRuntimeClassName(template, workspace.Config))
	if err != nil {
		// Every mapping error is a property of the devfile, whether or not it wraps ErrUnsupportedDevfile.
		return r.failWorkspace(workspace, err.Error(), metrics.ReasonBadRequest, reqLogger, reconcileStatus), nil
	}
	for _, dropped := range request.Dropped {
		reconcileStatus.addWarning(fmt.Sprintf("Devfile field %s is ignored by the openshell workload kind", dropped))
	}

	// Projects are cloned by the sandbox's own command. This only matters when the sandbox is
	// created, but it is done every time so that the warnings stay on the status.
	request.Spec.Environment[devfileConstants.ProjectsSourceEnvVar] = openshell.ProjectSource(request.Spec.Command, template.Projects)
	command, skippedProjects := openshell.WithProjectClone(request.Spec.Command, template.Projects)
	request.Spec.Command = command
	for _, skipped := range skippedProjects {
		reconcileStatus.addWarning(fmt.Sprintf("Not cloned into the OpenShell sandbox: %s", skipped))
	}

	// Record the names before anything is created, so that the sandbox can always be found and deleted.
	sandboxWorkspace, sandboxName := workspace.Namespace, openshell.SandboxName(workspace.Status.DevWorkspaceId)
	if recordOpenShellNames(clusterWorkspace, sandboxWorkspace, sandboxName) {
		if err := r.Update(ctx, clusterWorkspace.DevWorkspace); err != nil {
			if k8sErrors.IsConflict(err) {
				return reconcile.Result{Requeue: true}, nil
			}
			return reconcile.Result{}, err
		}
		return reconcile.Result{Requeue: true}, nil
	}

	if err := ensureOpenShellWorkspace(gatewayCtx, gateway, sandboxWorkspace); err != nil {
		return r.handleOpenShellStartError(workspace, err, reqLogger, reconcileStatus)
	}

	mainEndpoint := openShellMainEndpoint(template)
	sandbox, created, err := ensureOpenShellSandbox(gatewayCtx, gateway, workspace, request, mainEndpoint)
	if err != nil {
		return r.handleOpenShellStartError(workspace, err, reqLogger, reconcileStatus)
	}
	if created {
		reqLogger.Info("Created OpenShell sandbox", "openshellWorkspace", sandboxWorkspace, "sandbox", sandboxName)
	} else if createdFrom := sandbox.Labels[openShellTemplateHashLabel]; createdFrom != "" && createdFrom != openShellTemplateHash(workspace) {
		// A sandbox is never updated, and creating it again would delete the data under
		// SandboxProjectsRoot, so the change is only reported.
		reconcileStatus.addWarning(fmt.Sprintf("The devfile was changed after the OpenShell sandbox was created. The change is not applied, because "+
			"a sandbox is never updated: to apply it, delete the DevWorkspace and create it again, which also deletes the data under %s",
			openshell.SandboxProjectsRoot))
	}

	if recorded, ok := sandbox.Labels[openShellMainEndpointLabel]; ok && !created {
		// The sandbox exposes the endpoints of the devfile it was created from, which
		// may have been changed since.
		mainEndpoint = recorded
	}
	if created && mainEndpoint != "" {
		// The URLs of the exposed services are only returned when the sandbox is created.
		if url := sandbox.ServiceURLs[mainEndpoint]; url != "" {
			clusterWorkspace.Status.MainUrl = url
		}
	}

	switch sandbox.Status.Phase {
	case openshellv1.SandboxStopped:
		reqLogger.Info("Starting OpenShell sandbox", "sandboxPhase", sandbox.Status.Phase)
		sandbox, err = gateway.Sandboxes().Start(gatewayCtx, sandboxWorkspace, sandboxName)
		if err == nil && sandbox == nil {
			err = errNoSandboxReturned
		}
		if err != nil {
			return r.handleOpenShellStartError(workspace, mapOpenShellError(err, "Failed to start the OpenShell sandbox"), reqLogger, reconcileStatus)
		}
	}

	switch phase := sandbox.Status.Phase; phase {
	case openshellv1.SandboxReady:
		if !created {
			mainURL, warning, err := openShellMainURL(gatewayCtx, gateway, sandboxWorkspace, sandboxName, mainEndpoint)
			if err != nil {
				return r.handleOpenShellStartError(workspace, err, reqLogger, reconcileStatus)
			}
			if warning != "" {
				reconcileStatus.addWarning(warning)
			}
			clusterWorkspace.Status.MainUrl = mainURL
		}
		reconcileStatus.setConditionTrue(conditions.SandboxReady, "OpenShell sandbox is ready")
		reconcileStatus.setConditionTrue(dw.DevWorkspaceReady, "")
		reconcileStatus.phase = dw.DevWorkspaceStatusRunning
		return reconcile.Result{RequeueAfter: openShellRunningRequeueInterval}, nil

	case openshellv1.SandboxProvisioning, openshellv1.SandboxStarting,
		openshellv1.SandboxStopped, openshellv1.SandboxStopping:
		reconcileStatus.setConditionFalse(conditions.SandboxReady, waitingForSandboxMessage(phase))
		return reconcile.Result{RequeueAfter: openShellProgressRequeueInterval}, nil

	case openshellv1.SandboxError:
		msg := fmt.Sprintf("OpenShell sandbox failed: %s", openShellSandboxFailureMessage(sandbox))
		return r.failWorkspace(workspace, msg, metrics.ReasonBadRequest, reqLogger, reconcileStatus), nil

	case openshellv1.SandboxCompleted:
		msg := "sandbox process exited"
		if sandbox.Status.ExitCode != nil {
			msg = fmt.Sprintf("%s with exit code %d", msg, *sandbox.Status.ExitCode)
		}
		return r.failWorkspace(workspace, msg, metrics.ReasonBadRequest, reqLogger, reconcileStatus), nil

	default:
		// Deleting, Unknown, and any phase a newer gateway may report.
		reconcileStatus.addWarning(fmt.Sprintf("OpenShell sandbox is in phase %q", phase))
		reconcileStatus.setConditionFalse(conditions.SandboxReady, waitingForSandboxMessage(phase))
		return reconcile.Result{RequeueAfter: openShellProgressRequeueInterval}, nil
	}
}

// checkForOpenShellStartTimeout returns an error when the workspace has been
// starting for longer than the configured progress timeout.
//
// Unlike checkForStartTimeout it counts from the moment the start began, not
// from the last change of a condition. The message of the SandboxReady
// condition changes whenever the gateway cannot be reached for a moment, and
// each change would begin the timeout again, so a sandbox that never becomes
// ready, for example because its image cannot be pulled, would keep the
// workspace starting forever.
//
// A running workspace is starting again when the gateway reports that its
// sandbox is no longer ready. The timeout then counts from that moment, so
// that a workspace that was started long ago is not failed at once. A running
// workspace whose gateway cannot be reached stays running and never gets here:
// see handleOpenShellStartError.
func checkForOpenShellStartTimeout(workspace *common.DevWorkspaceWithConfig) error {
	if workspace.Status.Phase != dw.DevWorkspaceStatusStarting {
		return nil
	}
	timeout, err := time.ParseDuration(workspace.Config.Workspace.ProgressTimeout)
	if err != nil {
		return fmt.Errorf("invalid duration specified for timeout: %w", err)
	}
	started := conditions.GetConditionByType(workspace.Status.Conditions, conditions.Started)
	if started == nil || started.Status != corev1.ConditionTrue || started.LastTransitionTime.IsZero() {
		return nil
	}
	// The Ready condition is added when the sandbox first becomes ready, and is removed when the
	// workspace is started again. While the workspace is starting it is Unknown, and its transition
	// time is the moment the workspace stopped running.
	ready := conditions.GetConditionByType(workspace.Status.Conditions, dw.DevWorkspaceReady)
	countFrom := started.LastTransitionTime
	if ready != nil {
		countFrom = ready.LastTransitionTime
	}
	if !countFrom.Add(timeout).Before(clock.Now()) {
		return nil
	}
	lastStep := "no status was reported for the sandbox"
	sandboxReady := conditions.GetConditionByType(workspace.Status.Conditions, conditions.SandboxReady)
	if sandboxReady != nil && sandboxReady.Message != "" {
		lastStep = "last status: " + sandboxReady.Message
	}
	if ready != nil {
		return fmt.Errorf("OpenShell sandbox stopped being ready and did not become ready again within %s (%s)",
			workspace.Config.Workspace.ProgressTimeout, lastStep)
	}
	notReady := fmt.Sprintf("OpenShell sandbox was not ready after %s (%s)", workspace.Config.Workspace.ProgressTimeout, lastStep)
	if sandboxReady != nil && sandboxReady.Message == waitingForSandboxMessage(openshellv1.SandboxProvisioning) {
		// The gateway reports a sandbox that cannot start as provisioning, without a reason.
		return fmt.Errorf("%s; the OpenShell gateway does not report why a sandbox does not start: "+
			"check that the image exists and can be pulled", notReady)
	}
	return errors.New(notReady)
}

// waitingForSandboxMessage returns the message of the SandboxReady condition
// while the sandbox is in a phase that is not ready yet.
func waitingForSandboxMessage(phase openshellv1.SandboxPhase) string {
	return fmt.Sprintf("Waiting for the OpenShell sandbox: %s", phase)
}

// openShellClient returns the gateway client for the gateway in the global
// operator configuration.
//
// Tokens for the gateway are requested from the OIDC issuer with an HTTP client
// built from the global routing configuration, so the issuer is verified
// against the CA bundle in routing.tlsCertificateConfigmapRef and reached
// through the configured proxy. Like the gateway itself, this is taken from the
// global configuration only: a configuration that a workspace references
// cannot add certificate authorities for the issuer.
func (r *DevWorkspaceReconciler) openShellClient(ctx context.Context) (openshellv1.ClientInterface, error) {
	if r.OpenShell == nil {
		return nil, openshell.ErrNotConfigured
	}
	globalConfig := wkspConfig.GetGlobalConfig()
	issuerHTTPClient := httpfactory.HttpFactory.GetHttpClient(ctx, globalConfig.Routing)
	gateway, err := r.OpenShell.Get(ctx, globalConfig.OpenShell, issuerHTTPClient)
	if err != nil {
		return nil, err
	}
	if gateway == nil {
		return nil, openshell.ErrNotConfigured
	}
	return gateway, nil
}

// stopOpenShellWithoutGateway is the reconcile of a workspace that is not
// started while there is no gateway client, for the given reason. A workspace
// that cannot have a sandbox is stopped as usual. For any other one the sandbox
// can neither be stopped nor looked at, so the status keeps what was last
// known, says so in a warning, and is never changed to say that the sandbox is
// stopped.
func (r *DevWorkspaceReconciler) stopOpenShellWithoutGateway(ctx context.Context, workspace *common.DevWorkspaceWithConfig, reason string, logger logr.Logger, reconcileStatus *currentStatus) (reconcile.Result, error) {
	if _, _, mayExist := openShellSandboxNames(workspace, logger); !mayExist {
		// Without a sandbox the gateway is not needed, and is not used.
		return r.stopOpenShell(ctx, workspace, nil, logger, reconcileStatus)
	}

	status := currentStatus{phase: dw.DevWorkspaceStatusStopping}
	status.warningConditions = reconcileStatus.warningConditions
	failedCondition := conditions.GetConditionByType(workspace.Status.Conditions, dw.DevWorkspaceFailedStart)
	switch workspace.Status.Phase {
	case dw.DevWorkspaceStatusStopped:
		status.phase = dw.DevWorkspaceStatusStopped
		status.setConditionFalse(conditions.Started, "Workspace is stopped")
	case dw.DevWorkspaceStatusFailed:
		status.phase = dw.DevWorkspaceStatusFailed
		status.setConditionFalse(conditions.Started, "Workspace stopped due to error")
	case devworkspacePhaseFailing:
		status.phase = devworkspacePhaseFailing
	}
	if failedCondition != nil && status.phase != dw.DevWorkspaceStatusStopping && status.phase != dw.DevWorkspaceStatusStopped {
		status.setCondition(dw.DevWorkspaceFailedStart, *failedCondition)
	}
	msg := fmt.Sprintf("The OpenShell sandbox can be neither stopped nor checked, and may be running: %s", reason)
	logger.Info(msg)
	status.addWarning(msg)
	return r.updateWorkspaceStatus(workspace, logger, &status, reconcile.Result{RequeueAfter: openShellFinalizeRetryRequeueInterval}, nil)
}

// handleOpenShellStartError turns an error from the gateway into the result of
// a reconcile of a started workspace.
//
// A running workspace stays running, with a warning, while the gateway cannot
// be asked about its sandbox, whether the gateway does not answer or the client
// for it cannot be set up: the sandbox does not need the gateway's API to keep
// running, and failing the workspace would stop it once the gateway is back.
// Only a sandbox that the gateway reports as not ready can fail a running
// workspace.
func (r *DevWorkspaceReconciler) handleOpenShellStartError(workspace *common.DevWorkspaceWithConfig, err error, logger logr.Logger, status *currentStatus) (reconcile.Result, error) {
	switch gatewayErr := err.(type) {
	case *dwerrors.RetryError:
		logger.Info(gatewayErr.Error())
		if workspace.Status.Phase == dw.DevWorkspaceStatusRunning {
			status.phase = dw.DevWorkspaceStatusRunning
			status.setConditionTrue(conditions.SandboxReady, "OpenShell sandbox was ready when the gateway could last be asked")
			status.setConditionTrue(dw.DevWorkspaceReady, "")
			status.addWarning(fmt.Sprintf("The OpenShell sandbox cannot be checked: %s", gatewayErr.Error()))
			return reconcile.Result{RequeueAfter: gatewayErr.RequeueAfter}, nil
		}
		status.setConditionFalse(conditions.SandboxReady, gatewayErr.Error())
		return reconcile.Result{RequeueAfter: gatewayErr.RequeueAfter}, nil
	case *dwerrors.FailError:
		return r.failWorkspace(workspace, gatewayErr.Error(), metrics.ReasonInfrastructureFailure, logger, status), nil
	default:
		return reconcile.Result{}, err
	}
}

// stopOpenShell stops the sandbox of a workspace that is not started. The
// sandbox and the data under SandboxProjectsRoot are kept.
func (r *DevWorkspaceReconciler) stopOpenShell(ctx context.Context, workspace *common.DevWorkspaceWithConfig, gateway openshellv1.ClientInterface, logger logr.Logger, reconcileStatus *currentStatus) (reconcile.Result, error) {
	status := currentStatus{phase: dw.DevWorkspaceStatusStopping}
	status.warningConditions = reconcileStatus.warningConditions
	// Keep the failure of a workspace that is stopped because it failed.
	failed := workspace.Status.Phase == devworkspacePhaseFailing || workspace.Status.Phase == dw.DevWorkspaceStatusFailed
	if failed {
		status.phase = workspace.Status.Phase
		if failedCondition := conditions.GetConditionByType(workspace.Status.Conditions, dw.DevWorkspaceFailedStart); failedCondition != nil {
			status.setCondition(dw.DevWorkspaceFailedStart, *failedCondition)
		}
	}

	stopped, err := r.doStopOpenShell(ctx, workspace, gateway, logger)
	if err != nil {
		switch gatewayErr := err.(type) {
		case *dwerrors.RetryError:
			logger.Info(gatewayErr.Error())
			status.addWarning(gatewayErr.Error())
			return r.updateWorkspaceStatus(workspace, logger, &status, reconcile.Result{RequeueAfter: gatewayErr.RequeueAfter}, nil)
		case *dwerrors.FailError:
			// The sandbox may still be running, and the status has to say so.
			logger.Info(gatewayErr.Error())
			status.phase = dw.DevWorkspaceStatusFailed
			status.setConditionTrueWithReason(dw.DevWorkspaceFailedStart, gatewayErr.Error(), string(metrics.ReasonInfrastructureFailure))
			status.setConditionFalse(conditions.Started, "Workspace stopped due to error")
			return r.updateWorkspaceStatus(workspace, logger, &status, reconcile.Result{}, nil)
		default:
			return reconcile.Result{}, err
		}
	}

	if !stopped {
		return r.updateWorkspaceStatus(workspace, logger, &status, reconcile.Result{RequeueAfter: openShellProgressRequeueInterval}, nil)
	}
	if failed {
		status.phase = dw.DevWorkspaceStatusFailed
		status.setConditionFalse(conditions.Started, "Workspace stopped due to error")
	} else {
		status.phase = dw.DevWorkspaceStatusStopped
		status.setConditionFalse(conditions.Started, "Workspace is stopped")
	}
	if stoppedBy, ok := workspace.Annotations[constants.DevWorkspaceStopReasonAnnotation]; ok {
		logger.Info("Workspace stopped with reason", "stopped-by", stoppedBy)
	}
	return r.updateWorkspaceStatus(workspace, logger, &status, reconcile.Result{}, nil)
}

// doStopOpenShell asks the gateway to stop the workspace's sandbox and reports
// whether it is stopped. Errors are those of mapOpenShellError.
func (r *DevWorkspaceReconciler) doStopOpenShell(ctx context.Context, workspace *common.DevWorkspaceWithConfig, gateway openshellv1.ClientInterface, logger logr.Logger) (stopped bool, err error) {
	sandboxWorkspace, sandboxName, mayExist := openShellSandboxNames(workspace, logger)
	if !mayExist {
		return true, nil
	}

	sandbox, err := gateway.Sandboxes().Get(ctx, sandboxWorkspace, sandboxName)
	if err != nil {
		if openshellv1.IsNotFound(err) {
			return true, nil
		}
		return false, mapOpenShellError(err, "Failed to get the OpenShell sandbox")
	}
	if sandbox == nil {
		return false, mapOpenShellError(errNoSandboxReturned, "Failed to get the OpenShell sandbox")
	}
	if !ownsOpenShellSandbox(workspace, sandbox) {
		logger.Info("Not stopping an OpenShell sandbox that was not created for this DevWorkspace",
			"openshellWorkspace", sandboxWorkspace, "sandbox", sandboxName)
		return true, nil
	}

	switch phase := sandbox.Status.Phase; phase {
	case openshellv1.SandboxReady, openshellv1.SandboxProvisioning, openshellv1.SandboxStarting,
		openshellv1.SandboxError, openshellv1.SandboxCompleted:
		logger.Info("Stopping OpenShell sandbox", "sandboxPhase", phase)
		stoppedSandbox, err := gateway.Sandboxes().Stop(ctx, sandboxWorkspace, sandboxName)
		if err != nil {
			if openshellv1.IsNotFound(err) {
				return true, nil
			}
			terminal := phase == openshellv1.SandboxError || phase == openshellv1.SandboxCompleted
			if terminal && openshellv1.IsConflict(err) {
				// Nothing is running in a sandbox that failed or exited, so a gateway
				// that refuses to stop it leaves nothing to wait for.
				logger.Info("The OpenShell gateway refused to stop a sandbox that is not running; treating it as stopped",
					"sandboxPhase", phase, "error", err.Error())
				return true, nil
			}
			return false, mapOpenShellError(err, "Failed to stop the OpenShell sandbox")
		}
		if stoppedSandbox == nil {
			return false, nil
		}
		sandbox = stoppedSandbox
	}

	switch sandbox.Status.Phase {
	case openshellv1.SandboxStopped:
		return true, nil
	default:
		return false, nil
	}
}

// openShellSandboxNames returns the OpenShell workspace and sandbox of a
// DevWorkspace, and whether the sandbox may exist. It may exist once the
// DevWorkspace has the cleanup finalizer, which is added before a sandbox is
// created.
//
// The names are fixed: the DevWorkspace's namespace, and the name
// openshell.SandboxName derives from its ID. The annotations only record them
// for users and tools. Whoever can edit the DevWorkspace can change or remove
// them, which must neither point the operator at somebody else's sandbox nor
// make it leave this one behind.
func openShellSandboxNames(workspace *common.DevWorkspaceWithConfig, logger logr.Logger) (sandboxWorkspace, sandboxName string, mayExist bool) {
	sandboxWorkspace, sandboxName = workspace.Namespace, openshell.SandboxName(workspace.Status.DevWorkspaceId)
	if !controllerutil.ContainsFinalizer(workspace, constants.OpenShellCleanupFinalizer) || workspace.Status.DevWorkspaceId == "" {
		return sandboxWorkspace, sandboxName, false
	}
	recordedWorkspace := workspace.Annotations[constants.OpenShellWorkspaceAnnotation]
	recordedSandbox := workspace.Annotations[constants.OpenShellSandboxAnnotation]
	if recordedWorkspace != sandboxWorkspace || recordedSandbox != sandboxName {
		logger.Info("Ignoring OpenShell annotations that do not name this DevWorkspace's own sandbox",
			constants.OpenShellWorkspaceAnnotation, recordedWorkspace, constants.OpenShellSandboxAnnotation, recordedSandbox,
			"openshellWorkspace", sandboxWorkspace, "sandbox", sandboxName)
	}
	return sandboxWorkspace, sandboxName, true
}

// recordOpenShellNames puts the cleanup finalizer and the two name annotations
// on the workspace, and removes the reason the workspace was last stopped for.
// It returns true when the object changed and has to be updated.
func recordOpenShellNames(workspace *common.DevWorkspaceWithConfig, sandboxWorkspace, sandboxName string) (changed bool) {
	if !controllerutil.ContainsFinalizer(workspace, constants.OpenShellCleanupFinalizer) {
		controllerutil.AddFinalizer(workspace, constants.OpenShellCleanupFinalizer)
		changed = true
	}
	if workspace.Annotations == nil {
		workspace.Annotations = map[string]string{}
	}
	if workspace.Annotations[constants.OpenShellWorkspaceAnnotation] != sandboxWorkspace {
		workspace.Annotations[constants.OpenShellWorkspaceAnnotation] = sandboxWorkspace
		changed = true
	}
	if workspace.Annotations[constants.OpenShellSandboxAnnotation] != sandboxName {
		workspace.Annotations[constants.OpenShellSandboxAnnotation] = sandboxName
		changed = true
	}
	if _, ok := workspace.Annotations[constants.DevWorkspaceStopReasonAnnotation]; ok {
		delete(workspace.Annotations, constants.DevWorkspaceStopReasonAnnotation)
		changed = true
	}
	return changed
}

// ensureOpenShellWorkspace creates the OpenShell workspace when it does not
// exist. It is never deleted. Errors are those of mapOpenShellError.
func ensureOpenShellWorkspace(ctx context.Context, gateway openshellv1.ClientInterface, name string) error {
	_, err := gateway.Workspaces().Get(ctx, name)
	if err == nil {
		return nil
	}
	if !openshellv1.IsNotFound(err) {
		return mapOpenShellError(err, fmt.Sprintf("Failed to get OpenShell workspace %s", name))
	}

	labels := map[string]string{openShellCreatedByLabel: "devworkspace-operator"}
	if _, err := gateway.Workspaces().Create(ctx, name, labels); err != nil && !openshellv1.IsAlreadyExists(err) {
		if openshellv1.IsPermissionDenied(err) {
			return &dwerrors.FailError{
				Err:     err,
				Message: fmt.Sprintf("the operator may not create OpenShell workspace %s; ask an administrator to create it", name),
			}
		}
		return mapOpenShellError(err, fmt.Sprintf("Failed to create OpenShell workspace %s", name))
	}
	return nil
}

// ensureOpenShellSandbox returns the workspace's sandbox, creating it from
// request when it does not exist. An existing sandbox is returned as it is:
// its spec is never updated. mainEndpoint, when not empty, is recorded on a new
// sandbox as the endpoint that gives the workspace's main URL. A new sandbox
// also gets the creator label of the DevWorkspace. These labels are kept by the
// gateway and are not set on the pods of the sandbox. Errors are those of
// mapOpenShellError.
func ensureOpenShellSandbox(ctx context.Context, gateway openshellv1.ClientInterface, workspace *common.DevWorkspaceWithConfig, request *openshell.SandboxRequest, mainEndpoint string) (sandbox *openshellv1.Sandbox, created bool, err error) {
	sandboxWorkspace, sandboxName := workspace.Namespace, openshell.SandboxName(workspace.Status.DevWorkspaceId)

	sandbox, err = gateway.Sandboxes().Get(ctx, sandboxWorkspace, sandboxName)
	if openshellv1.IsNotFound(err) {
		labels := map[string]string{
			openShellNamespaceLabel:         workspace.Namespace,
			constants.DevWorkspaceNameLabel: workspace.Name,
			constants.DevWorkspaceIDLabel:   workspace.Status.DevWorkspaceId,
			openShellTemplateHashLabel:      openShellTemplateHash(workspace),
		}
		if mainEndpoint != "" {
			labels[openShellMainEndpointLabel] = mainEndpoint
		}
		if creator := workspace.Labels[constants.DevWorkspaceCreatorLabel]; creator != "" {
			labels[constants.DevWorkspaceCreatorLabel] = creator
		}
		var createOptions []openshellv1.CreateOptions
		if len(request.ServiceExposures) > 0 {
			createOptions = append(createOptions, openshellv1.CreateOptions{ServiceExposures: request.ServiceExposures})
		}
		sandbox, err = gateway.Sandboxes().Create(ctx, sandboxWorkspace, sandboxName, request.Spec, labels, createOptions...)
		switch {
		case err == nil:
			created = true
		case openshellv1.IsAlreadyExists(err):
			sandbox, err = gateway.Sandboxes().Get(ctx, sandboxWorkspace, sandboxName)
			if err != nil {
				return nil, false, mapOpenShellError(err, "Failed to get the OpenShell sandbox")
			}
		default:
			return nil, false, mapOpenShellError(err, "Failed to create the OpenShell sandbox")
		}
	} else if err != nil {
		return nil, false, mapOpenShellError(err, "Failed to get the OpenShell sandbox")
	}
	if sandbox == nil {
		return nil, false, mapOpenShellError(errNoSandboxReturned, "Failed to get the OpenShell sandbox")
	}
	if !created && !ownsOpenShellSandbox(workspace, sandbox) {
		return nil, false, &dwerrors.FailError{Message: fmt.Sprintf("sandbox %s in OpenShell workspace %s was not created for this DevWorkspace: "+
			"its label %s is %q", sandboxName, sandboxWorkspace, constants.DevWorkspaceIDLabel, sandbox.Labels[constants.DevWorkspaceIDLabel])}
	}
	return sandbox, created, nil
}

// ownsOpenShellSandbox returns true when the sandbox has the label that the
// operator puts on the sandbox it creates for the DevWorkspace. A sandbox that
// only has the DevWorkspace's sandbox name is not used, stopped or deleted.
func ownsOpenShellSandbox(workspace *common.DevWorkspaceWithConfig, sandbox *openshellv1.Sandbox) bool {
	return sandbox.Labels[constants.DevWorkspaceIDLabel] == workspace.Status.DevWorkspaceId
}

// openShellTemplateHash returns a hash of the template and the contributions
// of the DevWorkspace, in a form that fits a label value. It tells whether the
// devfile was changed after the sandbox was created.
func openShellTemplateHash(workspace *common.DevWorkspaceWithConfig) string {
	// Marshalling these types cannot fail, and map keys are sorted.
	content, _ := json.Marshal(struct {
		Template      dw.DevWorkspaceTemplateSpec
		Contributions []dw.ComponentContribution
	}{workspace.Spec.Template, workspace.Spec.Contributions})
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:16])
}

// errNoSandboxReturned is the error for a call that succeeds without a sandbox.
var errNoSandboxReturned = errors.New("the OpenShell gateway returned no sandbox")

// mapOpenShellError classifies an error from the gateway: a *dwerrors.FailError
// for one that will not go away on its own, and a *dwerrors.RetryError for
// anything else. An error that is not known is therefore shown in the status
// of the workspace, and a start that keeps failing ends with the progress timeout.
func mapOpenShellError(err error, action string) error {
	switch {
	case err == nil:
		return nil
	case openshellv1.IsUnimplemented(err):
		return &dwerrors.FailError{
			Err:     err,
			Message: action + " (the gateway does not implement the call; the OpenShell SDK used by the operator and the gateway versions may not match)",
		}
	case openshellv1.IsInvalidArgument(err), openshellv1.IsPermissionDenied(err):
		return &dwerrors.FailError{Err: err, Message: action}
	default:
		return &dwerrors.RetryError{Err: err, Message: action, RequeueAfter: openShellRetryRequeueInterval}
	}
}

// openShellRuntimeClassName returns the runtime class for the sandbox: the
// DevWorkspace attribute when set, else the one in the operator configuration,
// as for Deployment-based workspaces.
func openShellRuntimeClassName(template *dw.DevWorkspaceTemplateSpec, config *controllerv1alpha1.OperatorConfiguration) string {
	if template.Attributes.Exists(constants.RuntimeClassNameAttribute) {
		if runtimeClassName := template.Attributes.GetString(constants.RuntimeClassNameAttribute, nil); runtimeClassName != "" {
			return runtimeClassName
		}
	}
	if config != nil && config.Workspace != nil && config.Workspace.RuntimeClassName != nil {
		return *config.Workspace.RuntimeClassName
	}
	return ""
}

// openShellMainEndpoint returns the name of the endpoint whose URL is the
// workspace's main URL: the one with the main type, as for Deployment-based
// workspaces, else the first one. It returns "" when there are no endpoints.
func openShellMainEndpoint(template *dw.DevWorkspaceTemplateSpec) string {
	first := ""
	for _, component := range template.Components {
		if component.Container == nil {
			continue
		}
		for _, endpoint := range component.Container.Endpoints {
			if endpoint.Attributes.GetString(string(controllerv1alpha1.TypeEndpointAttribute), nil) == string(controllerv1alpha1.MainEndpointType) {
				return endpoint.Name
			}
			if first == "" {
				first = endpoint.Name
			}
		}
	}
	return first
}

// openShellMainURL asks the gateway for the URL of the main endpoint of an
// existing sandbox. A sandbox that does not expose the endpoint gives an empty
// URL and a warning. Errors are those of mapOpenShellError.
func openShellMainURL(ctx context.Context, gateway openshellv1.ClientInterface, sandboxWorkspace, sandboxName, endpointName string) (mainURL, warning string, err error) {
	if endpointName == "" {
		return "", "", nil
	}
	service, err := gateway.Services().Get(ctx, sandboxWorkspace, sandboxName, endpointName)
	if err != nil {
		if openshellv1.IsNotFound(err) {
			return "", fmt.Sprintf("Endpoint %s is not exposed by the OpenShell sandbox", endpointName), nil
		}
		return "", "", mapOpenShellError(err, fmt.Sprintf("Failed to get the URL of endpoint %s", endpointName))
	}
	if service == nil {
		return "", "", nil
	}
	return service.URL, "", nil
}

// openShellSandboxFailureMessage returns why a sandbox is in the Error phase,
// from its conditions.
func openShellSandboxFailureMessage(sandbox *openshellv1.Sandbox) string {
	message := ""
	for _, condition := range sandbox.Status.Conditions {
		if condition.Message == "" {
			continue
		}
		text := condition.Message
		if condition.Reason != "" {
			text = fmt.Sprintf("%s: %s", condition.Reason, condition.Message)
		}
		// A condition that is not true is the one that explains a failure; the last
		// one wins, and any message is better than none.
		if condition.Status != string(metav1.ConditionTrue) || message == "" {
			message = text
		}
	}
	if message == "" {
		return "the sandbox is in the Error phase"
	}
	return message
}

// finalizeOpenShell deletes the sandbox of a DevWorkspace that is being
// deleted, and removes the cleanup finalizer once the sandbox is gone. The
// OpenShell workspace is never deleted, even when this was its last sandbox.
func (r *DevWorkspaceReconciler) finalizeOpenShell(ctx context.Context, log logr.Logger, workspace *common.DevWorkspaceWithConfig, finalizeStatus *currentStatus) (reconcile.Result, error) {
	sandboxWorkspace, sandboxName, mayExist := openShellSandboxNames(workspace, log)

	if workspace.Annotations[constants.OpenShellSkipCleanupAnnotation] == "true" {
		log.Info("WARNING: skipping OpenShell sandbox cleanup because the DevWorkspace has the skip annotation; the sandbox may be orphaned",
			"annotation", constants.OpenShellSkipCleanupAnnotation, "openshellWorkspace", sandboxWorkspace, "sandbox", sandboxName)
		return r.removeOpenShellFinalizer(ctx, workspace)
	}
	if !mayExist {
		log.Info("No OpenShell sandbox was created; clearing finalizer")
		return r.removeOpenShellFinalizer(ctx, workspace)
	}

	skipHint := fmt.Sprintf("to delete the DevWorkspace without deleting sandbox %s in OpenShell workspace %s, set annotation %s to \"true\"",
		sandboxName, sandboxWorkspace, constants.OpenShellSkipCleanupAnnotation)

	// Only the gateway calls use this context.
	gatewayCtx, cancel := context.WithTimeout(ctx, openShellGatewayTimeout)
	defer cancel()

	gateway, err := r.openShellClient(gatewayCtx)
	if err != nil {
		msg := fmt.Sprintf("Cannot delete the OpenShell sandbox: %s; %s", err, skipHint)
		if errors.Is(err, openshell.ErrNotConfigured) {
			msg = fmt.Sprintf("Cannot delete the OpenShell sandbox: %s; %s", openShellNotConfiguredMessage, skipHint)
		}
		log.Info(msg)
		finalizeStatus.setConditionFalse(conditions.SandboxReady, msg)
		return reconcile.Result{RequeueAfter: openShellFinalizeRetryRequeueInterval}, nil
	}

	existing, err := gateway.Sandboxes().Get(gatewayCtx, sandboxWorkspace, sandboxName)
	switch {
	case openshellv1.IsNotFound(err):
		log.Info("OpenShell sandbox deleted; clearing finalizer")
		return r.removeOpenShellFinalizer(ctx, workspace)
	case err == nil && existing != nil && !ownsOpenShellSandbox(workspace, existing):
		log.Info("Not deleting an OpenShell sandbox that was not created for this DevWorkspace; clearing finalizer",
			"openshellWorkspace", sandboxWorkspace, "sandbox", sandboxName)
		return r.removeOpenShellFinalizer(ctx, workspace)
	case err == nil:
		_, err = gateway.Sandboxes().Delete(gatewayCtx, sandboxWorkspace, sandboxName, openshellv1.DeleteOptions{AllowMissing: true})
	}
	if err == nil || openshellv1.IsNotFound(err) {
		_, err = gateway.Sandboxes().Get(gatewayCtx, sandboxWorkspace, sandboxName)
		if err == nil {
			finalizeStatus.setConditionFalse(conditions.SandboxReady, "waiting for the OpenShell sandbox to be deleted")
			return reconcile.Result{RequeueAfter: openShellProgressRequeueInterval}, nil
		}
		if openshellv1.IsNotFound(err) {
			log.Info("OpenShell sandbox deleted; clearing finalizer")
			return r.removeOpenShellFinalizer(ctx, workspace)
		}
	}

	// The gateway cannot be reached, or refuses the request. Either way the sandbox may
	// still exist, so the finalizer stays and deletion is tried again.
	gatewayAddress := ""
	if openShellConfig := wkspConfig.GetGlobalConfig().OpenShell; openShellConfig != nil {
		gatewayAddress = openShellConfig.GatewayAddress
	}
	msg := fmt.Sprintf("Failed to delete the OpenShell sandbox through gateway %s: %s; deletion will be retried, or %s", gatewayAddress, err, skipHint)
	log.Info(msg)
	finalizeStatus.setConditionFalse(conditions.SandboxReady, msg)
	return reconcile.Result{RequeueAfter: openShellFinalizeRetryRequeueInterval}, nil
}

func (r *DevWorkspaceReconciler) removeOpenShellFinalizer(ctx context.Context, workspace *common.DevWorkspaceWithConfig) (reconcile.Result, error) {
	controllerutil.RemoveFinalizer(workspace, constants.OpenShellCleanupFinalizer)
	return reconcile.Result{}, r.Update(ctx, workspace.DevWorkspace)
}
