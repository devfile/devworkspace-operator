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
	"context"
	"net/http"
	"sync"

	openshellv1 "github.com/NVIDIA/OpenShell/sdk/go/openshell/v1"
	openshellfake "github.com/NVIDIA/OpenShell/sdk/go/openshell/v1/fake"

	controllerv1alpha1 "github.com/devfile/devworkspace-operator/apis/controller/v1alpha1"
	"github.com/devfile/devworkspace-operator/pkg/openshell"
	"github.com/devfile/devworkspace-operator/pkg/openshell/openshelltest"
)

// testOpenShellGateway is the openshell.ClientProvider given to the reconciler
// under test. It hands out the SDK's in-memory fake, from
// openshelltest.NewFakeClientProvider, behind a thin wrapper that adds what
// the fake cannot do on its own:
//
//   - count the calls made to the gateway;
//   - fail calls with a chosen error, as the fake only fails once it is closed
//     and then only with Unavailable;
//   - never answer, until the context of the call is done;
//   - fail to hand out a client at all;
//   - answer Services().Get and fill Sandbox.ServiceURLs on Create, which the
//     fake leaves unimplemented and empty.
type testOpenShellGateway struct {
	mu       sync.Mutex
	provider *openshelltest.FakeClientProvider
	calls    map[string]int
	// issuerHTTPClient is the HTTP client the reconciler last passed to Get.
	issuerHTTPClient *http.Client
	// err, when set, is returned by every gateway call.
	err error
	// clientErr, when set, is returned by Get instead of a client.
	clientErr error
	// workspaceCreateErr, when set, is returned by Workspaces().Create.
	workspaceCreateErr error
	// callErrs holds the error that the named gateway call, such as
	// "Services.Get", is answered with.
	callErrs map[string]error
	// serviceURLs holds the URL of each exposed service, by service name.
	serviceURLs map[string]string
	// onCall, when set, is run before every gateway call with the call's name.
	onCall func(name string)
	// hang makes every gateway call wait until its context is done.
	hang bool
}

var _ openshell.ClientProvider = (*testOpenShellGateway)(nil)

func newTestOpenShellGateway() *testOpenShellGateway {
	gateway := &testOpenShellGateway{}
	gateway.reset()
	return gateway
}

// reset replaces the fake with an empty one and clears every setting.
func (g *testOpenShellGateway) reset() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.provider = openshelltest.NewFakeClientProvider()
	g.calls = map[string]int{}
	g.issuerHTTPClient = nil
	g.err = nil
	g.clientErr = nil
	g.workspaceCreateErr = nil
	g.callErrs = map[string]error{}
	g.serviceURLs = nil
	g.onCall = nil
	g.hang = false
}

// setHang makes every gateway call wait until its context is done, like a
// gateway that accepts a connection and never answers.
func (g *testOpenShellGateway) setHang(hang bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.hang = hang
}

func (g *testOpenShellGateway) Get(ctx context.Context, cfg *controllerv1alpha1.OpenShellConfig, issuerHTTPClient *http.Client) (openshellv1.ClientInterface, error) {
	g.mu.Lock()
	provider := g.provider
	g.issuerHTTPClient = issuerHTTPClient
	clientErr := g.clientErr
	g.mu.Unlock()
	if clientErr != nil {
		return nil, clientErr
	}
	client, err := provider.Get(ctx, cfg, issuerHTTPClient)
	if err != nil {
		return nil, err
	}
	return &testOpenShellClient{ClientInterface: client, gateway: g}, nil
}

func (g *testOpenShellGateway) Close() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.provider.Close()
}

// fake returns the SDK fake, for seeding and inspecting gateway state without
// being counted as a call.
func (g *testOpenShellGateway) fake() *openshellfake.Client {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.provider.Client
}

func (g *testOpenShellGateway) setError(err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.err = err
}

// setClientError makes Get fail, like a gateway whose CA bundle cannot be read.
func (g *testOpenShellGateway) setClientError(err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.clientErr = err
}

func (g *testOpenShellGateway) setWorkspaceCreateError(err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.workspaceCreateErr = err
}

// setCallError makes the named gateway call, such as "Services.Get", fail
// with err, or succeed again when err is nil.
func (g *testOpenShellGateway) setCallError(name string, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.callErrs[name] = err
}

func (g *testOpenShellGateway) setServiceURLs(urls map[string]string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.serviceURLs = urls
}

// callCount returns how often the named gateway call was made, or the number
// of all calls when name is empty.
func (g *testOpenShellGateway) lastIssuerHTTPClient() *http.Client {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.issuerHTTPClient
}

func (g *testOpenShellGateway) callCount(name string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	if name != "" {
		return g.calls[name]
	}
	total := 0
	for _, count := range g.calls {
		total += count
	}
	return total
}

func (g *testOpenShellGateway) setOnCall(onCall func(name string)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.onCall = onCall
}

// called records a gateway call and returns the error it has to fail with.
func (g *testOpenShellGateway) called(ctx context.Context, name string) error {
	g.mu.Lock()
	onCall := g.onCall
	hang := g.hang
	g.mu.Unlock()
	if onCall != nil {
		onCall(name)
	}
	if hang {
		<-ctx.Done()
		g.mu.Lock()
		g.calls[name]++
		g.mu.Unlock()
		return &openshellv1.StatusError{Code: openshellv1.ErrorDeadlineExceeded, Message: ctx.Err().Error()}
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls[name]++
	if g.err != nil {
		return g.err
	}
	if name == "Workspaces.Create" {
		return g.workspaceCreateErr
	}
	return g.callErrs[name]
}

func (g *testOpenShellGateway) serviceURL(name string) (string, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	url, ok := g.serviceURLs[name]
	return url, ok
}

func (g *testOpenShellGateway) copyServiceURLs() map[string]string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.serviceURLs == nil {
		return nil
	}
	urls := make(map[string]string, len(g.serviceURLs))
	for name, url := range g.serviceURLs {
		urls[name] = url
	}
	return urls
}

type testOpenShellClient struct {
	openshellv1.ClientInterface
	gateway *testOpenShellGateway
}

func (c *testOpenShellClient) Sandboxes() openshellv1.SandboxInterface {
	return &testOpenShellSandboxes{SandboxInterface: c.ClientInterface.Sandboxes(), gateway: c.gateway}
}

func (c *testOpenShellClient) Workspaces() openshellv1.WorkspaceInterface {
	return &testOpenShellWorkspaces{WorkspaceInterface: c.ClientInterface.Workspaces(), gateway: c.gateway}
}

func (c *testOpenShellClient) Services() openshellv1.ServiceInterface {
	return &testOpenShellServices{ServiceInterface: c.ClientInterface.Services(), gateway: c.gateway}
}

type testOpenShellSandboxes struct {
	openshellv1.SandboxInterface
	gateway *testOpenShellGateway
}

func (s *testOpenShellSandboxes) Create(ctx context.Context, workspace, name string, spec *openshellv1.SandboxSpec, labels map[string]string, opts ...openshellv1.CreateOptions) (*openshellv1.Sandbox, error) {
	if err := s.gateway.called(ctx, "Sandboxes.Create"); err != nil {
		return nil, err
	}
	sandbox, err := s.SandboxInterface.Create(ctx, workspace, name, spec, labels, opts...)
	if err == nil {
		// The gateway returns the URLs of the exposed services only from Create.
		sandbox.ServiceURLs = s.gateway.copyServiceURLs()
	}
	return sandbox, err
}

func (s *testOpenShellSandboxes) Get(ctx context.Context, workspace, name string) (*openshellv1.Sandbox, error) {
	if err := s.gateway.called(ctx, "Sandboxes.Get"); err != nil {
		return nil, err
	}
	return s.SandboxInterface.Get(ctx, workspace, name)
}

func (s *testOpenShellSandboxes) Start(ctx context.Context, workspace, name string) (*openshellv1.Sandbox, error) {
	if err := s.gateway.called(ctx, "Sandboxes.Start"); err != nil {
		return nil, err
	}
	return s.SandboxInterface.Start(ctx, workspace, name)
}

func (s *testOpenShellSandboxes) Stop(ctx context.Context, workspace, name string) (*openshellv1.Sandbox, error) {
	if err := s.gateway.called(ctx, "Sandboxes.Stop"); err != nil {
		return nil, err
	}
	return s.SandboxInterface.Stop(ctx, workspace, name)
}

func (s *testOpenShellSandboxes) Delete(ctx context.Context, workspace, name string, opts ...openshellv1.DeleteOptions) (*openshellv1.DeletionResult, error) {
	if err := s.gateway.called(ctx, "Sandboxes.Delete"); err != nil {
		return nil, err
	}
	return s.SandboxInterface.Delete(ctx, workspace, name, opts...)
}

type testOpenShellWorkspaces struct {
	openshellv1.WorkspaceInterface
	gateway *testOpenShellGateway
}

func (w *testOpenShellWorkspaces) Get(ctx context.Context, name string) (*openshellv1.Workspace, error) {
	if err := w.gateway.called(ctx, "Workspaces.Get"); err != nil {
		return nil, err
	}
	return w.WorkspaceInterface.Get(ctx, name)
}

func (w *testOpenShellWorkspaces) Create(ctx context.Context, name string, labels map[string]string) (*openshellv1.Workspace, error) {
	if err := w.gateway.called(ctx, "Workspaces.Create"); err != nil {
		return nil, err
	}
	return w.WorkspaceInterface.Create(ctx, name, labels)
}

func (w *testOpenShellWorkspaces) Delete(ctx context.Context, name string, opts ...openshellv1.DeleteOptions) (*openshellv1.DeletionResult, error) {
	if err := w.gateway.called(ctx, "Workspaces.Delete"); err != nil {
		return nil, err
	}
	return w.WorkspaceInterface.Delete(ctx, name, opts...)
}

type testOpenShellServices struct {
	openshellv1.ServiceInterface
	gateway *testOpenShellGateway
}

// Get answers from the configured service URLs, because the fake returns
// Unimplemented for every service call.
func (s *testOpenShellServices) Get(ctx context.Context, workspace, sandboxName, serviceName string) (*openshellv1.ServiceEndpoint, error) {
	if err := s.gateway.called(ctx, "Services.Get"); err != nil {
		return nil, err
	}
	url, ok := s.gateway.serviceURL(serviceName)
	if !ok {
		return nil, &openshellv1.StatusError{Code: openshellv1.ErrorNotFound, Message: serviceName + " not found"}
	}
	return &openshellv1.ServiceEndpoint{Workspace: workspace, Sandbox: sandboxName, Name: serviceName, URL: url}, nil
}
