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

package config

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"

	dw "github.com/devfile/api/v2/pkg/apis/workspaces/v1alpha2"
	"github.com/devfile/devworkspace-operator/pkg/config/proxy"
	routeV1 "github.com/openshift/api/route/v1"
	corev1 "k8s.io/api/core/v1"
	k8sErrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/strategicpatch"
	"k8s.io/utils/pointer"
	ctrl "sigs.k8s.io/controller-runtime"
	crclient "sigs.k8s.io/controller-runtime/pkg/client"

	controller "github.com/devfile/devworkspace-operator/apis/controller/v1alpha1"
	"github.com/devfile/devworkspace-operator/pkg/constants"
	"github.com/devfile/devworkspace-operator/pkg/infrastructure"
)

const (
	OperatorConfigName     = "devworkspace-operator-config"
	openShiftTestRouteName = "devworkspace-controller-test-route"
)

var (
	internalConfig  *controller.OperatorConfiguration
	configMutex     sync.Mutex
	configNamespace string
	log             = ctrl.Log.WithName("operator-configuration")
)

func GetGlobalConfig() *controller.OperatorConfiguration {
	return internalConfig.DeepCopy()
}

// ResolveConfigForWorkspace returns the resulting config from merging the global DevWorkspaceOperatorConfig with the
// DevWorkspaceOperatorConfig specified by the optional workspace attribute `controller.devfile.io/devworkspace-config`.
// If the `controller.devfile.io/devworkspace-config` is not set, the global DevWorkspaceOperatorConfig is returned.
// If the `controller.devfile.io/devworkspace-config` attribute is incorrectly set, or the specified DevWorkspaceOperatorConfig
// does not exist on the cluster, an error is returned.
func ResolveConfigForWorkspace(workspace *dw.DevWorkspace, client crclient.Client) (*controller.OperatorConfiguration, error) {
	if !workspace.Spec.Template.Attributes.Exists(constants.ExternalDevWorkspaceConfiguration) {
		return GetGlobalConfig(), nil
	}

	namespacedName := types.NamespacedName{}
	err := workspace.Spec.Template.Attributes.GetInto(constants.ExternalDevWorkspaceConfiguration, &namespacedName)
	if err != nil {
		return nil, fmt.Errorf("failed to read attribute %s in DevWorkspace attributes: %w", constants.ExternalDevWorkspaceConfiguration, err)
	}

	if namespacedName.Name == "" {
		return nil, fmt.Errorf("'name' must be set for attribute %s in DevWorkspace attributes", constants.ExternalDevWorkspaceConfiguration)
	}

	if namespacedName.Namespace == "" {
		return nil, fmt.Errorf("'namespace' must be set for attribute %s in DevWorkspace attributes", constants.ExternalDevWorkspaceConfiguration)
	}

	externalDWOC := &controller.DevWorkspaceOperatorConfig{}
	err = client.Get(context.TODO(), namespacedName, externalDWOC)
	if err != nil {
		return nil, fmt.Errorf("could not fetch external DWOC with name %s in namespace %s: %w", namespacedName.Name, namespacedName.Namespace, err)
	}
	mergedConfig := getMergedConfig(externalDWOC.Config, internalConfig)
	// The OpenShell Gateway is configured only in the global DWOC: an external DWOC must not
	// be able to redirect the operator to another gateway.
	mergedConfig.OpenShell = internalConfig.OpenShell.DeepCopy()
	return mergedConfig, nil
}

func GetConfigForTesting(customConfig *controller.OperatorConfiguration) *controller.OperatorConfiguration {
	configMutex.Lock()
	defer configMutex.Unlock()
	testConfig := defaultConfig.DeepCopy()
	mergeConfig(customConfig, testConfig)
	return testConfig
}

func SetGlobalConfigForTesting(testConfig *controller.OperatorConfiguration) {
	configMutex.Lock()
	defer configMutex.Unlock()
	setDefaultPodSecurityContext()
	setDefaultContainerSecurityContext()
	setDefaultOverrideConfig()
	setDefaultNetworkPolicy()
	internalConfig = defaultConfig.DeepCopy()
	mergeConfig(testConfig, internalConfig)
}

func SetupControllerConfig(client crclient.Client) error {
	if internalConfig != nil {
		return fmt.Errorf("internal controller configuration is already set up")
	}
	if err := setDefaultPodSecurityContext(); err != nil {
		return err
	}
	if err := setDefaultContainerSecurityContext(); err != nil {
		return err
	}
	if err := setDefaultOverrideConfig(); err != nil {
		return err
	}
	if err := setDefaultNetworkPolicy(); err != nil {
		return err
	}
	internalConfig = &controller.OperatorConfiguration{}

	namespace, err := infrastructure.GetNamespace()
	if err != nil {
		return err
	}
	configNamespace = namespace

	config, err := getClusterConfig(configNamespace, client)
	if err != nil {
		return err
	}
	if config == nil {
		internalConfig = defaultConfig.DeepCopy()
	} else {
		syncConfigFrom(config)
	}

	defaultRoutingSuffix, err := discoverRouteSuffix(client)
	if err != nil {
		return err
	}
	defaultConfig.Routing.ClusterHostSuffix = defaultRoutingSuffix
	if internalConfig.Routing.ClusterHostSuffix == "" {
		internalConfig.Routing.ClusterHostSuffix = defaultRoutingSuffix
	}

	clusterProxy, err := proxy.GetClusterProxyConfig(client)
	if err != nil {
		return err
	}
	defaultConfig.Routing.ProxyConfig = clusterProxy
	internalConfig.Routing.ProxyConfig = proxy.MergeProxyConfigs(clusterProxy, internalConfig.Routing.ProxyConfig)

	logCurrentConfig()
	return nil
}

func IsSetUp() bool {
	return internalConfig != nil
}

func ExperimentalFeaturesEnabled() bool {
	if internalConfig == nil || internalConfig.EnableExperimentalFeatures == nil {
		return false
	}
	return *internalConfig.EnableExperimentalFeatures
}

func getClusterConfig(namespace string, client crclient.Client) (*controller.DevWorkspaceOperatorConfig, error) {
	clusterConfig := &controller.DevWorkspaceOperatorConfig{}
	if err := client.Get(context.Background(), types.NamespacedName{Name: OperatorConfigName, Namespace: namespace}, clusterConfig); err != nil {
		if k8sErrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return clusterConfig, nil
}

func getMergedConfig(from, to *controller.OperatorConfiguration) *controller.OperatorConfiguration {
	mergedConfig := to.DeepCopy()
	fromCopy := from.DeepCopy()
	mergeConfig(fromCopy, mergedConfig)
	return mergedConfig
}

func syncConfigFrom(newConfig *controller.DevWorkspaceOperatorConfig) {
	if newConfig == nil || newConfig.Name != OperatorConfigName || newConfig.Namespace != configNamespace {
		return
	}
	configMutex.Lock()
	defer configMutex.Unlock()
	internalConfig = defaultConfig.DeepCopy()
	mergeConfig(newConfig.Config, internalConfig)
	logCurrentConfig()
}

func restoreDefaultConfig() {
	configMutex.Lock()
	defer configMutex.Unlock()
	internalConfig = defaultConfig.DeepCopy()
	logCurrentConfig()
}

// discoverRouteSuffix attempts to determine a clusterHostSuffix that is compatible with the current cluster.
// On OpenShift, this is done by creating a temporary route and reading the auto-filled .spec.host. On Kubernetes,
// there's no way to determine this value automatically so ("", nil) is returned.
func discoverRouteSuffix(client crclient.Client) (string, error) {
	if !infrastructure.IsOpenShift() {
		return "", nil
	}

	testRoute := &routeV1.Route{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: configNamespace,
			Name:      openShiftTestRouteName,
		},
		Spec: routeV1.RouteSpec{
			To: routeV1.RouteTargetReference{
				Kind: "Service",
				Name: "devworkspace-controller-test-route",
			},
		},
	}

	err := client.Create(context.TODO(), testRoute)
	if err != nil {
		if k8sErrors.IsAlreadyExists(err) {
			err := client.Get(context.TODO(), types.NamespacedName{
				Name:      openShiftTestRouteName,
				Namespace: configNamespace,
			}, testRoute)
			if err != nil {
				return "", err
			}
		} else {
			return "", err
		}
	}
	defer client.Delete(context.TODO(), testRoute)
	host := testRoute.Spec.Host
	prefixToRemove := fmt.Sprintf("%s-%s.", openShiftTestRouteName, configNamespace)
	host = strings.TrimPrefix(host, prefixToRemove)
	return host, nil
}

func mergeConfig(from, to *controller.OperatorConfiguration) {
	if to == nil {
		to = &controller.OperatorConfiguration{}
	}
	if from == nil {
		return
	}
	if from.EnableExperimentalFeatures != nil {
		to.EnableExperimentalFeatures = from.EnableExperimentalFeatures
	}
	if from.Webhook != nil {
		if to.Webhook == nil {
			to.Webhook = &controller.WebhookConfig{}
		}
		if from.Webhook.NodeSelector != nil {
			to.Webhook.NodeSelector = from.Webhook.NodeSelector
		}
		if from.Webhook.Tolerations != nil {
			to.Webhook.Tolerations = from.Webhook.Tolerations
		}
		if from.Webhook.Replicas != nil {
			to.Webhook.Replicas = from.Webhook.Replicas
		}
	}
	if from.OpenShell != nil {
		if to.OpenShell == nil {
			to.OpenShell = &controller.OpenShellConfig{}
		}
		if from.OpenShell.GatewayAddress != "" {
			to.OpenShell.GatewayAddress = from.OpenShell.GatewayAddress
		}
		if from.OpenShell.OIDC != nil {
			if to.OpenShell.OIDC == nil {
				to.OpenShell.OIDC = &controller.OpenShellOIDCConfig{}
			}
			if from.OpenShell.OIDC.Issuer != "" {
				to.OpenShell.OIDC.Issuer = from.OpenShell.OIDC.Issuer
			}
			if from.OpenShell.OIDC.ClientID != "" {
				to.OpenShell.OIDC.ClientID = from.OpenShell.OIDC.ClientID
			}
			if from.OpenShell.OIDC.ClientSecretName != "" {
				to.OpenShell.OIDC.ClientSecretName = from.OpenShell.OIDC.ClientSecretName
			}
			if from.OpenShell.OIDC.Audience != "" {
				to.OpenShell.OIDC.Audience = from.OpenShell.OIDC.Audience
			}
		}
		if from.OpenShell.TLSCertificateConfigmapRef != nil {
			to.OpenShell.TLSCertificateConfigmapRef = mergeTLSCertificateConfigmapRef(from.OpenShell.TLSCertificateConfigmapRef, to.OpenShell.TLSCertificateConfigmapRef)
		}
	}
	if from.Routing != nil {
		if to.Routing == nil {
			to.Routing = &controller.RoutingConfig{}
		}
		if from.Routing.DefaultRoutingClass != "" {
			to.Routing.DefaultRoutingClass = from.Routing.DefaultRoutingClass
		}
		if from.Routing.ClusterHostSuffix != "" {
			to.Routing.ClusterHostSuffix = from.Routing.ClusterHostSuffix
		}
		if from.Routing.ProxyConfig != nil {
			if to.Routing.ProxyConfig == nil {
				to.Routing.ProxyConfig = &controller.Proxy{}
			}
			to.Routing.ProxyConfig = proxy.MergeProxyConfigs(from.Routing.ProxyConfig, defaultConfig.Routing.ProxyConfig)
		}
		if from.Routing.TLSCertificateConfigmapRef != nil {
			if to.Routing.TLSCertificateConfigmapRef == nil {
				to.Routing.TLSCertificateConfigmapRef = &controller.ConfigmapReference{}
			}
			to.Routing.TLSCertificateConfigmapRef = mergeTLSCertificateConfigmapRef(from.Routing.TLSCertificateConfigmapRef, defaultConfig.Routing.TLSCertificateConfigmapRef)
		}
	}
	if from.Workspace != nil {
		if to.Workspace == nil {
			to.Workspace = &controller.WorkspaceConfig{}
		}
		if from.Workspace.StorageClassName != nil {
			to.Workspace.StorageClassName = from.Workspace.StorageClassName
		}
		if from.Workspace.RuntimeClassName != nil {
			to.Workspace.RuntimeClassName = from.Workspace.RuntimeClassName
		}
		if from.Workspace.PVCName != "" {
			to.Workspace.PVCName = from.Workspace.PVCName
		}
		if from.Workspace.ServiceAccount != nil {
			if to.Workspace.ServiceAccount == nil {
				to.Workspace.ServiceAccount = &controller.ServiceAccountConfig{}
			}
			if from.Workspace.ServiceAccount.ServiceAccountName != "" {
				to.Workspace.ServiceAccount.ServiceAccountName = from.Workspace.ServiceAccount.ServiceAccountName
			}
			if from.Workspace.ServiceAccount.DisableCreation != nil {
				to.Workspace.ServiceAccount.DisableCreation = pointer.Bool(*from.Workspace.ServiceAccount.DisableCreation)
			}
			if from.Workspace.ServiceAccount.ServiceAccountTokens != nil {
				to.Workspace.ServiceAccount.ServiceAccountTokens = from.Workspace.ServiceAccount.ServiceAccountTokens
			}
		}
		if from.Workspace.ImagePullPolicy != "" {
			to.Workspace.ImagePullPolicy = from.Workspace.ImagePullPolicy
		}
		if from.Workspace.DeploymentStrategy != "" {
			to.Workspace.DeploymentStrategy = from.Workspace.DeploymentStrategy
		}
		if from.Workspace.IdleTimeout != "" {
			to.Workspace.IdleTimeout = from.Workspace.IdleTimeout
		}
		if from.Workspace.ProgressTimeout != "" {
			to.Workspace.ProgressTimeout = from.Workspace.ProgressTimeout
		}
		if from.Workspace.IgnoredUnrecoverableEvents != nil {
			to.Workspace.IgnoredUnrecoverableEvents = from.Workspace.IgnoredUnrecoverableEvents
		}
		if from.Workspace.CleanupOnStop != nil {
			to.Workspace.CleanupOnStop = from.Workspace.CleanupOnStop
		}
		if from.Workspace.PodSecurityContext != nil {
			to.Workspace.PodSecurityContext = mergePodSecurityContext(to.Workspace.PodSecurityContext, from.Workspace.PodSecurityContext)
		}
		if from.Workspace.ContainerSecurityContext != nil {
			to.Workspace.ContainerSecurityContext = mergeContainerSecurityContext(to.Workspace.ContainerSecurityContext, from.Workspace.ContainerSecurityContext)
		}
		if from.Workspace.StorageAccessMode != nil {
			to.Workspace.StorageAccessMode = from.Workspace.StorageAccessMode
		}
		if from.Workspace.DefaultStorageSize != nil {
			if to.Workspace.DefaultStorageSize == nil {
				to.Workspace.DefaultStorageSize = &controller.StorageSizes{}
			}
			if from.Workspace.DefaultStorageSize.Common != nil {
				commonSizeCopy := from.Workspace.DefaultStorageSize.Common.DeepCopy()
				to.Workspace.DefaultStorageSize.Common = &commonSizeCopy
			}
			if from.Workspace.DefaultStorageSize.PerWorkspace != nil {
				perWorkspaceSizeCopy := from.Workspace.DefaultStorageSize.PerWorkspace.DeepCopy()
				to.Workspace.DefaultStorageSize.PerWorkspace = &perWorkspaceSizeCopy
			}
		}
		if from.Workspace.PersistUserHome != nil {
			if to.Workspace.PersistUserHome == nil {
				to.Workspace.PersistUserHome = &controller.PersistentHomeConfig{}
			}
			if from.Workspace.PersistUserHome.Enabled != nil {
				to.Workspace.PersistUserHome.Enabled = from.Workspace.PersistUserHome.Enabled
			}
			if from.Workspace.PersistUserHome.DisableInitContainer != nil {
				to.Workspace.PersistUserHome.DisableInitContainer = from.Workspace.PersistUserHome.DisableInitContainer
			}
		}
		if from.Workspace.DefaultTemplate != nil {
			templateSpecContentCopy := from.Workspace.DefaultTemplate.DeepCopy()
			to.Workspace.DefaultTemplate = templateSpecContentCopy
		}
		if from.Workspace.SchedulerName != "" {
			to.Workspace.SchedulerName = from.Workspace.SchedulerName
		}
		if from.Workspace.PodAffinity != nil {
			to.Workspace.PodAffinity = from.Workspace.PodAffinity.DeepCopy()
		}
		if from.Workspace.PodAntiAffinity != nil {
			to.Workspace.PodAntiAffinity = from.Workspace.PodAntiAffinity.DeepCopy()
		}
		if from.Workspace.TopologySpreadConstraints != nil {
			topologySpreadConstraintsCopy := make([]corev1.TopologySpreadConstraint, len(from.Workspace.TopologySpreadConstraints))
			for i, constraint := range from.Workspace.TopologySpreadConstraints {
				topologySpreadConstraintsCopy[i] = *constraint.DeepCopy()
			}
			to.Workspace.TopologySpreadConstraints = topologySpreadConstraintsCopy
		}
		if from.Workspace.ProjectCloneConfig != nil {
			if to.Workspace.ProjectCloneConfig == nil {
				to.Workspace.ProjectCloneConfig = &controller.ProjectCloneConfig{}
			}
			if from.Workspace.ProjectCloneConfig.Image != "" {
				to.Workspace.ProjectCloneConfig.Image = from.Workspace.ProjectCloneConfig.Image
			}
			if from.Workspace.ProjectCloneConfig.ImagePullPolicy != "" {
				to.Workspace.ProjectCloneConfig.ImagePullPolicy = from.Workspace.ProjectCloneConfig.ImagePullPolicy
			}
			if from.Workspace.ProjectCloneConfig.Resources != nil {
				if to.Workspace.ProjectCloneConfig.Resources == nil {
					to.Workspace.ProjectCloneConfig.Resources = &corev1.ResourceRequirements{}
				}
				to.Workspace.ProjectCloneConfig.Resources = mergeResources(from.Workspace.ProjectCloneConfig.Resources, to.Workspace.ProjectCloneConfig.Resources)
			}

			// Overwrite env instead of trying to merge, don't want to bother merging lists when
			// the default is empty
			if from.Workspace.ProjectCloneConfig.Env != nil {
				to.Workspace.ProjectCloneConfig.Env = from.Workspace.ProjectCloneConfig.Env
			}
		}
		if from.Workspace.RestoreConfig != nil {
			if to.Workspace.RestoreConfig == nil {
				to.Workspace.RestoreConfig = &controller.RestoreConfig{}
			}
			if from.Workspace.RestoreConfig.ImagePullPolicy != "" {
				to.Workspace.RestoreConfig.ImagePullPolicy = from.Workspace.RestoreConfig.ImagePullPolicy
			}
			if from.Workspace.RestoreConfig.Resources != nil {
				if to.Workspace.RestoreConfig.Resources == nil {
					to.Workspace.RestoreConfig.Resources = &corev1.ResourceRequirements{}
				}
				to.Workspace.RestoreConfig.Resources = mergeResources(from.Workspace.RestoreConfig.Resources, to.Workspace.RestoreConfig.Resources)
			}

			// Overwrite env instead of trying to merge, don't want to bother merging lists when
			// the default is empty
			if from.Workspace.RestoreConfig.Env != nil {
				to.Workspace.RestoreConfig.Env = from.Workspace.RestoreConfig.Env
			}
		}
		if from.Workspace.DefaultContainerResources != nil {
			if to.Workspace.DefaultContainerResources == nil {
				to.Workspace.DefaultContainerResources = &corev1.ResourceRequirements{}
			}
			to.Workspace.DefaultContainerResources = mergeResources(from.Workspace.DefaultContainerResources, to.Workspace.DefaultContainerResources)
		}
		if from.Workspace.ContainerResourceCaps != nil {
			if to.Workspace.ContainerResourceCaps == nil {
				to.Workspace.ContainerResourceCaps = &corev1.ResourceRequirements{}
			}
			to.Workspace.ContainerResourceCaps = mergeResources(from.Workspace.ContainerResourceCaps, to.Workspace.ContainerResourceCaps)
		}

		if from.Workspace.PodAnnotations != nil {
			if to.Workspace.PodAnnotations == nil {
				to.Workspace.PodAnnotations = make(map[string]string)
			}
			for key, value := range from.Workspace.PodAnnotations {
				to.Workspace.PodAnnotations[key] = value
			}
		}

		if from.Workspace.CleanupCronJob != nil {
			if to.Workspace.CleanupCronJob == nil {
				to.Workspace.CleanupCronJob = &controller.CleanupCronJobConfig{}
			}
			if from.Workspace.CleanupCronJob.Enable != nil {
				to.Workspace.CleanupCronJob.Enable = from.Workspace.CleanupCronJob.Enable
			}
			if from.Workspace.CleanupCronJob.DryRun != nil {
				to.Workspace.CleanupCronJob.DryRun = from.Workspace.CleanupCronJob.DryRun
			}
			if from.Workspace.CleanupCronJob.RetainTime != nil {
				to.Workspace.CleanupCronJob.RetainTime = from.Workspace.CleanupCronJob.RetainTime
			}
			if from.Workspace.CleanupCronJob.Schedule != "" {
				to.Workspace.CleanupCronJob.Schedule = from.Workspace.CleanupCronJob.Schedule
			}
		}
		if from.Workspace.BackupCronJob != nil {
			if to.Workspace.BackupCronJob == nil {
				to.Workspace.BackupCronJob = &controller.BackupCronJobConfig{}
			}
			if from.Workspace.BackupCronJob.Enable != nil {
				to.Workspace.BackupCronJob.Enable = from.Workspace.BackupCronJob.Enable
			}
			if from.Workspace.BackupCronJob.Schedule != "" {
				to.Workspace.BackupCronJob.Schedule = from.Workspace.BackupCronJob.Schedule
			}
			if from.Workspace.BackupCronJob.Registry != nil {
				if to.Workspace.BackupCronJob.Registry == nil {
					to.Workspace.BackupCronJob.Registry = &controller.RegistryConfig{}
				}
				if from.Workspace.BackupCronJob.Registry.Path != "" {
					to.Workspace.BackupCronJob.Registry.Path = from.Workspace.BackupCronJob.Registry.Path
				}
				if from.Workspace.BackupCronJob.Registry.AuthSecret != "" {
					to.Workspace.BackupCronJob.Registry.AuthSecret = from.Workspace.BackupCronJob.Registry.AuthSecret
				}
			}
			if from.Workspace.BackupCronJob.OrasConfig != nil {
				if to.Workspace.BackupCronJob.OrasConfig == nil {
					to.Workspace.BackupCronJob.OrasConfig = &controller.OrasConfig{}
				}
				if from.Workspace.BackupCronJob.OrasConfig.ExtraArgs != "" {
					to.Workspace.BackupCronJob.OrasConfig.ExtraArgs = from.Workspace.BackupCronJob.OrasConfig.ExtraArgs
				}
			}
			if from.Workspace.BackupCronJob.BackoffLimit != nil {
				to.Workspace.BackupCronJob.BackoffLimit = from.Workspace.BackupCronJob.BackoffLimit
			}
		}

		if from.Workspace.PostStartTimeout != "" {
			to.Workspace.PostStartTimeout = from.Workspace.PostStartTimeout
		}

		if from.Workspace.HostUsers != nil {
			to.Workspace.HostUsers = from.Workspace.HostUsers
		}

		if from.Workspace.InitContainers != nil {
			initContainersCopy := make([]corev1.Container, len(from.Workspace.InitContainers))
			for i, container := range from.Workspace.InitContainers {
				initContainersCopy[i] = *container.DeepCopy()
			}
			to.Workspace.InitContainers = initContainersCopy
		}

		if from.Workspace.Overrides != nil {
			if to.Workspace.Overrides == nil {
				to.Workspace.Overrides = &controller.OverrideConfig{}
			}
			if from.Workspace.Overrides.RestrictedContainerOverrideFields != nil {
				to.Workspace.Overrides.RestrictedContainerOverrideFields = from.Workspace.Overrides.RestrictedContainerOverrideFields
			}
			if from.Workspace.Overrides.RestrictedPodOverrideFields != nil {
				to.Workspace.Overrides.RestrictedPodOverrideFields = from.Workspace.Overrides.RestrictedPodOverrideFields
			}
		}
		if from.Workspace.NetworkPolicy != nil {
			if to.Workspace.NetworkPolicy == nil {
				to.Workspace.NetworkPolicy = &controller.NetworkPolicyConfig{}
			}
			if from.Workspace.NetworkPolicy.Enabled != nil {
				to.Workspace.NetworkPolicy.Enabled = from.Workspace.NetworkPolicy.Enabled
			}
			if from.Workspace.NetworkPolicy.Ingress != nil {
				to.Workspace.NetworkPolicy.Ingress = from.Workspace.NetworkPolicy.Ingress
			}
			if from.Workspace.NetworkPolicy.Egress != nil {
				to.Workspace.NetworkPolicy.Egress = from.Workspace.NetworkPolicy.Egress
			}
		}
	}
}

func mergePodSecurityContext(base, patch *corev1.PodSecurityContext) *corev1.PodSecurityContext {
	baseBytes, err := json.Marshal(base)
	if err != nil {
		log.Info("Failed to serialize base pod security context: %s", err)
		return base
	}
	patchBytes, err := json.Marshal(patch)
	if err != nil {
		log.Info("Failed to serialize configured pod security context: %s", err)
		return base
	}
	patchedBytes, err := strategicpatch.StrategicMergePatch(baseBytes, patchBytes, &corev1.PodSecurityContext{})
	if err != nil {
		log.Info("Failed to merge configured pod security context: %s", err)
		return base
	}
	patched := &corev1.PodSecurityContext{}
	if err := json.Unmarshal(patchedBytes, patched); err != nil {
		log.Info("Failed to deserialize patched pod security context: %s", patched)
		return base
	}
	return patched
}

func mergeContainerSecurityContext(base, patch *corev1.SecurityContext) *corev1.SecurityContext {
	baseBytes, err := json.Marshal(base)
	if err != nil {
		log.Info("Failed to serialize base container security context: %s", err)
		return base
	}
	patchBytes, err := json.Marshal(patch)
	if err != nil {
		log.Info("Failed to serialize configured container security context: %s", err)
		return base
	}
	patchedBytes, err := strategicpatch.StrategicMergePatch(baseBytes, patchBytes, &corev1.SecurityContext{})
	if err != nil {
		log.Info("Failed to merge configured container security context: %s", err)
		return base
	}
	patched := &corev1.SecurityContext{}
	if err := json.Unmarshal(patchedBytes, patched); err != nil {
		log.Info("Failed to deserialize patched container security context: %s", patched)
		return base
	}
	return patched
}

func mergeTLSCertificateConfigmapRef(operatorConfig, clusterConfig *controller.ConfigmapReference) *controller.ConfigmapReference {
	if clusterConfig == nil {
		return operatorConfig
	}
	if operatorConfig == nil {
		return clusterConfig
	}
	mergedConfigmapReference := &controller.ConfigmapReference{
		Name:      operatorConfig.Name,
		Namespace: operatorConfig.Namespace,
	}

	if mergedConfigmapReference.Name == "" {
		mergedConfigmapReference.Name = clusterConfig.Name
	}
	if mergedConfigmapReference.Namespace == "" {
		mergedConfigmapReference.Namespace = clusterConfig.Namespace
	}

	return mergedConfigmapReference
}

func mergeResources(from, to *corev1.ResourceRequirements) *corev1.ResourceRequirements {
	result := to.DeepCopy()
	if from.Limits != nil {
		if result.Limits == nil {
			result.Limits = corev1.ResourceList{}
		}
		if cpu, ok := from.Limits[corev1.ResourceCPU]; ok {
			result.Limits[corev1.ResourceCPU] = cpu
		}
		if memory, ok := from.Limits[corev1.ResourceMemory]; ok {
			result.Limits[corev1.ResourceMemory] = memory
		}
	}
	if from.Requests != nil {
		if result.Requests == nil {
			result.Requests = corev1.ResourceList{}
		}
		if cpu, ok := from.Requests[corev1.ResourceCPU]; ok {
			result.Requests[corev1.ResourceCPU] = cpu
		}
		if memory, ok := from.Requests[corev1.ResourceMemory]; ok {
			result.Requests[corev1.ResourceMemory] = memory
		}
	}
	return result
}

func GetCurrentConfigString(currConfig *controller.OperatorConfiguration) string {
	if currConfig == nil {
		return ""
	}

	routing := currConfig.Routing
	var config []string
	if routing != nil {
		if routing.ClusterHostSuffix != "" && routing.ClusterHostSuffix != defaultConfig.Routing.ClusterHostSuffix {
			config = append(config, fmt.Sprintf("routing.clusterHostSuffix=%s", routing.ClusterHostSuffix))
		}
		if routing.DefaultRoutingClass != defaultConfig.Routing.DefaultRoutingClass {
			config = append(config, fmt.Sprintf("routing.defaultRoutingClass=%s", routing.DefaultRoutingClass))
		}
	}
	webhook := currConfig.Webhook
	if webhook != nil {
		if webhook.NodeSelector != nil {
			webhookNodeSelectors := make([]string, 0)
			for label, value := range webhook.NodeSelector {
				webhookNodeSelectors = append(webhookNodeSelectors, fmt.Sprintf("%s=%s", label, value))
			}
			config = append(config, fmt.Sprintf("webhook.nodeSelectors=[%s]", strings.Join(webhookNodeSelectors, ", ")))
		}
		if webhook.Tolerations != nil {
			webhookTolerations := make([]string, 0)
			for _, toleration := range webhook.Tolerations {
				webhookTolerations = append(webhookTolerations, toleration.String())
			}
			config = append(config, fmt.Sprintf("webhook.tolerations=[%s]", strings.Join(webhookTolerations, ", ")))
		}
		if webhook.Replicas != nil && *webhook.Replicas != *defaultConfig.Webhook.Replicas {
			config = append(config, fmt.Sprintf("webhook.replicas=%d", *webhook.Replicas))
		}
	}
	workspace := currConfig.Workspace
	if workspace != nil {
		if workspace.ImagePullPolicy != defaultConfig.Workspace.ImagePullPolicy {
			config = append(config, fmt.Sprintf("workspace.imagePullPolicy=%s", workspace.ImagePullPolicy))
		}
		if workspace.DeploymentStrategy != defaultConfig.Workspace.DeploymentStrategy {
			config = append(config, fmt.Sprintf("workspace.deploymentStrategy=%s", workspace.DeploymentStrategy))
		}
		if workspace.NetworkPolicy != nil && pointer.BoolDeref(workspace.NetworkPolicy.Enabled, constants.DefaultNetworkPolicyEnabled) {
			config = append(config, "workspace.networkPolicy.enabled=true")
		}
		if workspace.PVCName != defaultConfig.Workspace.PVCName {
			config = append(config, fmt.Sprintf("workspace.pvcName=%s", workspace.PVCName))
		}
		if workspace.ServiceAccount != nil {
			if workspace.ServiceAccount.ServiceAccountName != defaultConfig.Workspace.ServiceAccount.ServiceAccountName {
				config = append(config, fmt.Sprintf("workspace.serviceAccount.serviceAccountName=%s", workspace.ServiceAccount.ServiceAccountName))
			}
			if workspace.ServiceAccount.DisableCreation != nil && *workspace.ServiceAccount.DisableCreation != *defaultConfig.Workspace.ServiceAccount.DisableCreation {
				config = append(config, fmt.Sprintf("workspace.serviceAccount.disableCreation=%t", *workspace.ServiceAccount.DisableCreation))
			}
			if workspace.ServiceAccount.ServiceAccountTokens != nil {
				serviceAccountTokens := make([]string, 0)
				for _, saToken := range workspace.ServiceAccount.ServiceAccountTokens {
					serviceAccountTokens = append(serviceAccountTokens, saToken.String())
				}
				config = append(config, fmt.Sprintf("workspace.serviceAccount.serviceAccountTokens=[%s]", strings.Join(serviceAccountTokens, ", ")))
			}
		}
		if workspace.StorageClassName != nil && workspace.StorageClassName != defaultConfig.Workspace.StorageClassName {
			config = append(config, fmt.Sprintf("workspace.storageClassName=%s", *workspace.StorageClassName))
		}
		if workspace.RuntimeClassName != nil && workspace.RuntimeClassName != defaultConfig.Workspace.RuntimeClassName {
			config = append(config, fmt.Sprintf("workspace.runtimeClassName=%s", *workspace.RuntimeClassName))
		}
		if workspace.IdleTimeout != defaultConfig.Workspace.IdleTimeout {
			config = append(config, fmt.Sprintf("workspace.idleTimeout=%s", workspace.IdleTimeout))
		}
		if workspace.PostStartTimeout != defaultConfig.Workspace.PostStartTimeout {
			config = append(config, fmt.Sprintf("workspace.postStartTimeout=%s", workspace.PostStartTimeout))
		}
		if workspace.ProgressTimeout != "" && workspace.ProgressTimeout != defaultConfig.Workspace.ProgressTimeout {
			config = append(config, fmt.Sprintf("workspace.progressTimeout=%s", workspace.ProgressTimeout))
		}
		if workspace.IgnoredUnrecoverableEvents != nil {
			config = append(config, fmt.Sprintf("workspace.ignoredUnrecoverableEvents=%s",
				strings.Join(workspace.IgnoredUnrecoverableEvents, ";")))
		}
		if workspace.CleanupOnStop != nil && *workspace.CleanupOnStop != *defaultConfig.Workspace.CleanupOnStop {
			config = append(config, fmt.Sprintf("workspace.cleanupOnStop=%t", *workspace.CleanupOnStop))
		}
		if workspace.DefaultStorageSize != nil {
			if workspace.DefaultStorageSize.Common != nil && workspace.DefaultStorageSize.Common.String() != defaultConfig.Workspace.DefaultStorageSize.Common.String() {
				config = append(config, fmt.Sprintf("workspace.defaultStorageSize.common=%s", workspace.DefaultStorageSize.Common.String()))
			}
			if workspace.DefaultStorageSize.PerWorkspace != nil && workspace.DefaultStorageSize.PerWorkspace.String() != defaultConfig.Workspace.DefaultStorageSize.PerWorkspace.String() {
				config = append(config, fmt.Sprintf("workspace.defaultStorageSize.perWorkspace=%s", workspace.DefaultStorageSize.PerWorkspace.String()))
			}
		}
		if workspace.PersistUserHome != nil {
			if workspace.PersistUserHome.Enabled != nil && *workspace.PersistUserHome.Enabled != *defaultConfig.Workspace.PersistUserHome.Enabled {
				config = append(config, fmt.Sprintf("workspace.persistUserHome.enabled=%t", *workspace.PersistUserHome.Enabled))
			}
			if workspace.PersistUserHome.DisableInitContainer != nil && *workspace.PersistUserHome.DisableInitContainer != *defaultConfig.Workspace.PersistUserHome.DisableInitContainer {
				config = append(config, fmt.Sprintf("workspace.persistUserHome.disableInitContainer=%t", *workspace.PersistUserHome.DisableInitContainer))
			}
		}
		if !reflect.DeepEqual(workspace.PodSecurityContext, defaultConfig.Workspace.PodSecurityContext) {
			config = append(config, "workspace.podSecurityContext is set")
		}
		if !reflect.DeepEqual(workspace.ContainerSecurityContext, defaultConfig.Workspace.ContainerSecurityContext) {
			config = append(config, "workspace.containerSecurityContext is set")
		}
		if workspace.DefaultTemplate != nil {
			config = append(config, "workspace.defaultTemplate is set")
		}
		if workspace.SchedulerName != "" {
			config = append(config, fmt.Sprintf("workspace.schedulerName=%s", workspace.SchedulerName))
		}
		if !reflect.DeepEqual(workspace.PodAffinity, defaultConfig.Workspace.PodAffinity) {
			config = append(config, "workspace.podAffinity is set")
		}
		if !reflect.DeepEqual(workspace.PodAntiAffinity, defaultConfig.Workspace.PodAntiAffinity) {
			config = append(config, "workspace.podAntiAffinity is set")
		}
		if !reflect.DeepEqual(workspace.TopologySpreadConstraints, defaultConfig.Workspace.TopologySpreadConstraints) {
			config = append(config, "workspace.topologySpreadConstraints is set")
		}
		if workspace.ProjectCloneConfig != nil {
			if workspace.ProjectCloneConfig.Image != defaultConfig.Workspace.ProjectCloneConfig.Image {
				config = append(config, fmt.Sprintf("workspace.projectClone.image=%s", workspace.ProjectCloneConfig.Image))
			}
			if workspace.ProjectCloneConfig.ImagePullPolicy != defaultConfig.Workspace.ProjectCloneConfig.ImagePullPolicy {
				config = append(config, fmt.Sprintf("workspace.projectClone.imagePullPolicy=%s", workspace.ProjectCloneConfig.ImagePullPolicy))
			}
			if workspace.ProjectCloneConfig.Env != nil {
				config = append(config, "workspace.projectClone.env is set")
			}
			if !reflect.DeepEqual(workspace.ProjectCloneConfig.Resources, defaultConfig.Workspace.ProjectCloneConfig.Resources) {
				config = append(config, "workspace.projectClone.resources is set")
			}
		}
		if !reflect.DeepEqual(workspace.DefaultContainerResources, defaultConfig.Workspace.DefaultContainerResources) {
			config = append(config, "workspace.defaultContainerResources is set")
		}
		if workspace.ContainerResourceCaps != nil {
			config = append(config, "workspace.containerResourceCaps is set")
		}
		if !reflect.DeepEqual(workspace.PodAnnotations, defaultConfig.Workspace.PodAnnotations) {
			config = append(config, "workspace.podAnnotations is set")
		}
		if workspace.CleanupCronJob != nil {
			if workspace.CleanupCronJob.Enable != nil && *workspace.CleanupCronJob.Enable != *defaultConfig.Workspace.CleanupCronJob.Enable {
				config = append(config, fmt.Sprintf("workspace.cleanupCronJob.enable=%t", *workspace.CleanupCronJob.Enable))
			}
			if workspace.CleanupCronJob.DryRun != nil && *workspace.CleanupCronJob.DryRun != *defaultConfig.Workspace.CleanupCronJob.DryRun {
				config = append(config, fmt.Sprintf("workspace.cleanupCronJob.dryRun=%t", *workspace.CleanupCronJob.DryRun))
			}
			if workspace.CleanupCronJob.RetainTime != nil && *workspace.CleanupCronJob.RetainTime != *defaultConfig.Workspace.CleanupCronJob.RetainTime {
				config = append(config, fmt.Sprintf("workspace.cleanupCronJob.retainTime=%d", *workspace.CleanupCronJob.RetainTime))
			}
			if workspace.CleanupCronJob.Schedule != defaultConfig.Workspace.CleanupCronJob.Schedule {
				config = append(config, fmt.Sprintf("workspace.cleanupCronJob.cronJobScript=%s", workspace.CleanupCronJob.Schedule))
			}
		}
		if workspace.BackupCronJob != nil {
			if workspace.BackupCronJob.Enable != nil && *workspace.BackupCronJob.Enable != *defaultConfig.Workspace.BackupCronJob.Enable {
				config = append(config, fmt.Sprintf("workspace.backupCronJob.enable=%t", *workspace.BackupCronJob.Enable))
			}
			if workspace.BackupCronJob.Schedule != defaultConfig.Workspace.BackupCronJob.Schedule {
				config = append(config, fmt.Sprintf("workspace.backupCronJob.schedule=%s", workspace.BackupCronJob.Schedule))
			}
			if workspace.BackupCronJob.Registry != nil {
				config = append(config, fmt.Sprintf("workspace.backupCronJob.registry.path=%s", workspace.BackupCronJob.Registry.Path))
				config = append(config, fmt.Sprintf("workspace.backupCronJob.registry.authSecret=%s", workspace.BackupCronJob.Registry.AuthSecret))
			}
			if workspace.BackupCronJob.OrasConfig != nil {
				if workspace.BackupCronJob.OrasConfig.ExtraArgs != "" {
					config = append(config, fmt.Sprintf("workspace.backupCronJob.orasConfig.extraArgs=%s", workspace.BackupCronJob.OrasConfig.ExtraArgs))
				}
			}
			if workspace.BackupCronJob.BackoffLimit != nil && *workspace.BackupCronJob.BackoffLimit != *defaultConfig.Workspace.BackupCronJob.BackoffLimit {
				config = append(config, fmt.Sprintf("workspace.backupCronJob.backoffLimit=%d", *workspace.BackupCronJob.BackoffLimit))
			}
		}
		if workspace.HostUsers != nil {
			config = append(config, fmt.Sprintf("workspace.hostUsers=%t", *workspace.HostUsers))
		}
		if workspace.Overrides != nil {
			if workspace.Overrides.RestrictedContainerOverrideFields != nil {
				config = append(config, fmt.Sprintf("workspace.overrides.restrictedContainerOverrideFields=[%s]", strings.Join(workspace.Overrides.RestrictedContainerOverrideFields, ", ")))
			}
			if workspace.Overrides.RestrictedPodOverrideFields != nil {
				config = append(config, fmt.Sprintf("workspace.overrides.restrictedPodOverrideFields=[%s]", strings.Join(workspace.Overrides.RestrictedPodOverrideFields, ", ")))
			}
		}
		if len(workspace.InitContainers) > 0 {
			initContainerNames := make([]string, len(workspace.InitContainers))
			for i, container := range workspace.InitContainers {
				initContainerNames[i] = container.Name
			}
			config = append(config, fmt.Sprintf("workspace.initContainers=[%s]", strings.Join(initContainerNames, ", ")))
		}
	}
	if currConfig.EnableExperimentalFeatures != nil && *currConfig.EnableExperimentalFeatures {
		config = append(config, "enableExperimentalFeatures=true")
	}
	// Only names and addresses are printed for OpenShell; the client secret itself is never read here.
	if openShell := currConfig.OpenShell; openShell != nil {
		if openShell.GatewayAddress != "" {
			config = append(config, fmt.Sprintf("openshell.gatewayAddress=%s", openShell.GatewayAddress))
		}
		if openShell.OIDC != nil {
			if openShell.OIDC.Issuer != "" {
				config = append(config, fmt.Sprintf("openshell.oidc.issuer=%s", openShell.OIDC.Issuer))
			}
			if openShell.OIDC.ClientID != "" {
				config = append(config, fmt.Sprintf("openshell.oidc.clientID=%s", openShell.OIDC.ClientID))
			}
			if openShell.OIDC.ClientSecretName != "" {
				config = append(config, fmt.Sprintf("openshell.oidc.clientSecretName=%s", openShell.OIDC.ClientSecretName))
			}
			if openShell.OIDC.Audience != "" {
				config = append(config, fmt.Sprintf("openshell.oidc.audience=%s", openShell.OIDC.Audience))
			}
		}
		if openShell.TLSCertificateConfigmapRef != nil {
			config = append(config, fmt.Sprintf("openshell.tlsCertificateConfigmapRef=%s/%s", openShell.TLSCertificateConfigmapRef.Namespace, openShell.TLSCertificateConfigmapRef.Name))
		}
	}
	if len(config) == 0 {
		return ""
	} else {
		return strings.Join(config, ",")
	}
}

// logCurrentConfig formats the current operator configuration as a plain string
func logCurrentConfig() {
	currConfig := GetCurrentConfigString(internalConfig)
	if len(currConfig) == 0 {
		log.Info("Updated config to [(default config)]")
	} else {
		log.Info(fmt.Sprintf("Updated config to [%s]", currConfig))
	}

	if internalConfig.Routing.ProxyConfig != nil {
		log.Info("Resolved proxy configuration", "proxy", internalConfig.Routing.ProxyConfig)
	}
}
