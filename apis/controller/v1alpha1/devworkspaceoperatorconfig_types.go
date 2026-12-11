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

package v1alpha1

import (
	"fmt"

	dw "github.com/devfile/api/v2/pkg/apis/workspaces/v1alpha2"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// OperatorConfiguration defines configuration options for the DevWorkspace
// Operator.
type OperatorConfiguration struct {
	// Routing defines configuration options related to DevWorkspace networking
	Routing *RoutingConfig `json:"routing,omitempty"`
	// Workspace defines configuration options related to how DevWorkspaces are
	// managed
	Workspace *WorkspaceConfig `json:"workspace,omitempty"`
	// Webhook defines configuration options for the DevWorkspace Webhook Server.
	// Note: In order for changes made to the webhook configuration to take effect:
	//
	// - The changes must be made in the global DevWorkspaceOperatorConfig, which has the
	//   name 'devworkspace-operator-config' and exists in the same namespace where the
	//   DevWorkspaceOperator is deployed.
	//
	// - The devworkspace-controller-manager pod must be terminated and recreated for the
	//   DevWorkspace Webhook Server deployment to be updated.
	Webhook *WebhookConfig `json:"webhook,omitempty"`
	// EnableExperimentalFeatures turns on in-development features of the controller.
	// This option should generally not be enabled, as any capabilites are subject
	// to removal without notice.
	EnableExperimentalFeatures *bool `json:"enableExperimentalFeatures,omitempty"`
}

type CleanupCronJobConfig struct {
	// Enable determines whether the cleanup cron job is enabled.
	// Defaults to false if not specified.
	// +kubebuilder:validation:Optional
	Enable *bool `json:"enable,omitempty"`
	// RetainTime specifies the minimum time (in seconds) since a DevWorkspace was last started before it is considered stale and eligible for cleanup.
	// For example, a value of 2592000 (30 days) would mean that any DevWorkspace that has not been started in the last 30 days will be deleted.
	// Defaults to 2592000 seconds (30 days) if not specified.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:default:=2592000
	// +kubebuilder:validation:Optional
	RetainTime *int32 `json:"retainTime,omitempty"`
	// DryRun determines whether the cleanup cron job should be run in dry-run mode.
	// If set to true, the cron job will not delete any DevWorkspaces, but will log the DevWorkspaces that would have been deleted.
	// Defaults to false if not specified.
	// +kubebuilder:validation:Optional
	DryRun *bool `json:"dryRun,omitempty"`
	// Schedule specifies the cron schedule for the cleanup cron job.
	// +kubebuilder:default:="0 0 1 * *"
	// +kubebuilder:validation:Optional
	Schedule string `json:"schedule,omitempty"`
}

type RegistryConfig struct {
	// A registry where backup images are stored. Images are stored
	// in {path}/${DEVWORKSPACE_NAMESPACE}/${DEVWORKSPACE_NAME}:latest
	// +kubebuilder:validation:Required
	Path string `json:"path,omitempty"`
	// AuthSecret is the name of a Kubernetes secret of
	// type kubernetes.io/dockerconfigjson.
	// The secret is expected to be in the same namespace the workspace is running in.
	// If secret is not found in the workspace namespace, the operator will look for the secret
	// in the namespace where the operator is running in.
	// as the DevWorkspaceOperatorCongfig.
	// The secret must contain "controller.devfile.io/watch-secret=true" label so that it can be
	// recognized by the operator.
	// +kubebuilder:validation:Optional
	AuthSecret string `json:"authSecret,omitempty"`
}

type OrasConfig struct {
	// ExtraArgs are additional arguments passed to the oras CLI
	// +kubebuilder:validation:Optional
	ExtraArgs string `json:"extraArgs,omitempty"`
}

type BackupCronJobConfig struct {
	// Enable determines whether backup CronJobs should be created for workspace PVCs.
	// Defaults to false if not specified.
	// +kubebuilder:validation:Optional
	Enable *bool `json:"enable,omitempty"`
	// RegistryConfig defines the registry configuration where backup images are stored.
	// +kubebuilder:validation:Required
	Registry *RegistryConfig `json:"registry,omitempty"`
	// OrasConfig defines additional configuration options for the oras CLI used to
	// push and pull backup images.
	OrasConfig *OrasConfig `json:"oras,omitempty"`
	// Schedule specifies the cron schedule for the backup cron job.
	// For example, "0 1 * * *" runs daily at 1 AM.
	// +kubebuilder:default:="0 0 1 * *"
	// +kubebuilder:validation:Optional
	Schedule string `json:"schedule,omitempty"`
	// BackoffLimit specifies the number of retries before marking a backup job as failed.
	// Defaults to 1 if not specified.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:default:=1
	// +kubebuilder:validation:Optional
	BackoffLimit *int32 `json:"backoffLimit,omitempty"`
}

// GatewayReference defines a reference to a Gateway API Gateway resource
// that HTTPRoutes should attach to via parentRefs.
type GatewayReference struct {
	// Name is the name of the Gateway resource
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	Name string `json:"name"`
	// Namespace is the namespace of the Gateway resource.
	// If not specified, HTTPRoutes will reference a Gateway in the same namespace
	// as the DevWorkspace.
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Namespace *string `json:"namespace,omitempty"`
	// HTTPListenerName is the name (sectionName) of the Gateway listener that serves plaintext
	// HTTP traffic, used by the HTTP-to-HTTPS redirect HTTPRoutes. Selecting a listener by name is
	// the recommended way to target a specific Gateway listener. If not specified, the redirect
	// routes attach to the Gateway's port 80 listener instead.
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	HTTPListenerName *string `json:"httpListenerName,omitempty"`
	// HTTPSListenerName is the name (sectionName) of the Gateway listener that serves HTTPS
	// traffic, used by the backend HTTPRoutes. Selecting a listener by name is the recommended way
	// to target a specific Gateway listener. If not specified, the backend routes attach to the
	// Gateway's port 443 listener instead.
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	HTTPSListenerName *string `json:"httpsListenerName,omitempty"`
}

type RoutingConfig struct {
	// DefaultRoutingClass specifies the routingClass to be used when a DevWorkspace
	// specifies an empty `.spec.routingClass`. Supported routingClasses can be defined
	// in other controllers. If not specified, the default value of "basic" is used.
	DefaultRoutingClass string `json:"defaultRoutingClass,omitempty"`
	// ClusterHostSuffix is the hostname suffix to be used for DevWorkspace endpoints.
	// On OpenShift, the DevWorkspace Operator will attempt to determine the appropriate
	// value automatically. Must be specified on Kubernetes.
	//
	// When defaultRoutingClass is "gateway-api", this value is NOT auto-discovered (the
	// discovered value is the OpenShift router domain, which does not route to the Gateway)
	// and must be set explicitly to a domain whose wildcard DNS ("*.<clusterHostSuffix>")
	// resolves to the configured Gateway.
	ClusterHostSuffix string `json:"clusterHostSuffix,omitempty"`
	// ProxyConfig defines the proxy settings that should be used for all DevWorkspaces.
	// These values are propagated to workspace containers as environment variables.
	//
	// On OpenShift, the operator automatically reads values from the "cluster" proxies.config.openshift.io
	// object and this value only needs to be set to override those defaults. Values for httpProxy
	// and httpsProxy override the cluster configuration directly. Entries for noProxy are merged
	// with the noProxy values in the cluster configuration. To ignore automatically read values from the cluster,
	// set values in fields to the empty string ("")
	//
	// Changes to the proxy configuration are detected by the DevWorkspace Operator and propagated to
	// DevWorkspaces. However, changing the proxy configuration for the DevWorkspace Operator itself
	// requires restarting the controller deployment.
	ProxyConfig *Proxy `json:"proxyConfig,omitempty"`
	// TLSCertificateConfigmapRef defines the name and namespace of the configmap with a certificate to inject into the
	// HTTP client.
	TLSCertificateConfigmapRef *ConfigmapReference `json:"tlsCertificateConfigmapRef,omitempty"`
	// GatewayRef defines a reference to a Gateway API Gateway resource that HTTPRoutes
	// should attach to when using the 'gateway-api' routing class. This field is required
	// when routingClass is set to 'gateway-api'. The referenced Gateway must be provisioned
	// by the cluster administrator before workspaces can use Gateway API routing.
	//
	// Administrator prerequisites when using the gateway-api routing class:
	//   - The Gateway is typically provisioned in a dedicated infrastructure namespace; set
	//     gatewayRef.namespace accordingly (it defaults to the workspace namespace).
	//   - For HTTPRoutes to attach across namespaces, the Gateway listener must permit them
	//     via its allowedRoutes configuration; the operator does not set this.
	//   - Wildcard DNS for "*.<clusterHostSuffix>" must resolve to the Gateway.
	//
	// Changing gatewayRef re-points the HTTPRoutes of existing workspaces to the new Gateway on
	// their next reconcile; the routes are updated in place, so the previously referenced Gateway
	// no longer has them attached. The change is not pushed to existing workspaces immediately, and
	// endpoints may be briefly unreachable while the new Gateway programs the routes.
	// +kubebuilder:validation:Optional
	GatewayRef *GatewayReference `json:"gatewayRef,omitempty"`
}

// OverrideConfig defines configuration options for controlling which fields are restricted
// in `container-overrides` and `pod-overrides` DevWorkspace attributes.
// Entries support value-level restrictions: "fieldName" restricts the field entirely,
// while "fieldName=value" restricts only that specific value (other values remain allowed).
type OverrideConfig struct {
	// RestrictedContainerOverrideFields defines a list of container-level fields that are restricted
	// in `container-overrides` attributes. Note that the following fields are always implicitly
	// restricted and cannot be permitted: `name`, `image`, `command`, `args`, `ports`, `env`.
	// +kubebuilder:validation:Optional
	RestrictedContainerOverrideFields []string `json:"restrictedContainerOverrideFields,omitempty"`

	// RestrictedPodOverrideFields defines a list of pod-level fields that are restricted
	// in `pod-overrides` attributes. Note that the following fields are always implicitly
	// restricted and cannot be permitted: `containers`, `initContainers`.
	// +kubebuilder:validation:Optional
	RestrictedPodOverrideFields []string `json:"restrictedPodOverrideFields,omitempty"`
}

type WorkspaceConfig struct {
	// ProjectCloneConfig defines configuration related to the project clone init container
	// that is used to clone git projects into the DevWorkspace.
	ProjectCloneConfig *ProjectCloneConfig `json:"projectClone,omitempty"`
	// RestoreConfig defines configuration related to the workspace restore init container
	// that is used to restore workspace data from a backup image.
	RestoreConfig *RestoreConfig `json:"restore,omitempty"`
	// ImagePullPolicy defines the imagePullPolicy used for containers in a DevWorkspace
	// For additional information, see Kubernetes documentation for imagePullPolicy. If
	// not specified, the default value of "Always" is used.
	// +kubebuilder:validation:Enum=IfNotPresent;Always;Never
	ImagePullPolicy string `json:"imagePullPolicy,omitempty"`
	// DeploymentStrategy defines the deployment strategy to use to replace existing DevWorkspace pods
	// with new ones. The available deployment stragies are "Recreate" and "RollingUpdate".
	// With the "Recreate" deployment strategy, the existing workspace pod is killed before the new one is created.
	// With the "RollingUpdate" deployment strategy, a new workspace pod is created and the existing workspace pod is deleted
	// only when the new workspace pod is in a ready state.
	// If not specified, the default "Recreate" deployment strategy is used.
	// +kubebuilder:validation:Enum=Recreate;RollingUpdate
	DeploymentStrategy appsv1.DeploymentStrategyType `json:"deploymentStrategy,omitempty"`
	// PVCName defines the name used for the persistent volume claim created
	// to support workspace storage when the 'common' storage class is used.
	// If not specified, the default value of `claim-devworkspace` is used.
	// Note that changing this configuration value after workspaces have been
	// created will disconnect all existing workspaces from the previously-used
	// persistent volume claim, and will require manual removal of the old PVCs
	// in the cluster.
	// +kubebuilder:validation:Pattern=^[a-z0-9]([-a-z0-9]*[a-z0-9])?$
	// +kubebuilder:validation:MaxLength=63
	PVCName string `json:"pvcName,omitempty"`
	// ServiceAccount defines configuration options for the ServiceAccount used for
	// DevWorkspaces.
	ServiceAccount *ServiceAccountConfig `json:"serviceAccount,omitempty"`
	// StorageClassName defines an optional storageClass to use for persistent
	// volume claims created to support DevWorkspaces
	StorageClassName *string `json:"storageClassName,omitempty"`
	// DefaultStorageSize defines an optional struct with fields to specify the sizes of Persistent Volume Claims for storage
	// classes used by DevWorkspaces.
	DefaultStorageSize *StorageSizes `json:"defaultStorageSize,omitempty"`
	// StorageAccessMode are the desired access modes the volume should have. It defaults
	// to ReadWriteOnce if not specified
	StorageAccessMode []corev1.PersistentVolumeAccessMode `json:"storageAccessMode,omitempty"`
	// PersistUserHome defines configuration options for persisting the `/home/user/`
	// directory in workspaces.
	PersistUserHome *PersistentHomeConfig `json:"persistUserHome,omitempty"`
	// IdleTimeout determines how long a workspace should sit idle before being
	// automatically scaled down. Proper functionality of this configuration property
	// requires support in the workspace being started. If not specified, the default
	// value of "15m" is used.
	IdleTimeout string `json:"idleTimeout,omitempty"`
	// ProgressTimeout determines the maximum duration a DevWorkspace can be in
	// a "Starting" or "Failing" phase without progressing before it is automatically failed.
	// Duration should be specified in a format parseable by Go's time package, e.g.
	// "15m", "20s", "1h30m", etc. If not specified, the default value of "5m" is used.
	ProgressTimeout string `json:"progressTimeout,omitempty"`
	// IgnoredUnrecoverableEvents defines a list of Kubernetes event names that should
	// be ignored when deciding to fail a DevWorkspace startup. This option should be used
	// if a transient cluster issue is triggering false-positives (for example, if
	// the cluster occasionally encounters FailedScheduling events). Events listed
	// here will not trigger DevWorkspace failures.
	IgnoredUnrecoverableEvents []string `json:"ignoredUnrecoverableEvents,omitempty"`
	// CleanupOnStop governs how the Operator handles stopped DevWorkspaces. If set to
	// true, additional resources associated with a DevWorkspace (e.g. services, deployments,
	// configmaps, etc.) will be removed from the cluster when a DevWorkspace has
	// .spec.started = false. If set to false, resources will be scaled down (e.g. deployments
	// but the objects will be left on the cluster). The default value is false.
	CleanupOnStop *bool `json:"cleanupOnStop,omitempty"`
	// PodSecurityContext overrides the default PodSecurityContext used for all workspace-related
	// pods created by the DevWorkspace Operator. If set, defined values are merged into the default
	// configuration
	PodSecurityContext *corev1.PodSecurityContext `json:"podSecurityContext,omitempty"`
	// ContainerSecurityContext overrides the default ContainerSecurityContext used for all
	// workspace-related containers created by the DevWorkspace Operator. If set, defined
	// values are merged into the default configuration
	ContainerSecurityContext *corev1.SecurityContext `json:"containerSecurityContext,omitempty"`
	// DefaultTemplate defines an optional DevWorkspace Spec Template which gets applied to the workspace
	// if the workspace's Template Spec Components are not defined. The DefaultTemplate will overwrite the existing
	// Template Spec, with the exception of Projects (if any are defined).
	DefaultTemplate *dw.DevWorkspaceTemplateSpecContent `json:"defaultTemplate,omitempty"`
	// SchedulerName is the name of the pod scheduler for DevWorkspace pods.
	// If not specified, the pod scheduler is set to the default scheduler on the cluster.
	SchedulerName string `json:"schedulerName,omitempty"`
	// PodAffinity defines the pod affinity rules that are applied for workspace pods,
	// PVC cleanup pods and backup pods.
	PodAffinity *corev1.PodAffinity `json:"podAffinity,omitempty"`
	// PodAntiAffinity defines the pod anti-affinity rules that are applied for workspace pods,
	// PVC cleanup pods and backup pods
	PodAntiAffinity *corev1.PodAntiAffinity `json:"podAntiAffinity,omitempty"`
	// TopologySpreadConstraints defines the topology spread constraints that are applied for
	// workspace pods, PVC cleanup pods and backup pods.
	TopologySpreadConstraints []corev1.TopologySpreadConstraint `json:"topologySpreadConstraints,omitempty"`
	// DefaultContainerResources defines the resource requirements (memory/cpu limit/request) used for
	// container components that do not define limits or requests. In order to not set a field by default,
	// the value "0" should be used. By default, the memory limit is 256Mi and the memory request is 128Mi.
	// No CPU limit or request is added by default.
	DefaultContainerResources *corev1.ResourceRequirements `json:"defaultContainerResources,omitempty"`
	// ContainerResourceCaps defines the maximum resource requirements enforced for workspace
	// containers. If a container specifies limits or requests that exceed these values, they
	// will be capped at the maximum. Note: Caps only apply when resources are already specified
	// on a container. For containers without resource specifications, use DefaultContainerResources
	// instead. These resource caps do not apply to initContainers or the projectClone container.
	ContainerResourceCaps *corev1.ResourceRequirements `json:"containerResourceCaps,omitempty"`
	// PodAnnotations defines the metadata.annotations for DevWorkspace pods created by the DevWorkspace Operator.
	PodAnnotations map[string]string `json:"podAnnotations,omitempty"`
	// RuntimeClassName defines the spec.runtimeClassName for DevWorkspace pods created by the DevWorkspace Operator.
	RuntimeClassName *string `json:"runtimeClassName,omitempty"`
	// CleanupCronJobConfig defines configuration options for a cron job that automatically cleans up stale DevWorkspaces.
	CleanupCronJob *CleanupCronJobConfig `json:"cleanupCronJob,omitempty"`
	// BackupCronJobConfig defines configuration options for a cron job that automatically backs up workspace PVCs.
	BackupCronJob *BackupCronJobConfig `json:"backupCronJob,omitempty"`
	// PostStartTimeout defines the maximum duration the PostStart hook can run
	// before it is automatically failed. This timeout is used for the postStart lifecycle hook
	// that is used to run commands in the workspace container. The timeout is specified in seconds.
	// Duration should be specified in a format parseable by Go's time package, e.g. "20s", "2m".
	// If not specified or "0", the timeout is disabled.
	// +kubebuilder:validation:Optional
	PostStartTimeout string `json:"postStartTimeout,omitempty"`
	// Controls whether the Pod uses the host's user namespace.
	// If true (or omitted), the Pod runs in the host's user namespace.
	// If false, a new user namespace is created for the Pod.
	// This field is only used when the UserNamespacesSupport feature is enabled.
	// If the feature is disabled, setting this field may cause an endless workspace start loop.
	// +kubebuilder:validation:Optional
	HostUsers *bool `json:"hostUsers,omitempty"`
	// InitContainers defines a list of Kubernetes init containers that are automatically injected into all workspace pods.
	// Typical uses cases include injecting organization tools/configs, initializing persistent home, etc.
	InitContainers []corev1.Container `json:"initContainers,omitempty"`
	// Overrides defines configuration options for `container-overrides` and
	// `pod-overrides` DevWorkspace attributes.
	Overrides *OverrideConfig `json:"overrides,omitempty"`
	// NetworkPolicy defines configuration options for the NetworkPolicy provisioned
	// for each DevWorkspace.
	NetworkPolicy *NetworkPolicyConfig `json:"networkPolicy,omitempty"`
}

type WebhookConfig struct {
	// NodeSelector defines the map of Kubernetes nodeSelectors to apply to the DevWorkspace Webhook
	// Server pod(s).
	// No NodeSelectors are added by default.
	// +kubebuilder:validation:Optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`
	// Tolerations defines the array of Kubernetes pod tolerations to apply to the DevWorkspace Webhook
	// Server pod(s).
	// No Tolerations are added by default.
	// +kubebuilder:validation:Optional
	Tolerations []corev1.Toleration `json:"tolerations,omitempty"`
	// Replicas defines the number of desired DevWorkspace Webhook Server pods.
	// Defaults to 2.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:default:=2
	// +kubebuilder:validation:Optional
	Replicas *int32 `json:"replicas,omitempty"`
}

type PersistentHomeConfig struct {
	// Determines whether the `/home/user/` directory in workspaces should persist between
	// workspace shutdown and startup.
	// Must be used with the 'per-user'/'common' or 'per-workspace' storage class in order to take effect.
	// Disabled by default.
	Enabled *bool `json:"enabled,omitempty"`
	// Determines whether the init container that initializes the persistent home directory should be disabled.
	// When the `/home/user` directory is persisted, the init container is used to initialize the directory before
	// the workspace starts. If set to true, the init container will not be created.
	// This field is not used if the `workspace.persistUserHome.enabled` field is set to false.
	// Enabled by default.
	DisableInitContainer *bool `json:"disableInitContainer,omitempty"`
}

// NetworkPolicyConfig defines the NetworkPolicy the DevWorkspace Operator provisions for
// DevWorkspaces. One NetworkPolicy is created per DevWorkspace and applies to that
// workspace's pods only. The policy is owned by its DevWorkspace and is removed along
// with it.
//
// The name, labels, podSelector and policyTypes of the NetworkPolicy are controlled by
// the DevWorkspace Operator; only the ingress and egress rules are configurable.
type NetworkPolicyConfig struct {
	// Enabled determines whether a NetworkPolicy is provisioned for each DevWorkspace.
	// Disabled by default. Changing this field does not immediately affect existing
	// DevWorkspaces: changing the DevWorkspaceOperatorConfig does not enqueue the
	// DevWorkspaces it affects, so the new value is applied to a DevWorkspace the next
	// time that DevWorkspace is reconciled for any reason. Restarting a workspace is not
	// required. Both enabling and disabling apply to running and stopped DevWorkspaces
	// alike.
	Enabled *bool `json:"enabled,omitempty"`
	// Ingress defines the ingress rules applied to DevWorkspace pods. If this field is not
	// specified, the default ingress rules of the DevWorkspace Operator apply. On OpenShift,
	// the defaults allow traffic from the operator's own namespace and from the OpenShift
	// monitoring, ingress, and host-network namespaces, and deny all other ingress traffic.
	// On Kubernetes, the default allows all ingress traffic, since the namespace of the
	// cluster's ingress controller is not known to the operator; administrators are expected
	// to replace this with rules appropriate to their cluster.
	// If this field is specified as an empty list, all ingress traffic to DevWorkspace pods
	// is denied. If this field is specified as a non-empty list, exactly those rules apply
	// and the default rules no longer apply.
	// +kubebuilder:validation:Optional
	Ingress []networkingv1.NetworkPolicyIngressRule `json:"ingress"`
	// Egress defines the egress rules applied to DevWorkspace pods. If this field is not
	// specified, the default egress rule of the DevWorkspace Operator applies, which allows
	// all egress traffic. If this field is specified as an empty list, all egress traffic
	// from DevWorkspace pods is denied. If this field is specified as a non-empty list,
	// exactly those rules apply and the default rule no longer applies.
	// +kubebuilder:validation:Optional
	Egress []networkingv1.NetworkPolicyEgressRule `json:"egress"`
}

type Proxy struct {
	// HttpProxy is the URL of the proxy for HTTP requests, in the format http://USERNAME:PASSWORD@SERVER:PORT/. To ignore
	// automatically detected proxy settings for the cluster, set this field to an empty string ("")
	HttpProxy *string `json:"httpProxy,omitempty"`
	// HttpsProxy is the URL of the proxy for HTTPS requests, in the format http://USERNAME:PASSWORD@SERVER:PORT/. To ignore
	// automatically detected proxy settings for the cluster, set this field to an empty string ("")
	HttpsProxy *string `json:"httpsProxy,omitempty"`
	// NoProxy is a comma-separated list of hostnames and/or CIDRs for which the proxy should not be used. Ignored
	// when HttpProxy and HttpsProxy are unset. To ignore automatically detected proxy settings for the cluster, set this
	// field to an empty string ("")
	NoProxy *string `json:"noProxy,omitempty"`
}

type StorageSizes struct {
	// The default Persistent Volume Claim size for the "common" storage class.
	// Note that the "async" storage class also uses the PVC size set for the "common" storage class.
	// If not specified, the "common" and "async" Persistent Volume Claim sizes are set to 10Gi
	Common *resource.Quantity `json:"common,omitempty"`
	// The default Persistent Volume Claim size for the "per-workspace" storage class.
	// If not specified, the "per-workspace" Persistent Volume Claim size is set to 10Gi
	PerWorkspace *resource.Quantity `json:"perWorkspace,omitempty"`
}

type ServiceAccountConfig struct {
	// ServiceAccountName defines a fixed name to be used for all DevWorkspaces. If set, the DevWorkspace
	// Operator will not generate a separate ServiceAccount for each DevWorkspace, and will instead create
	// a ServiceAccount with the specified name in each namespace where DevWorkspaces are created. If specified,
	// the created ServiceAccount will not be removed when DevWorkspaces are deleted and must be cleaned up manually.
	// +kubebuilder:validation:Pattern=^[a-z0-9]([-a-z0-9]*[a-z0-9])?$
	// +kubebuilder:validation:MaxLength=63
	ServiceAccountName string `json:"serviceAccountName,omitempty"`
	// Disable creation of DevWorkspace ServiceAccounts by the DevWorkspace Operator. If set to true, the serviceAccountName
	// field must also be set. If ServiceAccount creation is disabled, it is assumed that the specified ServiceAccount already
	// exists in any namespace where a workspace is created. If a suitable ServiceAccount does not exist, starting DevWorkspaces
	// will fail.
	DisableCreation *bool `json:"disableCreation,omitempty"`
	// List of ServiceAccount tokens that will be mounted into workspace pods as projected volumes.
	ServiceAccountTokens []ServiceAccountToken `json:"serviceAccountTokens,omitempty"`
}

type ServiceAccountToken struct {
	// Identifiable name of the ServiceAccount token.
	// If multiple ServiceAccount tokens use the same mount path, a generic name will be used
	// for the projected volume instead.
	// +kubebuilder:validation:Required
	Name string `json:"name"`
	// Path within the workspace container at which the token should be mounted.  Must
	// not contain ':'.
	// +kubebuilder:validation:Required
	MountPath string `json:"mountPath"`
	// Path is the path relative to the mount point of the file to project the
	// token into.
	// +kubebuilder:validation:Required
	Path string `json:"path"`
	// Audience is the intended audience of the token. A recipient of a token
	// must identify itself with an identifier specified in the audience of the
	// token, and otherwise should reject the token. The audience defaults to the
	// identifier of the apiserver.
	// +kubebuilder:validation:Optional
	Audience string `json:"audience,omitempty"`
	// ExpirationSeconds is the requested duration of validity of the service
	// account token. As the token approaches expiration, the kubelet volume
	// plugin will proactively rotate the service account token. The kubelet will
	// start trying to rotate the token if the token is older than 80 percent of
	// its time to live or if the token is older than 24 hours. Defaults to 1 hour
	// and must be at least 10 minutes.
	// +kubebuilder:validation:Minimum=600
	// +kubebuilder:default:=3600
	// +kubebuilder:validation:Optional
	ExpirationSeconds int64 `json:"expirationSeconds,omitempty"`
}

type ProjectCloneConfig struct {
	// Image is the container image to use for cloning projects
	Image string `json:"image,omitempty"`
	// ImagePullPolicy configures the imagePullPolicy for the project clone container.
	// If undefined, the general setting .config.workspace.imagePullPolicy is used instead.
	// If neither is set, defaults to IfNotPresent.
	ImagePullPolicy corev1.PullPolicy `json:"imagePullPolicy,omitempty"`
	// Resources defines the resource (cpu, memory) limits and requests for the project
	// clone container. To explicitly not specify a limit or request, define the resource
	// quantity as zero ('0')
	Resources *corev1.ResourceRequirements `json:"resources,omitempty"`
	// Env allows defining additional environment variables for the project clone container.
	Env []corev1.EnvVar `json:"env,omitempty"`
}

type RestoreConfig struct {
	// ImagePullPolicy configures the imagePullPolicy for the restore container.
	// If undefined, defaults to IfNotPresent.
	ImagePullPolicy corev1.PullPolicy `json:"imagePullPolicy,omitempty"`
	// Resources defines the resource (cpu, memory) limits and requests for the restore
	// container. To explicitly not specify a limit or request, define the resource
	// quantity as zero ('0')
	Resources *corev1.ResourceRequirements `json:"resources,omitempty"`
	// Env allows defining additional environment variables for the restore container.
	Env []corev1.EnvVar `json:"env,omitempty"`
}

type ConfigmapReference struct {
	// Name is the name of the configmap
	Name string `json:"name"`
	// Namespace is the namespace of the configmap
	Namespace string `json:"namespace"`
}

type OperatorConfigurationStatus struct {
	// Conditions represent the latest available observations of the OperatorConfiguration's state
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// LastBackupTime is the timestamp of the last successful backup. Nil if
	// no backup is configured or no backup has yet succeeded.
	LastBackupTime *metav1.Time `json:"lastBackupTime,omitempty"`
}

// DevWorkspaceOperatorConfig is the Schema for the devworkspaceoperatorconfigs API
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:path=devworkspaceoperatorconfigs,scope=Namespaced,shortName=dwoc
type DevWorkspaceOperatorConfig struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Config *OperatorConfiguration `json:"config,omitempty"`
	// Status represents the current status of the DevWorkspaceOperatorConfig
	// automatically managed by the DevWorkspace Operator.
	Status *OperatorConfigurationStatus `json:"status,omitempty"`
}

// DevWorkspaceOperatorConfigList contains a list of DevWorkspaceOperatorConfig
// +kubebuilder:object:root=true
type DevWorkspaceOperatorConfigList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []DevWorkspaceOperatorConfig `json:"items"`
}

func init() {
	SchemeBuilder.Register(&DevWorkspaceOperatorConfig{}, &DevWorkspaceOperatorConfigList{})
}

func (saToken ServiceAccountToken) String() string {
	return fmt.Sprintf("{name: %s, path: %s, mountPath: %s, audience: %s, expirationSeconds %d}", saToken.Name, saToken.Path, saToken.MountPath, saToken.Audience, saToken.ExpirationSeconds)
}
