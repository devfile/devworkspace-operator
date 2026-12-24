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

package openshell

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testIssuer is an OIDC issuer served over TLS with a certificate that only
// issuer.server.Client() trusts.
type testIssuer struct {
	server *httptest.Server

	mu sync.Mutex
	// tokenRequests holds the form of every token request received.
	tokenRequests []url.Values
	// discoveryRequests counts requests for the discovery document.
	discoveryRequests int
	// tokenResponse replaces the default token response when set.
	tokenResponse func(w http.ResponseWriter)
	// discovery replaces fields of the discovery document when set.
	discovery map[string]string
	// authMethods is token_endpoint_auth_methods_supported in the discovery
	// document, which leaves the field out when this is nil.
	authMethods []string
	// basicAuth holds the client ID and secret of the last token request that
	// sent them in the Authorization header.
	basicAuth [2]string
	// expiresIn is the lifetime of issued tokens, in seconds.
	expiresIn int
}

func newTestIssuer(t *testing.T) *testIssuer {
	t.Helper()
	issuer := &testIssuer{expiresIn: 300, authMethods: []string{"client_secret_basic", "client_secret_post"}}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		issuer.mu.Lock()
		issuer.discoveryRequests++
		document := map[string]any{
			"issuer":         issuer.server.URL,
			"token_endpoint": issuer.server.URL + "/token",
		}
		if issuer.authMethods != nil {
			document["token_endpoint_auth_methods_supported"] = issuer.authMethods
		}
		for key, value := range issuer.discovery {
			document[key] = value
		}
		issuer.mu.Unlock()
		_ = json.NewEncoder(w).Encode(document)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		issuer.mu.Lock()
		issuer.tokenRequests = append(issuer.tokenRequests, r.PostForm)
		if id, secret, ok := r.BasicAuth(); ok {
			issuer.basicAuth = [2]string{id, secret}
		}
		respond, expiresIn, count := issuer.tokenResponse, issuer.expiresIn, len(issuer.tokenRequests)
		issuer.mu.Unlock()
		if respond != nil {
			respond(w)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "token-" + string(rune('0'+count)),
			"token_type":   "Bearer",
			"expires_in":   expiresIn,
		})
	})
	issuer.server = httptest.NewTLSServer(mux)
	t.Cleanup(issuer.server.Close)
	return issuer
}

func (i *testIssuer) requests() []url.Values {
	i.mu.Lock()
	defer i.mu.Unlock()
	return append([]url.Values(nil), i.tokenRequests...)
}

// newTestAuth returns an auth provider for issuer that trusts its certificate.
func newTestAuth(issuer *testIssuer) *clientCredentialsAuth {
	auth := &clientCredentialsAuth{
		issuer:   issuer.server.URL,
		clientID: "devworkspace-operator",
		audience: "openshell-gateway",
		secret:   func(context.Context) (string, error) { return testSecretValue, nil },
	}
	auth.setHTTPClient(issuer.server.Client())
	return auth
}

func TestAuthRequestsTokenWithClientCredentials(t *testing.T) {
	issuer := newTestIssuer(t)
	auth := newTestAuth(issuer)

	metadata, err := auth.GetRequestMetadata(context.Background())
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"authorization": "Bearer token-1"}, metadata)

	requests := issuer.requests()
	require.Len(t, requests, 1)
	assert.Equal(t, "client_credentials", requests[0].Get("grant_type"))
	assert.Equal(t, "devworkspace-operator", requests[0].Get("client_id"))
	assert.Equal(t, testSecretValue, requests[0].Get("client_secret"))
	assert.Equal(t, "openshell-gateway", requests[0].Get("audience"))
	assert.True(t, auth.RequireTransportSecurity())
}

func TestAuthSendsTheSecretTheWayTheIssuerTakesIt(t *testing.T) {
	inHeader := [2]string{"devworkspace-operator", testSecretValue}
	tests := []struct {
		name         string
		authMethods  []string
		wantInHeader bool
	}{
		{name: "in the body when the issuer takes client_secret_post", authMethods: []string{"client_secret_basic", "client_secret_post"}},
		{name: "in the header when the issuer only takes client_secret_basic", authMethods: []string{"private_key_jwt", "client_secret_basic"}, wantInHeader: true},
		{name: "in the header when the issuer lists no methods", authMethods: nil, wantInHeader: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			issuer := newTestIssuer(t)
			issuer.authMethods = tt.authMethods
			auth := newTestAuth(issuer)

			_, err := auth.GetRequestMetadata(context.Background())
			require.NoError(t, err)

			requests := issuer.requests()
			require.Len(t, requests, 1, "the request must not be repeated with the secret in another place")
			issuer.mu.Lock()
			basicAuth := issuer.basicAuth
			issuer.mu.Unlock()
			if tt.wantInHeader {
				assert.Equal(t, inHeader, basicAuth)
				assert.Empty(t, requests[0].Get("client_secret"))
			} else {
				assert.Equal(t, [2]string{}, basicAuth)
				assert.Equal(t, testSecretValue, requests[0].Get("client_secret"))
			}
		})
	}
}

func TestAuthFailsWhenTheIssuerTakesNoClientSecret(t *testing.T) {
	issuer := newTestIssuer(t)
	issuer.authMethods = []string{"private_key_jwt"}
	auth := newTestAuth(issuer)

	_, err := auth.GetRequestMetadata(context.Background())
	require.ErrorIs(t, err, ErrTokenRequest)
	assert.ErrorContains(t, err, "takes neither client_secret_basic nor client_secret_post, only private_key_jwt")
	assert.Empty(t, issuer.requests())
}

func TestAuthLeavesOutAudienceWhenUnset(t *testing.T) {
	issuer := newTestIssuer(t)
	auth := newTestAuth(issuer)
	auth.audience = ""

	_, err := auth.GetRequestMetadata(context.Background())
	require.NoError(t, err)
	assert.False(t, issuer.requests()[0].Has("audience"))
}

func TestAuthReusesTokenUntilItIsAboutToExpire(t *testing.T) {
	issuer := newTestIssuer(t)
	auth := newTestAuth(issuer)
	ctx := context.Background()

	first, err := auth.GetRequestMetadata(ctx)
	require.NoError(t, err)
	second, err := auth.GetRequestMetadata(ctx)
	require.NoError(t, err)
	assert.Equal(t, first, second)
	assert.Len(t, issuer.requests(), 1, "a valid token should be reused")
	assert.Equal(t, 1, issuer.discoveryRequests, "the token endpoint should be looked up once")

	// Within the leeway the token counts as expired.
	auth.mu.Lock()
	auth.token.Expiry = time.Now().Add(tokenExpiryLeeway / 2)
	auth.mu.Unlock()

	third, err := auth.GetRequestMetadata(ctx)
	require.NoError(t, err)
	assert.Equal(t, "Bearer token-2", third["authorization"])
	assert.Len(t, issuer.requests(), 2)
}

func TestAuthReadsSecretForEveryTokenRequest(t *testing.T) {
	issuer := newTestIssuer(t)
	auth := newTestAuth(issuer)
	secret := "first-secret"
	auth.secret = func(context.Context) (string, error) { return secret, nil }
	ctx := context.Background()

	_, err := auth.GetRequestMetadata(ctx)
	require.NoError(t, err)

	secret = "rotated-secret"
	auth.mu.Lock()
	auth.token = nil
	auth.mu.Unlock()
	_, err = auth.GetRequestMetadata(ctx)
	require.NoError(t, err)

	requests := issuer.requests()
	require.Len(t, requests, 2)
	assert.Equal(t, "first-secret", requests[0].Get("client_secret"))
	assert.Equal(t, "rotated-secret", requests[1].Get("client_secret"))
}

func TestAuthSharesOneTokenRequestBetweenConcurrentCalls(t *testing.T) {
	issuer := newTestIssuer(t)
	auth := newTestAuth(issuer)

	const callers = 10
	var wg sync.WaitGroup
	errs := make([]error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = auth.GetRequestMetadata(context.Background())
		}(i)
	}
	wg.Wait()

	for _, err := range errs {
		require.NoError(t, err)
	}
	assert.Len(t, issuer.requests(), 1)
}

func TestAuthFailsWhenIssuerCertificateIsNotTrusted(t *testing.T) {
	issuer := newTestIssuer(t)
	auth := newTestAuth(issuer)
	// The default client trusts only the system roots, which do not include
	// the test issuer's certificate.
	auth.setHTTPClient(nil)

	_, err := auth.GetRequestMetadata(context.Background())
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrTokenRequest)
	assert.Contains(t, err.Error(), "the certificate of the OIDC issuer is not trusted")
	assert.Contains(t, err.Error(), "routing.tlsCertificateConfigmapRef")
	assert.Empty(t, issuer.requests(), "the client secret must not be sent to an unverified issuer")
}

func TestAuthUsesTheLatestHTTPClient(t *testing.T) {
	issuer := newTestIssuer(t)
	auth := newTestAuth(issuer)
	auth.setHTTPClient(nil)
	ctx := context.Background()

	_, err := auth.GetRequestMetadata(ctx)
	require.Error(t, err)

	// Once the CA is trusted, the next call succeeds without a new provider.
	auth.setHTTPClient(issuer.server.Client())
	_, err = auth.GetRequestMetadata(ctx)
	require.NoError(t, err)
}

func TestAuthReportsRejectedTokenRequestWithoutTheSecret(t *testing.T) {
	issuer := newTestIssuer(t)
	issuer.tokenResponse = func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized_client","error_description":"Invalid client or Invalid client credentials"}`))
	}
	auth := newTestAuth(issuer)

	_, err := auth.GetRequestMetadata(context.Background())
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrTokenRequest)
	assert.Contains(t, err.Error(), "the issuer rejected the token request (HTTP 401): unauthorized_client")
	assert.NotContains(t, err.Error(), testSecretValue)
	assert.Len(t, issuer.requests(), 1, "a rejected request must not be repeated with the secret elsewhere")
}

func TestAuthNeverUsesAnExpiredToken(t *testing.T) {
	issuer := newTestIssuer(t)
	auth := newTestAuth(issuer)
	ctx := context.Background()

	_, err := auth.GetRequestMetadata(ctx)
	require.NoError(t, err)

	auth.mu.Lock()
	auth.token.Expiry = time.Now().Add(-time.Minute)
	auth.mu.Unlock()
	issuer.mu.Lock()
	issuer.tokenResponse = func(w http.ResponseWriter) { w.WriteHeader(http.StatusServiceUnavailable) }
	issuer.mu.Unlock()

	metadata, err := auth.GetRequestMetadata(ctx)
	require.Error(t, err)
	assert.Nil(t, metadata)
}

func TestAuthRejectsTokenWithoutExpiry(t *testing.T) {
	issuer := newTestIssuer(t)
	issuer.tokenResponse = func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"forever","token_type":"Bearer"}`))
	}
	auth := newTestAuth(issuer)

	_, err := auth.GetRequestMetadata(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "without expires_in")
}

func TestAuthRejectsTokenThatHasAlreadyExpired(t *testing.T) {
	issuer := newTestIssuer(t)
	issuer.expiresIn = -1
	auth := newTestAuth(issuer)

	metadata, err := auth.GetRequestMetadata(context.Background())
	require.ErrorIs(t, err, ErrTokenRequest)
	assert.Contains(t, err.Error(), "already expired")
	assert.Nil(t, metadata)
}

func TestAuthStopsWaitingForAnotherTokenRequestWhenTheCallerGivesUp(t *testing.T) {
	issuer := newTestIssuer(t)
	release := make(chan struct{})
	// The issuer is released even when an assertion ends the test early, so
	// that closing the test server does not wait for the blocked request.
	releaseIssuer := sync.OnceFunc(func() { close(release) })
	t.Cleanup(releaseIssuer)
	arrived := make(chan struct{}, 1)
	issuer.tokenResponse = func(w http.ResponseWriter) {
		arrived <- struct{}{}
		<-release
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	auth := newTestAuth(issuer)

	// The first caller holds the turn while the issuer does not answer.
	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		_, _ = auth.GetRequestMetadata(context.Background())
	}()
	<-arrived

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err := auth.GetRequestMetadata(ctx)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(started), 5*time.Second, "The second caller should not wait for the first request")
	assert.Len(t, issuer.requests(), 1, "The second caller should not have asked the issuer")

	releaseIssuer()
	<-firstDone
}

func TestAuthDoesNotFollowRedirectsWithTheSecret(t *testing.T) {
	var redirected bool
	target := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { redirected = true }))
	t.Cleanup(target.Close)

	issuer := newTestIssuer(t)
	issuer.tokenResponse = func(w http.ResponseWriter) {
		w.Header().Set("Location", target.URL)
		w.WriteHeader(http.StatusTemporaryRedirect)
	}
	auth := newTestAuth(issuer)

	_, err := auth.GetRequestMetadata(context.Background())
	require.Error(t, err)
	assert.False(t, redirected, "the token request must not be replayed to a redirect target")
}

func TestAuthValidatesDiscoveryDocument(t *testing.T) {
	tests := []struct {
		name          string
		discovery     map[string]string
		expectedError string
	}{
		{
			name:          "issuer mismatch",
			discovery:     map[string]string{"issuer": "https://other.invalid"},
			expectedError: "not for the configured oidc.issuer",
		},
		{
			name:          "no token endpoint",
			discovery:     map[string]string{"token_endpoint": ""},
			expectedError: "has no token_endpoint",
		},
		{
			name:          "plaintext token endpoint",
			discovery:     map[string]string{"token_endpoint": "http://issuer.invalid/token"},
			expectedError: "token_endpoint must be an https URL",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			issuer := newTestIssuer(t)
			issuer.discovery = tt.discovery
			auth := newTestAuth(issuer)

			_, err := auth.GetRequestMetadata(context.Background())
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.expectedError)
			assert.Empty(t, issuer.requests())
		})
	}
}

func TestAuthRejectsPlaintextIssuer(t *testing.T) {
	auth := &clientCredentialsAuth{
		issuer:   "http://issuer.invalid/realms/test",
		clientID: "devworkspace-operator",
		secret:   func(context.Context) (string, error) { return testSecretValue, nil },
	}

	_, err := auth.GetRequestMetadata(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "oidc.issuer must be an https URL")
}

func TestAuthLooksUpTheTokenEndpointAgainAfterAFailure(t *testing.T) {
	issuer := newTestIssuer(t)
	auth := newTestAuth(issuer)
	ctx := context.Background()

	issuer.tokenResponse = func(w http.ResponseWriter) { w.WriteHeader(http.StatusNotFound) }
	_, err := auth.GetRequestMetadata(ctx)
	require.Error(t, err)

	issuer.mu.Lock()
	issuer.tokenResponse = nil
	issuer.mu.Unlock()
	_, err = auth.GetRequestMetadata(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, issuer.discoveryRequests)
}

func TestAuthReturnsSecretErrorWithoutContactingTheIssuer(t *testing.T) {
	issuer := newTestIssuer(t)
	auth := newTestAuth(issuer)
	secretErr := errors.New("secret unavailable")
	auth.secret = func(context.Context) (string, error) { return "", secretErr }

	_, err := auth.GetRequestMetadata(context.Background())
	require.ErrorIs(t, err, secretErr)
	assert.ErrorIs(t, err, ErrTokenRequest)
	assert.Zero(t, issuer.discoveryRequests)
}

func TestAuthDoesNotRepeatAFailedTokenRequestAtOnce(t *testing.T) {
	issuer := newTestIssuer(t)
	auth := newTestAuth(issuer)
	auth.failureBackoff = time.Hour
	ctx := context.Background()

	issuer.tokenResponse = func(w http.ResponseWriter) { w.WriteHeader(http.StatusServiceUnavailable) }
	_, firstErr := auth.GetRequestMetadata(ctx)
	require.ErrorIs(t, firstErr, ErrTokenRequest)

	issuer.mu.Lock()
	issuer.tokenResponse = nil
	issuer.mu.Unlock()
	_, err := auth.GetRequestMetadata(ctx)
	require.ErrorIs(t, err, ErrTokenRequest)
	assert.Equal(t, firstErr.Error(), err.Error())
	assert.Len(t, issuer.requests(), 1, "The issuer should not be asked again during the backoff")

	// Once the backoff is over the issuer is asked again.
	auth.mu.Lock()
	auth.lastFailureAt = time.Now().Add(-2 * time.Hour)
	auth.mu.Unlock()
	metadata, err := auth.GetRequestMetadata(ctx)
	require.NoError(t, err)
	assert.NotEmpty(t, metadata["authorization"])
	assert.Len(t, issuer.requests(), 2)
}

func TestAuthDoesNotRememberARequestTheCallerGaveUpOn(t *testing.T) {
	issuer := newTestIssuer(t)
	auth := newTestAuth(issuer)
	auth.failureBackoff = time.Hour

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := auth.GetRequestMetadata(cancelled)
	require.Error(t, err)

	_, err = auth.GetRequestMetadata(context.Background())
	require.NoError(t, err)
}
