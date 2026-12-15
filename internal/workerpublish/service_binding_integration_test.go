//go:build integration

package workerpublish_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/google/uuid"
	"github.com/moby/moby/client"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/controlplane"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/gateway"
	"github.com/wendaining/cloudlet/internal/routes"
	"github.com/wendaining/cloudlet/internal/workerpublish"
)

func TestWorkerServiceBindingHTTP(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	store, docker := openWorkerIntegrationRuntime(t, ctx)
	configuration := config.WorkerRuntime{
		Directory: t.TempDir(), HostID: "service-binding-" + uuid.NewString(),
		HostBudget:            config.ResourceBudget{CPUMillis: 12000, MemoryBytes: 6 << 30, Instances: 12},
		ProjectQuota:          config.ResourceBudget{CPUMillis: 4000, MemoryBytes: 2 << 30, Instances: 4},
		ServiceGatewayAddress: freeServiceGatewayAddress(t),
	}
	secretKey := make([]byte, 32)
	front, err := gateway.NewHandler(config.Config{APIAddress: "127.0.0.1:0", GatewayAddress: "127.0.0.1:0"}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	publisher, err := routes.NewPublisher(store, front)
	if err != nil {
		t.Fatal(err)
	}
	publication, err := workerpublish.NewService(ctx, store, docker, publisher, configuration, "publication", secretKey)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Instance: "publication", PublicOrigin: "http://localhost", SecretKey: secretKey}
	api := httptest.NewUnstartedServer(nil)
	endpoint := "http://" + api.Listener.Addr().String()
	management, closeSessions, err := controlplane.NewHandlerWithMCPAndWorkers(store, nil, nil, cfg, slog.Default(), endpoint, publication, nil)
	if err != nil {
		t.Fatal(err)
	}
	api.Config.Handler = management
	api.Start()
	public := httptest.NewServer(front)
	t.Cleanup(func() {
		api.Close()
		closeSessions()
		public.Close()
		if err := publication.Close(); err != nil {
			t.Error(err)
		}
	})
	const password = "service-binding-account-password"
	login := func(email string) (*http.Client, database.User) {
		t.Helper()
		if err := store.SeedUser(ctx, email, password); err != nil {
			t.Fatal(err)
		}
		user, err := store.Authenticate(ctx, email, password)
		if err != nil {
			t.Fatal(err)
		}
		jar, err := cookiejar.New(nil)
		if err != nil {
			t.Fatal(err)
		}
		browser := &http.Client{Jar: jar, Timeout: 70 * time.Second}
		data, err := json.Marshal(apigen.LoginRequest{Email: email, Password: password})
		if err != nil {
			t.Fatal(err)
		}
		response, err := browser.Post(api.URL+"/api/v1/auth/login", "application/json", bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("login %s: %d", email, response.StatusCode)
		}
		return browser, user
	}
	owner, ownerUser := login("service-binding-owner@cloudlet.local")
	otherOwner, otherUser := login("service-binding-other@cloudlet.local")
	project, err := store.CreateProject(ctx, ownerUser.ID, "Service binding project")
	if err != nil {
		t.Fatal(err)
	}
	otherProject, err := store.CreateProject(ctx, otherUser.ID, "Foreign service binding project")
	if err != nil {
		t.Fatal(err)
	}
	request := func(browser *http.Client, method, path, key string, body any, expected int) []byte {
		t.Helper()
		var reader io.Reader
		if body != nil {
			data, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			reader = bytes.NewReader(data)
		}
		req, err := http.NewRequestWithContext(ctx, method, api.URL+path, reader)
		if err != nil {
			t.Fatal(err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		response, err := browser.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != expected {
			t.Fatalf("%s %s: status=%d body=%s error=%v", method, path, response.StatusCode, data, err)
		}
		return data
	}
	decode := func(data []byte) apigen.WorkerDeployment {
		return decodeWorkerMetadata(t, data)
	}
	deployPath := func(projectID, name string) string {
		return "/api/v1/projects/" + projectID + "/workers/" + name + "/deployments"
	}
	metadataPath := func(projectID string, id uuid.UUID) string {
		return "/api/v1/projects/" + projectID + "/worker-deployments/" + id.String()
	}
	targetModule := func(version string) string {
		return `export default {
  async fetch(request) {
    const url = new URL(request.url);
    const token = request.headers.get("x-cloudlet-service-token") ?? "none";
    return new Response("` + version + ` " + request.method + " " + url.pathname + url.search + " " + url.host + " " + await request.text() + " token=" + token);
  }
};`
	}
	const callerModule = `export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    const body = request.method === "GET" || request.method === "HEAD" ? undefined : await request.text();
    const init = { method: request.method, headers: request.headers };
    if (body !== undefined) init.body = body;
    const response = await env.BACKEND.fetch(new Request("https://forged.example" + url.pathname + url.search, init));
    return new Response(await response.text(), { status: response.status });
  }
};`
	const compatibilityDate = "2026-10-12"
	target := decode(request(owner, http.MethodPost, deployPath(project.ID, "backend"), "backend-a", workerpublish.Request{
		Module: targetModule("target-a"), CompatibilityDate: compatibilityDate, Hostname: "backend-a.localhost",
	}, http.StatusCreated))
	if len(target.ServiceBindings) != 0 {
		t.Fatalf("target Worker unexpectedly has service bindings: %+v", target.ServiceBindings)
	}
	callerRequest := workerpublish.Request{
		Module: callerModule, CompatibilityDate: compatibilityDate, Hostname: "caller.localhost",
		ServiceBindings: []workerpublish.ServiceBinding{{Name: "BACKEND", TargetWorkerID: target.WorkerId.String()}},
	}
	callerBody := request(owner, http.MethodPost, deployPath(project.ID, "caller"), "caller", callerRequest, http.StatusCreated)
	if bytes.Contains(callerBody, []byte("X-Cloudlet-Service-Token")) || bytes.Contains(callerBody, []byte(configuration.ServiceGatewayAddress)) {
		t.Fatalf("public deployment metadata exposed service gateway details: %s", callerBody)
	}
	caller := decode(callerBody)
	if len(caller.ServiceBindings) != 1 ||
		caller.ServiceBindings[0].Name != "BACKEND" ||
		caller.ServiceBindings[0].TargetWorkerId != target.WorkerId ||
		caller.ServiceBindings[0].TargetWorkerName != "backend" {
		t.Fatalf("caller service binding metadata: %+v", caller.ServiceBindings)
	}
	storedCaller := decode(request(owner, http.MethodGet, metadataPath(project.ID, caller.Id), "", nil, http.StatusOK))
	if len(storedCaller.ServiceBindings) != 1 || storedCaller.ServiceBindings[0] != caller.ServiceBindings[0] {
		t.Fatalf("stored service bindings = %+v", storedCaller.ServiceBindings)
	}
	replayedCaller := decode(request(owner, http.MethodPost, deployPath(project.ID, "caller"), "caller", callerRequest, http.StatusOK))
	if replayedCaller.Id != caller.Id || len(replayedCaller.ServiceBindings) != 1 || replayedCaller.ServiceBindings[0] != caller.ServiceBindings[0] {
		t.Fatalf("replayed service bindings = %+v", replayedCaller)
	}
	callCaller := func(path, body string) string {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, public.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = "caller.localhost"
		response, err := owner.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != http.StatusOK {
			t.Fatalf("caller request: status=%d body=%s err=%v", response.StatusCode, data, err)
		}
		return strings.TrimSpace(string(data))
	}
	if got := callCaller("/echo?mode=1", "cloudlet"); !strings.HasPrefix(got, "target-a POST /echo?mode=1 ") || !strings.HasSuffix(got, " cloudlet token=none") {
		t.Fatalf("service binding response = %q", got)
	}
	candidate := decode(request(owner, http.MethodPost, deployPath(project.ID, "backend"), "backend-b", workerpublish.Request{
		Module: targetModule("target-b"), CompatibilityDate: compatibilityDate, Hostname: "backend-a.localhost", Stage: true,
	}, http.StatusCreated))
	if candidate.State != "ready" {
		t.Fatalf("candidate state = %s", candidate.State)
	}
	if got := callCaller("/echo?version=a", "before-switch"); !strings.HasPrefix(got, "target-a ") {
		t.Fatalf("candidate changed caller before activation: %q", got)
	}
	request(owner, http.MethodPost, metadataPath(project.ID, candidate.Id)+"/activate", "activate-backend-b", nil, http.StatusOK)
	if got := callCaller("/echo?version=b", "after-switch"); !strings.HasPrefix(got, "target-b POST /echo?version=b ") || !strings.HasSuffix(got, " after-switch token=none") {
		t.Fatalf("caller did not follow target activation: %q", got)
	}
	foreign := decode(request(otherOwner, http.MethodPost, deployPath(otherProject.ID, "foreign"), "foreign", workerpublish.Request{
		Module: targetModule("foreign"), CompatibilityDate: compatibilityDate, Hostname: "foreign.localhost",
	}, http.StatusCreated))
	crossRequest := callerRequest
	crossRequest.Hostname = "cross-project.localhost"
	crossRequest.ServiceBindings = []workerpublish.ServiceBinding{{Name: "BACKEND", TargetWorkerID: foreign.WorkerId.String()}}
	crossBody := request(owner, http.MethodPost, deployPath(project.ID, "cross-project"), "cross-project", crossRequest, http.StatusNotFound)
	if bytes.Contains(crossBody, []byte("foreign.localhost")) {
		t.Fatalf("cross-project rejection exposed target details: %s", crossBody)
	}
	crossPublic, err := http.NewRequestWithContext(ctx, http.MethodGet, public.URL+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	crossPublic.Host = "cross-project.localhost"
	crossResponse, err := owner.Do(crossPublic)
	if err != nil {
		t.Fatal(err)
	}
	crossResponse.Body.Close()
	if crossResponse.StatusCode != http.StatusNotFound {
		t.Fatalf("rejected cross-project deployment created route: HTTP %d", crossResponse.StatusCode)
	}
	conflictRequest := callerRequest
	conflictRequest.Hostname = "conflict.localhost"
	conflictRequest.Environment = map[string]string{"BACKEND": "value"}
	request(owner, http.MethodPost, deployPath(project.ID, "conflict"), "conflict", conflictRequest, http.StatusBadRequest)
	stopPath := metadataPath(project.ID, candidate.Id) + "/stop"
	request(otherOwner, http.MethodPost, stopPath, "", nil, http.StatusNotFound)
	request(owner, http.MethodPost, stopPath, "", nil, http.StatusConflict)
	if got := callCaller("/still-bound", "after-denial"); !strings.Contains(got, "after-denial") {
		t.Fatalf("rejected stop interrupted the caller: %q", got)
	}
	if _, err := docker.ContainerStop(ctx, candidate.ContainerId, client.ContainerStopOptions{}); err != nil {
		t.Fatal(err)
	}
	stoppedTarget := decode(request(owner, http.MethodGet, metadataPath(project.ID, candidate.Id), "", nil, http.StatusOK))
	if stoppedTarget.ExecutionState != "stopped" {
		t.Fatalf("target execution state = %s", stoppedTarget.ExecutionState)
	}
	unavailableRequest := callerRequest
	unavailableRequest.Hostname = "unavailable.localhost"
	unavailableRequest.ServiceBindings = []workerpublish.ServiceBinding{{Name: "BACKEND", TargetWorkerID: target.WorkerId.String()}}
	request(owner, http.MethodPost, deployPath(project.ID, "unavailable"), "unavailable", unavailableRequest, http.StatusConflict)
	request(owner, http.MethodPost, metadataPath(project.ID, caller.Id)+"/stop", "", nil, http.StatusOK)
	request(owner, http.MethodPost, stopPath, "", nil, http.StatusOK)
	if _, err := docker.ContainerInspect(ctx, candidate.ContainerId, client.ContainerInspectOptions{}); !cerrdefs.IsNotFound(err) {
		t.Fatalf("externally exited Worker not removed: %v", err)
	}
}
