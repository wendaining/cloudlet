//go:build integration

package controlplane_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/controlplane"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/operations"
	"github.com/wendaining/cloudlet/pkg/client"
)

func TestProjectResourcesQuery(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	data, err := os.ReadFile(filepath.Join("..", "..", "configs", "images.json"))
	if err != nil {
		t.Fatal(err)
	}
	var images struct {
		Postgres string `json:"postgres"`
	}
	if err := json.Unmarshal(data, &images); err != nil {
		t.Fatal(err)
	}
	container, err := postgres.Run(ctx, images.Postgres,
		postgres.WithDatabase("cloudlet"), postgres.WithUsername("cloudlet"),
		postgres.WithPassword("resources-api-integration-password"),
		testcontainers.WithCmd("postgres"), postgres.BasicWaitStrategies())
	if container != nil {
		t.Cleanup(func() {
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), time.Minute)
			defer cleanupCancel()
			if err := container.Terminate(cleanupCtx); err != nil {
				t.Error(err)
			}
		})
	}
	if err != nil {
		t.Fatal(err)
	}
	connection, err := container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	store, err := database.Open(ctx, connection)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.SQL.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	const ownerAEmail = "resources-owner-a@cloudlet.local"
	const viewerAEmail = "resources-viewer-a@cloudlet.local"
	const ownerBEmail = "resources-owner-b@cloudlet.local"
	const password = "resources-api-integration-password"
	for _, email := range []string{ownerAEmail, viewerAEmail, ownerBEmail} {
		if err := store.SeedUser(ctx, email, password); err != nil {
			t.Fatal(err)
		}
	}
	ownerA, err := store.Authenticate(ctx, ownerAEmail, password)
	if err != nil {
		t.Fatal(err)
	}
	viewerA, err := store.Authenticate(ctx, viewerAEmail, password)
	if err != nil {
		t.Fatal(err)
	}
	ownerB, err := store.Authenticate(ctx, ownerBEmail, password)
	if err != nil {
		t.Fatal(err)
	}

	projectA := createProject(t, ctx, store, ownerA.ID, "资源状态项目 A")
	projectB := createProject(t, ctx, store, ownerB.ID, "资源状态项目 B")
	if err := store.UpsertProjectMember(ctx, projectA.String(), viewerA.ID, "viewer"); err != nil {
		t.Fatal(err)
	}

	opStore, err := operations.NewStore(store.DB)
	if err != nil {
		t.Fatal(err)
	}
	registerDoneOp := func(projectID uuid.UUID, action, key string, outcome operations.Outcome) operations.Operation {
		t.Helper()
		op, _, err := opStore.Register(ctx, operations.Registration{
			ProjectID: projectID, Action: action, IdempotencyKey: key, RequestFingerprint: key,
		})
		if err != nil {
			t.Fatal(err)
		}
		op, err = opStore.Advance(ctx, projectID, op.ID, op.Phase, operations.Progress{
			Phase: operations.Finalizing, Outcome: operations.InProgress,
		})
		if err != nil {
			t.Fatal(err)
		}
		op, err = opStore.Advance(ctx, projectID, op.ID, op.Phase, operations.Progress{
			Phase: operations.Finalizing, Outcome: outcome,
		})
		if err != nil {
			t.Fatal(err)
		}
		return op
	}

	// Seed a failed Worker (no Docker container created) and an active Worker
	// whose latest operation is worker.activate in project A, plus a failed
	// container in project A, and isolated resources in project B.
	failedOpA := registerDoneOp(projectA, "worker.deploy:broken-worker", "broken-key", operations.Failed)
	failedDep, _, err := store.CreateWorkerDeployment(ctx, "broken-worker", database.WorkerDeployment{
		ID: uuid.New(), ProjectID: projectA, OperationID: failedOpA.ID,
		ArtifactDigest: strings.Repeat("a", 64), ConfigDigest: strings.Repeat("b", 64),
		Entry: "worker.mjs", CompatibilityDate: "2026-10-12", RuntimeVersion: "1",
		RuntimeImage: "workerd:test", Hostname: "broken-a.localhost", CPUMillis: 1000, MemoryBytes: 256 << 20, State: "pending",
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FailWorkerDeployment(ctx, failedDep.ID, os.ErrNotExist, true); err != nil {
		t.Fatal(err)
	}

	deployOpA := registerDoneOp(projectA, "worker.deploy:api-a", "deploy-a-v1", operations.Succeeded)
	activeDepA, activeExecA, err := store.CreateWorkerDeployment(ctx, "api-a", database.WorkerDeployment{
		ID: uuid.New(), ProjectID: projectA, OperationID: deployOpA.ID,
		ArtifactDigest: strings.Repeat("c", 64), ConfigDigest: strings.Repeat("d", 64),
		Entry: "worker.mjs", CompatibilityDate: "2026-10-12", RuntimeVersion: "1",
		RuntimeImage: "workerd:test", Hostname: "api-a.localhost", CPUMillis: 1000, MemoryBytes: 256 << 20, State: "pending",
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ActivateWorkerDeployment(ctx, activeDepA, activeExecA, "http://127.0.0.1:9001"); err != nil {
		t.Fatal(err)
	}
	stageOpA := registerDoneOp(projectA, "worker.deploy:api-a", "deploy-a-v2", operations.Succeeded)
	stagedDepA, stagedExecA, err := store.CreateWorkerDeployment(ctx, "api-a", database.WorkerDeployment{
		ID: uuid.New(), ProjectID: projectA, OperationID: stageOpA.ID,
		ArtifactDigest: strings.Repeat("e", 64), ConfigDigest: strings.Repeat("f", 64),
		Entry: "worker.mjs", CompatibilityDate: "2026-10-12", RuntimeVersion: "1",
		RuntimeImage: "workerd:test", Hostname: "api-a.localhost", CPUMillis: 1000, MemoryBytes: 256 << 20, State: "pending",
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ReadyWorkerDeployment(ctx, stagedDepA, stagedExecA); err != nil {
		t.Fatal(err)
	}
	activateOpA := registerDoneOp(projectA, "worker.activate", "activate-a-v2", operations.Succeeded)
	if _, err := store.SwitchWorkerDeployment(ctx, stagedDepA, activateOpA.ID, "http://127.0.0.1:9002"); err != nil {
		t.Fatal(err)
	}

	containerOpA := registerDoneOp(projectA, "container.create:web-a", "container-a-1", operations.Failed)
	containerA, containerExecA, err := store.CreateContainerExecution(ctx, "web-a", database.ContainerExecution{
		ID: uuid.New(), ProjectID: projectA, OperationID: containerOpA.ID,
		Image: "nginx@sha256:" + strings.Repeat("1", 64), ImageDigest: "sha256:" + strings.Repeat("1", 64),
		Port: 8080, Hostname: "web-a.localhost", PathPrefix: "/", CPUMillis: 500, MemoryBytes: 128 << 20,
		PIDs: 64, OpenFiles: 256, UserName: "101:101", HealthPath: "/", HealthTimeoutMS: 5000, State: "pending",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FailContainerExecution(ctx, projectA, containerA.ID, containerExecA.ID, os.ErrInvalid); err != nil {
		t.Fatal(err)
	}

	secretOpB := registerDoneOp(projectB, "worker.deploy:secret-worker-b", "deploy-b-1", operations.Failed)
	secretDepB, _, err := store.CreateWorkerDeployment(ctx, "secret-worker-b", database.WorkerDeployment{
		ID: uuid.New(), ProjectID: projectB, OperationID: secretOpB.ID,
		ArtifactDigest: strings.Repeat("2", 64), ConfigDigest: strings.Repeat("3", 64),
		Entry: "worker.mjs", CompatibilityDate: "2026-10-12", RuntimeVersion: "1",
		RuntimeImage: "workerd:test", Hostname: "secret-b.localhost", CPUMillis: 1000, MemoryBytes: 256 << 20, State: "pending",
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FailWorkerDeployment(ctx, secretDepB.ID, os.ErrNotExist, true); err != nil {
		t.Fatal(err)
	}

	handler, cleanup := controlplane.NewHandler(store, config.Config{
		Instance: "resources-api-test", PublicOrigin: "http://localhost",
	}, slog.Default())
	defer cleanup()
	server := httptest.NewServer(handler)
	defer server.Close()

	loginClient := func(email string) *client.Client {
		t.Helper()
		httpClient := login(t, server, email, password)
		baseURL, err := url.Parse(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		cookieHeader := ""
		for _, cookie := range httpClient.Jar.Cookies(baseURL) {
			if cookieHeader != "" {
				cookieHeader += "; "
			}
			cookieHeader += cookie.Name + "=" + cookie.Value
		}
		c, err := client.New(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.SetSessionCookie(cookieHeader); err != nil {
			t.Fatal(err)
		}
		return c
	}

	// Unauthenticated requests are rejected with 401.
	resp, err := http.Get(server.URL + "/api/v1/projects/" + projectA.String() + "/resources")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", resp.StatusCode)
	}

	ownerAClient := loginClient(ownerAEmail)
	viewerAClient := loginClient(viewerAEmail)
	ownerBClient := loginClient(ownerBEmail)

	for _, c := range []*client.Client{ownerAClient, viewerAClient} {
		res, err := c.GetProjectResources(ctx, projectA.String())
		if err != nil {
			t.Fatal(err)
		}
		if res.ProjectId != projectA || len(res.Workers) != 2 || len(res.Containers) != 1 {
			t.Fatalf("unexpected project A resources: %+v", res)
		}
		workersByName := map[string]apigen.WorkerResourceStatus{}
		for _, w := range res.Workers {
			workersByName[w.Name] = w
		}
		broken := workersByName["broken-worker"]
		if broken.ActiveDeploymentId != nil || broken.DesiredState != "failed" ||
			broken.ActualState != "absent" || broken.OperationId != failedOpA.ID ||
			broken.OperationOutcome != "failed" {
			t.Fatalf("broken-worker = %+v", broken)
		}
		active := workersByName["api-a"]
		if active.ActiveDeploymentId == nil || *active.ActiveDeploymentId != stagedDepA.ID ||
			active.DesiredState != "active" || active.ExecutionState != "running" ||
			active.ActualState != "absent" || active.OperationId != activateOpA.ID ||
			active.OperationAction != "worker.activate" || active.OperationOutcome != "succeeded" {
			t.Fatalf("api-a = %+v", active)
		}
		ctr := res.Containers[0]
		if ctr.Name != "web-a" || ctr.ActiveExecutionId != nil || ctr.DesiredState != "failed" ||
			ctr.ExecutionState != "failed" || ctr.ActualState != "absent" ||
			ctr.OperationId != containerOpA.ID || ctr.OperationOutcome != "failed" {
			t.Fatalf("web-a = %+v", ctr)
		}
	}

	// Cross-project requests must return 404 without leaking project B or project A details.
	viewerAHTTP := login(t, server, viewerAEmail, password)
	crossResp, err := viewerAHTTP.Get(server.URL + "/api/v1/projects/" + projectB.String() + "/resources")
	if err != nil {
		t.Fatal(err)
	}
	crossBody, err := io.ReadAll(crossResp.Body)
	crossResp.Body.Close()
	if err != nil || crossResp.StatusCode != http.StatusNotFound {
		t.Fatalf("viewer A accessing project B = %d (%s, %v), want 404", crossResp.StatusCode, crossBody, err)
	}
	if strings.Contains(string(crossBody), "secret-worker-b") || strings.Contains(string(crossBody), "secret-b.localhost") {
		t.Fatalf("cross-project 404 leaked project B details: %s", crossBody)
	}
	if _, err := ownerBClient.GetProjectResources(ctx, projectA.String()); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("owner B accessing project A error = %v, want 404", err)
	}
	if _, err := ownerAClient.GetProjectResources(ctx, "not-a-uuid"); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("invalid project ID error = %v, want 404", err)
	}

	// Fail fast with 503 if a recorded execution references a Docker container without a runtime attached.
	if err := store.DB.Model(&database.ContainerExecution{}).
		Where("id = ?", containerExecA.ID).
		Update("docker_container_id", "deadbeef1234").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := ownerAClient.GetProjectResources(ctx, projectA.String()); err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("missing runtime observation error = %v, want 503", err)
	}
}
