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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	openshellv1 "github.com/NVIDIA/OpenShell/sdk/go/openshell/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/devfile/devworkspace-operator/apis/controller/v1alpha1"
)

const (
	testOperatorNamespace = "test-operator-namespace"
	// Nothing listens on this address; no test may connect to it.
	testGatewayAddress = "127.0.0.1:1"
	testSecretName     = "openshell-client"
	testCAConfigMap    = "openshell-gateway-ca"
	testSecretValue    = "test-client-secret-value"
)

// trackedClient counts how many times the provider closed a client.
type trackedClient struct {
	openshellv1.ClientInterface
	mu     sync.Mutex
	closed int
}

func (c *trackedClient) Close() error {
	c.mu.Lock()
	c.closed++
	c.mu.Unlock()
	return c.ClientInterface.Close()
}

func (c *trackedClient) closeCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// builds records what the provider passed to the SDK.
type builds struct {
	mu      sync.Mutex
	configs []openshellv1.Config
}

func (b *builds) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.configs)
}

func (b *builds) last(t *testing.T) openshellv1.Config {
	b.mu.Lock()
	defer b.mu.Unlock()
	require.NotEmpty(t, b.configs, "no client was built")
	return b.configs[len(b.configs)-1]
}

// newTestProvider returns a provider that builds real SDK clients through
// NewClient, wrapped so that tests can see the SDK configuration and whether
// each client was closed.
func newTestProvider(t *testing.T, objs ...client.Object) (*clientProvider, client.Client, *builds) {
	t.Helper()
	k8sClient := fake.NewClientBuilder().WithObjects(objs...).Build()
	provider := NewClientProvider(k8sClient, testOperatorNamespace).(*clientProvider)
	recorded := &builds{}
	provider.newClient = func(cfg openshellv1.Config) (openshellv1.ClientInterface, error) {
		sdkClient, err := NewClient(cfg)
		if err != nil {
			return nil, err
		}
		recorded.mu.Lock()
		recorded.configs = append(recorded.configs, cfg)
		recorded.mu.Unlock()
		return &trackedClient{ClientInterface: sdkClient}, nil
	}
	t.Cleanup(func() { _ = provider.Close() })
	return provider, k8sClient, recorded
}

func testOpenShellConfig() *v1alpha1.OpenShellConfig {
	return &v1alpha1.OpenShellConfig{
		GatewayAddress: testGatewayAddress,
		OIDC: &v1alpha1.OpenShellOIDCConfig{
			Issuer:           "https://issuer.invalid/realms/test",
			ClientID:         "devworkspace-operator",
			ClientSecretName: testSecretName,
			Audience:         "openshell-gateway",
		},
	}
}

func testOpenShellConfigWithCA() *v1alpha1.OpenShellConfig {
	cfg := testOpenShellConfig()
	cfg.TLSCertificateConfigmapRef = &v1alpha1.ConfigmapReference{Name: testCAConfigMap, Namespace: testOperatorNamespace}
	return cfg
}

func testSecret(value string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: testSecretName, Namespace: testOperatorNamespace},
		Data:       map[string][]byte{ClientSecretKey: []byte(value)},
	}
}

func testCAConfigMapObject(caBundle string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: testCAConfigMap, Namespace: testOperatorNamespace},
		Data:       map[string]string{CACertificateKey: caBundle},
	}
}

// generateTestCA returns a new self-signed CA certificate in PEM form.
func generateTestCA(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: "test-openshell-gateway-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func TestGetReturnsErrNotConfigured(t *testing.T) {
	tests := []struct {
		name string
		cfg  *v1alpha1.OpenShellConfig
	}{
		{name: "nil config", cfg: nil},
		{name: "empty config", cfg: &v1alpha1.OpenShellConfig{}},
		{
			name: "empty gateway address",
			cfg:  &v1alpha1.OpenShellConfig{OIDC: testOpenShellConfig().OIDC},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			provider, _, recorded := newTestProvider(t)
			sdkClient, err := provider.Get(context.Background(), tt.cfg, nil)
			assert.ErrorIs(t, err, ErrNotConfigured)
			assert.Nil(t, sdkClient)
			assert.Zero(t, recorded.count(), "no client should be built")
		})
	}
}

func TestGetValidatesOIDCConfig(t *testing.T) {
	tests := []struct {
		name          string
		mutate        func(cfg *v1alpha1.OpenShellConfig)
		expectedError string
	}{
		{
			name:          "missing oidc section",
			mutate:        func(cfg *v1alpha1.OpenShellConfig) { cfg.OIDC = nil },
			expectedError: "oidc must be set",
		},
		{
			name:          "missing issuer",
			mutate:        func(cfg *v1alpha1.OpenShellConfig) { cfg.OIDC.Issuer = "" },
			expectedError: "oidc.issuer must be set",
		},
		{
			name:          "missing client ID",
			mutate:        func(cfg *v1alpha1.OpenShellConfig) { cfg.OIDC.ClientID = "" },
			expectedError: "oidc.clientID must be set",
		},
		{
			name:          "missing client secret name",
			mutate:        func(cfg *v1alpha1.OpenShellConfig) { cfg.OIDC.ClientSecretName = "" },
			expectedError: "oidc.clientSecretName must be set",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			provider, _, recorded := newTestProvider(t)
			cfg := testOpenShellConfig()
			tt.mutate(cfg)
			sdkClient, err := provider.Get(context.Background(), cfg, nil)
			require.Error(t, err)
			assert.NotErrorIs(t, err, ErrNotConfigured)
			assert.Contains(t, err.Error(), tt.expectedError)
			assert.Nil(t, sdkClient)
			assert.Zero(t, recorded.count(), "no client should be built")
		})
	}
}

func TestGetRejectsPlaintextGatewayAddress(t *testing.T) {
	provider, _, _ := newTestProvider(t)
	cfg := testOpenShellConfig()
	cfg.GatewayAddress = "http://" + testGatewayAddress
	sdkClient, err := provider.Get(context.Background(), cfg, nil)
	require.Error(t, err, "client-credentials auth requires transport security")
	assert.Nil(t, sdkClient)
}

func TestGetReusesClientForUnchangedConfig(t *testing.T) {
	provider, _, recorded := newTestProvider(t, testCAConfigMapObject(generateTestCA(t)))

	first, err := provider.Get(context.Background(), testOpenShellConfigWithCA(), nil)
	require.NoError(t, err)
	// A distinct but equal config object must hit the cache too.
	second, err := provider.Get(context.Background(), testOpenShellConfigWithCA(), nil)
	require.NoError(t, err)

	assert.Same(t, first, second)
	assert.Equal(t, 1, recorded.count(), "the client should be built once")
	assert.Zero(t, first.(*trackedClient).closeCount())
}

func TestGetPassesConfigToSDK(t *testing.T) {
	provider, _, recorded := newTestProvider(t)

	_, err := provider.Get(context.Background(), testOpenShellConfig(), nil)
	require.NoError(t, err)

	sdkConfig := recorded.last(t)
	assert.Equal(t, testGatewayAddress, sdkConfig.Address)
	assert.Nil(t, sdkConfig.TLS, "without a CA configmap the SDK should verify against the system roots")
	require.NotNil(t, sdkConfig.Auth)
	assert.True(t, sdkConfig.Auth.RequireTransportSecurity())
}

func TestGetRebuildsClientWhenConfigChanges(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(cfg *v1alpha1.OpenShellConfig)
	}{
		{name: "gateway address", mutate: func(cfg *v1alpha1.OpenShellConfig) { cfg.GatewayAddress = "127.0.0.2:1" }},
		{name: "issuer", mutate: func(cfg *v1alpha1.OpenShellConfig) { cfg.OIDC.Issuer = "https://other-issuer.invalid" }},
		{name: "client ID", mutate: func(cfg *v1alpha1.OpenShellConfig) { cfg.OIDC.ClientID = "other-client" }},
		{name: "audience", mutate: func(cfg *v1alpha1.OpenShellConfig) { cfg.OIDC.Audience = "other-audience" }},
		{name: "client secret name", mutate: func(cfg *v1alpha1.OpenShellConfig) { cfg.OIDC.ClientSecretName = "other-secret" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			provider, _, recorded := newTestProvider(t)

			first, err := provider.Get(context.Background(), testOpenShellConfig(), nil)
			require.NoError(t, err)

			changed := testOpenShellConfig()
			tt.mutate(changed)
			second, err := provider.Get(context.Background(), changed, nil)
			require.NoError(t, err)

			assert.NotSame(t, first, second)
			assert.Equal(t, 2, recorded.count())
			assert.Equal(t, 1, first.(*trackedClient).closeCount(), "the old client should be closed")
			assert.Zero(t, second.(*trackedClient).closeCount(), "the new client should stay open")
		})
	}
}

func TestGetWritesCAFileAndRemovesItOnClose(t *testing.T) {
	caBundle := generateTestCA(t)
	provider, _, recorded := newTestProvider(t, testCAConfigMapObject(caBundle))

	_, err := provider.Get(context.Background(), testOpenShellConfigWithCA(), nil)
	require.NoError(t, err)

	sdkConfig := recorded.last(t)
	require.NotNil(t, sdkConfig.TLS)
	assert.False(t, sdkConfig.TLS.Insecure)
	caFile := sdkConfig.TLS.CAFile
	require.NotEmpty(t, caFile)

	content, err := os.ReadFile(caFile)
	require.NoError(t, err)
	assert.Equal(t, caBundle, string(content))
	info, err := os.Stat(caFile)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0600), info.Mode().Perm())

	require.NoError(t, provider.Close())
	_, err = os.Stat(caFile)
	assert.True(t, os.IsNotExist(err), "the CA file should be removed on Close, got: %v", err)
}

func TestGetRebuildsClientWhenCAContentChanges(t *testing.T) {
	firstCA, secondCA := generateTestCA(t), generateTestCA(t)
	configMap := testCAConfigMapObject(firstCA)
	provider, k8sClient, recorded := newTestProvider(t, configMap)
	ctx := context.Background()

	first, err := provider.Get(ctx, testOpenShellConfigWithCA(), nil)
	require.NoError(t, err)
	firstCAFile := recorded.last(t).TLS.CAFile

	require.NoError(t, k8sClient.Get(ctx, client.ObjectKeyFromObject(configMap), configMap))
	configMap.Data[CACertificateKey] = secondCA
	require.NoError(t, k8sClient.Update(ctx, configMap))

	second, err := provider.Get(ctx, testOpenShellConfigWithCA(), nil)
	require.NoError(t, err)
	secondCAFile := recorded.last(t).TLS.CAFile

	assert.NotSame(t, first, second)
	assert.Equal(t, 1, first.(*trackedClient).closeCount(), "the old client should be closed")
	assert.NotEqual(t, firstCAFile, secondCAFile)
	_, err = os.Stat(firstCAFile)
	assert.True(t, os.IsNotExist(err), "the old CA file should be removed on rebuild, got: %v", err)
	content, err := os.ReadFile(secondCAFile)
	require.NoError(t, err)
	assert.Equal(t, secondCA, string(content))
}

func TestGetKeepsCachedClientWhenRebuildFails(t *testing.T) {
	configMap := testCAConfigMapObject(generateTestCA(t))
	provider, k8sClient, recorded := newTestProvider(t, configMap)
	ctx := context.Background()

	first, err := provider.Get(ctx, testOpenShellConfigWithCA(), nil)
	require.NoError(t, err)
	firstCAFile := recorded.last(t).TLS.CAFile

	require.NoError(t, k8sClient.Get(ctx, client.ObjectKeyFromObject(configMap), configMap))
	configMap.Data[CACertificateKey] = "not a certificate"
	require.NoError(t, k8sClient.Update(ctx, configMap))

	failed, err := provider.Get(ctx, testOpenShellConfigWithCA(), nil)
	require.Error(t, err)
	assert.Nil(t, failed)
	assert.Zero(t, first.(*trackedClient).closeCount(), "the cached client should not be closed by a failed rebuild")
	_, err = os.Stat(firstCAFile)
	assert.NoError(t, err, "the cached client's CA file should be kept")
}

func TestGetFailsWhenCAConfigMapIsUnusable(t *testing.T) {
	tests := []struct {
		name          string
		objs          []client.Object
		expectedError string
	}{
		{name: "missing configmap", expectedError: "must exist and have the label controller.devfile.io/watch-configmap=true"},
		{
			name: "missing ca.crt key",
			objs: []client.Object{&corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Name: testCAConfigMap, Namespace: testOperatorNamespace},
				Data:       map[string]string{"other-key": "value"},
			}},
			expectedError: `has no "ca.crt" key`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			provider, _, recorded := newTestProvider(t, tt.objs...)
			sdkClient, err := provider.Get(context.Background(), testOpenShellConfigWithCA(), nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.expectedError)
			assert.Nil(t, sdkClient)
			assert.Zero(t, recorded.count())
		})
	}
}

func TestGetReadsCAConfigMapFromOperatorNamespaceByDefault(t *testing.T) {
	provider, _, _ := newTestProvider(t, testCAConfigMapObject(generateTestCA(t)))
	cfg := testOpenShellConfigWithCA()
	cfg.TLSCertificateConfigmapRef.Namespace = ""

	_, err := provider.Get(context.Background(), cfg, nil)
	assert.NoError(t, err)
}

func TestMissingSecretFailsOnlyWhenSecretProviderRuns(t *testing.T) {
	// No Secret exists in the cluster.
	provider, _, recorded := newTestProvider(t)

	sdkClient, err := provider.Get(context.Background(), testOpenShellConfig(), nil)
	require.NoError(t, err, "a missing Secret should not fail Get")
	require.NotNil(t, sdkClient)

	// The secret is read before the issuer is contacted, so this fails without
	// opening a connection.
	_, err = recorded.last(t).Auth.GetRequestMetadata(context.Background())
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrTokenRequest)
	assert.Contains(t, err.Error(), "must exist and have the label controller.devfile.io/watch-secret=true")

	_, err = provider.clientSecretProvider(testSecretName)(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), testOperatorNamespace+"/"+testSecretName)
	assert.Contains(t, err.Error(), "must exist and have the label controller.devfile.io/watch-secret=true")
}

func TestSecretProviderReadsSecretOnEachCall(t *testing.T) {
	secret := testSecret(testSecretValue)
	provider, k8sClient, _ := newTestProvider(t, secret)
	ctx := context.Background()
	readSecret := provider.clientSecretProvider(testSecretName)

	value, err := readSecret(ctx)
	require.NoError(t, err)
	assert.Equal(t, testSecretValue, value)

	// A rotated secret is picked up without rebuilding anything.
	require.NoError(t, k8sClient.Get(ctx, client.ObjectKeyFromObject(secret), secret))
	secret.Data[ClientSecretKey] = []byte("rotated-value")
	require.NoError(t, k8sClient.Update(ctx, secret))

	value, err = readSecret(ctx)
	require.NoError(t, err)
	assert.Equal(t, "rotated-value", value)
}

func TestSecretProviderFailsWithoutClientSecretKey(t *testing.T) {
	secret := testSecret(testSecretValue)
	secret.Data = map[string][]byte{"other-key": []byte(testSecretValue)}
	provider, _, _ := newTestProvider(t, secret)

	value, err := provider.clientSecretProvider(testSecretName)(context.Background())
	require.Error(t, err)
	assert.Empty(t, value)
	assert.Contains(t, err.Error(), `has no "client-secret" key`)
	assert.NotContains(t, err.Error(), testSecretValue)
}

func TestCloseReleasesClientAndAllowsRebuild(t *testing.T) {
	provider, _, recorded := newTestProvider(t)
	require.NoError(t, provider.Close(), "Close with nothing cached should succeed")

	first, err := provider.Get(context.Background(), testOpenShellConfig(), nil)
	require.NoError(t, err)
	require.NoError(t, provider.Close())
	assert.Equal(t, 1, first.(*trackedClient).closeCount())
	require.NoError(t, provider.Close(), "Close should be safe to call twice")
	assert.Equal(t, 1, first.(*trackedClient).closeCount())

	second, err := provider.Get(context.Background(), testOpenShellConfig(), nil)
	require.NoError(t, err)
	assert.NotSame(t, first, second)
	assert.Equal(t, 2, recorded.count())
}

func TestGetIsSafeForConcurrentUse(t *testing.T) {
	provider, _, recorded := newTestProvider(t, testCAConfigMapObject(generateTestCA(t)))

	const callers = 20
	clients := make([]openshellv1.ClientInterface, callers)
	errs := make([]error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			clients[i], errs[i] = provider.Get(context.Background(), testOpenShellConfigWithCA(), nil)
		}(i)
	}
	wg.Wait()

	for i := 0; i < callers; i++ {
		require.NoError(t, errs[i])
		assert.Same(t, clients[0], clients[i])
	}
	assert.Equal(t, 1, recorded.count(), "concurrent callers should share one client")
}

func TestWriteCAFileUsesTheGatewayCADir(t *testing.T) {
	dir := t.TempDir()
	previous := gatewayCADir
	gatewayCADir = dir
	t.Cleanup(func() { gatewayCADir = previous })

	file, err := writeCAFile([]byte("ca bundle"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.Remove(file) })

	assert.Equal(t, dir, filepath.Dir(file), "the CA should be written to the directory the Deployment makes writable")
	content, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, "ca bundle", string(content))
	info, err := os.Stat(file)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "the CA file should be readable only by the operator")
}

func TestWriteCAFileFallsBackWhenTheGatewayCADirIsMissing(t *testing.T) {
	previous := gatewayCADir
	gatewayCADir = filepath.Join(t.TempDir(), "does-not-exist")
	t.Cleanup(func() { gatewayCADir = previous })

	file, err := writeCAFile([]byte("ca bundle"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.Remove(file) })

	assert.Equal(t, filepath.Clean(os.TempDir()), filepath.Dir(file), "outside its Deployment the operator should use the default temporary directory")
}

func TestGetAppliesTheIssuerHTTPClientWithoutRebuilding(t *testing.T) {
	provider, _, recorded := newTestProvider(t)

	first, err := provider.Get(context.Background(), testOpenShellConfig(), nil)
	require.NoError(t, err)
	assert.Nil(t, provider.auth.httpClient.Load())

	httpClient := &http.Client{}
	second, err := provider.Get(context.Background(), testOpenShellConfig(), httpClient)
	require.NoError(t, err)

	assert.Same(t, first, second, "a different issuer HTTP client should not rebuild the gateway client")
	assert.Equal(t, 1, recorded.count())
	assert.Same(t, httpClient, provider.auth.httpClient.Load())
}
