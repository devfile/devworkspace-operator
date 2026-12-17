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

package devworkspacerouting

import (
	"context"
	"errors"
	"fmt"
	"time"

	dwv2 "github.com/devfile/api/v2/pkg/apis/workspaces/v1alpha2"
	"github.com/go-logr/logr"
	"github.com/google/go-cmp/cmp"
	routeV1 "github.com/openshift/api/route/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	k8sErrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	gwapiv1 "sigs.k8s.io/gateway-api/apis/v1"

	controllerv1alpha1 "github.com/devfile/devworkspace-operator/apis/controller/v1alpha1"
	"github.com/devfile/devworkspace-operator/controllers/controller/devworkspacerouting/solvers"
	maputils "github.com/devfile/devworkspace-operator/internal/map"
	"github.com/devfile/devworkspace-operator/pkg/config"
	"github.com/devfile/devworkspace-operator/pkg/constants"
	"github.com/devfile/devworkspace-operator/pkg/infrastructure"
	"github.com/devfile/devworkspace-operator/pkg/provision/sync"
)

var (
	NoSolversEnabled = errors.New("reconciler does not define SolverGetter")
)

const devWorkspaceRoutingFinalizer = "devworkspacerouting.controller.devfile.io"

// DevWorkspaceRoutingReconciler reconciles a DevWorkspaceRouting object
type DevWorkspaceRoutingReconciler struct {
	client.Client
	NonCachingClient client.Client
	Log              logr.Logger
	Scheme           *runtime.Scheme
	// SolverGetter will be used to get solvers for a particular devWorkspaceRouting
	SolverGetter solvers.RoutingSolverGetter
	// Enable additional debug logging
	DebugLogging bool
}

// +kubebuilder:rbac:groups=controller.devfile.io,resources=devworkspaceroutings,verbs=*
// +kubebuilder:rbac:groups=controller.devfile.io,resources=devworkspaceroutings/status,verbs=get;update;patch
// +kubebuilder:rbac:groups="",resources=services,verbs=*
// +kubebuilder:rbac:groups=networking.k8s.io,resources=ingresses,verbs=*
// +kubebuilder:rbac:groups=route.openshift.io,resources=routes,verbs=*
// +kubebuidler:rbac:groups=route.openshift.io,resources=routes/status,verbs=get,list,watch
// +kubebuilder:rbac:groups=route.openshift.io,resources=routes/custom-host,verbs=create
// +kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=httproutes,verbs=get;list;watch;create;update;patch;delete

func (r *DevWorkspaceRoutingReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	reqLogger := r.Log.WithValues("Request.Namespace", req.Namespace, "Request.Name", req.Name)

	// Fetch the DevWorkspaceRouting instance
	instance := &controllerv1alpha1.DevWorkspaceRouting{}
	err := r.Get(ctx, req.NamespacedName, instance)
	if err != nil {
		if k8sErrors.IsNotFound(err) {
			// Request object not found, could have been deleted after reconcile request.
			// Owned objects are automatically garbage collected. For additional cleanup logic use finalizers.
			// Return and don't requeue
			return reconcile.Result{}, nil
		}
		// Error reading the object - requeue the request.
		return reconcile.Result{}, err
	}

	reqLogger = reqLogger.WithValues(constants.DevWorkspaceIDLoggerKey, instance.Spec.DevWorkspaceId)
	reqLogger.Info("Reconciling DevWorkspaceRouting")

	if instance.Spec.RoutingClass == "" {
		return reconcile.Result{}, r.markRoutingFailed(ctx, instance, "DevWorkspaceRouting requires field routingClass to be set")
	}

	// Solvers need fresh Service ownership data, including Services excluded from the cache.
	if r.NonCachingClient == nil {
		return reconcile.Result{}, fmt.Errorf("non-caching client is not configured")
	}
	solverAPI := r.NonCachingClient
	solver, err := r.SolverGetter.GetSolver(solverAPI, instance.Spec.RoutingClass)
	if err != nil {
		if errors.Is(err, solvers.RoutingNotSupported) {
			reqLogger.Info("Routing class not supported by this controller, skipping reconciliation", "routingClass", instance.Spec.RoutingClass)
			return reconcile.Result{}, nil
		}
		return reconcile.Result{}, r.markRoutingFailed(ctx, instance, fmt.Sprintf("Invalid routingClass for DevWorkspace: %s", err))
	}

	// Check if the DevWorkspaceRouting instance is marked to be deleted, which is
	// indicated by the deletion timestamp being set.
	if instance.GetDeletionTimestamp() != nil {
		reqLogger.Info("Finalizing DevWorkspaceRouting")
		return reconcile.Result{}, r.finalize(solver, instance)
	}

	if instance.Annotations != nil && instance.Annotations[constants.DevWorkspaceStartedStatusAnnotation] == "false" {
		if err := r.setStatusStopped(ctx, instance); err != nil {
			return reconcile.Result{}, err
		}
		return reconcile.Result{}, nil
	}

	// Generated by Codex
	if instance.Status.Phase == controllerv1alpha1.RoutingFailed {
		if instance.Status.ObservedGeneration == instance.Generation {
			return reconcile.Result{}, nil
		}
		instance.Status.PodAdditions = nil
		instance.Status.ExposedEndpoints = nil
		if err := r.reconcileStatus(ctx, instance, nil, nil, false, "Retrying routing after spec change"); err != nil {
			return reconcile.Result{}, err
		}
	}

	// Add finalizer for this CR if not already present
	if err := r.setFinalizer(reqLogger, solver, instance); err != nil {
		return reconcile.Result{}, err
	}

	workspaceMeta := solvers.DevWorkspaceMetadata{
		DevWorkspaceId:         instance.Spec.DevWorkspaceId,
		DevWorkspaceName:       workspaceName(instance),
		DevWorkspaceRoutingUID: instance.UID,
		Namespace:              instance.Namespace,
		PodSelector:            instance.Spec.PodSelector,
	}

	restrictedAccess, setRestrictedAccess := instance.Annotations[constants.DevWorkspaceRestrictedAccessAnnotation]
	routingObjects, err := solver.GetSpecObjects(ctx, instance, workspaceMeta)
	if err != nil {
		var notReady *solvers.RoutingNotReady
		if errors.As(err, &notReady) {
			duration := notReady.Retry
			if duration.Milliseconds() == 0 {
				duration = 1 * time.Second
			}
			reqLogger.Info("controller not ready for devworkspace routing. Retrying", "DelayMs", duration.Milliseconds())
			return reconcile.Result{RequeueAfter: duration}, r.reconcileStatus(ctx, instance, nil, nil, false, "Waiting for DevWorkspaceRouting controller to be ready")
		}

		var invalid *solvers.RoutingInvalid
		if errors.As(err, &invalid) {
			reqLogger.Error(invalid, "routing controller considers routing invalid")
			return reconcile.Result{}, r.markRoutingFailed(ctx, instance, fmt.Sprintf("Unable to provision networking for DevWorkspace: %s", invalid))
		}

		var conflict *solvers.ServiceConflictError
		if errors.As(err, &conflict) {
			reqLogger.Error(conflict, "Routing controller detected a service conflict", "endpointName", conflict.EndpointName, "workspaceName", conflict.WorkspaceName)
			return reconcile.Result{}, r.markRoutingFailed(ctx, instance, fmt.Sprintf("Unable to provision networking for DevWorkspace: %s", conflict))
		}

		var duplicate *solvers.DuplicateEndpointError
		if errors.As(err, &duplicate) {
			reqLogger.Error(duplicate, "Routing controller detected a duplicate endpoint name", "endpointName", duplicate.EndpointName)
			return reconcile.Result{}, r.markRoutingFailed(ctx, instance, fmt.Sprintf("Unable to provision networking for DevWorkspace: %s", duplicate))
		}

		// generic error, just fail the reconciliation
		return reconcile.Result{}, err
	}

	services := routingObjects.Services
	for idx := range services {
		err := controllerutil.SetControllerReference(instance, &services[idx], r.Scheme)
		if err != nil {
			return reconcile.Result{}, err
		}
		if setRestrictedAccess {
			services[idx].Annotations = maputils.Append(services[idx].Annotations, constants.DevWorkspaceRestrictedAccessAnnotation, restrictedAccess)
		}
	}
	ingresses := routingObjects.Ingresses
	for idx := range ingresses {
		err := controllerutil.SetControllerReference(instance, &ingresses[idx], r.Scheme)
		if err != nil {
			return reconcile.Result{}, err
		}
		if setRestrictedAccess {
			ingresses[idx].Annotations = maputils.Append(ingresses[idx].Annotations, constants.DevWorkspaceRestrictedAccessAnnotation, restrictedAccess)
		}
	}
	routes := routingObjects.Routes
	for idx := range routes {
		err := controllerutil.SetControllerReference(instance, &routes[idx], r.Scheme)
		if err != nil {
			return reconcile.Result{}, err
		}
		if setRestrictedAccess {
			routes[idx].Annotations = maputils.Append(routes[idx].Annotations, constants.DevWorkspaceRestrictedAccessAnnotation, restrictedAccess)
		}
	}
	httpRoutes := routingObjects.HTTPRoutes
	for idx := range httpRoutes {
		err := controllerutil.SetControllerReference(instance, &httpRoutes[idx], r.Scheme)
		if err != nil {
			return reconcile.Result{}, err
		}
		if setRestrictedAccess {
			httpRoutes[idx].Annotations = maputils.Append(httpRoutes[idx].Annotations, constants.DevWorkspaceRestrictedAccessAnnotation, restrictedAccess)
		}
	}

	servicesInSync, clusterServices, err := r.syncServices(ctx, instance, services)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return reconcile.Result{}, err
		}
		failError := &sync.UnrecoverableSyncError{}
		if errors.As(err, &failError) {
			return reconcile.Result{}, r.markRoutingFailed(ctx, instance, err.Error())
		}
		reqLogger.Error(err, "Error syncing services")
		return reconcile.Result{Requeue: true}, r.reconcileStatus(ctx, instance, nil, nil, false, "Preparing services")
	} else if !servicesInSync {
		reqLogger.Info("Services not in sync")
		return reconcile.Result{Requeue: true}, r.reconcileStatus(ctx, instance, nil, nil, false, "Preparing services")
	}

	// Generated by Codex.
	if clusterSolver, builtin := solver.(*solvers.ClusterSolver); builtin && clusterSolver.TLS {
		if err := r.validateServingCertificates(ctx, clusterServices); err != nil {
			instance.Status.PodAdditions = nil
			instance.Status.ExposedEndpoints = nil
			var invalid *solvers.RoutingInvalid
			if errors.As(err, &invalid) {
				return reconcile.Result{}, r.markRoutingFailed(ctx, instance, fmt.Sprintf("Unable to provision networking for DevWorkspace: %s", invalid))
			}
			statusErr := r.reconcileStatus(ctx, instance, nil, nil, false, "Waiting for serving certificates")
			var notReady *solvers.RoutingNotReady
			if errors.As(err, &notReady) {
				return reconcile.Result{RequeueAfter: notReady.Retry}, statusErr
			}
			return reconcile.Result{}, errors.Join(err, statusErr)
		}
	}

	clusterRoutingObj := solvers.RoutingObjects{
		Services: clusterServices,
	}

	if infrastructure.IsOpenShift() {
		routesInSync, clusterRoutes, err := r.syncRoutes(instance, routes)
		if err != nil {
			failError := &sync.UnrecoverableSyncError{}
			if errors.As(err, &failError) {
				return reconcile.Result{}, r.markRoutingFailed(ctx, instance, err.Error())
			}
			reqLogger.Error(err, "Error syncing routes")
			return reconcile.Result{Requeue: true}, r.reconcileStatus(ctx, instance, nil, nil, false, "Preparing routes")
		} else if !routesInSync {
			reqLogger.Info("Routes not in sync")
			return reconcile.Result{Requeue: true}, r.reconcileStatus(ctx, instance, nil, nil, false, "Preparing routes")
		}
		clusterRoutingObj.Routes = clusterRoutes
	} else {
		ingressesInSync, clusterIngresses, err := r.syncIngresses(instance, ingresses)
		if err != nil {
			failError := &sync.UnrecoverableSyncError{}
			if errors.As(err, &failError) {
				return reconcile.Result{}, r.markRoutingFailed(ctx, instance, err.Error())
			}
			reqLogger.Error(err, "Error syncing ingresses")
			return reconcile.Result{Requeue: true}, r.reconcileStatus(ctx, instance, nil, nil, false, "Preparing ingresses")
		} else if !ingressesInSync {
			reqLogger.Info("Ingresses not in sync")
			return reconcile.Result{Requeue: true}, r.reconcileStatus(ctx, instance, nil, nil, false, "Preparing ingresses")
		}
		clusterRoutingObj.Ingresses = clusterIngresses
	}

	// Sync HTTPRoutes (always, so stale HTTPRoutes get cleaned up even when 0 are desired), but only when
	// gatewayAPIRoutingEnabled() holds. This gate must mirror the Owns(&gwapiv1.HTTPRoute{}) watch
	// registration in SetupWithManager, so both share gatewayAPIRoutingEnabled().
	if r.gatewayAPIRoutingEnabled() {
		httpRoutesInSync, clusterHTTPRoutes, err := r.syncHTTPRoutes(ctx, instance, httpRoutes)
		if err != nil {
			failError := &sync.UnrecoverableSyncError{}
			if errors.As(err, &failError) {
				return reconcile.Result{}, r.markRoutingFailed(ctx, instance, err.Error())
			}
			reqLogger.Error(err, "Error syncing HTTPRoutes")
			return reconcile.Result{Requeue: true}, r.reconcileStatus(ctx, instance, nil, nil, false, "Preparing HTTPRoutes")
		} else if !httpRoutesInSync {
			reqLogger.Info("HTTPRoutes not in sync")
			return reconcile.Result{Requeue: true}, r.reconcileStatus(ctx, instance, nil, nil, false, "Preparing HTTPRoutes")
		}
		clusterRoutingObj.HTTPRoutes = clusterHTTPRoutes
	}

	exposedEndpoints, endpointsAreReady, err := solver.GetExposedEndpoints(instance.Spec.Endpoints, clusterRoutingObj)
	if err != nil {
		reqLogger.Error(err, "Could not get exposed endpoints for devworkspace")
		return reconcile.Result{}, r.markRoutingFailed(ctx, instance, fmt.Sprintf("Could not get exposed endpoints for DevWorkspace: %s", err))
	}

	if !endpointsAreReady {
		reqLogger.Info("Endpoints not ready")
		return reconcile.Result{}, r.reconcileStatus(ctx, instance, nil, nil, false, "Waiting for endpoints to be ready")
	}

	return reconcile.Result{}, r.reconcileStatus(ctx, instance, &routingObjects, exposedEndpoints, endpointsAreReady, "")
}

// Generated by Codex.
func workspaceName(routing *controllerv1alpha1.DevWorkspaceRouting) string {
	owner := metav1.GetControllerOf(routing)
	if owner == nil || owner.Kind != "DevWorkspace" || schema.FromAPIVersionAndKind(owner.APIVersion, owner.Kind).Group != dwv2.SchemeGroupVersion.Group {
		return ""
	}
	return owner.Name
}

// setFinalizer ensures a finalizer is set on a devWorkspaceRouting instance; no-op if finalizer is already present.
func (r *DevWorkspaceRoutingReconciler) setFinalizer(reqLogger logr.Logger, solver solvers.RoutingSolver, m *controllerv1alpha1.DevWorkspaceRouting) error {
	if !solver.FinalizerRequired(m) || contains(m.GetFinalizers(), devWorkspaceRoutingFinalizer) {
		return nil
	}

	reqLogger.Info("Adding Finalizer for the DevWorkspaceRouting")
	m.SetFinalizers(append(m.GetFinalizers(), devWorkspaceRoutingFinalizer))

	// Update CR
	err := r.Update(context.TODO(), m)
	if err != nil {
		reqLogger.Error(err, "Failed to update DevWorkspaceRouting with finalizer")
		return err
	}
	return nil
}

func (r *DevWorkspaceRoutingReconciler) finalize(solver solvers.RoutingSolver, instance *controllerv1alpha1.DevWorkspaceRouting) error {
	if contains(instance.GetFinalizers(), devWorkspaceRoutingFinalizer) {
		// let the solver finalize its stuff
		err := solver.Finalize(instance)
		if err != nil {
			return err
		}

		// Remove devWorkspaceRoutingFinalizer. Once all finalizers have been
		// removed, the object will be deleted.
		instance.SetFinalizers(remove(instance.GetFinalizers(), devWorkspaceRoutingFinalizer))
		err = r.Update(context.TODO(), instance)
		if err != nil {
			return err
		}
	}
	return nil
}

// Generated by Codex
func (r *DevWorkspaceRoutingReconciler) markRoutingFailed(ctx context.Context, instance *controllerv1alpha1.DevWorkspaceRouting, message string) error {
	if instance.Status.Phase == controllerv1alpha1.RoutingFailed &&
		instance.Status.Message == message && instance.Status.ObservedGeneration == instance.Generation {
		return nil
	}
	instance.Status.Message = message
	instance.Status.Phase = controllerv1alpha1.RoutingFailed
	instance.Status.ObservedGeneration = instance.Generation
	return r.Status().Update(ctx, instance)
}

func (r *DevWorkspaceRoutingReconciler) reconcileStatus(
	ctx context.Context,
	instance *controllerv1alpha1.DevWorkspaceRouting,
	routingObjects *solvers.RoutingObjects,
	exposedEndpoints map[string]controllerv1alpha1.ExposedEndpointList,
	endpointsReady bool,
	message string) error {

	if !endpointsReady {
		instance.Status.Phase = controllerv1alpha1.RoutingPreparing
		instance.Status.Message = message
		instance.Status.ObservedGeneration = instance.Generation
		return r.Status().Update(ctx, instance)
	}
	if instance.Status.Phase == controllerv1alpha1.RoutingReady &&
		instance.Status.ObservedGeneration == instance.Generation &&
		cmp.Equal(instance.Status.PodAdditions, routingObjects.PodAdditions) &&
		cmp.Equal(instance.Status.ExposedEndpoints, exposedEndpoints) {
		return nil
	}
	instance.Status.Phase = controllerv1alpha1.RoutingReady
	instance.Status.Message = "DevWorkspaceRouting prepared"
	instance.Status.PodAdditions = routingObjects.PodAdditions
	instance.Status.ExposedEndpoints = exposedEndpoints
	instance.Status.ObservedGeneration = instance.Generation
	return r.Status().Update(ctx, instance)
}

func (r *DevWorkspaceRoutingReconciler) setStatusStopped(ctx context.Context, instance *controllerv1alpha1.DevWorkspaceRouting) error {
	instance.Status.Phase = controllerv1alpha1.RoutingStopped
	instance.Status.Message = "DevWorkspace is not started"
	instance.Status.PodAdditions = nil
	instance.Status.ExposedEndpoints = nil
	instance.Status.ObservedGeneration = instance.Generation
	return r.Status().Update(ctx, instance)
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func remove(list []string, s string) []string {
	for i, v := range list {
		if v == s {
			list = append(list[:i], list[i+1:]...)
		}
	}
	return list
}

// gatewayAPIRoutingEnabled reports whether this reconciler should watch and reconcile HTTPRoutes. Both
// conditions are required: the Gateway API CRD must be served on the cluster (otherwise listing HTTPRoutes
// fails and none can exist), AND this operator's solver set must support the gateway-api routing class
// (otherwise this operator never produces HTTPRoutes and its cache has no HTTPRoute informer to list from).
//
// Gating the watch on CRD presence alone would force every consumer that embeds this reconciler (e.g.
// che-operator, whose solver only handles the "che" routing class) to register gwapiv1 in its scheme and
// grant httproutes RBAC just because the cluster serves the CRD. The HasSolver check keeps HTTPRoute
// handling scoped to operators that can actually produce HTTPRoutes.
//
// Both the Owns(&gwapiv1.HTTPRoute{}) watch registration and the reconcile-time HTTPRoute sync call this,
// so the two never drift apart.
//
// Generated by Claude Opus 4.8
func (r *DevWorkspaceRoutingReconciler) gatewayAPIRoutingEnabled() bool {
	return infrastructure.IsGatewayAPIInstalled() &&
		r.SolverGetter != nil &&
		r.SolverGetter.HasSolver(controllerv1alpha1.DevWorkspaceRoutingGatewayAPI)
}

func (r *DevWorkspaceRoutingReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.NonCachingClient == nil {
		freshClient, err := client.New(mgr.GetConfig(), client.Options{Scheme: mgr.GetScheme()})
		if err != nil {
			return err
		}
		r.NonCachingClient = freshClient
	}

	maxConcurrentReconciles, err := config.GetMaxConcurrentReconciles()
	if err != nil {
		return err
	}

	bld := ctrl.NewControllerManagedBy(mgr).
		WithOptions(controller.Options{
			MaxConcurrentReconciles: maxConcurrentReconciles,
			UsePriorityQueue:        ptr.To(false),
		}).
		For(&controllerv1alpha1.DevWorkspaceRouting{}).
		Owns(&corev1.Service{}).
		Owns(&networkingv1.Ingress{})
	if infrastructure.IsOpenShift() {
		bld.Owns(&routeV1.Route{})
	}
	if r.SolverGetter == nil {
		return NoSolversEnabled
	}
	if r.gatewayAPIRoutingEnabled() {
		bld.Owns(&gwapiv1.HTTPRoute{})
	}

	if err := r.SolverGetter.SetupControllerManager(bld); err != nil {
		return err
	}

	bld.WithEventFilter(getRoutingPredicatesForSolverFunc(r.SolverGetter))

	return bld.Complete(r)
}
