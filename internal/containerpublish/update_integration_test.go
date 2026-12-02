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
	"strings"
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
	"github.com/wendaining/cloudlet/internal/routes"
)

// greetingCommand serves the GREETING environment variable as the HTTP body so
// a configuration update is observable through the public route.
func greetingCommand() []string {
	return []string{"/bin/sh", "-ec", `mkdir -p /tmp/html
printf "%s" "$GREETING" > /tmp/html/index.html
cat > /tmp/nginx.conf <<"EOF"
worker_processes 1;
error_log /tmp/error.log notice;
pid /tmp/nginx.pid;
events { worker_connections 64; }
http {
  access_log /tmp/access.log;
  server {
    listen 8080;
    location / { root /tmp/html; }
  }
}
EOF
exec nginx -c /tmp/nginx.conf -g "daemon off;"`}
}

func TestContainerConfigUpdateHTTP(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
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
	if images.ContainerHTTP == "" {
		t.Fatal("configs/images.json: container_http is required")
	}
	postgresContainer, err := postgres.Run(ctx, images.Postgres,
		postgres.WithDatabase("cloudlet"), postgres.WithUsername("cloudlet"),
		postgres.WithPassword("container-update-integration-password"),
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
		var volumes []string
		if err := store.DB.Model(&database.ContainerExecution{}).Where("volume_name <> ''").Pluck("volume_name", &volumes).Error; err != nil {
			t.Error(err)
			return
		}
		for _, volume := range volumes {
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
			_, err := docker.VolumeRemove(cleanupCtx, volume, client.VolumeRemoveOptions{Force: true})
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
			err := adapter.RemoveNetwork(cleanupCtx, containers.NetworkSpec{Environment: "container-update-test", Project: project})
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
		HostID:       "container-update-" + uuid.NewString(),
		HostBudget:   config.ResourceBudget{CPUMillis: 4000, MemoryBytes: 4 << 30, Instances: 4},
		ProjectQuota: config.ResourceBudget{CPUMillis: 4000, MemoryBytes: 4 << 30, Instances: 4},
	}
	service, err := containerpublish.NewService(ctx, store, docker, publisher, configuration, "container-update-test", make([]byte, 32), slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := service.Close(); err != nil {
			t.Error(err)
		}
	})
	handler, closeSessions := controlplane.NewHandlerWithContainers(store, config.Config{Instance: "container-update-test", PublicOrigin: "http://localhost"}, slog.Default(), service)
	api := httptest.NewServer(handler)
	public := httptest.NewServer(front)
	t.Cleanup(func() {
		api.Close()
		public.Close()
		closeSessions()
	})

	const password = "container-update-account-password"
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
	owner, ownerUser := login("container-update-owner@cloudlet.local")
	viewer, viewerUser := login("container-update-viewer@cloudlet.local")
	outsider, outsiderUser := login("container-update-outsider@cloudlet.local")
	project, err := store.CreateProject(ctx, ownerUser.ID, "Container config update")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertProjectMember(ctx, project.ID, viewerUser.ID, "viewer"); err != nil {
		t.Fatal(err)
	}
	_ = outsiderUser

	request := func(browser *http.Client, method, path, key string, body any, expected int) (http.Header, []byte) {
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
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != expected {
			t.Fatalf("%s %s: status=%d body=%s", method, path, response.StatusCode, data)
		}
		return response.Header, data
	}
	decode := func(data []byte) apigen.Container {
		t.Helper()
		var value apigen.Container
		if err := json.Unmarshal(data, &value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	collectionPath := "/api/v1/projects/" + project.ID + "/containers"
	itemPath := func(id uuid.UUID) string { return collectionPath + "/" + id.String() }
	publicClient := &http.Client{Timeout: 10 * time.Second}
	t.Cleanup(publicClient.CloseIdleConnections)
	publicBody := func(hostname string) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, public.URL+"/", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = hostname
		response, err := publicClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		return response.StatusCode, string(body)
	}
	waitPublic := func(hostname, want string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			status, body := publicBody(hostname)
			if status == http.StatusOK && body == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("public %s: status=%d body=%q, want %q", hostname, status, body, want)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	capacityStore, err := capacity.NewStore(store.DB)
	if err != nil {
		t.Fatal(err)
	}
	projectUsage := func() capacity.Resources {
		t.Helper()
		usage, err := capacityStore.ProjectUsage(ctx, uuid.MustParse(project.ID))
		if err != nil {
			t.Fatal(err)
		}
		return usage.Used
	}
	executionState := func(id uuid.UUID) (string, string) {
		t.Helper()
		var state, environment string
		if err := store.SQL.QueryRowContext(ctx, "SELECT state, env FROM container_executions WHERE id = $1", id).Scan(&state, &environment); err != nil {
			t.Fatal(err)
		}
		return state, environment
	}

	app := containerpublish.Request{
		Name: "config-app", Image: images.ContainerHTTP, Port: 8080, Hostname: "config.localhost",
		CPUMillis: 500, MemoryBytes: 128 << 20, User: "101:101",
		Command: greetingCommand(), Env: []string{"GREETING=A"},
	}
	_, data := request(owner, http.MethodPost, collectionPath, "create-config-app", app, http.StatusCreated)
	created := decode(data)
	if created.Generation != 1 || created.State != "active" || created.ExecutionState != "running" {
		t.Fatalf("created container = %+v", created)
	}
	waitPublic("config.localhost", "A")
	if used := projectUsage(); used.Instances != 1 {
		t.Fatalf("project instances after create = %d, want 1", used.Instances)
	}
	oldExecutionID, oldDockerID, oldTarget := created.ExecutionId, created.DockerContainerId, created.Target

	// 权限、输入和幂等键在进入准备流程前拒绝。
	update := map[string]any{"env": []string{"GREETING=B"}}
	request(viewer, http.MethodPut, itemPath(created.Id), "viewer-update", update, http.StatusForbidden)
	request(outsider, http.MethodPut, itemPath(created.Id), "outsider-update", update, http.StatusNotFound)
	request(&http.Client{Timeout: 10 * time.Second}, http.MethodPut, itemPath(created.Id), "anonymous-update", update, http.StatusUnauthorized)
	request(owner, http.MethodPut, itemPath(created.Id), "", update, http.StatusBadRequest)
	request(owner, http.MethodPut, itemPath(created.Id), "invalid-env", map[string]any{"env": []string{"NO_EQUALS"}}, http.StatusBadRequest)
	request(owner, http.MethodPut, itemPath(created.Id), "no-fields", map[string]any{}, http.StatusBadRequest)
	request(owner, http.MethodPut, itemPath(created.Id), "unknown-field", map[string]any{"image": "nginx:latest"}, http.StatusBadRequest)

	// 更新准备新执行，就绪后切换活动配置与路由，再停止旧执行。
	headers, data := request(owner, http.MethodPut, itemPath(created.Id), "update-to-b", update, http.StatusOK)
	if want := itemPath(created.Id); headers.Get("Location") != want {
		t.Errorf("Location = %q, want %q", headers.Get("Location"), want)
	}
	updated := decode(data)
	if updated.Generation != 2 || updated.ExecutionState != "running" || updated.State != "active" || updated.OperationOutcome != "succeeded" {
		t.Fatalf("updated container = %+v", updated)
	}
	if updated.ExecutionId == oldExecutionID || updated.Env == nil || !strings.Contains(strings.Join(*updated.Env, ","), "GREETING=B") {
		t.Fatalf("updated execution = %+v", updated)
	}
	if updated.Target == "" || updated.Target == oldTarget {
		t.Fatalf("updated target = %q, old = %q", updated.Target, oldTarget)
	}
	waitPublic("config.localhost", "B")
	if state, environment := executionState(oldExecutionID); state != "stopped" || !strings.Contains(environment, "GREETING=A") {
		t.Fatalf("old execution state = %q, environment = %q", state, environment)
	}
	if _, err := docker.ContainerInspect(ctx, oldDockerID, client.ContainerInspectOptions{}); !cerrdefs.IsNotFound(err) {
		t.Fatalf("old Docker container still exists: %v", err)
	}
	if used := projectUsage(); used.Instances != 1 {
		t.Fatalf("project instances after update = %d, want 1", used.Instances)
	}
	var active uuid.UUID
	if err := store.SQL.QueryRowContext(ctx, "SELECT active_execution_id FROM containers WHERE id = $1", created.Id).Scan(&active); err != nil {
		t.Fatal(err)
	}
	if active != updated.ExecutionId {
		t.Fatalf("active execution = %s, want %s", active, updated.ExecutionId)
	}
	_, data = request(viewer, http.MethodGet, itemPath(created.Id), "", nil, http.StatusOK)
	detail := decode(data)
	if detail.ExecutionId != updated.ExecutionId || detail.Generation != 2 || detail.OperationId != updated.OperationId || detail.OperationOutcome != "succeeded" {
		t.Fatalf("detail after update = %+v", detail)
	}

	// 相同幂等键和请求返回同一结果，不创建第三个执行。
	_, data = request(owner, http.MethodPut, itemPath(created.Id), "update-to-b", update, http.StatusOK)
	retried := decode(data)
	if retried.ExecutionId != updated.ExecutionId || retried.Generation != 2 {
		t.Fatalf("idempotent retry = %+v", retried)
	}
	var executionCount int
	if err := store.SQL.QueryRowContext(ctx, "SELECT COUNT(*) FROM container_executions WHERE container_id = $1", created.Id).Scan(&executionCount); err != nil {
		t.Fatal(err)
	}
	if executionCount != 2 {
		t.Fatalf("execution count after retry = %d, want 2", executionCount)
	}
	request(owner, http.MethodPut, itemPath(created.Id), "update-to-b", map[string]any{"env": []string{"GREETING=C"}}, http.StatusConflict)

	// 新执行未通过就绪检查时，旧执行保持活动和可访问，新容量释放。
	_, failureData := request(owner, http.MethodPut, itemPath(created.Id), "update-failing-command", map[string]any{"command": []string{"/bin/sh", "-c", "exit 1"}}, http.StatusUnprocessableEntity)
	failed := decode(failureData)
	if failed.ExecutionState != "failed" || failed.State != "active" || failed.Generation != 3 || failed.OperationOutcome != "failed" {
		t.Fatalf("failed update response = %+v", failed)
	}
	if failed.DockerContainerId != "" {
		if _, err := docker.ContainerInspect(ctx, failed.DockerContainerId, client.ContainerInspectOptions{}); !cerrdefs.IsNotFound(err) {
			t.Fatalf("failed update left a Docker container: %v", err)
		}
	}
	_, data = request(viewer, http.MethodGet, itemPath(created.Id), "", nil, http.StatusOK)
	afterFailure := decode(data)
	if afterFailure.ExecutionId != updated.ExecutionId || afterFailure.Target != updated.Target {
		t.Fatalf("old execution is no longer active after failed update: %+v", afterFailure)
	}
	waitPublic("config.localhost", "B")
	if used := projectUsage(); used.Instances != 1 {
		t.Fatalf("project instances after failed update = %d, want 1", used.Instances)
	}
	if state, _ := executionState(failed.ExecutionId); state != "failed" {
		t.Fatalf("failed candidate execution state = %q", state)
	}

	// 再次成功更新必须清理真正的前驱 gen2，而不是失败候选 gen3。
	_, data = request(owner, http.MethodPut, itemPath(created.Id), "update-to-c", map[string]any{"env": []string{"GREETING=C"}}, http.StatusOK)
	latest := decode(data)
	if latest.Generation != 4 || latest.State != "active" || latest.ExecutionState != "running" || latest.OperationOutcome != "succeeded" {
		t.Fatalf("second successful update = %+v", latest)
	}
	waitPublic("config.localhost", "C")
	if state, _ := executionState(failed.ExecutionId); state != "failed" {
		t.Fatalf("failed candidate execution state after later update = %q, want failed", state)
	}
	if state, environment := executionState(updated.ExecutionId); state != "stopped" || !strings.Contains(environment, "GREETING=B") {
		t.Fatalf("predecessor execution state = %q, environment = %q", state, environment)
	}
	if _, err := docker.ContainerInspect(ctx, updated.DockerContainerId, client.ContainerInspectOptions{}); !cerrdefs.IsNotFound(err) {
		t.Fatalf("predecessor Docker container still exists: %v", err)
	}
	if used := projectUsage(); used.Instances != 1 {
		t.Fatalf("project instances after second update = %d, want 1", used.Instances)
	}

	// 成功更新的幂等重放返回该 Operation 对应的执行，而不是当前活动执行。
	_, data = request(owner, http.MethodPut, itemPath(created.Id), "update-to-b", update, http.StatusOK)
	replayed := decode(data)
	if replayed.OperationId != updated.OperationId {
		t.Fatalf("replayed operation = %s, want %s", replayed.OperationId, updated.OperationId)
	}
	if replayed.ExecutionId != updated.ExecutionId || replayed.Generation != 2 {
		t.Fatalf("replayed execution = %s generation %d, want %s generation 2", replayed.ExecutionId, replayed.Generation, updated.ExecutionId)
	}
	if replayed.ExecutionId == latest.ExecutionId {
		t.Fatal("replayed result returned the current execution instead of the operation execution")
	}
	if replayed.State != "active" || replayed.ExecutionState != "stopped" {
		t.Fatalf("replayed states = container %q execution %q, want active/stopped", replayed.State, replayed.ExecutionState)
	}

	// 可写数据卷容器不能同时运行两个执行。
	volumeApp := app
	volumeApp.Name, volumeApp.Hostname = "volume-app", "volume.localhost"
	volumeApp.DataVolume = &containerpublish.DataVolumeRequest{MountPath: "/data", Directory: "state"}
	_, data = request(owner, http.MethodPost, collectionPath, "create-volume-app", volumeApp, http.StatusCreated)
	volumeContainer := decode(data)
	request(owner, http.MethodPut, itemPath(volumeContainer.Id), "volume-update", update, http.StatusConflict)
	_, data = request(viewer, http.MethodGet, itemPath(volumeContainer.Id), "", nil, http.StatusOK)
	if detail := decode(data); detail.Generation != 1 || detail.ExecutionState != "running" {
		t.Fatalf("writable volume container changed after rejected update: %+v", detail)
	}

	// 只读卷容器可以与源容器并存，因此可以更新配置。
	readerRequest := app
	readerRequest.Name, readerRequest.Hostname = "reader-app", "reader.localhost"
	readerRequest.Env = []string{"GREETING=R1"}
	readerRequest.DataVolume = &containerpublish.DataVolumeRequest{MountPath: "/read", ReadOnly: true, SourceContainer: volumeApp.Name}
	_, data = request(owner, http.MethodPost, collectionPath, "create-reader-app", readerRequest, http.StatusCreated)
	reader := decode(data)
	waitPublic("reader.localhost", "R1")
	_, data = request(owner, http.MethodPut, itemPath(reader.Id), "reader-update", map[string]any{"env": []string{"GREETING=R2"}}, http.StatusOK)
	readerUpdated := decode(data)
	if readerUpdated.Generation != 2 || readerUpdated.ExecutionState != "running" || readerUpdated.DataVolume == nil || !readerUpdated.DataVolume.ReadOnly {
		t.Fatalf("read-only volume update = %+v", readerUpdated)
	}
	waitPublic("reader.localhost", "R2")

	for _, id := range []uuid.UUID{reader.Id, volumeContainer.Id, created.Id} {
		request(owner, http.MethodDelete, itemPath(id), "delete-"+id.String(), nil, http.StatusNoContent)
	}
	if used := projectUsage(); used.Instances != 0 {
		t.Fatalf("project instances after delete = %d, want 0", used.Instances)
	}
}
