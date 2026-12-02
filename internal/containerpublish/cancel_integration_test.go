//go:build integration

package containerpublish_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/google/uuid"
	"github.com/moby/moby/client"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/capacity"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/containerpublish"
	"github.com/wendaining/cloudlet/internal/containers"
	"github.com/wendaining/cloudlet/internal/controlplane"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/gateway"
	"github.com/wendaining/cloudlet/internal/operations"
	"github.com/wendaining/cloudlet/internal/routes"
)

// TestContainerStartCancellationHTTP verifies the cancellation endpoint with a
// real PostgreSQL, Docker Engine and management HTTP API. The slow container
// delays nginx until after the readiness deadline, so the cancellation runs
// while the creation still holds the service lock.
func TestContainerStartCancellationHTTP(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
	defer cancel()

	imagesData, err := os.ReadFile(filepath.Join("..", "..", "configs", "images.json"))
	if err != nil {
		t.Fatal(err)
	}
	var images struct {
		Postgres      string `json:"postgres"`
		ContainerHTTP string `json:"container_http"`
	}
	if err := json.Unmarshal(imagesData, &images); err != nil {
		t.Fatal(err)
	}
	postgresContainer, err := postgres.Run(ctx, images.Postgres,
		postgres.WithDatabase("cloudlet"), postgres.WithUsername("cloudlet"),
		postgres.WithPassword("container-cancel-password"),
		testcontainers.WithCmd("postgres"), postgres.BasicWaitStrategies())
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
		var executions []database.ContainerExecution
		if err := store.DB.Find(&executions).Error; err != nil {
			t.Error(err)
			return
		}
		for _, execution := range executions {
			if execution.DockerContainerID == "" {
				continue
			}
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
			_, err := docker.ContainerRemove(cleanupCtx, execution.DockerContainerID, client.ContainerRemoveOptions{Force: true})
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
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		adapter, err := containers.New(cleanupCtx, docker)
		if err != nil {
			t.Error(err)
			return
		}
		for _, project := range projects {
			err := adapter.RemoveNetwork(cleanupCtx, containers.NetworkSpec{Environment: "container-cancel-test", Project: project})
			if err != nil && !errors.Is(err, containers.ErrNetworkNotFound) {
				t.Errorf("cleanup network for project %s: %v", project, err)
			}
		}
	})

	front, err := gateway.NewHandler(config.Config{
		APIAddress: "127.0.0.1:0", GatewayAddress: "127.0.0.1:0",
		Routes: []config.Route{{Host: "reserved.localhost", Target: "http://127.0.0.1:1"}},
	}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	publisher, err := routes.NewPublisherWithSites(store, front, nil)
	if err != nil {
		t.Fatal(err)
	}
	configuration := config.ContainerRuntime{
		HostID:       "container-cancel-" + uuid.NewString(),
		HostBudget:   config.ResourceBudget{CPUMillis: 4000, MemoryBytes: 4 << 30, Instances: 4},
		ProjectQuota: config.ResourceBudget{CPUMillis: 4000, MemoryBytes: 4 << 30, Instances: 4},
	}
	service, err := containerpublish.NewService(ctx, store, docker, publisher, configuration, "container-cancel-test", make([]byte, 32), slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := service.Close(); err != nil {
			t.Error(err)
		}
	})
	handler, closeSessions := controlplane.NewHandlerWithContainers(store, config.Config{Instance: "container-cancel-test", PublicOrigin: "http://localhost"}, slog.Default(), service)
	api := httptest.NewServer(handler)
	public := httptest.NewServer(front)
	t.Cleanup(func() {
		api.Close()
		public.Close()
		closeSessions()
	})

	const password = "container-cancel-account-password"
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
		browser := &http.Client{Jar: jar, Timeout: 4 * time.Minute}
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
	owner, ownerUser := login("container-cancel-owner@cloudlet.local")
	viewer, viewerUser := login("container-cancel-viewer@cloudlet.local")
	outsider, outsiderUser := login("container-cancel-outsider@cloudlet.local")
	project, err := store.CreateProject(ctx, ownerUser.ID, "Container cancellation")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertProjectMember(ctx, project.ID, viewerUser.ID, "viewer"); err != nil {
		t.Fatal(err)
	}

	do := func(browser *http.Client, method, path, key string, body any) (int, http.Header, []byte, error) {
		var reader io.Reader
		if body != nil {
			data, err := json.Marshal(body)
			if err != nil {
				return 0, nil, nil, err
			}
			reader = bytes.NewReader(data)
		}
		req, err := http.NewRequestWithContext(ctx, method, api.URL+path, reader)
		if err != nil {
			return 0, nil, nil, err
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		response, err := browser.Do(req)
		if err != nil {
			return 0, nil, nil, err
		}
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		return response.StatusCode, response.Header, data, err
	}
	must := func(browser *http.Client, method, path, key string, body any, expected int) []byte {
		t.Helper()
		status, _, data, err := do(browser, method, path, key, body)
		if err != nil {
			t.Fatal(err)
		}
		if status != expected {
			t.Fatalf("%s %s: status=%d body=%s", method, path, status, data)
		}
		return data
	}
	decodeContainer := func(data []byte) apigen.Container {
		t.Helper()
		var value apigen.Container
		if err := json.Unmarshal(data, &value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	decodeCancel := func(data []byte) apigen.CancelContainerStartResult {
		t.Helper()
		var value apigen.CancelContainerStartResult
		if err := json.Unmarshal(data, &value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	operationsPath := func(projectID string) string {
		return "/api/v1/projects/" + projectID + "/operations"
	}
	cancelPath := func(projectID, operationID string) string {
		return operationsPath(projectID) + "/" + operationID + "/cancel"
	}
	containerPath := func(projectID string, id uuid.UUID) string {
		return "/api/v1/projects/" + projectID + "/containers/" + id.String()
	}
	listOperations := func() []apigen.Operation {
		t.Helper()
		var value []apigen.Operation
		if err := json.Unmarshal(must(owner, http.MethodGet, operationsPath(project.ID), "", nil, http.StatusOK), &value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	waitOperation := func(action string, inProgress bool) apigen.Operation {
		t.Helper()
		deadline := time.Now().Add(time.Minute)
		for time.Now().Before(deadline) {
			for _, op := range listOperations() {
				if op.Action == action && (!inProgress || op.Outcome == string(operations.InProgress)) {
					return op
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("operation %s did not appear", action)
		return apigen.Operation{}
	}

	missingOperation := uuid.NewString()
	must(viewer, http.MethodPost, cancelPath(project.ID, missingOperation), "viewer-cancel", nil, http.StatusForbidden)
	must(outsider, http.MethodPost, cancelPath(project.ID, missingOperation), "outsider-cancel", nil, http.StatusNotFound)
	must(&http.Client{Timeout: 10 * time.Second}, http.MethodPost, cancelPath(project.ID, missingOperation), "anonymous-cancel", nil, http.StatusUnauthorized)
	must(owner, http.MethodPost, cancelPath(project.ID, missingOperation), "", nil, http.StatusBadRequest)
	must(owner, http.MethodPost, cancelPath(project.ID, "not-a-uuid"), "invalid-operation", nil, http.StatusNotFound)

	// Another project's operation is not visible from this project.
	foreignProject, err := store.CreateProject(ctx, outsiderUser.ID, "Foreign cancellation")
	if err != nil {
		t.Fatal(err)
	}
	operationStore, err := operations.NewStore(store.DB)
	if err != nil {
		t.Fatal(err)
	}
	foreignOperation, _, err := operationStore.Register(ctx, operations.Registration{
		ProjectID: uuid.MustParse(foreignProject.ID), Action: "container.create:foreign", IdempotencyKey: "foreign-create", RequestFingerprint: "foreign",
	})
	if err != nil {
		t.Fatal(err)
	}
	must(owner, http.MethodPost, cancelPath(project.ID, foreignOperation.ID.String()), "cross-project-cancel", nil, http.StatusNotFound)

	// Cancelling a non-creation operation is a conflict.
	stopOperation, _, err := operationStore.Register(ctx, operations.Registration{
		ProjectID: uuid.MustParse(project.ID), Action: "container.stop:" + uuid.NewString(), IdempotencyKey: "seed-stop", RequestFingerprint: "stop",
	})
	if err != nil {
		t.Fatal(err)
	}
	must(owner, http.MethodPost, cancelPath(project.ID, stopOperation.ID.String()), "stop-cancel", nil, http.StatusConflict)

	slow := containerpublish.Request{
		Name: "slow", Image: images.ContainerHTTP, Port: 8080, Hostname: "slow.localhost",
		CPUMillis: 500, MemoryBytes: 128 << 20, User: "101:101",
		HealthCheckPath: "/", HealthCheckTimeoutMS: 30000,
		Command: []string{"/bin/sh", "-c", "sleep 30; exec nginx -g \"daemon off;\""},
	}
	type creation struct {
		status int
		body   []byte
		err    error
	}
	created := make(chan creation, 1)
	go func() {
		status, _, body, err := do(owner, http.MethodPost, "/api/v1/projects/"+project.ID+"/containers", "slow-create", slow)
		created <- creation{status: status, body: body, err: err}
	}()
	target := waitOperation("container.create:slow", true)

	// Wait until the real Docker container exists and capacity is reserved, so
	// the cancellation exercises the running-start cleanup path.
	deadline := time.Now().Add(time.Minute)
	var dockerContainerID string
	for time.Now().Before(deadline) {
		var value string
		err := store.SQL.QueryRowContext(ctx,
			"SELECT COALESCE(docker_container_id, '') FROM container_executions WHERE operation_id = $1", target.Id).
			Scan(&value)
		if err == nil && value != "" {
			dockerContainerID = value
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if dockerContainerID == "" {
		t.Fatal("slow container was not started before cancellation")
	}
	capacityStore, err := capacity.NewStore(store.DB)
	if err != nil {
		t.Fatal(err)
	}
	usage, err := capacityStore.ProjectUsage(ctx, uuid.MustParse(project.ID))
	if err != nil || usage.Used.Instances != 1 {
		t.Fatalf("reserved capacity = %+v (%v)", usage.Used, err)
	}

	cancelledData := must(owner, http.MethodPost, cancelPath(project.ID, target.Id.String()), "cancel-slow", nil, http.StatusOK)
	cancelled := decodeCancel(cancelledData)
	if cancelled.Operation.Action != "container.cancel:"+target.Id.String() || cancelled.Operation.Outcome != string(operations.Succeeded) {
		t.Fatalf("cancel operation = %+v", cancelled.Operation)
	}
	if cancelled.Target.Id != target.Id || cancelled.Target.Outcome != string(operations.Failed) {
		t.Fatalf("cancel target = %+v", cancelled.Target)
	}
	if cancelled.Container == nil {
		t.Fatal("cancel response omitted the recorded container")
	}
	if cancelled.Container.State != "failed" || cancelled.Container.ExecutionState != "failed" ||
		!bytes.Contains([]byte(cancelled.Container.Failure), []byte("取消")) {
		t.Fatalf("cancelled container = %+v", cancelled.Container)
	}

	result := <-created
	if result.err != nil {
		t.Fatal(result.err)
	}
	if result.status != http.StatusConflict || !bytes.Contains(result.body, []byte("取消")) {
		t.Fatalf("create after cancellation: status=%d body=%s", result.status, result.body)
	}

	detail := decodeContainer(must(owner, http.MethodGet, containerPath(project.ID, cancelled.Container.Id), "", nil, http.StatusOK))
	if detail.State != "failed" || detail.ExecutionState != "failed" || !bytes.Contains([]byte(detail.Failure), []byte("取消")) {
		t.Fatalf("container detail = %+v", detail)
	}
	if _, err := docker.ContainerInspect(ctx, dockerContainerID, client.ContainerInspectOptions{}); !cerrdefs.IsNotFound(err) {
		t.Fatalf("cancelled Docker container still exists: %v", err)
	}
	usage, err = capacityStore.ProjectUsage(ctx, uuid.MustParse(project.ID))
	if err != nil || usage.Used != (capacity.Resources{}) {
		t.Fatalf("capacity after cancellation = %+v (%v)", usage.Used, err)
	}
	var routeCount int64
	if err := store.DB.Raw("SELECT COUNT(*) FROM project_routes WHERE project_id = ? AND resource = ?", project.ID, cancelled.Container.Id).
		Row().Scan(&routeCount); err != nil {
		t.Fatal(err)
	}
	if routeCount != 0 {
		t.Fatalf("cancelled container registered %d routes", routeCount)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, public.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "slow.localhost"
	response, err := public.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("cancelled container public route returned %d", response.StatusCode)
	}
	for _, op := range listOperations() {
		if op.Id == target.Id && op.Outcome != string(operations.Failed) {
			t.Fatalf("target operation = %+v", op)
		}
	}

	// Repeating the same idempotency key returns the same cancellation.
	repeated := decodeCancel(must(owner, http.MethodPost, cancelPath(project.ID, target.Id.String()), "cancel-slow", nil, http.StatusOK))
	if repeated.Operation.Id != cancelled.Operation.Id || repeated.Target.Id != target.Id || repeated.Target.Outcome != string(operations.Failed) {
		t.Fatalf("repeated cancellation = %+v", repeated)
	}

	// Cancelling a creation that already succeeded returns its current state.
	ready := containerpublish.Request{
		Name: "ready", Image: images.ContainerHTTP, Port: 8080, Hostname: "ready.localhost",
		CPUMillis: 500, MemoryBytes: 128 << 20, User: "101:101",
	}
	readyContainer := decodeContainer(must(owner, http.MethodPost, "/api/v1/projects/"+project.ID+"/containers", "ready-create", ready, http.StatusCreated))
	readyCancel := decodeCancel(must(owner, http.MethodPost, cancelPath(project.ID, readyContainer.OperationId.String()), "cancel-ready", nil, http.StatusOK))
	if readyCancel.Target.Outcome != string(operations.Succeeded) || readyCancel.Container == nil ||
		readyCancel.Container.State != "active" || readyCancel.Container.Id != readyContainer.Id {
		t.Fatalf("cancel of a successful creation = %+v", readyCancel)
	}
	must(owner, http.MethodDelete, containerPath(project.ID, readyContainer.Id), "delete-ready", nil, http.StatusNoContent)
}
