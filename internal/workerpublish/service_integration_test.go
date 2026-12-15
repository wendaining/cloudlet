//go:build integration

package workerpublish_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/google/uuid"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/capacity"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/containers"
	"github.com/wendaining/cloudlet/internal/controlplane"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/gateway"
	"github.com/wendaining/cloudlet/internal/operations"
	"github.com/wendaining/cloudlet/internal/routes"
	"github.com/wendaining/cloudlet/internal/workerpublish"
	"github.com/wendaining/cloudlet/internal/workers"
	sharedclient "github.com/wendaining/cloudlet/pkg/client"
)

func openWorkerIntegrationRuntime(t *testing.T, ctx context.Context) (*database.Store, *client.Client) {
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
	postgresContainer, err := postgres.Run(ctx, images.Postgres, postgres.WithDatabase("cloudlet"), postgres.WithUsername("cloudlet"), postgres.WithPassword("worker-integration-password"), testcontainers.WithCmd("postgres"), postgres.BasicWaitStrategies())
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
	})
	t.Cleanup(func() {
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
			err := adapter.RemoveNetwork(cleanupCtx, containers.NetworkSpec{Environment: "publication", Project: project})
			if err != nil && !errors.Is(err, containers.ErrNetworkNotFound) {
				t.Errorf("cleanup network for project %s: %v", project, err)
			}
		}
	})
	return store, docker
}

func TestWorkerPublicationHTTP(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	store, docker := openWorkerIntegrationRuntime(t, ctx)
	// Keep a host slot for the second project in the Durable Object isolation case.
	configuration := config.WorkerRuntime{Directory: t.TempDir(), HostID: "publication-" + uuid.NewString(), HostBudget: config.ResourceBudget{CPUMillis: 15000, MemoryBytes: 6 << 30, Instances: 15}, ProjectQuota: config.ResourceBudget{CPUMillis: 3000, MemoryBytes: 1 << 30, Instances: 3}, ServiceGatewayAddress: freeServiceGatewayAddress(t)}
	secretKey := make([]byte, 32)
	newFront := func() *gateway.Handler {
		front, err := gateway.NewHandler(config.Config{APIAddress: "127.0.0.1:0", GatewayAddress: "127.0.0.1:0"}, slog.Default())
		if err != nil {
			t.Fatal(err)
		}
		return front
	}
	newPublisher := func(front *gateway.Handler) *routes.Publisher {
		t.Helper()
		publisher, err := routes.NewPublisher(store, front)
		if err != nil {
			t.Fatal(err)
		}
		return publisher
	}
	front := newFront()
	publisher := newPublisher(front)
	publication, err := workerpublish.NewService(ctx, store, docker, publisher, configuration, "publication", secretKey)
	if err != nil {
		t.Fatal(err)
	}
	if duplicate, err := workerpublish.NewService(ctx, store, docker, publisher, configuration, "publication", secretKey); err == nil {
		duplicate.Close()
		t.Fatal("second controller accepted")
	}
	cfg := config.Config{Instance: "publication", PublicOrigin: "http://localhost", SecretKey: secretKey}
	startManagement := func(publication *workerpublish.Service) (*httptest.Server, func()) {
		t.Helper()
		server := httptest.NewUnstartedServer(nil)
		endpoint := "http://" + server.Listener.Addr().String()
		handler, cleanup, err := controlplane.NewHandlerWithMCPAndWorkers(store, nil, nil, cfg, slog.Default(), endpoint, publication, nil)
		if err != nil {
			server.Close()
			t.Fatal(err)
		}
		server.Config.Handler = handler
		server.Start()
		return server, cleanup
	}
	api, closeSessions := startManagement(publication)
	public := httptest.NewServer(front)
	t.Cleanup(func() {
		api.Close()
		closeSessions()
		public.Close()
		if publication != nil {
			if err := publication.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	const password = "worker-integration-account-password"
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
		body, err := json.Marshal(apigen.LoginRequest{Email: email, Password: password})
		if err != nil {
			t.Fatal(err)
		}
		response, err := browser.Post(api.URL+"/api/v1/auth/login", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("login: %d", response.StatusCode)
		}
		return browser, user
	}
	owner, user := login("worker-owner@cloudlet.local")
	viewer, viewerUser := login("worker-viewer@cloudlet.local")
	developer, developerUser := login("worker-developer@cloudlet.local")
	outsider, outsiderUser := login("worker-outsider@cloudlet.local")
	project, err := store.CreateProject(ctx, user.ID, "Worker integration")
	if err != nil {
		t.Fatal(err)
	}
	otherProject, err := store.CreateProject(ctx, outsiderUser.ID, "Other project")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertProjectMember(ctx, project.ID, viewerUser.ID, "viewer"); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertProjectMember(ctx, project.ID, developerUser.ID, "developer"); err != nil {
		t.Fatal(err)
	}
	requestWithLocation := func(browser *http.Client, method, path, key string, body any, expected int) (string, []byte) {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(ctx, method, api.URL+path, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		response, err := browser.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		data, err = io.ReadAll(response.Body)
		if err != nil || response.StatusCode != expected {
			t.Fatalf("%s %s: status=%d body=%s error=%v", method, path, response.StatusCode, data, err)
		}
		return response.Header.Get("Location"), data
	}
	request := func(browser *http.Client, method, path, key string, body any, expected int) []byte {
		t.Helper()
		_, data := requestWithLocation(browser, method, path, key, body, expected)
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
	module := `export default { async fetch(request) { const url = new URL(request.url); return new Response(request.method + " " + url.pathname + " " + await request.text(), { headers: { "X-Worker": "workerd" } }); } };`
	valid := workerpublish.Request{Module: module, CompatibilityDate: "2026-10-12", Hostname: "worker.localhost"}
	path := deployPath(project.ID, "echo")
	request(viewer, http.MethodPost, path, "viewer", valid, http.StatusForbidden)
	request(outsider, http.MethodPost, path, "outsider", valid, http.StatusNotFound)
	request(&http.Client{}, http.MethodPost, path, "anonymous", valid, http.StatusUnauthorized)
	request(owner, http.MethodPost, path, "", valid, http.StatusBadRequest)
	request(owner, http.MethodPost, path, "unknown-fields", map[string]any{"module": module, "compatibility_date": "2026-10-12", "hostname": "worker.localhost", "bindings": []string{"secret"}}, http.StatusBadRequest)
	initial := decode(request(owner, http.MethodPost, path, "first-publication", valid, http.StatusCreated))
	request(viewer, http.MethodPost, metadataPath(project.ID, initial.Id)+"/stop", "", nil, http.StatusForbidden)
	request(outsider, http.MethodPost, metadataPath(project.ID, initial.Id)+"/stop", "", nil, http.StatusNotFound)
	request(owner, http.MethodPost, metadataPath(project.ID, uuid.New())+"/stop", "", nil, http.StatusNotFound)
	if initial.State != "active" || initial.OperationOutcome != "succeeded" || initial.RuntimeVersion != workers.RuntimeVersion || initial.ArtifactDigest != fmt.Sprintf("%x", sha256.Sum256([]byte(module))) || initial.ContainerId == "" {
		t.Fatalf("publication result: %+v", initial)
	}
	inspect, err := docker.ContainerInspect(ctx, initial.ContainerId, client.ContainerInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	projectNetwork := containers.NetworkSpec{Environment: "publication", Project: project.ID}
	if got := string(inspect.Container.HostConfig.NetworkMode); got != projectNetwork.Name() {
		t.Fatalf("execution uses network %q, want project network %q", got, projectNetwork.Name())
	}
	if inspect.Container.Config.User != "1000:1000" || inspect.Container.Config.Labels["io.cloudlet.resource"] != initial.WorkerId.String() || inspect.Container.HostConfig.Memory != 256<<20 {
		t.Fatalf("runtime identity and limits: %+v", inspect.Container)
	}
	getPublic := func() {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, public.URL+"/echo", strings.NewReader("cloudlet"))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = "WORKER.localhost.:8081"
		response, err := owner.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != 200 || string(data) != "POST /echo cloudlet" || response.Header.Get("X-Worker") != "workerd" {
			t.Fatalf("public Worker: status=%d body=%s err=%v", response.StatusCode, data, err)
		}
		t.Logf("public workerd: HTTP %d, body=%s, container=%s", response.StatusCode, data, initial.ContainerId)
	}
	getPublic()
	shared, err := sharedclient.New(api.URL)
	if err != nil {
		t.Fatal(err)
	}
	apiURL, err := url.Parse(api.URL)
	if err != nil {
		t.Fatal(err)
	}
	cookieRequest := &http.Request{Header: make(http.Header)}
	for _, cookie := range owner.Jar.Cookies(apiURL) {
		cookieRequest.AddCookie(cookie)
	}
	if err := shared.SetSessionCookie(cookieRequest.Header.Get("Cookie")); err != nil {
		t.Fatal(err)
	}
	duplicate, err := shared.PublishWorker(ctx, project.ID, "echo", "first-publication", sharedclient.WorkerPublicationRequest{Module: module, Hostname: valid.Hostname, CompatibilityDate: openapi_types.Date{Time: time.Date(2026, 10, 12, 0, 0, 0, 0, time.UTC)}})
	if err != nil || duplicate.Id != initial.Id {
		t.Fatalf("shared publication client: %+v %v", duplicate, err)
	}
	clientMetadata, err := shared.GetWorkerDeployment(ctx, project.ID, initial.Id.String())
	if err != nil || clientMetadata.ContainerId != initial.ContainerId {
		t.Fatalf("shared metadata client: %+v %v", clientMetadata, err)
	}
	metadata := decode(request(viewer, http.MethodGet, metadataPath(project.ID, initial.Id), "", nil, http.StatusOK))
	if metadata.Id != initial.Id || metadata.ArtifactDigest != initial.ArtifactDigest {
		t.Fatal("metadata changed")
	}
	request(outsider, http.MethodGet, metadataPath(project.ID, initial.Id), "", nil, http.StatusNotFound)
	request(outsider, http.MethodGet, metadataPath(otherProject.ID, initial.Id), "", nil, http.StatusNotFound)
	operationStore, err := operations.NewStore(store.DB)
	if err != nil {
		t.Fatal(err)
	}
	pendingRequest := valid
	pendingRequest.Hostname = "pending.localhost"
	pendingData, err := json.Marshal(pendingRequest)
	if err != nil {
		t.Fatal(err)
	}
	pendingOperation, _, err := operationStore.Register(ctx, operations.Registration{ProjectID: uuid.MustParse(project.ID), Action: "worker.deploy:pending", IdempotencyKey: "pending-stage", RequestFingerprint: fmt.Sprintf("%x", sha256.Sum256(pendingData))})
	if err != nil {
		t.Fatal(err)
	}
	pending, _, err := store.WorkerDeployment(ctx, uuid.MustParse(project.ID), initial.Id)
	if err != nil {
		t.Fatal(err)
	}
	pending.ID, pending.OperationID, pending.State, pending.Hostname = uuid.New(), pendingOperation.ID, "pending", "pending.localhost"
	if _, _, err := store.CreateWorkerDeployment(ctx, "pending", pending, false); err != nil {
		t.Fatal(err)
	}
	location, _ := requestWithLocation(owner, http.MethodPost, deployPath(project.ID, "pending"), "second-pending", pendingRequest, http.StatusConflict)
	if location != "" {
		t.Fatalf("new conflicting operation returned an unregistered deployment URL: %s", location)
	}
	location, _ = requestWithLocation(owner, http.MethodPost, deployPath(project.ID, "pending"), "pending-stage", pendingRequest, http.StatusConflict)
	if want := metadataPath(project.ID, pending.ID); location != want {
		t.Errorf("pending publication Location = %q, want %q", location, want)
	} else {
		pendingMetadata := decode(request(owner, http.MethodGet, location, "", nil, http.StatusOK))
		if pendingMetadata.Id != pending.ID || pendingMetadata.OperationId != pendingOperation.ID || pendingMetadata.State != "pending" || pendingMetadata.OperationOutcome != "in_progress" {
			t.Fatalf("pending publication metadata: %+v", pendingMetadata)
		}
	}
	var wg sync.WaitGroup
	var results [4]apigen.WorkerDeployment
	var failures [4]error
	data, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	for index := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, api.URL+path, bytes.NewReader(data))
			if err != nil {
				failures[index] = err
				return
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Idempotency-Key", "first-publication")
			response, err := owner.Do(req)
			if err != nil {
				failures[index] = err
				return
			}
			defer response.Body.Close()
			if response.StatusCode != http.StatusOK {
				failures[index] = fmt.Errorf("duplicate status %d", response.StatusCode)
				return
			}
			failures[index] = json.NewDecoder(response.Body).Decode(&results[index])
		}()
	}
	wg.Wait()
	for index := range results {
		if failures[index] != nil || results[index].Id != initial.Id || results[index].ContainerId != initial.ContainerId {
			t.Fatalf("duplicate publication %d: %+v %v", index, results[index], failures[index])
		}
	}
	changed := valid
	changed.Module += "\n// next version"
	request(owner, http.MethodPost, path, "first-publication", changed, http.StatusConflict)
	request(owner, http.MethodPost, path, "new-version", changed, http.StatusConflict)
	getPublic()
	if err := store.DB.Exec("INSERT INTO webhook_subscriptions(project_id,endpoint) VALUES(?,?)", project.ID, "https://receiver.invalid").Error; err != nil {
		t.Fatal(err)
	}
	syntax := valid
	syntax.Module = "export default {"
	syntax.Hostname = "syntax.localhost"
	failed := decode(request(owner, http.MethodPost, deployPath(project.ID, "syntax"), "syntax", syntax, http.StatusUnprocessableEntity))
	if failed.State != "failed" || failed.OperationOutcome != "failed" || !strings.Contains(failed.Failure, "load") || failed.ExecutionState != "stopped" {
		t.Fatalf("preflight failure: %+v", failed)
	}
	failedRetry := decode(request(owner, http.MethodPost, deployPath(project.ID, "syntax"), "syntax", syntax, http.StatusOK))
	if failedRetry.Id != failed.Id || failedRetry.OperationId != failed.OperationId || failedRetry.Failure != failed.Failure {
		t.Fatal("repeated failed publication changed its recorded result")
	}
	var eventCount int
	if err := store.SQL.QueryRowContext(ctx, "SELECT count(*) FROM webhook_events WHERE kind='deployment.failed' AND resource='worker.deploy:syntax'").Scan(&eventCount); err != nil {
		t.Fatal(err)
	}
	if eventCount != 1 {
		t.Fatalf("failed deployment events = %d, want 1", eventCount)
	}
	clientFailed, err := shared.PublishWorker(ctx, project.ID, "syntax", "syntax", sharedclient.WorkerPublicationRequest{Module: syntax.Module, Hostname: syntax.Hostname, CompatibilityDate: openapi_types.Date{Time: time.Date(2026, 10, 12, 0, 0, 0, 0, time.UTC)}})
	if err == nil || clientFailed.Id != failed.Id {
		t.Fatalf("shared client did not report the failed operation: %+v %v", clientFailed, err)
	}
	syntax.Module = module
	retried := decode(request(owner, http.MethodPost, deployPath(project.ID, "syntax"), "valid-retry", syntax, http.StatusCreated))
	if retried.WorkerId != failed.WorkerId || retried.Generation != 2 {
		t.Fatalf("retry changed Worker identity: %+v %+v", failed, retried)
	}
	initialization := valid
	initialization.Module = `throw new Error("publication initialization failure"); export default { fetch() { return new Response("ready") } };`
	initialization.Hostname = "initialize.localhost"
	initializationFailure := decode(request(owner, http.MethodPost, deployPath(project.ID, "initialize"), "initialize", initialization, http.StatusUnprocessableEntity))
	if !strings.Contains(initializationFailure.Failure, "initialize") || initializationFailure.ExecutionState != "stopped" {
		t.Fatalf("initialize failure: %+v", initializationFailure)
	}
	unhealthy := valid
	unhealthy.Module = `export default { fetch() { return new Response("unhealthy", {status:503}) } };`
	unhealthy.Hostname = "unhealthy.localhost"
	unhealthyFailure := decode(request(owner, http.MethodPost, deployPath(project.ID, "unhealthy"), "unhealthy", unhealthy, http.StatusUnprocessableEntity))
	if !strings.Contains(unhealthyFailure.Failure, "HTTP 503") || unhealthyFailure.ExecutionState != "stopped" {
		t.Fatalf("readiness failure: %+v", unhealthyFailure)
	}
	foreign := valid
	location, _ = requestWithLocation(outsider, http.MethodPost, deployPath(otherProject.ID, "foreign"), "foreign", foreign, http.StatusConflict)
	if location != "" {
		t.Fatalf("early route conflict returned a deployment URL: %s", location)
	}
	lateConflict := valid
	lateConflict.Hostname = "late-conflict.localhost"
	lateConflict.Module = `let readyAt = 0;
export default {
  fetch() {
    if (readyAt === 0) readyAt = Date.now() + 8000;
    return new Response("delayed Worker", {status: Date.now() < readyAt ? 503 : 200});
  }
};`
	lateData, err := json.Marshal(lateConflict)
	if err != nil {
		t.Fatal(err)
	}
	lateRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, api.URL+deployPath(project.ID, "late-conflict"), bytes.NewReader(lateData))
	if err != nil {
		t.Fatal(err)
	}
	lateRequest.Header.Set("Content-Type", "application/json")
	lateRequest.Header.Set("Idempotency-Key", "late-conflict")
	type publicationResponse struct {
		status   int
		location string
		body     []byte
		err      error
	}
	publicationDone := make(chan publicationResponse, 1)
	go func() {
		response, err := owner.Do(lateRequest)
		if err != nil {
			publicationDone <- publicationResponse{err: err}
			return
		}
		data, readErr := io.ReadAll(response.Body)
		closeErr := response.Body.Close()
		publicationDone <- publicationResponse{status: response.StatusCode, location: response.Header.Get("Location"), body: data, err: errors.Join(readErr, closeErr)}
	}()
	var lateDeploymentID uuid.UUID
	var lateContainerID string
	preparingDeadline := time.NewTimer(20 * time.Second)
	defer preparingDeadline.Stop()
	preparingTick := time.NewTicker(20 * time.Millisecond)
	defer preparingTick.Stop()
preparing:
	for {
		select {
		case <-preparingDeadline.C:
			t.Fatal("Worker did not reach its actual preparing stage")
		case response := <-publicationDone:
			t.Fatalf("Worker publication completed before the route claim: %+v", response)
		case <-preparingTick.C:
			err := store.DB.WithContext(ctx).Raw(`SELECT d.id, e.container_id
FROM worker_deployments d
JOIN workers w ON w.id = d.worker_id
JOIN worker_executions e ON e.deployment_id = d.id
JOIN operations o ON o.id = d.operation_id
WHERE d.project_id = ? AND w.name = 'late-conflict'
AND d.state = 'pending' AND o.phase = 'preparing' AND e.container_id <> ''`, project.ID).Row().Scan(&lateDeploymentID, &lateContainerID)
			if err == nil {
				break preparing
			}
			if !errors.Is(err, sql.ErrNoRows) {
				t.Fatal(err)
			}
		}
	}
	opponent, err := routes.NewPublisher(store, front)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := opponent.PublishProject(ctx, otherProject.ID, []routes.Route{{Resource: "management-health", Host: lateConflict.Hostname, Target: api.URL}}); err != nil {
		t.Fatal(err)
	}
	var lateResponse publicationResponse
	select {
	case lateResponse = <-publicationDone:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if lateResponse.err != nil || lateResponse.status != http.StatusConflict {
		t.Fatalf("activation conflict response: %+v", lateResponse)
	}
	if want := metadataPath(project.ID, lateDeploymentID); lateResponse.location != want {
		t.Errorf("activation conflict Location = %q, want %q", lateResponse.location, want)
	} else {
		failedMetadata := decode(request(owner, http.MethodGet, lateResponse.location, "", nil, http.StatusOK))
		if failedMetadata.Id != lateDeploymentID || failedMetadata.State != "failed" || failedMetadata.OperationPhase != "activating" || failedMetadata.OperationOutcome != "failed" || failedMetadata.ExecutionState != "stopped" || !strings.Contains(failedMetadata.Failure, "route conflict") {
			t.Fatalf("activation conflict metadata: %+v", failedMetadata)
		}
		request(outsider, http.MethodGet, lateResponse.location, "", nil, http.StatusNotFound)
	}
	if _, err := docker.ContainerInspect(ctx, lateContainerID, client.ContainerInspectOptions{}); !cerrdefs.IsNotFound(err) {
		t.Fatalf("activation conflict left its Worker container: %v", err)
	}
	capacityStore, err := capacity.NewStore(store.DB)
	if err != nil {
		t.Fatal(err)
	}
	usageAfterConflict, err := capacityStore.Usage(ctx, configuration.HostID, uuid.MustParse(project.ID))
	if err != nil || usageAfterConflict.ProjectUsed.CPUMillis != 2000 || usageAfterConflict.ProjectUsed.Instances != 2 {
		t.Fatalf("activation conflict capacity: %+v %v", usageAfterConflict, err)
	}
	healthRequest, err := http.NewRequestWithContext(ctx, http.MethodGet, public.URL+"/healthz", nil)
	if err != nil {
		t.Fatal(err)
	}
	healthRequest.Host = lateConflict.Hostname
	healthResponse, err := owner.Do(healthRequest)
	if err != nil {
		t.Fatal(err)
	}
	healthBody, readErr := io.ReadAll(healthResponse.Body)
	closeErr := healthResponse.Body.Close()
	if readErr != nil || closeErr != nil || healthResponse.StatusCode != http.StatusOK || !bytes.Contains(healthBody, []byte(`"status":"ok"`)) {
		t.Fatalf("claimed project route: HTTP %d body=%s error=%v", healthResponse.StatusCode, healthBody, errors.Join(readErr, closeErr))
	}
	getPublic()
	third := valid
	third.Hostname = "third.localhost"
	thirdDeployment := decode(request(developer, http.MethodPost, deployPath(project.ID, "third"), "third", third, http.StatusCreated))
	fourth := valid
	fourth.Hostname = "fourth.localhost"
	quotaFailure := decode(request(owner, http.MethodPost, deployPath(project.ID, "fourth"), "fourth", fourth, http.StatusTooManyRequests))
	if quotaFailure.State != "failed" || quotaFailure.ContainerId != "" {
		t.Fatalf("quota failure: %+v", quotaFailure)
	}
	reservations, err := capacity.NewStore(store.DB)
	if err != nil {
		t.Fatal(err)
	}
	usage, err := reservations.Usage(ctx, configuration.HostID, uuid.MustParse(project.ID))
	if err != nil {
		t.Fatal(err)
	}
	if usage.ProjectUsed.CPUMillis != 3000 || usage.ProjectUsed.Instances != 3 {
		t.Fatalf("failed publication leaked capacity: %+v", usage)
	}
	t.Run("validate compatibility flags with pinned workerd", func(t *testing.T) {
		input := workerpublish.Request{
			Module: `import { Buffer } from "node:buffer";
export default { fetch() { return new Response(Buffer.from("636f6d706174", "hex").toString()) } };`,
			CompatibilityDate:  valid.CompatibilityDate,
			Hostname:           "compatibility.localhost",
			CompatibilityFlags: []string{"nodejs_compat", "cloudlet_unknown_compat_flag"},
		}
		path := deployPath(otherProject.ID, "compatibility")
		rejected := decode(request(outsider, http.MethodPost, path, "unsupported-flag", input, http.StatusUnprocessableEntity))
		if rejected.State != "failed" || rejected.OperationOutcome != "failed" || !strings.Contains(rejected.Failure, "cloudlet_unknown_compat_flag") {
			t.Fatalf("unsupported workerd flag was not rejected: %+v", rejected)
		}
		input.CompatibilityFlags = []string{"nodejs_compat"}
		good := decode(request(outsider, http.MethodPost, path, "supported-flag", input, http.StatusCreated))
		stored := decode(request(outsider, http.MethodGet, metadataPath(otherProject.ID, good.Id), "", nil, http.StatusOK))
		if good.OperationOutcome != "succeeded" || len(good.CompatibilityFlags) != 1 || good.CompatibilityFlags[0] != "nodejs_compat" ||
			len(stored.CompatibilityFlags) != 1 || stored.CompatibilityFlags[0] != "nodejs_compat" || stored.ConfigDigest != good.ConfigDigest {
			t.Fatalf("compatibility flag manifest: %+v %+v", good, stored)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, public.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = input.Hostname
		response, err := outsider.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != http.StatusOK || string(body) != "compat" {
			t.Fatalf("Worker node:buffer response: HTTP %d %q %v", response.StatusCode, body, err)
		}
		input.CompatibilityFlags = nil
		request(outsider, http.MethodPost, path, "supported-flag", input, http.StatusConflict)
		t.Logf("workerd validated nodejs_compat for deployment %s, config %s", good.Id, good.ConfigDigest)
	})
	t.Run("publish and restart a Worker with Durable Objects", func(t *testing.T) {
		const hostname = "objects.localhost"
		module := `import { DurableObject } from "cloudflare:workers";
export class ObjectStore extends DurableObject {
  constructor(ctx, env) {
    super(ctx, env);
    this.sql = ctx.storage.sql;
    this.sql.exec("CREATE TABLE IF NOT EXISTS data (value TEXT PRIMARY KEY)");
  }
  set(value, commit) {
    try {
      this.ctx.storage.transactionSync(() => {
        this.sql.exec("DELETE FROM data");
        this.sql.exec("INSERT INTO data VALUES (?)", value);
        if (!commit) throw new Error("rollback");
      });
    } catch (err) {
      if (commit || err.message !== "rollback") throw err;
    }
  }
  get() {
    return this.sql.exec("SELECT value FROM data").toArray()[0]?.value ?? null;
  }
}
export default {
  async fetch(request, env) {
    const name = new URL(request.url).pathname.slice(1);
    if (!name) return new Response("ready");
    const id = env.STORE.idFromName(name);
    const object = env.STORE.get(id);
    if (request.method === "PUT") await object.set(await request.text(), true);
    if (request.method === "PATCH") await object.set(await request.text(), false);
    return Response.json({ id: id.toString(), value: await object.get() });
  }
};`
		declared := []workerpublish.DurableObjectBinding{{ClassName: "ObjectStore", Bindings: []string{"STORE"}}}
		input := workerpublish.Request{Module: module, CompatibilityDate: valid.CompatibilityDate, Hostname: hostname, DurableObjects: declared}
		path := deployPath(otherProject.ID, "objects")
		missingClass := input
		missingClass.DurableObjects = []workerpublish.DurableObjectBinding{{ClassName: "Missing", Bindings: []string{"STORE"}}}
		invalid := decode(request(outsider, http.MethodPost, path, "missing-class", missingClass, http.StatusUnprocessableEntity))
		if invalid.OperationOutcome != "failed" || !strings.Contains(invalid.Failure, "Missing Durable Object class export: Missing") {
			t.Fatalf("missing class preflight result: %+v", invalid)
		}
		badBinding := input
		badBinding.DurableObjects = []workerpublish.DurableObjectBinding{{ClassName: "ObjectStore", Bindings: []string{"STORE", "STORE"}}}
		request(outsider, http.MethodPost, path, "invalid-binding", badBinding, http.StatusBadRequest)
		published := decode(request(outsider, http.MethodPost, path, "with-objects", input, http.StatusCreated))
		if published.State != "active" || published.OperationOutcome != "succeeded" {
			t.Fatalf("publish Durable Objects: %+v", published)
		}
		request(outsider, http.MethodPost, path, "second-writer", input, http.StatusConflict)
		var ownership database.WorkerDurableStorage
		if err := store.DB.Where("worker_id = ?", published.WorkerId).Take(&ownership).Error; err != nil {
			t.Fatal(err)
		}
		var namespace database.WorkerDurableNamespace
		if err := store.DB.Where("worker_id = ?", published.WorkerId).Take(&namespace).Error; err != nil {
			t.Fatal(err)
		}
		if ownership.ProjectID.String() != otherProject.ID || ownership.OwnerExecutionID == nil || *ownership.OwnerExecutionID != published.ExecutionId ||
			namespace.ProjectID != ownership.ProjectID || namespace.WorkerID != ownership.WorkerID || namespace.ClassName != "ObjectStore" || namespace.ID == uuid.Nil {
			t.Fatalf("Durable Object registration: %+v %+v", ownership, namespace)
		}
		// The status API must return the identity persisted by the real
		// deployment, which follows the documented derivation for every version.
		namespacePath := "/api/v1/projects/" + otherProject.ID + "/workers/objects/durable-object-namespaces"
		var listed apigen.WorkerDurableObjectNamespaceList
		if err := json.Unmarshal(request(outsider, http.MethodGet, namespacePath, "", nil, http.StatusOK), &listed); err != nil {
			t.Fatal(err)
		}
		expectedNamespaceID := uuid.NewSHA1(uuid.MustParse(otherProject.ID), []byte("cloudlet/durable-object/objects/ObjectStore"))
		if len(listed.Namespaces) != 1 {
			t.Fatalf("namespace status list: %+v", listed.Namespaces)
		}
		listedNamespace := listed.Namespaces[0]
		if listedNamespace.Id != expectedNamespaceID || listedNamespace.Id != namespace.ID || listedNamespace.ClassName != "ObjectStore" {
			t.Fatalf("namespace identity = %s, stored %s, expected %s", listedNamespace.Id, namespace.ID, expectedNamespaceID)
		}
		if listedNamespace.MigrationStatus != apigen.WorkerDurableObjectNamespaceMigrationStatus("active") ||
			listedNamespace.OwnerExecutionId == nil || *listedNamespace.OwnerExecutionId != published.ExecutionId ||
			listedNamespace.OwnerDeploymentId == nil || *listedNamespace.OwnerDeploymentId != published.Id {
			t.Fatalf("namespace owner status: %+v", listedNamespace)
		}
		request(owner, http.MethodGet, namespacePath, "", nil, http.StatusNotFound)
		// Exercise the storage guard directly. The first-publication API rejects
		// another deployment before it reaches the storage claim.
		competingOperation, _, err := operationStore.Register(ctx, operations.Registration{
			ProjectID: ownership.ProjectID, Action: "worker.deploy:objects", IdempotencyKey: "competing-claim",
			RequestFingerprint: "competing-claim",
		})
		if err != nil {
			t.Fatal(err)
		}
		competingDeployment, competingExecution, err := store.WorkerDeployment(ctx, ownership.ProjectID, published.Id)
		if err != nil {
			t.Fatal(err)
		}
		competingDeployment.ID, competingDeployment.OperationID, competingDeployment.State = uuid.New(), competingOperation.ID, "pending"
		competingExecution.ID, competingExecution.DeploymentID = uuid.New(), competingDeployment.ID
		competingExecution.Generation++
		competingExecution.ContainerID, competingExecution.State = "", "pending"
		if err := store.DB.Create(&competingDeployment).Error; err != nil {
			t.Fatal(err)
		}
		if err := store.DB.Create(&competingExecution).Error; err != nil {
			t.Fatal(err)
		}
		if _, err := store.ClaimWorkerDurableStorage(ctx, competingExecution, nil); !errors.Is(err, database.ErrWorkerStorageOwned) {
			t.Fatalf("competing execution claimed a writable volume: %v", err)
		}
		if err := store.DB.Where("worker_id = ?", published.WorkerId).Take(&ownership).Error; err != nil {
			t.Fatal(err)
		}
		if ownership.OwnerExecutionID == nil || *ownership.OwnerExecutionID != published.ExecutionId {
			t.Fatalf("competing claim changed the storage owner: %+v", ownership)
		}
		// Retire the simulated competing deployment so later publications are not
		// blocked by its pending state.
		if err := store.DB.Model(&database.WorkerDeployment{}).Where("id = ?", competingDeployment.ID).Update("state", "failed").Error; err != nil {
			t.Fatal(err)
		}
		worker, err := docker.ContainerInspect(ctx, published.ContainerId, client.ContainerInspectOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if worker.Container.Config.User != "1000:1000" || len(worker.Container.Mounts) != 1 || worker.Container.Mounts[0].Name != ownership.VolumeName || !worker.Container.Mounts[0].RW {
			t.Fatalf("unexpected mounted storage: %+v", worker.Container.Mounts)
		}
		type objectValue struct {
			ID    string
			Value *string
		}
		callAt := func(endpoint, domain, method, name, value string) objectValue {
			t.Helper()
			req, err := http.NewRequestWithContext(ctx, method, endpoint+"/"+name, strings.NewReader(value))
			if err != nil {
				t.Fatal(err)
			}
			req.Host = domain
			response, err := outsider.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			body, err := io.ReadAll(response.Body)
			if err != nil || response.StatusCode != http.StatusOK {
				t.Fatalf("Durable Object %s returned HTTP %d: %s (%v)", name, response.StatusCode, body, err)
			}
			var result objectValue
			if err := json.Unmarshal(body, &result); err != nil || result.ID == "" {
				t.Fatalf("decode object %s: %s (%v)", name, body, err)
			}
			return result
		}
		call := func(endpoint, method, name, value string) objectValue {
			t.Helper()
			return callAt(endpoint, hostname, method, name, value)
		}
		assertValue := func(object objectValue, id, value string) {
			t.Helper()
			if object.ID != id || object.Value == nil || *object.Value != value {
				t.Fatalf("object ID and committed value: %+v, want %s and %s", object, id, value)
			}
		}
		alpha := call(public.URL, http.MethodPut, "alpha", "first")
		isolatedProject, err := store.CreateProject(ctx, user.ID, "Isolated object worker")
		if err != nil {
			t.Fatal(err)
		}
		isolatedInput := input
		isolatedInput.Hostname = "isolated-objects.localhost"
		isolated := decode(request(owner, http.MethodPost, deployPath(isolatedProject.ID, "objects"),
			"project-b-objects", isolatedInput, http.StatusCreated))
		request(outsider, http.MethodGet, metadataPath(isolatedProject.ID, isolated.Id), "", nil, http.StatusNotFound)
		request(owner, http.MethodGet, metadataPath(otherProject.ID, published.Id), "", nil, http.StatusNotFound)
		if empty := callAt(public.URL, isolatedInput.Hostname, http.MethodGet, "alpha", ""); empty.ID == alpha.ID || empty.Value != nil {
			t.Fatalf("same object name shared across projects: %+v %+v", alpha, empty)
		}
		foreignAlpha := callAt(public.URL, isolatedInput.Hostname, http.MethodPut, "alpha", "project-b")
		assertValue(callAt(public.URL, isolatedInput.Hostname, http.MethodGet, "alpha", ""), foreignAlpha.ID, "project-b")
		assertValue(call(public.URL, http.MethodGet, "alpha", ""), alpha.ID, "first")
		if empty := call(public.URL, http.MethodGet, "beta", ""); empty.ID == alpha.ID || empty.Value != nil {
			t.Fatalf("object IDs share state: %+v %+v", alpha, empty)
		}
		beta := call(public.URL, http.MethodPut, "beta", "second")
		assertValue(call(public.URL, http.MethodPatch, "alpha", "rolled back"), alpha.ID, "first")
		// A staged candidate that drops an existing namespace must be rejected
		// before it can take the storage owner away from the serving version.
		incompatible := input
		incompatible.Stage = true
		incompatible.DurableObjects = []workerpublish.DurableObjectBinding{{ClassName: "OtherStore", Bindings: []string{"STORE"}}}
		rejected := decode(request(outsider, http.MethodPost, path, "dropped-class", incompatible, http.StatusUnprocessableEntity))
		if rejected.State != "failed" || rejected.OperationOutcome != "failed" ||
			!strings.Contains(rejected.Failure, "ObjectStore") || !strings.Contains(rejected.Failure, "missing") {
			t.Fatalf("incompatible Durable Object declaration was not rejected: %+v", rejected)
		}
		var failedDeployment database.WorkerDeployment
		if err := store.DB.Where("id = ?", rejected.Id).Take(&failedDeployment).Error; err != nil {
			t.Fatal(err)
		}
		var servingWorker database.Worker
		if err := store.DB.Where("id = ?", published.WorkerId).Take(&servingWorker).Error; err != nil {
			t.Fatal(err)
		}
		var servingExecution database.WorkerExecution
		if err := store.DB.Where("id = ?", published.ExecutionId).Take(&servingExecution).Error; err != nil {
			t.Fatal(err)
		}
		if failedDeployment.State != "failed" || servingWorker.ActiveDeploymentID == nil || *servingWorker.ActiveDeploymentID != published.Id ||
			servingExecution.State != "running" {
			t.Fatalf("rejected migration changed the serving version: %+v %+v %+v", failedDeployment, servingWorker, servingExecution)
		}
		if err := store.DB.Where("worker_id = ?", published.WorkerId).Take(&ownership).Error; err != nil {
			t.Fatal(err)
		}
		if ownership.OwnerExecutionID == nil || *ownership.OwnerExecutionID != published.ExecutionId {
			t.Fatalf("rejected migration changed the storage owner: %+v", ownership)
		}
		assertValue(call(public.URL, http.MethodGet, "alpha", ""), alpha.ID, "first")
		assertValue(call(public.URL, http.MethodGet, "beta", ""), beta.ID, "second")
		if _, err := docker.ContainerRestart(ctx, published.ContainerId, client.ContainerRestartOptions{}); err != nil {
			t.Fatal(err)
		}
		restarted, err := docker.ContainerInspect(ctx, published.ContainerId, client.ContainerInspectOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if !restarted.Container.State.Running || restarted.Container.State.StartedAt == worker.Container.State.StartedAt {
			t.Fatalf("Docker did not restart the Worker: %+v", restarted.Container.State)
		}
		executor, err := containers.New(ctx, docker)
		if err != nil {
			t.Fatal(err)
		}
		readiness, err := executor.WaitReady(ctx, containers.Ownership{
			Environment: "publication", Project: otherProject.ID, Resource: published.WorkerId.String(), Generation: uint64(published.Generation),
		}, published.ContainerId, containers.ReadinessProbe{
			Port: workers.HTTPPort, Path: "/", Timeout: 10 * time.Second, Interval: 50 * time.Millisecond, Statuses: []int{http.StatusOK},
		})
		if err != nil {
			t.Fatal(err)
		}
		endpoint := strings.TrimSuffix(readiness.Endpoint, "/")
		assertValue(call(endpoint, http.MethodGet, "alpha", ""), alpha.ID, "first")
		assertValue(call(endpoint, http.MethodGet, "beta", ""), beta.ID, "second")
		t.Logf("Durable Object namespace %s preserved separate SQLite values and rejected rolled-back writes after restarting container %s", namespace.ID, published.ContainerId)
		t.Logf("incompatible declaration rejected with %q while deployment %s kept the storage owner", rejected.Failure, published.Id)
	})
	t.Run("activate ready version without interrupting requests", func(t *testing.T) {
		activationProject, err := store.CreateProject(ctx, outsiderUser.ID, "Worker activation")
		if err != nil {
			t.Fatal(err)
		}
		const hostname = "activation.localhost"
		oldCode := `export default {
  fetch(request) {
    if (new URL(request.url).pathname !== "/stream") return new Response("A");
    const encoder = new TextEncoder();
    return new Response(new ReadableStream({
      start(controller) {
        controller.enqueue(encoder.encode("A-start"));
      },
      async pull(controller) {
        await new Promise(resolve => setTimeout(resolve, 5000));
        controller.enqueue(encoder.encode("A-finish"));
        controller.close();
      }
    }));
  }
};`
		otherPath := deployPath(activationProject.ID, "activation")
		old := decode(request(outsider, http.MethodPost, otherPath, "version-a", workerpublish.Request{
			Module: oldCode, CompatibilityDate: valid.CompatibilityDate, Hostname: hostname,
		}, http.StatusCreated))
		candidateRequest := workerpublish.Request{
			Module: `export default { fetch() { return new Response("B") } };`, CompatibilityDate: valid.CompatibilityDate, Hostname: hostname, Stage: true,
		}
		wrongHost := candidateRequest
		wrongHost.Hostname = "another.localhost"
		request(outsider, http.MethodPost, otherPath, "wrong-host", wrongHost, http.StatusConflict)
		candidate := decode(request(outsider, http.MethodPost, otherPath, "version-b", candidateRequest, http.StatusCreated))
		if candidate.State != "ready" || candidate.WorkerId != old.WorkerId || candidate.Generation != old.Generation+1 || candidate.OperationOutcome != "succeeded" {
			t.Fatalf("candidate: %+v", candidate)
		}
		replayed := decode(request(outsider, http.MethodPost, otherPath, "version-b", candidateRequest, http.StatusOK))
		if replayed.Id != candidate.Id || replayed.OperationId != candidate.OperationId || replayed.State != "ready" {
			t.Fatalf("repeated candidate publication: %+v", replayed)
		}
		request(outsider, http.MethodPost, otherPath, "another-candidate", candidateRequest, http.StatusConflict)
		activationPath := metadataPath(activationProject.ID, candidate.Id) + "/activate"
		if err := store.UpsertProjectMember(ctx, activationProject.ID, viewerUser.ID, "viewer"); err != nil {
			t.Fatal(err)
		}
		if err := store.UpsertProjectMember(ctx, activationProject.ID, developerUser.ID, "developer"); err != nil {
			t.Fatal(err)
		}
		request(viewer, http.MethodPost, activationPath, "", nil, http.StatusForbidden)
		request(owner, http.MethodPost, activationPath, "", nil, http.StatusNotFound)
		request(outsider, http.MethodPost, metadataPath(activationProject.ID, old.Id)+"/activate", "", nil, http.StatusConflict)

		streamCtx, cancelStream := context.WithCancel(ctx)
		defer cancelStream()
		publicRequest := func(path string) (*http.Response, error) {
			req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, public.URL+path, nil)
			if err != nil {
				return nil, err
			}
			req.Host = hostname
			return outsider.Do(req)
		}
		publicBody := func() (string, error) {
			response, err := publicRequest("/")
			if err != nil {
				return "", err
			}
			defer response.Body.Close()
			if response.StatusCode != http.StatusOK {
				return "", fmt.Errorf("public version returned HTTP %d", response.StatusCode)
			}
			data, err := io.ReadAll(response.Body)
			return string(data), err
		}
		if body, err := publicBody(); err != nil || body != "A" {
			t.Fatalf("candidate changed public traffic before activation: %q %v", body, err)
		}
		stream, err := publicRequest("/stream")
		if err != nil {
			t.Fatal(err)
		}
		defer stream.Body.Close()
		prefix := make([]byte, len("A-start"))
		if _, err := io.ReadFull(stream.Body, prefix); err != nil || string(prefix) != "A-start" {
			t.Fatalf("old request did not start: %q %v", prefix, err)
		}
		activationClient, err := sharedclient.New(api.URL)
		if err != nil {
			t.Fatal(err)
		}
		developerSession := &http.Request{Header: make(http.Header)}
		for _, cookie := range developer.Jar.Cookies(apiURL) {
			developerSession.AddCookie(cookie)
		}
		if err := activationClient.SetSessionCookie(developerSession.Header.Get("Cookie")); err != nil {
			t.Fatal(err)
		}
		type activationResult struct {
			op  apigen.Operation
			err error
		}
		done := make(chan activationResult, 1)
		go func() {
			op, err := activationClient.ActivateWorkerDeployment(streamCtx, activationProject.ID, candidate.Id.String())
			done <- activationResult{op: op, err: err}
		}()
		deadline := time.NewTimer(10 * time.Second)
		defer deadline.Stop()
		tick := time.NewTicker(30 * time.Millisecond)
		defer tick.Stop()
	visible:
		for {
			select {
			case result := <-done:
				t.Fatalf("activation finished while an old request was in flight: %+v", result)
			case <-deadline.C:
				t.Fatal("new version did not receive traffic during drain")
			case <-tick.C:
				body, err := publicBody()
				if err != nil {
					t.Fatal(err)
				}
				if body == "B" {
					break visible
				}
				if body != "A" {
					t.Fatalf("unexpected public response %q", body)
				}
			}
		}
		if suffix, err := io.ReadAll(stream.Body); err != nil || string(suffix) != "A-finish" {
			t.Fatalf("old request did not finish on A: %q %v", suffix, err)
		}
		var activated apigen.Operation
		select {
		case result := <-done:
			if result.err != nil || result.op.Outcome != "succeeded" || result.op.Action != "worker.activate" {
				t.Fatalf("activation result: %+v", result)
			}
			activated = result.op
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		version, _, err := store.RouteSnapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		duplicate, err := activationClient.ActivateWorkerDeployment(ctx, activationProject.ID, candidate.Id.String())
		if err != nil || duplicate != activated {
			t.Fatalf("duplicate activation changed its operation: %+v %v", duplicate, err)
		}
		repeatedVersion, _, err := store.RouteSnapshot(ctx)
		if err != nil || repeatedVersion != version {
			t.Fatalf("duplicate activation rewrote Gateway snapshot: %d to %d, %v", version, repeatedVersion, err)
		}
		measured, err := reservations.Usage(ctx, configuration.HostID, uuid.MustParse(activationProject.ID))
		if err != nil || measured.ProjectUsed.Instances != 1 {
			t.Fatalf("retired execution capacity: %+v %v", measured, err)
		}
		retired := decode(request(outsider, http.MethodGet, metadataPath(activationProject.ID, old.Id), "", nil, http.StatusOK))
		active := decode(request(outsider, http.MethodGet, metadataPath(activationProject.ID, candidate.Id), "", nil, http.StatusOK))
		if retired.State != "retired" || retired.ExecutionState != "stopped" || active.State != "active" || active.Hostname != retired.Hostname {
			t.Fatalf("versions after switch: %+v %+v", retired, active)
		}
		if _, err := docker.ContainerInspect(ctx, old.ContainerId, client.ContainerInspectOptions{}); !cerrdefs.IsNotFound(err) {
			t.Fatalf("retired Worker container was not removed: %v", err)
		}
		var resources apigen.ProjectResources
		resourcesBody := request(outsider, http.MethodGet, "/api/v1/projects/"+activationProject.ID+"/resources", "", nil, http.StatusOK)
		if err := json.Unmarshal(resourcesBody, &resources); err != nil {
			t.Fatal(err)
		}
		if len(resources.Workers) != 1 || resources.Workers[0].ActiveDeploymentId == nil ||
			*resources.Workers[0].ActiveDeploymentId != active.Id ||
			resources.Workers[0].DesiredState != "active" ||
			resources.Workers[0].ExecutionState != "running" ||
			resources.Workers[0].ActualState != "running" ||
			resources.Workers[0].OperationId != activated.Id ||
			resources.Workers[0].OperationAction != "worker.activate" {
			t.Fatalf("unexpected worker resources after switch: %+v", resources.Workers)
		}
		request(owner, http.MethodGet, "/api/v1/projects/"+activationProject.ID+"/resources", "", nil, http.StatusNotFound)
		t.Logf("same-domain switch %s: version %s to %s, operation %s, old stream completed", hostname, retired.Id, active.Id, activated.Id)
	})
	t.Run("failed candidate keeps the active version serving", func(t *testing.T) {
		retentionProject, err := store.CreateProject(ctx, user.ID, "Worker failed deployment retention")
		if err != nil {
			t.Fatal(err)
		}
		const hostname = "retention.localhost"
		const activeModule = `export default { async fetch(request) { const url = new URL(request.url); return new Response("A " + request.method + " " + url.pathname + " " + await request.text()); } };`
		activeRequest := workerpublish.Request{Module: activeModule, CompatibilityDate: valid.CompatibilityDate, Hostname: hostname}
		active := decode(request(owner, http.MethodPost, deployPath(retentionProject.ID, "retention"), "retention-a", activeRequest, http.StatusCreated))
		if active.State != "active" || active.OperationOutcome != "succeeded" || active.ContainerId == "" {
			t.Fatalf("active version A: %+v", active)
		}
		readActive := func(method, path, body string) {
			t.Helper()
			req, err := http.NewRequestWithContext(ctx, method, public.URL+path, strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Host = hostname
			response, err := owner.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			data, err := io.ReadAll(response.Body)
			want := "A " + method + " " + path + " " + body
			if err != nil || response.StatusCode != http.StatusOK || string(data) != want {
				t.Fatalf("active version did not serve %s %s: status=%d body=%q err=%v", method, path, response.StatusCode, data, err)
			}
		}
		readActive(http.MethodPost, "/before-failure", "still-a")
		snapshot, _, err := store.RouteSnapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}

		preflightFailure := activeRequest
		preflightFailure.Module = "export default {"
		preflightFailure.Stage = true
		preflight := decode(request(owner, http.MethodPost, deployPath(retentionProject.ID, "retention"), "retention-b-preflight", preflightFailure, http.StatusUnprocessableEntity))
		if preflight.State != "failed" || preflight.OperationOutcome != "failed" || preflight.ExecutionState != "stopped" ||
			!strings.Contains(preflight.Failure, "load") || preflight.ContainerId != "" {
			t.Fatalf("preflight failure: %+v", preflight)
		}
		readActive(http.MethodPost, "/after-preflight-failure", "still-a")

		readinessFailure := activeRequest
		readinessFailure.Module = `export default { fetch() { return new Response("unhealthy", {status:503}) } };`
		readinessFailure.Stage = true
		readiness := decode(request(owner, http.MethodPost, deployPath(retentionProject.ID, "retention"), "retention-b-readiness", readinessFailure, http.StatusUnprocessableEntity))
		if readiness.State != "failed" || readiness.OperationOutcome != "failed" || readiness.ExecutionState != "stopped" ||
			!strings.Contains(readiness.Failure, "HTTP 503") || readiness.ContainerId == "" {
			t.Fatalf("readiness failure: %+v", readiness)
		}
		if _, err := docker.ContainerInspect(ctx, readiness.ContainerId, client.ContainerInspectOptions{}); !cerrdefs.IsNotFound(err) {
			t.Fatalf("failed candidate container was not removed: %v", err)
		}
		readActive(http.MethodPost, "/after-readiness-failure", "still-a")
		readActive(http.MethodGet, "/after-readiness-failure", "")

		afterSnapshot, _, err := store.RouteSnapshot(ctx)
		if err != nil || afterSnapshot != snapshot {
			t.Fatalf("failed deployments rewrote Gateway snapshot: %d to %d, %v", snapshot, afterSnapshot, err)
		}
		for _, failed := range []apigen.WorkerDeployment{preflight, readiness} {
			stored := decode(request(owner, http.MethodGet, metadataPath(retentionProject.ID, failed.Id), "", nil, http.StatusOK))
			if stored.State != "failed" || stored.OperationOutcome != "failed" || stored.ExecutionState != "stopped" ||
				stored.Failure == "" || stored.Failure != failed.Failure {
				t.Fatalf("management API lost the failed deployment reason: %+v", stored)
			}
		}
		measured, err := reservations.Usage(ctx, configuration.HostID, uuid.MustParse(retentionProject.ID))
		if err != nil || measured.ProjectUsed.Instances != 1 || measured.ProjectUsed.CPUMillis != 1000 {
			t.Fatalf("failed candidates leaked capacity: %+v %v", measured, err)
		}
		inspect, err := docker.ContainerInspect(ctx, active.ContainerId, client.ContainerInspectOptions{})
		if err != nil || !inspect.Container.State.Running {
			t.Fatalf("active version container stopped: %+v %v", inspect, err)
		}
		var resources apigen.ProjectResources
		resourcesBody := request(owner, http.MethodGet, "/api/v1/projects/"+retentionProject.ID+"/resources", "", nil, http.StatusOK)
		if err := json.Unmarshal(resourcesBody, &resources); err != nil {
			t.Fatal(err)
		}
		if len(resources.Workers) != 1 || resources.Workers[0].ActiveDeploymentId == nil ||
			*resources.Workers[0].ActiveDeploymentId != active.Id || resources.Workers[0].DesiredState != "active" ||
			resources.Workers[0].ExecutionState != "running" || resources.Workers[0].ActualState != "running" {
			t.Fatalf("failed candidates changed the active Worker: %+v", resources.Workers)
		}
		t.Logf("failed versions %s (preflight) and %s (readiness) stayed failed while version %s kept serving %s", preflight.Id, readiness.Id, active.Id, hostname)
	})
	t.Run("stream a Worker response and cancel through the Gateway", func(t *testing.T) {
		module, err := os.ReadFile(filepath.Join("testdata", "streaming.mjs"))
		if err != nil {
			t.Fatal(err)
		}
		input := workerpublish.Request{Module: string(module), CompatibilityDate: valid.CompatibilityDate, Hostname: "streaming.localhost"}
		deployment := decode(request(outsider, http.MethodPost, deployPath(otherProject.ID, "streaming"), "streaming", input, http.StatusCreated))
		get := func(requestCtx context.Context, path string) *http.Response {
			t.Helper()
			req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, public.URL+path, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Host = input.Hostname
			response, err := outsider.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			if response.StatusCode != http.StatusOK {
				response.Body.Close()
				t.Fatalf("%s returned HTTP %d", path, response.StatusCode)
			}
			return response
		}
		streamCtx, cancelStream := context.WithTimeout(ctx, 3*time.Second)
		defer cancelStream()
		start := time.Now()
		partial := get(streamCtx, "/stream/abort")
		partialReader := bufio.NewReader(partial.Body)
		first, err := partialReader.ReadString('\n')
		if err != nil || first != "first\n" {
			partial.Body.Close()
			t.Fatalf("first chunk did not arrive before the delayed tail: %q %v", first, err)
		}
		elapsed := time.Since(start)
		cancelStream()
		if _, err := partialReader.ReadByte(); !errors.Is(err, context.Canceled) {
			partial.Body.Close()
			t.Fatalf("client cancellation yielded %v", err)
		}
		if err := partial.Body.Close(); err != nil {
			t.Fatal(err)
		}
		// The complete request starts after cancellation and has the same
		// delayed tail, so its completion spans the canceled tail's deadline.
		fullCtx, cancelFull := context.WithTimeout(ctx, 15*time.Second)
		defer cancelFull()
		full := get(fullCtx, "/stream/full")
		fullBody, readErr := io.ReadAll(full.Body)
		closeErr := full.Body.Close()
		if readErr != nil || closeErr != nil || string(fullBody) != "first\nlast\n" {
			t.Fatalf("complete streamed body = %q, read=%v, close=%v", fullBody, readErr, closeErr)
		}
		logs, err := docker.ContainerLogs(ctx, deployment.ContainerId, client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true})
		if err != nil {
			t.Fatal(err)
		}
		var output bytes.Buffer
		_, readErr = stdcopy.StdCopy(&output, &output, logs)
		if err := errors.Join(readErr, logs.Close()); err != nil {
			t.Fatal(err)
		}
		text := output.String()
		if !strings.Contains(text, "cloudlet-stream:full:completed") || !strings.Contains(text, "cloudlet-stream:abort:first") ||
			!strings.Contains(text, "cloudlet-stream:abort:completed") {
			t.Fatalf("unexpected workerd streaming logs:\n%s", text)
		}
		ready := get(ctx, "/")
		readyBody, readErr := io.ReadAll(ready.Body)
		closeErr = ready.Body.Close()
		if readErr != nil || closeErr != nil || string(readyBody) != "ready" {
			t.Fatalf("Worker failed subsequent request: %q (%v %v)", readyBody, readErr, closeErr)
		}
		t.Logf("Gateway delivered first chunk in %v before the 5s tail. workerd logs:\n%s", elapsed, text)
	})
	if err := store.DB.Exec("UPDATE capacity_project_quotas SET cpu_millis = 8000, memory_bytes = 2147483648, instances = 8 WHERE project_id = ?", otherProject.ID).Error; err != nil {
		t.Fatal(err)
	}
	t.Run("snapshot Worker text bindings", func(t *testing.T) {
		const original = "你好, \"Worker\"\value\n下一行\u2028"
		input := workerpublish.Request{
			Module: `export default { fetch(request, environment) {
				return Response.json({message: environment.MESSAGE, empty: environment.EMPTY});
			} };`,
			CompatibilityDate: valid.CompatibilityDate,
			Hostname:          "text-a.localhost",
			Environment:       map[string]string{"MESSAGE": original, "EMPTY": ""},
		}
		invalid := input
		invalid.Environment = map[string]string{"invalid/name": "x"}
		path := deployPath(otherProject.ID, "environment-a")
		request(outsider, http.MethodPost, path, "invalid-name", invalid, http.StatusBadRequest)
		first := decode(request(outsider, http.MethodPost, path, "text-a", input, http.StatusCreated))
		read := func(host, message string) {
			t.Helper()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, public.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Host = host
			response, err := outsider.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			var result map[string]string
			err = json.NewDecoder(response.Body).Decode(&result)
			if err != nil || response.StatusCode != http.StatusOK || len(result) != 2 || result["message"] != message || result["empty"] != "" {
				t.Fatalf("text bindings at %s: HTTP %d %+v %v", host, response.StatusCode, result, err)
			}
		}
		read(first.Hostname, original)
		input.Environment["MESSAGE"] = "updated"
		request(outsider, http.MethodPost, path, "text-a", input, http.StatusConflict)
		input.Hostname = "text-b.localhost"
		second := decode(request(outsider, http.MethodPost, deployPath(otherProject.ID, "environment-b"), "text-b", input, http.StatusCreated))
		if first.ArtifactDigest != second.ArtifactDigest || first.ConfigDigest == second.ConfigDigest {
			t.Fatalf("unchanged module and independent configuration expected: %+v / %+v", first, second)
		}
		read(second.Hostname, "updated")
		read(first.Hostname, original)

		// Also publish and activate a second version on the same Worker with updated bindings,
		// then verify the new version serves the updated value while version A retains its snapshot.
		sameWorkerReq := input
		sameWorkerReq.Hostname = first.Hostname
		sameWorkerReq.Stage = true
		sameWorkerReq.Environment = map[string]string{"MESSAGE": "updated-same", "EMPTY": ""}
		secondSame := decode(request(outsider, http.MethodPost, path, "text-a-v2", sameWorkerReq, http.StatusCreated))
		if secondSame.ArtifactDigest != first.ArtifactDigest || secondSame.ConfigDigest == first.ConfigDigest {
			t.Fatalf("same-Worker update should reuse artifact and create a new config snapshot: %+v / %+v", first, secondSame)
		}
		request(outsider, http.MethodPost, metadataPath(otherProject.ID, secondSame.Id)+"/activate", "activate-text-a-v2", nil, http.StatusOK)
		read(first.Hostname, "updated-same")

		firstStored := decode(request(outsider, http.MethodGet, metadataPath(otherProject.ID, first.Id), "", nil, http.StatusOK))
		if firstStored.ConfigDigest != first.ConfigDigest {
			t.Fatalf("initial version configuration changed: %+v", firstStored)
		}
		for _, version := range []struct {
			digest string
			value  string
		}{{first.ConfigDigest, original}, {second.ConfigDigest, "updated"}, {secondSame.ConfigDigest, "updated-same"}} {
			digest := fmt.Sprintf("%x", sha256.Sum256([]byte(version.value)))
			configBytes, err := os.ReadFile(filepath.Join(configuration.Directory, version.digest))
			if err != nil || !bytes.Contains(configBytes, []byte("environment/MESSAGE-"+digest+".txt")) {
				t.Fatalf("deployment manifest did not retain its binding: %s %v", configBytes, err)
			}
			storedValue, err := os.ReadFile(filepath.Join(configuration.Directory, digest))
			if err != nil || string(storedValue) != version.value {
				t.Fatalf("stored value for %s: %q %v", digest, storedValue, err)
			}
		}
		t.Logf("Workers %s and %s retained their own text snapshots", first.Id, second.Id)
	})
	t.Run("pin project secret versions to Worker deployments", func(t *testing.T) {
		secretProject, err := store.CreateProject(ctx, user.ID, "Worker secrets")
		if err != nil {
			t.Fatal(err)
		}
		if err := store.DB.Exec("INSERT INTO capacity_project_quotas (project_id, cpu_millis, memory_bytes, instances) VALUES (?, 3000, 805306368, 3) ON CONFLICT (project_id) DO UPDATE SET cpu_millis = 3000, memory_bytes = 805306368, instances = 3", secretProject.ID).Error; err != nil {
			t.Fatal(err)
		}
		if err := store.UpsertProjectMember(ctx, secretProject.ID, viewerUser.ID, "viewer"); err != nil {
			t.Fatal(err)
		}
		if err := store.UpsertProjectMember(ctx, secretProject.ID, developerUser.ID, "developer"); err != nil {
			t.Fatal(err)
		}
		firstVersion, err := store.CreateProjectSecretVersion(ctx, secretProject.ID, "TOKEN", "version-one", secretKey)
		if err != nil {
			t.Fatal(err)
		}
		secondVersion, err := store.CreateProjectSecretVersion(ctx, secretProject.ID, "TOKEN", "version-two", secretKey)
		if err != nil {
			t.Fatal(err)
		}
		foreignVersion, err := store.CreateProjectSecretVersion(ctx, otherProject.ID, "TOKEN", "foreign-value", secretKey)
		if err != nil {
			t.Fatal(err)
		}
		oversizedVersion, err := store.CreateProjectSecretVersion(ctx, secretProject.ID, "OVERSIZED", strings.Repeat("x", 4097), secretKey)
		if err != nil {
			t.Fatal(err)
		}
		bind := func(id string) []workerpublish.SecretBinding {
			return []workerpublish.SecretBinding{{Name: "TOKEN", SecretVersionID: id}}
		}
		const secretModule = `export default { fetch(request, environment) { return new Response(environment.TOKEN); } };`
		base := workerpublish.Request{Module: secretModule, CompatibilityDate: valid.CompatibilityDate, Hostname: "secret-a.localhost", Secrets: bind(firstVersion.ID)}
		readSecret := func(host, want string) {
			t.Helper()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, public.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Host = host
			response, err := owner.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			body, err := io.ReadAll(response.Body)
			if err != nil || response.StatusCode != http.StatusOK || string(body) != want {
				t.Fatalf("secret binding at %s: HTTP %d body=%q err=%v, want %q", host, response.StatusCode, body, err, want)
			}
		}
		firstBody := request(owner, http.MethodPost, deployPath(secretProject.ID, "secret-a"), "secret-a-v1", base, http.StatusCreated)
		if bytes.Contains(firstBody, []byte("version-one")) {
			t.Fatalf("deployment response exposed the secret value: %s", firstBody)
		}
		firstDeployment := decode(firstBody)
		if len(firstDeployment.Secrets) != 1 || firstDeployment.Secrets[0].Name != "TOKEN" || firstDeployment.Secrets[0].SecretVersionId.String() != firstVersion.ID {
			t.Fatalf("first deployment secret metadata: %+v", firstDeployment.Secrets)
		}
		readSecret("secret-a.localhost", "version-one")
		replayed := decode(request(owner, http.MethodPost, deployPath(secretProject.ID, "secret-a"), "secret-a-v1", base, http.StatusOK))
		if replayed.Id != firstDeployment.Id || len(replayed.Secrets) != 1 || replayed.Secrets[0].SecretVersionId.String() != firstVersion.ID {
			t.Fatalf("idempotent replay changed secret binding: %+v", replayed)
		}
		secondRequest := base
		secondRequest.Hostname = "secret-b.localhost"
		secondRequest.Secrets = bind(secondVersion.ID)
		secondBody := request(owner, http.MethodPost, deployPath(secretProject.ID, "secret-b"), "secret-b-v2", secondRequest, http.StatusCreated)
		if bytes.Contains(secondBody, []byte("version-two")) {
			t.Fatalf("second deployment response exposed the secret value: %s", secondBody)
		}
		secondDeployment := decode(secondBody)
		if len(secondDeployment.Secrets) != 1 || secondDeployment.Secrets[0].SecretVersionId.String() != secondVersion.ID {
			t.Fatalf("second deployment secret metadata: %+v", secondDeployment.Secrets)
		}
		readSecret("secret-b.localhost", "version-two")

		candidateRequest := base
		candidateRequest.Stage = true
		candidateRequest.Secrets = bind(secondVersion.ID)
		candidate := decode(request(owner, http.MethodPost, deployPath(secretProject.ID, "secret-a"), "secret-a-v2", candidateRequest, http.StatusCreated))
		if candidate.State != "ready" || len(candidate.Secrets) != 1 || candidate.Secrets[0].SecretVersionId.String() != secondVersion.ID {
			t.Fatalf("candidate deployment: state=%s secrets=%+v", candidate.State, candidate.Secrets)
		}
		readSecret("secret-a.localhost", "version-one")
		request(owner, http.MethodPost, metadataPath(secretProject.ID, candidate.Id)+"/activate", "activate-secret-a-v2", nil, http.StatusOK)
		readSecret("secret-a.localhost", "version-two")
		retired := decode(request(owner, http.MethodGet, metadataPath(secretProject.ID, firstDeployment.Id), "", nil, http.StatusOK))
		if retired.State != "retired" || len(retired.Secrets) != 1 || retired.Secrets[0].SecretVersionId.String() != firstVersion.ID {
			t.Fatalf("retired deployment lost its pinned version: state=%s secrets=%+v", retired.State, retired.Secrets)
		}
		for digest, value := range map[string]string{firstDeployment.ConfigDigest: "version-one", candidate.ConfigDigest: "version-two"} {
			valueDigest := fmt.Sprintf("%x", sha256.Sum256([]byte(value)))
			configBytes, err := os.ReadFile(filepath.Join(configuration.Directory, digest))
			if err != nil || !bytes.Contains(configBytes, []byte("environment/TOKEN-"+valueDigest+".txt")) {
				t.Fatalf("deployment config did not retain secret %q: %s %v", value, configBytes, err)
			}
		}

		developerRequest := base
		developerRequest.Hostname = "secret-developer.localhost"
		developerDeployment := decode(request(developer, http.MethodPost, deployPath(secretProject.ID, "secret-developer"), "secret-developer", developerRequest, http.StatusCreated))
		if len(developerDeployment.Secrets) != 1 || developerDeployment.Secrets[0].SecretVersionId.String() != firstVersion.ID {
			t.Fatalf("developer secret deployment: %+v", developerDeployment.Secrets)
		}
		readSecret("secret-developer.localhost", "version-one")
		request(viewer, http.MethodPost, deployPath(secretProject.ID, "secret-viewer"), "secret-viewer", developerRequest, http.StatusForbidden)

		foreignRequest := base
		foreignRequest.Hostname = "secret-foreign.localhost"
		foreignRequest.Secrets = bind(foreignVersion.ID)
		foreignBody := request(owner, http.MethodPost, deployPath(secretProject.ID, "secret-foreign"), "secret-foreign", foreignRequest, http.StatusNotFound)
		if bytes.Contains(foreignBody, []byte("foreign-value")) {
			t.Fatalf("cross-project rejection exposed the secret value: %s", foreignBody)
		}
		unknownRequest := base
		unknownRequest.Hostname = "secret-unknown.localhost"
		unknownRequest.Secrets = bind(uuid.NewString())
		request(owner, http.MethodPost, deployPath(secretProject.ID, "secret-unknown"), "secret-unknown", unknownRequest, http.StatusNotFound)
		duplicateRequest := base
		duplicateRequest.Hostname = "secret-duplicate.localhost"
		duplicateRequest.Secrets = []workerpublish.SecretBinding{{Name: "TOKEN", SecretVersionID: firstVersion.ID}, {Name: "TOKEN", SecretVersionID: secondVersion.ID}}
		request(owner, http.MethodPost, deployPath(secretProject.ID, "secret-duplicate"), "secret-duplicate", duplicateRequest, http.StatusBadRequest)
		conflictRequest := base
		conflictRequest.Hostname = "secret-conflict.localhost"
		conflictRequest.Environment = map[string]string{"TOKEN": "text"}
		request(owner, http.MethodPost, deployPath(secretProject.ID, "secret-conflict"), "secret-conflict", conflictRequest, http.StatusBadRequest)
		oversizedRequest := base
		oversizedRequest.Hostname = "secret-oversized.localhost"
		oversizedRequest.Secrets = bind(oversizedVersion.ID)
		request(owner, http.MethodPost, deployPath(secretProject.ID, "secret-oversized"), "secret-oversized", oversizedRequest, http.StatusBadRequest)
		t.Logf("Workers %s and %s pinned project secret versions %s and %s", firstDeployment.Id, secondDeployment.Id, firstVersion.ID, secondVersion.ID)
	})
	t.Run("publish and track a Worker through MCP", func(t *testing.T) {
		session := func(browser *http.Client) *mcp.ClientSession {
			t.Helper()
			mcpClient := mcp.NewClient(&mcp.Implementation{Name: "cloudlet-worker-mcp-test", Version: "1.0.0"}, nil)
			session, err := mcpClient.Connect(ctx, &mcp.StreamableClientTransport{
				Endpoint: api.URL + "/mcp", HTTPClient: browser, DisableStandaloneSSE: true,
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := session.Close(); err != nil {
					t.Error(err)
				}
			})
			return session
		}
		call := func(connection *mcp.ClientSession, name string, args map[string]any, wantError bool) *mcp.CallToolResult {
			t.Helper()
			result, err := connection.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
			if err != nil {
				t.Fatal(err)
			}
			if result.IsError != wantError {
				t.Fatalf("MCP %s returned unexpected result %+v", name, result)
			}
			return result
		}
		decode := func(result *mcp.CallToolResult, value any) {
			t.Helper()
			body, err := json.Marshal(result.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(body, value); err != nil {
				t.Fatalf("decode MCP result %s: %v", body, err)
			}
		}
		ownerMCP := session(outsider)
		viewerMCP := session(viewer)
		anonymousMCP := session(&http.Client{Timeout: 5 * time.Second})
		var resource struct {
			ID string `json:"id"`
		}
		decode(call(ownerMCP, "get_project", map[string]any{"project_id": otherProject.ID}, false), &resource)
		if resource.ID != otherProject.ID {
			t.Fatalf("MCP returned project %q", resource.ID)
		}
		const hostname = "mcp-worker.localhost"
		args := map[string]any{
			"project_id": project.ID, "name": "mcp-worker", "idempotency_key": "mcp-worker", "module": module,
			"compatibility_date": valid.CompatibilityDate, "hostname": hostname,
		}
		call(ownerMCP, "publish_worker", args, true)
		call(viewerMCP, "publish_worker", args, true)
		call(anonymousMCP, "publish_worker", args, true)
		args["project_id"] = otherProject.ID
		args["compatibility_date"] = "2026-02-30"
		call(ownerMCP, "publish_worker", args, true)
		args["compatibility_date"] = valid.CompatibilityDate
		type result struct {
			WorkerID     uuid.UUID `json:"worker_id"`
			DeploymentID uuid.UUID `json:"deployment_id"`
			OperationID  uuid.UUID `json:"operation_id"`
			Hostname     string    `json:"hostname"`
			State        string    `json:"state"`
			Outcome      string    `json:"operation_outcome"`
		}
		args["module"] = "export default {"
		var failed result
		decode(call(ownerMCP, "publish_worker", args, true), &failed)
		if failed.DeploymentID == uuid.Nil || failed.OperationID == uuid.Nil || failed.Outcome != "failed" {
			t.Fatalf("failed MCP publication did not include its operation: %+v", failed)
		}
		args["module"] = module
		args["idempotency_key"] = "mcp-valid"
		var published, replay result
		decode(call(ownerMCP, "publish_worker", args, false), &published)
		decode(call(ownerMCP, "publish_worker", args, false), &replay)
		if replay != published || published.WorkerID == uuid.Nil || published.DeploymentID == uuid.Nil ||
			published.OperationID == uuid.Nil || published.Hostname != hostname || published.State != "active" || published.Outcome != "succeeded" {
			t.Fatalf("unexpected MCP publication or repeated result: %+v / %+v", published, replay)
		}
		deployment := decodeWorkerMetadata(t, request(outsider, http.MethodGet, metadataPath(otherProject.ID, published.DeploymentID), "", nil, http.StatusOK))
		if deployment.WorkerId != published.WorkerID || deployment.OperationId != published.OperationID || deployment.OperationOutcome != published.Outcome {
			t.Fatalf("MCP result differs from management API: %+v / %+v", published, deployment)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, public.URL+"/mcp", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = hostname
		response, err := outsider.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != http.StatusOK || string(body) != "GET /mcp " {
			t.Fatalf("MCP-published Worker returned HTTP %d %q: %v", response.StatusCode, body, err)
		}
		for _, recorded := range []result{published, failed} {
			input := map[string]any{"project_id": otherProject.ID, "operation_id": recorded.OperationID.String()}
			var operation apigen.Operation
			decode(call(ownerMCP, "get_operation", input, false), &operation)
			if operation.Id != recorded.OperationID || operation.Outcome != recorded.Outcome {
				t.Fatalf("MCP returned a different operation: %+v", operation)
			}
			call(viewerMCP, "get_operation", input, true)
		}
		input := map[string]any{"project_id": otherProject.ID, "deployment_id": published.DeploymentID.String()}
		call(anonymousMCP, "stop_worker_deployment", input, true)
		call(viewerMCP, "stop_worker_deployment", input, true)
		var stop, stopReplay apigen.Operation
		decode(call(ownerMCP, "stop_worker_deployment", input, false), &stop)
		decode(call(ownerMCP, "stop_worker_deployment", input, false), &stopReplay)
		if stop.Action != "worker.stop" || stop.Outcome != "succeeded" || stop.Id != stopReplay.Id {
			t.Fatalf("unexpected stop via MCP: %+v %+v", stop, stopReplay)
		}
		t.Logf("MCP published Worker %s at %s and stopped it with operation %s", published.WorkerID, hostname, stop.Id)
	})
	if err := os.Chmod(configuration.Directory, 0o500); err != nil {
		t.Fatal(err)
	}
	storageFailure := valid
	storageFailure.Module += "\n// unique storage failure"
	storageFailure.Hostname = "storage.localhost"
	request(owner, http.MethodPost, deployPath(project.ID, "storage"), "storage", storageFailure, http.StatusInternalServerError)
	if err := os.Chmod(configuration.Directory, 0o700); err != nil {
		t.Fatal(err)
	}
	api.Close()
	closeSessions()
	public.Close()
	if err := publication.Close(); err != nil {
		t.Fatal(err)
	}
	front = newFront()
	publication, err = workerpublish.NewService(ctx, store, docker, newPublisher(front), configuration, "publication", secretKey)
	if err != nil {
		t.Fatal(err)
	}
	api, closeSessions = startManagement(publication)
	public = httptest.NewServer(front)
	getPublic()
	metadata = decode(request(owner, http.MethodGet, metadataPath(project.ID, initial.Id), "", nil, http.StatusOK))
	if metadata.ContainerId != initial.ContainerId || metadata.OperationOutcome != "succeeded" {
		t.Fatalf("restart lost deployment: %+v", metadata)
	}
	reconnected, err := sharedclient.New(api.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := reconnected.Login(ctx, "worker-viewer@cloudlet.local", password); err != nil {
		t.Fatal(err)
	}
	view, err := reconnected.GetProjectResources(ctx, project.ID)
	if err != nil || view.ProjectId.String() != project.ID || view.ObservedAt.IsZero() {
		t.Fatalf("project state after restart: %v %v", view.ProjectId, err)
	}
	var restored bool
	for _, item := range view.Workers {
		if item.Id != initial.WorkerId {
			continue
		}
		restored = true
		if item.ActiveDeploymentId == nil || *item.ActiveDeploymentId != initial.Id || item.DesiredState != "active" ||
			item.DesiredReplicas != 1 || item.RunningReplicas != 1 || item.ActualState != "running" || len(item.Replicas) != 1 ||
			item.Replicas[0].ExecutionId != initial.ExecutionId || item.Replicas[0].ActualState != "running" {
			t.Fatalf("different Worker resource after restart: %+v", item)
		}
	}
	if !restored {
		t.Fatal("original Worker missing from restored project")
	}
	if _, err := reconnected.GetProjectResources(ctx, otherProject.ID); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("resource query outside the project: %v", err)
	}
	t.Run("record a real Worker execution exit", func(t *testing.T) {
		path := metadataPath(project.ID, thirdDeployment.Id)
		healthy := decode(request(viewer, http.MethodGet, path, "", nil, http.StatusOK))
		if healthy.ExecutionState != "running" || healthy.LastExit != nil {
			t.Fatalf("newly active Worker has exit metadata: %+v", healthy)
		}
		if _, err := docker.ContainerStop(ctx, thirdDeployment.ContainerId, client.ContainerStopOptions{}); err != nil {
			t.Fatal(err)
		}
		stopped, err := docker.ContainerInspect(ctx, thirdDeployment.ContainerId, client.ContainerInspectOptions{})
		if err != nil {
			t.Fatal(err)
		}
		state := stopped.Container.State
		expectedTime, err := time.Parse(time.RFC3339Nano, state.FinishedAt)
		if err != nil {
			t.Fatal(err)
		}
		exitReason := "normal_exit"
		if state.ExitCode != 0 {
			exitReason = "nonzero_exit"
		}
		exited := decode(request(viewer, http.MethodGet, path, "", nil, http.StatusOK))
		record := exited.LastExit
		if exited.State != "active" || exited.ExecutionState != "stopped" || exited.OperationOutcome != "succeeded" ||
			record == nil || record.Reason != exitReason || record.ExitCode == nil || *record.ExitCode != state.ExitCode ||
			record.FinishedAt == nil || !record.FinishedAt.Equal(expectedTime.Truncate(time.Microsecond)) || record.ObservedAt.IsZero() {
			t.Fatalf("Worker exit data differs from Docker: %+v, Docker %+v", record, state)
		}
		_, stored, err := store.WorkerDeployment(ctx, uuid.MustParse(project.ID), thirdDeployment.Id)
		if err != nil || stored.LastExit.Code == nil || *stored.LastExit.Code != state.ExitCode ||
			stored.LastExit.ObservedAt == nil || !stored.LastExit.ObservedAt.Equal(record.ObservedAt) || stored.State != "stopped" {
			t.Fatalf("persistent Worker exit: %+v %v", stored, err)
		}
		repeated := decode(request(viewer, http.MethodGet, path, "", nil, http.StatusOK))
		if repeated.LastExit == nil || !repeated.LastExit.ObservedAt.Equal(record.ObservedAt) {
			t.Fatalf("repeated observation rewrote the exit time: %+v", repeated.LastExit)
		}
		if _, err := docker.ContainerStart(ctx, thirdDeployment.ContainerId, client.ContainerStartOptions{}); err != nil {
			t.Fatal(err)
		}
		running := decode(request(viewer, http.MethodGet, path, "", nil, http.StatusOK))
		if running.ExecutionState != "running" || running.LastExit == nil || running.LastExit.Reason != exitReason {
			t.Fatalf("restarted execution lost its previous exit: %+v", running)
		}
		if _, err := docker.ContainerRemove(ctx, retried.ContainerId, client.ContainerRemoveOptions{Force: true}); err != nil {
			t.Fatal(err)
		}
		missing := decode(request(owner, http.MethodGet, metadataPath(project.ID, retried.Id), "", nil, http.StatusOK))
		if missing.ExecutionState != "stopped" || missing.LastExit == nil || missing.LastExit.Reason != "container_missing" ||
			missing.LastExit.ExitCode != nil || missing.LastExit.FinishedAt != nil {
			t.Fatalf("missing execution should have no fabricated exit code or finish time: %+v", missing)
		}
		t.Logf("Worker %s execution %s reported Docker exit %d (%s)", thirdDeployment.WorkerId, exited.ExecutionId, state.ExitCode, record.Reason)
	})
	getPublic()
	t.Logf("deployment=%s Worker=%s operation=%s digest=%s", initial.Id, initial.WorkerId, initial.OperationId, initial.ArtifactDigest)
	var operationCount int64
	if err := store.DB.Table("operations").Count(&operationCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.DB.Exec("SELECT pg_terminate_backend(pid) FROM pg_locks WHERE locktype = 'advisory' AND granted AND database = (SELECT oid FROM pg_database WHERE datname = current_database())").Error; err != nil {
		t.Fatal(err)
	}
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
lost:
	for {
		select {
		case <-deadline.C:
			t.Fatal("lost controller remained ready")
		case <-ticker.C:
			if err := publication.Ready(ctx); err != nil {
				break lost
			}
		}
	}
	request(owner, http.MethodGet, "/readyz", "", nil, http.StatusServiceUnavailable)
	request(owner, http.MethodPost, deployPath(project.ID, "lost-controller"), "lost-controller", valid, http.StatusInternalServerError)
	var countAfter int64
	if err := store.DB.Table("operations").Count(&countAfter).Error; err != nil {
		t.Fatal(err)
	}
	if countAfter != operationCount {
		t.Fatal("lost controller accepted a new operation")
	}
	getPublic()
	if err := publication.Close(); err == nil {
		t.Fatal("lost controller connection cleanup did not report its failure")
	}
	publication = nil
}

func decodeWorkerMetadata(t *testing.T, data []byte) apigen.WorkerDeployment {
	t.Helper()
	var deployment apigen.WorkerDeployment
	if err := json.Unmarshal(data, &deployment); err != nil {
		t.Fatal(err)
	}
	return deployment
}
