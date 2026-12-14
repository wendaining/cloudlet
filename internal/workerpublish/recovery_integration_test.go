//go:build integration

package workerpublish_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/google/uuid"
	"github.com/moby/moby/client"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/containers"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/operations"
)

func TestWorkerDeploymentRecoveryAfterProcessTermination(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
	defer cancel()
	const instance = "worker-recovery"
	store, databaseURL, docker := openWorkerRecoveryRuntime(t, ctx, instance)
	directory := t.TempDir()
	binary := filepath.Join(directory, "cloudlet-server")
	build := exec.CommandContext(ctx, "go", "build", "-buildvcs=false", "-o", binary, "../../cmd/server")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build server: %v\n%s", err, output)
	}
	const hostID = "worker-recovery-host"
	configuration := config.Config{
		Instance: instance, PublicOrigin: "http://localhost",
		SiteStorageDirectory: filepath.Join(directory, "sites"),
		APIAddress:           "127.0.0.1:0", GatewayAddress: "127.0.0.1:0",
		Workers: &config.WorkerRuntime{
			Directory: filepath.Join(directory, "workers"), HostID: hostID,
			HostBudget:            config.ResourceBudget{CPUMillis: 6000, MemoryBytes: 2 << 30, Instances: 6},
			ProjectQuota:          config.ResourceBudget{CPUMillis: 6000, MemoryBytes: 2 << 30, Instances: 6},
			ServiceGatewayAddress: freeServiceGatewayAddress(t),
		},
	}
	configData, err := json.Marshal(configuration)
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(directory, "server.json")
	if err := os.WriteFile(configPath, configData, 0o600); err != nil {
		t.Fatal(err)
	}
	secretKey := strings.Repeat("ab", 32)
	environment := append(os.Environ(),
		"CLOUDLET_DATABASE_URL="+databaseURL,
		"CLOUDLET_SECRET_KEY="+secretKey,
	)

	const email = "recovery-owner@cloudlet.local"
	const password = "worker-recovery-account-password"
	if err := store.SeedUser(ctx, email, password); err != nil {
		t.Fatal(err)
	}
	user, err := store.Authenticate(ctx, email, password)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, user.ID, "Worker recovery")
	if err != nil {
		t.Fatal(err)
	}
	projectID := uuid.MustParse(project.ID)

	server := startWorkerRecoveryServer(ctx, t, directory, binary, configPath, environment)
	browser := workerRecoveryLogin(ctx, t, server.api, email, password)
	const compatibilityDate = "2026-10-12"
	deploy := func(apiURL, name, key, hostname, module string, stage bool) apigen.WorkerDeployment {
		t.Helper()
		response, body, err := workerRecoveryDeploy(ctx, browser, apiURL, project.ID, name, key, workerRecoveryDeployRequest{
			Module: module, CompatibilityDate: compatibilityDate, Hostname: hostname, Stage: stage,
		})
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusCreated {
			t.Fatalf("deploy %s/%s: HTTP %d: %s", name, key, response.StatusCode, body)
		}
		return decodeWorkerMetadata(t, body)
	}
	startDeploy := func(apiURL, name, key, hostname, module string, stage bool) <-chan struct {
		status int
		body   []byte
		err    error
	} {
		result := make(chan struct {
			status int
			body   []byte
			err    error
		}, 1)
		go func() {
			response, body, err := workerRecoveryDeploy(ctx, browser, apiURL, project.ID, name, key, workerRecoveryDeployRequest{
				Module: module, CompatibilityDate: compatibilityDate, Hostname: hostname, Stage: stage,
			})
			status := 0
			if response != nil {
				status = response.StatusCode
			}
			result <- struct {
				status int
				body   []byte
				err    error
			}{status: status, body: body, err: err}
		}()
		return result
	}
	activeModule := func(value string) string {
		return fmt.Sprintf(`export default { fetch() { return new Response(%q) } };`, value)
	}
	const streamingActiveModule = `export default {
  fetch(request) {
    if (new URL(request.url).pathname !== "/slow") return new Response("A1");
    const encoder = new TextEncoder();
    return new Response(new ReadableStream({
      start(controller) { controller.enqueue(encoder.encode("A1-start")); },
      async pull(controller) {
        await new Promise(resolve => setTimeout(resolve, 8000));
        controller.enqueue(encoder.encode("A1-finish"));
        controller.close();
      }
    }));
  }
};`
	const takeoverHost = "takeover.localhost"
	const cleanupHost = "cleanup.localhost"
	takeoverActive := deploy(server.api, "takeover", "active-takeover", takeoverHost, streamingActiveModule, false)
	cleanupActive := deploy(server.api, "cleanup", "active-cleanup", cleanupHost, activeModule("A2"), false)
	if got := workerRecoveryGatewayGet(ctx, t, server.gateway, takeoverHost, "/check"); got != "A1" {
		t.Fatalf("initial active takeover Worker returned %q", got)
	}
	if got := workerRecoveryGatewayGet(ctx, t, server.gateway, cleanupHost, "/check"); got != "A2" {
		t.Fatalf("initial active cleanup Worker returned %q", got)
	}

	const slowCandidate = `let readyAt = 0;
export default {
  fetch() {
    if (readyAt === 0) readyAt = Date.now() + 4000;
    return new Response("B", {status: Date.now() < readyAt ? 503 : 200});
  }
};`
	takeoverRequest := startDeploy(server.api, "takeover", "stage-takeover", takeoverHost, slowCandidate, true)
	takeoverDeploymentID, takeoverContainerID := waitForWorkerExecutionRunning(ctx, t, store, docker, projectID, "stage-takeover")
	server.stop(t, false)
	waitForDeployAttempt(t, takeoverRequest)
	assertWorkerDeploymentOutcome(ctx, t, store, takeoverDeploymentID, "pending", "in_progress")

	server = startWorkerRecoveryServer(ctx, t, directory, binary, configPath, environment)
	takeoverRecovered := workerRecoveryMetadata(ctx, t, browser, server.api, project.ID, takeoverDeploymentID)
	if takeoverRecovered.State != "ready" || takeoverRecovered.OperationOutcome != "succeeded" {
		t.Fatalf("interrupted candidate was not taken over: %+v", takeoverRecovered)
	}
	if takeoverRecovered.ExecutionState != "running" || takeoverRecovered.ContainerId != takeoverContainerID {
		t.Fatalf("taken-over candidate execution changed: %+v", takeoverRecovered)
	}
	if got := workerRecoveryGatewayGet(ctx, t, server.gateway, takeoverHost, "/check"); got != "A1" {
		t.Fatalf("active version stopped serving after candidate takeover: %q", got)
	}
	inspect, err := docker.ContainerInspect(ctx, takeoverContainerID, client.ContainerInspectOptions{})
	if err != nil || inspect.Container.State == nil || !inspect.Container.State.Running {
		t.Fatalf("taken-over candidate container is not running: %v", err)
	}

	const failingCandidate = `export default { fetch() { return new Response("C", {status: 503}) } };`
	cleanupRequest := startDeploy(server.api, "cleanup", "stage-cleanup", cleanupHost, failingCandidate, true)
	cleanupDeploymentID, cleanupContainerID := waitForWorkerExecutionRunning(ctx, t, store, docker, projectID, "stage-cleanup")
	server.stop(t, false)
	waitForDeployAttempt(t, cleanupRequest)
	if _, err := docker.ContainerRemove(ctx, cleanupContainerID, client.ContainerRemoveOptions{Force: true}); err != nil {
		t.Fatal(err)
	}
	assertWorkerDeploymentOutcome(ctx, t, store, cleanupDeploymentID, "pending", "in_progress")

	server = startWorkerRecoveryServer(ctx, t, directory, binary, configPath, environment)
	cleanupRecovered := workerRecoveryMetadata(ctx, t, browser, server.api, project.ID, cleanupDeploymentID)
	if cleanupRecovered.State != "failed" || cleanupRecovered.OperationOutcome != "failed" || cleanupRecovered.ExecutionState != "stopped" {
		t.Fatalf("interrupted candidate was not cleaned up: %+v", cleanupRecovered)
	}
	if _, err := docker.ContainerInspect(ctx, cleanupContainerID, client.ContainerInspectOptions{}); !cerrdefs.IsNotFound(err) {
		t.Fatalf("cleaned candidate container still exists: %v", err)
	}
	var reservationState string
	if err := store.SQL.QueryRowContext(ctx, "SELECT state FROM capacity_reservations WHERE execution_id = $1", cleanupRecovered.ExecutionId).Scan(&reservationState); err != nil {
		t.Fatal(err)
	}
	if reservationState != "released" {
		t.Fatalf("cleaned candidate reservation state = %q", reservationState)
	}
	if got := workerRecoveryGatewayGet(ctx, t, server.gateway, cleanupHost, "/check"); got != "A2" {
		t.Fatalf("active cleanup Worker stopped serving after candidate cleanup: %q", got)
	}
	if got := workerRecoveryGatewayGet(ctx, t, server.gateway, takeoverHost, "/check"); got != "A1" {
		t.Fatalf("active takeover Worker stopped serving after second restart: %q", got)
	}
	_, activeState := workerDeploymentOutcome(ctx, t, store, takeoverActive.Id)
	_, cleanupOutcome := workerDeploymentOutcome(ctx, t, store, cleanupActive.Id)
	if activeState != "succeeded" || cleanupOutcome != "succeeded" {
		t.Fatalf("active operations changed: %s / %s", activeState, cleanupOutcome)
	}

	slowCtx, cancelSlow := context.WithCancel(ctx)
	defer cancelSlow()
	slowRequest, err := http.NewRequestWithContext(slowCtx, http.MethodGet, server.gateway+"/slow", nil)
	if err != nil {
		t.Fatal(err)
	}
	slowRequest.Host = takeoverHost
	slowResponse, err := (&http.Client{Timeout: 30 * time.Second}).Do(slowRequest)
	if err != nil {
		t.Fatal(err)
	}
	prefix := make([]byte, len("A1-start"))
	if _, err := io.ReadFull(slowResponse.Body, prefix); err != nil || string(prefix) != "A1-start" {
		t.Fatalf("old activation request did not start: %q %v", prefix, err)
	}
	activationResult := make(chan struct {
		status int
		body   []byte
		err    error
	}, 1)
	go func() {
		request, err := http.NewRequestWithContext(ctx, http.MethodPost,
			server.api+"/api/v1/projects/"+project.ID+"/worker-deployments/"+takeoverRecovered.Id.String()+"/activate", nil)
		if err != nil {
			activationResult <- struct {
				status int
				body   []byte
				err    error
			}{err: err}
			return
		}
		response, err := browser.Do(request)
		if err != nil {
			activationResult <- struct {
				status int
				body   []byte
				err    error
			}{err: err}
			return
		}
		body, readErr := io.ReadAll(response.Body)
		closeErr := response.Body.Close()
		activationResult <- struct {
			status int
			body   []byte
			err    error
		}{status: response.StatusCode, body: body, err: errors.Join(readErr, closeErr)}
	}()
	waitForWorkerActivationFinalizing(ctx, t, store, projectID, takeoverRecovered.Id)
	server.stop(t, false)
	cancelSlow()
	_ = slowResponse.Body.Close()
	waitForDeployAttempt(t, activationResult)

	server = startWorkerRecoveryServer(ctx, t, directory, binary, configPath, environment)
	activated := workerRecoveryMetadata(ctx, t, browser, server.api, project.ID, takeoverRecovered.Id)
	if activated.State != "active" || activated.ExecutionState != "running" {
		t.Fatalf("committed activation was not completed: %+v", activated)
	}
	if got := workerRecoveryGatewayGet(ctx, t, server.gateway, takeoverHost, "/check"); got != "B" {
		t.Fatalf("recovered activation did not serve the new version: %q", got)
	}
	var activationOutcome string
	if err := store.SQL.QueryRowContext(ctx, `
		SELECT outcome FROM operations
		WHERE project_id = $1 AND action = 'worker.activate' AND idempotency_key = $2`,
		projectID, takeoverRecovered.Id.String()).Scan(&activationOutcome); err != nil {
		t.Fatal(err)
	}
	if activationOutcome != "succeeded" {
		t.Fatalf("recovered activation outcome = %q", activationOutcome)
	}
	retired := workerRecoveryMetadata(ctx, t, browser, server.api, project.ID, takeoverActive.Id)
	if retired.State != "retired" || retired.ExecutionState != "stopped" {
		t.Fatalf("previous deployment was not retired: %+v", retired)
	}
	if _, err := docker.ContainerInspect(ctx, takeoverActive.ContainerId, client.ContainerInspectOptions{}); !cerrdefs.IsNotFound(err) {
		t.Fatalf("retired container still exists after activation recovery: %v", err)
	}

	pendingCandidate := deploy(server.api, "cleanup", "pending-activation", cleanupHost, activeModule("D"), true)
	if pendingCandidate.State != "ready" {
		t.Fatalf("staged candidate for pending activation is %s", pendingCandidate.State)
	}
	operationStore, err := operations.NewStore(store.DB)
	if err != nil {
		t.Fatal(err)
	}
	pendingActivation, _, err := operationStore.Register(ctx, operations.Registration{
		ProjectID: projectID, Action: "worker.activate",
		IdempotencyKey: pendingCandidate.Id.String(), RequestFingerprint: pendingCandidate.Id.String(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := operationStore.Advance(ctx, projectID, pendingActivation.ID, pendingActivation.Phase,
		operations.Progress{Phase: operations.Activating, Outcome: operations.InProgress}); err != nil {
		t.Fatal(err)
	}
	server.stop(t, false)
	server = startWorkerRecoveryServer(ctx, t, directory, binary, configPath, environment)
	activatedPending := workerRecoveryMetadata(ctx, t, browser, server.api, project.ID, pendingCandidate.Id)
	if activatedPending.State != "active" || activatedPending.ExecutionState != "running" {
		t.Fatalf("pending activation was not completed: %+v", activatedPending)
	}
	if got := workerRecoveryGatewayGet(ctx, t, server.gateway, cleanupHost, "/check"); got != "D" {
		t.Fatalf("recovered pending activation did not serve the candidate: %q", got)
	}
	var pendingOutcome string
	if err := store.SQL.QueryRowContext(ctx, "SELECT outcome FROM operations WHERE id = $1", pendingActivation.ID).Scan(&pendingOutcome); err != nil {
		t.Fatal(err)
	}
	if pendingOutcome != "succeeded" {
		t.Fatalf("pending activation outcome = %q", pendingOutcome)
	}
	retiredCleanup := workerRecoveryMetadata(ctx, t, browser, server.api, project.ID, cleanupActive.Id)
	if retiredCleanup.State != "retired" || retiredCleanup.ExecutionState != "stopped" {
		t.Fatalf("previous cleanup Worker deployment was not retired: %+v", retiredCleanup)
	}
	if _, err := docker.ContainerInspect(ctx, cleanupActive.ContainerId, client.ContainerInspectOptions{}); !cerrdefs.IsNotFound(err) {
		t.Fatalf("retired cleanup container still exists after pending activation recovery: %v", err)
	}
}

type workerRecoveryDeployRequest struct {
	Module            string `json:"module"`
	CompatibilityDate string `json:"compatibility_date"`
	Hostname          string `json:"hostname"`
	Stage             bool   `json:"stage,omitempty"`
}

type workerRecoveryServer struct {
	mu      sync.Mutex
	command *exec.Cmd
	done    chan error
	logs    *os.File
	logPath string
	api     string
	gateway string
	exited  bool
}

func startWorkerRecoveryServer(ctx context.Context, t *testing.T, directory, binary, configPath string, environment []string) *workerRecoveryServer {
	t.Helper()
	logs, err := os.CreateTemp(directory, "recovery-server-*.log")
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(binary, "-config", configPath)
	command.Env = environment
	command.Stdout = logs
	command.Stderr = logs
	if err := command.Start(); err != nil {
		logs.Close()
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- command.Wait()
		close(done)
	}()
	server := &workerRecoveryServer{command: command, done: done, logs: logs, logPath: logs.Name()}
	t.Cleanup(func() { server.stop(t, true) })
	deadline := time.NewTimer(20 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case err := <-done:
			server.mu.Lock()
			server.exited = true
			server.mu.Unlock()
			data, _ := os.ReadFile(server.logPath)
			t.Fatalf("management process exited before readiness: %v\n%s", err, data)
		case <-deadline.C:
			data, _ := os.ReadFile(server.logPath)
			server.stop(t, false)
			t.Fatalf("management process did not become ready\n%s", data)
		case <-ticker.C:
			data, err := os.ReadFile(server.logPath)
			if err != nil {
				t.Fatal(err)
			}
			api, gateway, ok := workerRecoveryAddresses(data)
			if ok {
				server.api, server.gateway = api, gateway
				return server
			}
		}
	}
}

func (s *workerRecoveryServer) stop(t *testing.T, graceful bool) {
	t.Helper()
	s.mu.Lock()
	if s.exited {
		s.mu.Unlock()
		return
	}
	command := s.command
	if graceful {
		_ = command.Process.Signal(os.Interrupt)
	} else {
		_ = command.Process.Kill()
	}
	s.mu.Unlock()
	select {
	case err := <-s.done:
		s.mu.Lock()
		s.exited = true
		s.mu.Unlock()
		_ = s.logs.Close()
		if graceful && err != nil {
			data, _ := os.ReadFile(s.logPath)
			t.Errorf("management process stop: %v\n%s", err, data)
		}
	case <-time.After(15 * time.Second):
		_ = command.Process.Kill()
		<-s.done
		s.mu.Lock()
		s.exited = true
		s.mu.Unlock()
		_ = s.logs.Close()
		t.Error("management process did not stop")
	}
}

func workerRecoveryAddresses(data []byte) (string, string, bool) {
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		var entry struct {
			Message string `json:"msg"`
			API     string `json:"api_address"`
			Gateway string `json:"gateway_address"`
		}
		if json.Unmarshal(line, &entry) == nil && entry.Message == "cloudlet started" &&
			entry.API != "" && entry.Gateway != "" {
			return "http://" + entry.API, "http://" + entry.Gateway, true
		}
	}
	return "", "", false
}

func workerRecoveryLogin(ctx context.Context, t *testing.T, apiURL, email, password string) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar, Timeout: 70 * time.Second}
	body, err := json.Marshal(map[string]string{"email": email, "password": password})
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL+"/api/v1/auth/login", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(response.Body)
		t.Fatalf("login: HTTP %d: %s", response.StatusCode, data)
	}
	return client
}

func workerRecoveryDeploy(ctx context.Context, client *http.Client, apiURL, projectID, name, key string, payload workerRecoveryDeployRequest) (*http.Response, []byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost,
		apiURL+"/api/v1/projects/"+projectID+"/workers/"+name+"/deployments", bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", key)
	response, err := client.Do(request)
	if err != nil {
		return nil, nil, err
	}
	defer response.Body.Close()
	data, readErr := io.ReadAll(response.Body)
	if readErr == nil {
		readErr = response.Body.Close()
	}
	return response, data, readErr
}

func waitForWorkerExecutionRunning(ctx context.Context, t *testing.T, store *database.Store, docker *client.Client, projectID uuid.UUID, key string) (uuid.UUID, string) {
	t.Helper()
	deadline := time.NewTimer(25 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	var last error
	for {
		var deploymentID uuid.UUID
		var containerID, phase, outcome string
		err := store.SQL.QueryRowContext(ctx, `
			SELECT d.id, e.container_id, o.phase, o.outcome
			FROM worker_deployments d
			JOIN operations o ON o.id = d.operation_id
			JOIN worker_executions e ON e.deployment_id = d.id
			WHERE d.project_id = $1 AND o.idempotency_key = $2
			ORDER BY d.created_at DESC
			LIMIT 1`, projectID, key).Scan(&deploymentID, &containerID, &phase, &outcome)
		if err == nil && containerID != "" && outcome == "in_progress" {
			inspect, inspectErr := docker.ContainerInspect(ctx, containerID, client.ContainerInspectOptions{})
			if inspectErr == nil && inspect.Container.State != nil && inspect.Container.State.Running {
				return deploymentID, containerID
			}
			last = inspectErr
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		} else {
			last = err
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-deadline.C:
			t.Fatalf("Worker deployment %q did not start a running execution: %v", key, last)
		case <-ticker.C:
		}
	}
}

func waitForDeployAttempt(t *testing.T, result <-chan struct {
	status int
	body   []byte
	err    error
}) {
	t.Helper()
	select {
	case <-result:
	case <-time.After(10 * time.Second):
		t.Fatal("interrupted deployment request did not finish")
	}
}

func workerRecoveryMetadata(ctx context.Context, t *testing.T, client *http.Client, apiURL, projectID string, deploymentID uuid.UUID) apigen.WorkerDeployment {
	t.Helper()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet,
		apiURL+"/api/v1/projects/"+projectID+"/worker-deployments/"+deploymentID.String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("read Worker deployment %s: HTTP %d: %s", deploymentID, response.StatusCode, data)
	}
	return decodeWorkerMetadata(t, data)
}

func workerRecoveryGatewayGet(ctx context.Context, t *testing.T, gatewayURL, host, path string) string {
	t.Helper()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, gatewayURL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Host = host
	client := &http.Client{Timeout: 10 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("Gateway %s%s: HTTP %d: %s", host, path, response.StatusCode, data)
	}
	return string(data)
}

func workerDeploymentOutcome(ctx context.Context, t *testing.T, store *database.Store, deploymentID uuid.UUID) (string, string) {
	t.Helper()
	var state, outcome string
	if err := store.SQL.QueryRowContext(ctx, `
		SELECT d.state, o.outcome
		FROM worker_deployments d
		JOIN operations o ON o.id = d.operation_id
		WHERE d.id = $1`, deploymentID).Scan(&state, &outcome); err != nil {
		t.Fatal(err)
	}
	return state, outcome
}

func assertWorkerDeploymentOutcome(ctx context.Context, t *testing.T, store *database.Store, deploymentID uuid.UUID, state, outcome string) {
	t.Helper()
	gotState, gotOutcome := workerDeploymentOutcome(ctx, t, store, deploymentID)
	if gotState != state || gotOutcome != outcome {
		t.Fatalf("Worker deployment %s is %s/%s, want %s/%s", deploymentID, gotState, gotOutcome, state, outcome)
	}
}

func waitForWorkerActivationFinalizing(ctx context.Context, t *testing.T, store *database.Store, projectID, deploymentID uuid.UUID) {
	t.Helper()
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		var phase, outcome string
		err := store.SQL.QueryRowContext(ctx, `
			SELECT o.phase, o.outcome
			FROM worker_activations a
			JOIN operations o ON o.id = a.operation_id
			WHERE a.project_id = $1 AND a.deployment_id = $2`, projectID, deploymentID).Scan(&phase, &outcome)
		if err == nil && phase == string(operations.Finalizing) && outcome == string(operations.InProgress) {
			return
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-deadline.C:
			t.Fatalf("Worker activation did not reach finalizing: phase=%q outcome=%q error=%v", phase, outcome, err)
		case <-ticker.C:
		}
	}
}

func openWorkerRecoveryRuntime(t *testing.T, ctx context.Context, instance string) (*database.Store, string, *client.Client) {
	t.Helper()
	imagesData, err := os.ReadFile(filepath.Join("..", "..", "configs", "images.json"))
	if err != nil {
		t.Fatal(err)
	}
	var images struct {
		Postgres string `json:"postgres"`
	}
	if err := json.Unmarshal(imagesData, &images); err != nil {
		t.Fatal(err)
	}
	postgresContainer, err := postgres.Run(ctx, images.Postgres, postgres.WithDatabase("cloudlet"), postgres.WithUsername("cloudlet"), postgres.WithPassword("worker-recovery-password"), testcontainers.WithCmd("postgres"), postgres.BasicWaitStrategies())
	testcontainers.CleanupContainer(t, postgresContainer)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := postgresContainer.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	store, err := database.Open(ctx, connection)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.SQL.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	docker, err := client.New(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := docker.Close(); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(func() {
		var volumes []database.WorkerDurableStorage
		if err := store.DB.Find(&volumes).Error; err != nil {
			t.Error(err)
			return
		}
		for _, volume := range volumes {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			_, err := docker.VolumeRemove(cleanupCtx, volume.VolumeName, client.VolumeRemoveOptions{})
			cancel()
			if err != nil && !cerrdefs.IsNotFound(err) {
				t.Error(err)
			}
		}
		var executions []database.WorkerExecution
		if err := store.DB.Find(&executions).Error; err != nil {
			t.Error(err)
			return
		}
		for _, execution := range executions {
			if execution.ContainerID == "" {
				continue
			}
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
			_, err := docker.ContainerRemove(cleanupCtx, execution.ContainerID, client.ContainerRemoveOptions{Force: true})
			cleanupCancel()
			if err != nil && !cerrdefs.IsNotFound(err) {
				t.Error(err)
			}
		}
		var projects []string
		if err := store.DB.Model(&database.Project{}).Pluck("id", &projects).Error; err != nil {
			t.Error(err)
			return
		}
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		adapter, err := containers.New(cleanupCtx, docker)
		if err != nil {
			t.Error(err)
			return
		}
		for _, project := range projects {
			err := adapter.RemoveNetwork(cleanupCtx, containers.NetworkSpec{Environment: instance, Project: project})
			if err != nil && !errors.Is(err, containers.ErrNetworkNotFound) {
				t.Errorf("cleanup network for project %s: %v", project, err)
			}
		}
	})
	return store, connection, docker
}
