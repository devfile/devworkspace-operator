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
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	openshellv1 "github.com/NVIDIA/OpenShell/sdk/go/openshell/v1"
	"github.com/NVIDIA/OpenShell/sdk/go/openshell/v1/oidc"
	corev1 "k8s.io/api/core/v1"
	k8sErrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/devfile/devworkspace-operator/apis/controller/v1alpha1"
	"github.com/devfile/devworkspace-operator/pkg/constants"
)

const (
	// ClientSecretKey is the key, in the Secret named by the OpenShell OIDC
	// configuration, that holds the OAuth2 client secret.
	ClientSecretKey = "client-secret"
	// CACertificateKey is the key, in the ConfigMap referenced by the OpenShell
	// configuration, that holds the PEM CA bundle used to verify the gateway.
	CACertificateKey = "ca.crt"
	// GatewayCADir is the directory the gateway CA bundle is written to. The
	// operator's root filesystem is read-only, so its Deployment mounts a
	// writable volume here.
	GatewayCADir = "/tmp/openshell-gateway-cert"

	// tokenRequestTimeout bounds one token request to the OIDC issuer.
	tokenRequestTimeout = 30 * time.Second
)

// gatewayCADir is GatewayCADir, as a variable so that tests can change it.
var gatewayCADir = GatewayCADir

// ErrNotConfigured is returned when no gateway is configured.
var ErrNotConfigured = errors.New("openshell gateway is not configured")

var log = ctrl.Log.WithName("openshell")

// ClientProvider hands out a long-lived OpenShell Gateway client.
type ClientProvider interface {
	// Get returns a client for cfg, reusing the cached one when cfg is unchanged.
	// It returns ErrNotConfigured when cfg is nil or has no gateway address.
	// Callers must not close the returned client; the provider owns it.
	//
	// When cfg or the contents of the gateway's CA bundle changed, Get builds a
	// new client and closes the previous one at once, without waiting for calls
	// that are still running on it. Such a call fails, usually as cancelled or
	// unavailable, and nothing says that it did not reach the gateway. A caller
	// that can run while another one calls Get must treat that failure as
	// temporary and repeat its work with the client from a new call to Get.
	//
	// Tokens for the gateway are requested from the OIDC issuer by the SDK. It
	// verifies the issuer against the system certificate roots of the operator's
	// container and takes a proxy from the environment only.
	Get(ctx context.Context, cfg *v1alpha1.OpenShellConfig) (openshellv1.ClientInterface, error)
	// Close releases the cached client and any files it created.
	Close() error
}

// NewClientProvider returns a ClientProvider that reads the client secret and
// the CA bundle through reader. The client secret is looked up in
// operatorNamespace. Constructing the provider does nothing else: no client is
// built and nothing is read until Get is called with a gateway configuration.
//
// The reader must be able to read the Secret named by the configuration and the
// referenced ConfigMap. The operator's cache only holds labelled objects, so
// with a cached reader the Secret needs the controller.devfile.io/watch-secret
// label and the ConfigMap the controller.devfile.io/watch-configmap label.
func NewClientProvider(reader client.Reader, operatorNamespace string) ClientProvider {
	return &clientProvider{reader: reader, operatorNamespace: operatorNamespace, newClient: NewClient}
}

// cacheKey identifies the configuration a cached client was built from.
type cacheKey struct {
	address    string
	issuer     string
	clientID   string
	audience   string
	secretName string
	caHash     string
}

type clientProvider struct {
	reader            client.Reader
	operatorNamespace string
	// newClient builds the gateway client; tests replace it to observe the
	// configuration passed to the SDK.
	newClient func(cfg openshellv1.Config) (openshellv1.ClientInterface, error)

	mu     sync.Mutex
	key    cacheKey
	client openshellv1.ClientInterface
	caFile string
}

func (p *clientProvider) Get(ctx context.Context, cfg *v1alpha1.OpenShellConfig) (openshellv1.ClientInterface, error) {
	if cfg == nil || cfg.GatewayAddress == "" {
		return nil, ErrNotConfigured
	}
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}

	caBundle, err := p.readCABundle(ctx, cfg.TLSCertificateConfigmapRef)
	if err != nil {
		return nil, err
	}

	key := cacheKey{
		address:    cfg.GatewayAddress,
		issuer:     cfg.OIDC.Issuer,
		clientID:   cfg.OIDC.ClientID,
		audience:   cfg.OIDC.Audience,
		secretName: cfg.OIDC.ClientSecretName,
	}
	if caBundle != nil {
		sum := sha256.Sum256(caBundle)
		key.caHash = hex.EncodeToString(sum[:])
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.client != nil && p.key == key {
		return p.client, nil
	}

	newClient, caFile, err := p.buildClient(cfg, caBundle)
	if err != nil {
		return nil, err
	}

	// The new client is in place before the old one is released, so a failed
	// rebuild leaves the previous client usable.
	oldClient, oldCAFile := p.client, p.caFile
	p.client, p.caFile, p.key = newClient, caFile, key
	if oldClient != nil {
		log.Info("OpenShell gateway configuration changed; replaced the cached client", "gatewayAddress", cfg.GatewayAddress)
	}
	if err := release(oldClient, oldCAFile); err != nil {
		log.Error(err, "Failed to release the previous OpenShell gateway client")
	}
	return newClient, nil
}

func (p *clientProvider) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	oldClient, oldCAFile := p.client, p.caFile
	p.client, p.caFile, p.key = nil, "", cacheKey{}
	return release(oldClient, oldCAFile)
}

// validateConfig checks the fields required to authenticate to the gateway.
func validateConfig(cfg *v1alpha1.OpenShellConfig) error {
	if cfg.OIDC == nil {
		return errors.New("invalid openshell configuration: oidc must be set")
	}
	if cfg.OIDC.Issuer == "" {
		return errors.New("invalid openshell configuration: oidc.issuer must be set")
	}
	if cfg.OIDC.ClientID == "" {
		return errors.New("invalid openshell configuration: oidc.clientID must be set")
	}
	if cfg.OIDC.ClientSecretName == "" {
		return errors.New("invalid openshell configuration: oidc.clientSecretName must be set")
	}
	return nil
}

// buildClient creates a gateway client for cfg without contacting the gateway
// or the issuer. When caBundle is set it is written to a private temporary
// file, whose path is returned so that it can be removed along with the client.
func (p *clientProvider) buildClient(cfg *v1alpha1.OpenShellConfig, caBundle []byte) (openshellv1.ClientInterface, string, error) {
	// The SDK's provider requests a token on first use, keeps it in memory only
	// and renews it shortly before it expires.
	auth, err := oidc.NewClientCredentialsAuth(
		oidc.WithIssuer(cfg.OIDC.Issuer),
		oidc.WithClientID(cfg.OIDC.ClientID),
		oidc.WithAudience(cfg.OIDC.Audience),
		oidc.WithClientSecretProvider(p.clientSecretProvider(cfg.OIDC.ClientSecretName)),
		oidc.WithTimeout(tokenRequestTimeout),
	)
	if err != nil {
		return nil, "", fmt.Errorf("failed to set up authentication for the openshell gateway: %w", err)
	}

	sdkConfig := openshellv1.Config{
		Address: cfg.GatewayAddress,
		Auth:    auth,
	}
	// With no TLS settings the SDK verifies the gateway against the system
	// roots. Insecure is never set: client-credentials auth requires transport
	// security.
	caFile := ""
	if caBundle != nil {
		caFile, err = writeCAFile(caBundle)
		if err != nil {
			return nil, "", err
		}
		sdkConfig.TLS = &openshellv1.TLSConfig{CAFile: caFile}
	}

	newClient, err := p.newClient(sdkConfig)
	if err != nil {
		if caFile != "" {
			_ = os.Remove(caFile)
		}
		return nil, "", fmt.Errorf("failed to create openshell gateway client: %w", err)
	}
	return newClient, caFile, nil
}

// clientSecretProvider returns a function that reads the OAuth2 client secret
// from the cluster. It is called for each token request, so a rotated secret is
// picked up without rebuilding the client.
//
// The SDK does not pass on the error of this function, so it is logged here.
func (p *clientProvider) clientSecretProvider(secretName string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		value, err := p.readClientSecret(ctx, secretName)
		if err != nil {
			log.Error(err, "Failed to read the OpenShell client secret")
		}
		return value, err
	}
}

func (p *clientProvider) readClientSecret(ctx context.Context, secretName string) (string, error) {
	secret := &corev1.Secret{}
	namespacedName := types.NamespacedName{Name: secretName, Namespace: p.operatorNamespace}
	if err := p.reader.Get(ctx, namespacedName, secret); err != nil {
		if k8sErrors.IsNotFound(err) {
			err = fmt.Errorf("openshell client secret %s not found: the Secret must exist and have the label %s=true: %w",
				namespacedName, constants.DevWorkspaceWatchSecretLabel, err)
		} else {
			err = fmt.Errorf("failed to read openshell client secret %s: %w", namespacedName, err)
		}
		return "", err
	}
	value, ok := secret.Data[ClientSecretKey]
	if !ok || len(value) == 0 {
		return "", fmt.Errorf("openshell client secret %s has no %q key", namespacedName, ClientSecretKey)
	}
	return string(value), nil
}

// readCABundle returns the CA bundle from the referenced ConfigMap, or nil
// when no ConfigMap is referenced.
func (p *clientProvider) readCABundle(ctx context.Context, ref *v1alpha1.ConfigmapReference) ([]byte, error) {
	if ref == nil {
		return nil, nil
	}
	namespacedName := types.NamespacedName{Name: ref.Name, Namespace: ref.Namespace}
	if namespacedName.Namespace == "" {
		namespacedName.Namespace = p.operatorNamespace
	}
	configMap := &corev1.ConfigMap{}
	if err := p.reader.Get(ctx, namespacedName, configMap); err != nil {
		if k8sErrors.IsNotFound(err) {
			return nil, fmt.Errorf("openshell gateway CA configmap %s not found: the ConfigMap must exist and have the label %s=true: %w",
				namespacedName, constants.DevWorkspaceWatchConfigMapLabel, err)
		}
		return nil, fmt.Errorf("failed to read openshell gateway CA configmap %s: %w", namespacedName, err)
	}
	if value, ok := configMap.Data[CACertificateKey]; ok && value != "" {
		return []byte(value), nil
	}
	if value, ok := configMap.BinaryData[CACertificateKey]; ok && len(value) > 0 {
		return value, nil
	}
	return nil, fmt.Errorf("openshell gateway CA configmap %s has no %q key", namespacedName, CACertificateKey)
}

// writeCAFile writes caBundle to a new file readable only by the operator,
// because the SDK accepts a CA only as a file path.
//
// The file is created in GatewayCADir. When that directory does not exist, as
// when the operator runs outside its Deployment, the default directory for
// temporary files is used.
func writeCAFile(caBundle []byte) (string, error) {
	dir := ""
	if info, err := os.Stat(gatewayCADir); err == nil && info.IsDir() {
		dir = gatewayCADir
	} else {
		log.Info("The directory for the OpenShell gateway CA does not exist; using the default directory for temporary files",
			"directory", gatewayCADir, "fallback", os.TempDir())
	}
	// os.CreateTemp creates the file with mode 0600.
	file, err := os.CreateTemp(dir, "openshell-gateway-ca-*.crt")
	if err != nil {
		return "", fmt.Errorf("failed to create openshell gateway CA file: %w", err)
	}
	_, writeErr := file.Write(caBundle)
	closeErr := file.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		_ = os.Remove(file.Name())
		return "", fmt.Errorf("failed to write openshell gateway CA file: %w", err)
	}
	return file.Name(), nil
}

// release closes a client and removes its CA file. Both arguments may be empty.
func release(oldClient openshellv1.ClientInterface, caFile string) error {
	var errs []error
	if oldClient != nil {
		if err := oldClient.Close(); err != nil {
			errs = append(errs, fmt.Errorf("failed to close openshell gateway client: %w", err))
		}
	}
	if caFile != "" {
		if err := os.Remove(caFile); err != nil && !os.IsNotExist(err) {
			errs = append(errs, fmt.Errorf("failed to remove openshell gateway CA file: %w", err))
		}
	}
	return errors.Join(errs...)
}
