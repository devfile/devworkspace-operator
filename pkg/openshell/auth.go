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
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"
)

const (
	// tokenExpiryLeeway is how long before its expiry a token stops being used.
	tokenExpiryLeeway = 30 * time.Second
	// tokenRequestTimeout bounds discovery and the token request together.
	tokenRequestTimeout = 30 * time.Second
	// tokenFailureBackoff is how long a failed token request is not repeated.
	tokenFailureBackoff = 5 * time.Second
	// maxDiscoveryResponseBytes caps the size of the discovery document.
	maxDiscoveryResponseBytes = 1 << 20
)

// ErrTokenRequest is returned when a token for the gateway cannot be obtained
// from the OIDC issuer.
var ErrTokenRequest = errors.New("failed to get a token for the openshell gateway")

// clientCredentialsAuth authenticates gateway calls with a token obtained from
// the OIDC issuer through the OAuth2 client-credentials grant. It implements
// the SDK's AuthProvider.
//
// The SDK has its own client-credentials provider, but that one talks to the
// issuer with an HTTP client that cannot be replaced, so it trusts only the
// system certificate roots and ignores the operator's proxy configuration.
// This provider uses the HTTP client it is given.
//
// The token is requested on first use, kept in memory only, and renewed
// shortly before it expires. An expired token is never used.
//
// Token requests are made one at a time, and each can take as long as
// tokenRequestTimeout. So that callers do not queue up behind one another
// while the issuer is down, a failed request is not repeated for
// failureBackoff: calls in that time get the same error at once. A caller that
// waits for the request of another one stops waiting when its own context is
// done.
type clientCredentialsAuth struct {
	issuer   string
	clientID string
	audience string
	// secret reads the client secret. It is called for every token request, so
	// a rotated secret is picked up.
	secret func(context.Context) (string, error)

	// httpClient is the client used to reach the issuer; nil selects a default
	// client that trusts the system roots.
	httpClient atomic.Pointer[http.Client]

	// turn serialises token requests, so that concurrent gateway calls share
	// one. Unlike a mutex it can be waited for with a context.
	turn turn
	// mu guards the fields below. It is only held by the caller whose turn it is.
	mu            sync.Mutex
	token         *oauth2.Token
	tokenEndpoint string
	// tokenAuthStyle is how the token endpoint takes the client secret. It is
	// read from the discovery document together with tokenEndpoint.
	tokenAuthStyle oauth2.AuthStyle

	// failureBackoff is how long a failed token request is not repeated. Zero
	// repeats it on every call.
	failureBackoff time.Duration
	// lastFailure and lastFailureAt are the error of the last failed token
	// request and when it failed. They are cleared by a request that succeeds.
	lastFailure   error
	lastFailureAt time.Time
}

// setHTTPClient sets the client used for later requests to the issuer.
func (a *clientCredentialsAuth) setHTTPClient(httpClient *http.Client) {
	a.httpClient.Store(httpClient)
}

func (a *clientCredentialsAuth) GetRequestMetadata(ctx context.Context, _ ...string) (map[string]string, error) {
	if err := a.turn.wait(ctx); err != nil {
		return nil, err
	}
	defer a.turn.done()
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.token == nil || !time.Now().Add(tokenExpiryLeeway).Before(a.token.Expiry) {
		a.token = nil
		if a.lastFailure != nil && time.Since(a.lastFailureAt) < a.failureBackoff {
			return nil, a.lastFailure
		}
		requestCtx, cancel := context.WithTimeout(ctx, tokenRequestTimeout)
		defer cancel()
		token, err := a.requestToken(requestCtx)
		if err != nil {
			// The issuer may have moved its token endpoint; look it up again
			// on the next attempt.
			a.tokenEndpoint = ""
			err = fmt.Errorf("%w: %w", ErrTokenRequest, err)
			// A request that the caller gave up on says nothing about the issuer.
			if ctx.Err() == nil {
				a.lastFailure, a.lastFailureAt = err, time.Now()
			}
			return nil, err
		}
		a.token, a.lastFailure = token, nil
	}
	return map[string]string{"authorization": "Bearer " + a.token.AccessToken}, nil
}

// turn lets one caller at a time through. Its zero value is ready to use.
type turn struct {
	once sync.Once
	busy chan struct{}
}

// wait returns nil once it is the caller's turn, which the caller ends with
// done. It returns the context's error when ctx is done first.
func (t *turn) wait(ctx context.Context) error {
	t.once.Do(func() { t.busy = make(chan struct{}, 1) })
	select {
	case t.busy <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (t *turn) done() {
	<-t.busy
}

// RequireTransportSecurity makes gRPC refuse to send the token over a
// plaintext connection.
func (*clientCredentialsAuth) RequireTransportSecurity() bool { return true }

func (a *clientCredentialsAuth) requestToken(ctx context.Context) (*oauth2.Token, error) {
	secret, err := a.secret(ctx)
	if err != nil {
		return nil, err
	}

	httpClient := &http.Client{Timeout: tokenRequestTimeout}
	if configured := a.httpClient.Load(); configured != nil {
		clientCopy := *configured
		httpClient = &clientCopy
	}
	// A redirected token request would send the client secret to the redirect
	// target, so redirects are not followed.
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	if a.tokenEndpoint == "" {
		endpoint, authStyle, err := discoverTokenEndpoint(ctx, httpClient, a.issuer)
		if err != nil {
			return nil, describeIssuerError(err)
		}
		a.tokenEndpoint, a.tokenAuthStyle = endpoint, authStyle
	}

	config := clientcredentials.Config{
		ClientID:     a.clientID,
		ClientSecret: secret,
		TokenURL:     a.tokenEndpoint,
		// Always one of the two explicit styles: with auto-detection a rejected
		// request is repeated with the secret in a different place.
		AuthStyle: a.tokenAuthStyle,
	}
	if a.audience != "" {
		config.EndpointParams = url.Values{"audience": {a.audience}}
	}
	token, err := config.Token(context.WithValue(ctx, oauth2.HTTPClient, httpClient))
	if err != nil {
		return nil, describeIssuerError(err)
	}
	if token.AccessToken == "" {
		return nil, errors.New("the issuer returned no access token")
	}
	if token.Expiry.IsZero() {
		// Without an expiry the token could not be renewed in time.
		return nil, errors.New("the issuer returned a token without expires_in")
	}
	if !token.Expiry.After(time.Now()) {
		// It would be sent once, and requested again by every call after that.
		return nil, errors.New("the issuer returned a token that has already expired")
	}
	return token, nil
}

// discoverTokenEndpoint returns the token endpoint from the issuer's OIDC
// discovery document, and how that endpoint takes the client secret.
func discoverTokenEndpoint(ctx context.Context, httpClient *http.Client, issuer string) (string, oauth2.AuthStyle, error) {
	issuer = strings.TrimRight(issuer, "/")
	if err := requireHTTPS("oidc.issuer", issuer); err != nil {
		return "", 0, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, issuer+"/.well-known/openid-configuration", nil)
	if err != nil {
		return "", 0, fmt.Errorf("invalid oidc.issuer: %w", err)
	}
	response, err := httpClient.Do(request)
	if err != nil {
		return "", 0, fmt.Errorf("failed to read the issuer's discovery document: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("the issuer's discovery document returned HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxDiscoveryResponseBytes+1))
	if err != nil {
		return "", 0, fmt.Errorf("failed to read the issuer's discovery document: %w", err)
	}
	if len(body) > maxDiscoveryResponseBytes {
		return "", 0, errors.New("the issuer's discovery document is too large")
	}
	var document struct {
		Issuer        string `json:"issuer"`
		TokenEndpoint string `json:"token_endpoint"`
		// AuthMethods is nil when the document does not list the methods.
		AuthMethods []string `json:"token_endpoint_auth_methods_supported"`
	}
	if err := json.Unmarshal(body, &document); err != nil {
		return "", 0, fmt.Errorf("the issuer's discovery document is not valid JSON: %w", err)
	}
	if strings.TrimRight(document.Issuer, "/") != issuer {
		return "", 0, fmt.Errorf("the issuer's discovery document is for %q, not for the configured oidc.issuer", document.Issuer)
	}
	if document.TokenEndpoint == "" {
		return "", 0, errors.New("the issuer's discovery document has no token_endpoint")
	}
	if err := requireHTTPS("token_endpoint", document.TokenEndpoint); err != nil {
		return "", 0, err
	}
	authStyle, err := tokenAuthStyle(document.AuthMethods)
	if err != nil {
		return "", 0, err
	}
	return document.TokenEndpoint, authStyle, nil
}

// tokenAuthStyle picks how the client secret is sent to the token endpoint,
// from the methods the issuer's discovery document lists: in the request body
// when the issuer takes client_secret_post, else in the Authorization header
// when it takes client_secret_basic. An issuer that lists no methods takes
// client_secret_basic, which is the default in OpenID Connect Discovery 1.0.
func tokenAuthStyle(methods []string) (oauth2.AuthStyle, error) {
	switch {
	case slices.Contains(methods, "client_secret_post"):
		return oauth2.AuthStyleInParams, nil
	case methods == nil, slices.Contains(methods, "client_secret_basic"):
		return oauth2.AuthStyleInHeader, nil
	}
	return 0, fmt.Errorf("the issuer's token endpoint takes neither client_secret_basic nor client_secret_post, only %s",
		strings.Join(methods, ", "))
}

func requireHTTPS(name, rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return fmt.Errorf("%s must be an https URL", name)
	}
	return nil
}

// describeIssuerError makes the two failures an administrator can act on
// readable: an issuer certificate the operator does not trust, and a token
// request the issuer rejected.
func describeIssuerError(err error) error {
	var unknownAuthority x509.UnknownAuthorityError
	if errors.As(err, &unknownAuthority) {
		return fmt.Errorf("the certificate of the OIDC issuer is not trusted: add its CA to the ConfigMap referenced by routing.tlsCertificateConfigmapRef: %w", err)
	}
	var rejected *oauth2.RetrieveError
	if errors.As(err, &rejected) {
		status := 0
		if rejected.Response != nil {
			status = rejected.Response.StatusCode
		}
		// The response body is left out: it is the issuer's to word, and may
		// be long. The error code says what was wrong.
		if rejected.ErrorCode != "" {
			return fmt.Errorf("the issuer rejected the token request (HTTP %d): %s", status, rejected.ErrorCode)
		}
		return fmt.Errorf("the issuer rejected the token request (HTTP %d)", status)
	}
	return err
}
