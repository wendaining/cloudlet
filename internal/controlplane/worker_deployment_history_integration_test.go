//go:build integration

package controlplane_test

import (
	"context"
	"encoding/json"
	"fmt"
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
)

func TestWorkerDeploymentHistory(t *testing.T) {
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
		postgres.WithPassword("history-api-integration-password"),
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

	const ownerAEmail = "history-owner-a@cloudlet.local"
	const viewerAEmail = "history-viewer-a@cloudlet.local"
	const ownerBEmail = "history-owner-b@cloudlet.local"
	const password = "history-api-integration-password"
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

	projectA := createProject(t, ctx, store, ownerA.ID, "部署历史项目 A")
	projectB := createProject(t, ctx, store, ownerB.ID, "部署历史项目 B")
	if err := store.UpsertProjectMember(ctx, projectA.String(), viewerA.ID, "viewer"); err != nil {
		t.Fatal(err)
	}

	opStore, err := operations.NewStore(store.DB)
	if err != nil {
		t.Fatal(err)
	}
	registerOp := func(projectID uuid.UUID, action, key string) operations.Operation {
		t.Helper()
		op, _, err := opStore.Register(ctx, operations.Registration{
			ProjectID: projectID, Action: action, IdempotencyKey: key, RequestFingerprint: key,
		})
		if err != nil {
			t.Fatal(err)
		}
		return op
	}
	deployment := func(projectID uuid.UUID, opID uuid.UUID, hostname, digest string) database.WorkerDeployment {
		return database.WorkerDeployment{
			ID: uuid.New(), ProjectID: projectID, OperationID: opID,
			ArtifactDigest: strings.Repeat(digest, 64), ConfigDigest: strings.Repeat("c", 64),
			Entry: "worker.mjs", CompatibilityDate: "2026-10-12", RuntimeVersion: "1",
			RuntimeImage: "workerd:test", Hostname: hostname, CPUMillis: 1000, MemoryBytes: 256 << 20, State: "pending",
		}
	}

	// Publish version 1, stage and switch version 2, then stage version 3. The
	// active deployment is version 2 while version 3 stays ready.
	v1, v1exec, err := store.CreateWorkerDeployment(ctx, "api-a", deployment(projectA, registerOp(projectA, "worker.deploy:api-a", "history-v1").ID, "api-a.localhost", "a"), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ActivateWorkerDeployment(ctx, v1, v1exec, "http://127.0.0.1:9001"); err != nil {
		t.Fatal(err)
	}
	v2, v2exec, err := store.CreateWorkerDeployment(ctx, "api-a", deployment(projectA, registerOp(projectA, "worker.deploy:api-a", "history-v2").ID, "api-a.localhost", "b"), true)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ReadyWorkerDeployment(ctx, v2, v2exec); err != nil {
		t.Fatal(err)
	}
	switchOp := registerOp(projectA, "worker.activate", "history-switch-v2")
	if _, err := store.SwitchWorkerDeployment(ctx, v2, switchOp.ID, "http://127.0.0.1:9002"); err != nil {
		t.Fatal(err)
	}
	if err := store.StopRetiredWorkerExecution(ctx, projectA, v1exec.ID); err != nil {
		t.Fatal(err)
	}
	v3, v3exec, err := store.CreateWorkerDeployment(ctx, "api-a", deployment(projectA, registerOp(projectA, "worker.deploy:api-a", "history-v3").ID, "api-a.localhost", "d"), true)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ReadyWorkerDeployment(ctx, v3, v3exec); err != nil {
		t.Fatal(err)
	}

	// Fix creation times so the expected newest-first order is deterministic.
	base := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	for i, id := range []uuid.UUID{v1.ID, v2.ID, v3.ID} {
		if err := store.DB.Model(&database.WorkerDeployment{}).Where("id = ?", id).
			Update("created_at", base.Add(time.Duration(i-2)*time.Hour)).Error; err != nil {
			t.Fatal(err)
		}
	}

	// Seed an isolated Worker in project B to prove cross-project reads do not leak.
	if _, _, err := store.CreateWorkerDeployment(ctx, "secret-worker-b", deployment(projectB, registerOp(projectB, "worker.deploy:secret-worker-b", "history-b1").ID, "secret-b.localhost", "e"), false); err != nil {
		t.Fatal(err)
	}

	handler, cleanup := controlplane.NewHandler(store, config.Config{
		Instance: "history-api-test", PublicOrigin: "http://localhost",
	}, slog.Default())
	defer cleanup()
	server := httptest.NewServer(handler)
	defer server.Close()

	ownerAClient := login(t, server, ownerAEmail, password)
	viewerAClient := login(t, server, viewerAEmail, password)
	ownerBClient := login(t, server, ownerBEmail, password)

	list := func(client *http.Client, projectID uuid.UUID, name string, query url.Values) apigen.WorkerDeploymentPage {
		t.Helper()
		endpoint := fmt.Sprintf("%s/api/v1/projects/%s/workers/%s/deployments", server.URL, projectID, name)
		if len(query) > 0 {
			endpoint += "?" + query.Encode()
		}
		var page apigen.WorkerDeploymentPage
		requestJSON(t, client, http.MethodGet, endpoint, nil, http.StatusOK, &page)
		return page
	}
	ids := func(page apigen.WorkerDeploymentPage) []uuid.UUID {
		t.Helper()
		result := make([]uuid.UUID, 0, len(page.Deployments))
		for _, item := range page.Deployments {
			result = append(result, item.Id)
		}
		return result
	}
	assertIDs := func(actual []uuid.UUID, expected ...uuid.UUID) {
		t.Helper()
		if len(actual) != len(expected) {
			t.Fatalf("deployment IDs = %v, want %v", actual, expected)
		}
		for i := range expected {
			if actual[i] != expected[i] {
				t.Fatalf("deployment IDs = %v, want %v", actual, expected)
			}
		}
	}

	for name, client := range map[string]*http.Client{"owner": ownerAClient, "viewer": viewerAClient} {
		t.Run(name, func(t *testing.T) {
			page := list(client, projectA, "api-a", nil)
			assertIDs(ids(page), v3.ID, v2.ID, v1.ID)
			if page.ActiveDeploymentId == nil || *page.ActiveDeploymentId != v2.ID {
				t.Fatalf("active deployment = %v, want %s", page.ActiveDeploymentId, v2.ID)
			}
			if page.NextCursor != nil {
				t.Fatalf("unexpected next cursor %q", *page.NextCursor)
			}
			if page.Deployments[0].State != "ready" || page.Deployments[1].State != "active" || page.Deployments[2].State != "retired" {
				t.Fatalf("deployment states = %s, %s, %s", page.Deployments[0].State, page.Deployments[1].State, page.Deployments[2].State)
			}
		})
	}

	first := list(ownerAClient, projectA, "api-a", url.Values{"limit": {"2"}})
	assertIDs(ids(first), v3.ID, v2.ID)
	if first.NextCursor == nil {
		t.Fatal("expected next cursor on first page")
	}
	if first.ActiveDeploymentId == nil || *first.ActiveDeploymentId != v2.ID {
		t.Fatalf("first page active deployment = %v, want %s", first.ActiveDeploymentId, v2.ID)
	}
	second := list(ownerAClient, projectA, "api-a", url.Values{"limit": {"2"}, "cursor": {*first.NextCursor}})
	assertIDs(ids(second), v1.ID)
	if second.NextCursor != nil {
		t.Fatalf("unexpected next cursor %q", *second.NextCursor)
	}
	if second.ActiveDeploymentId == nil || *second.ActiveDeploymentId != v2.ID {
		t.Fatalf("second page active deployment = %v, want %s", second.ActiveDeploymentId, v2.ID)
	}

	for name, query := range map[string]url.Values{
		"invalid cursor": {"cursor": {"not-a-cursor"}},
		"long cursor":    {"cursor": {strings.Repeat("A", 33)}},
		"zero limit":     {"limit": {"0"}},
		"large limit":    {"limit": {"101"}},
	} {
		t.Run(name, func(t *testing.T) {
			endpoint := fmt.Sprintf("%s/api/v1/projects/%s/workers/api-a/deployments?%s", server.URL, projectA, query.Encode())
			requestJSON(t, ownerAClient, http.MethodGet, endpoint, nil, http.StatusBadRequest, &apigen.Error{})
		})
	}

	// Unknown Workers and non-member projects are 404 rather than 403.
	requestJSON(t, ownerAClient, http.MethodGet,
		fmt.Sprintf("%s/api/v1/projects/%s/workers/missing/deployments", server.URL, projectA), nil, http.StatusNotFound, &apigen.Error{})
	requestJSON(t, ownerBClient, http.MethodGet,
		fmt.Sprintf("%s/api/v1/projects/%s/workers/api-a/deployments", server.URL, projectA), nil, http.StatusNotFound, &apigen.Error{})
	requestJSON(t, viewerAClient, http.MethodGet,
		fmt.Sprintf("%s/api/v1/projects/%s/workers/secret-worker-b/deployments", server.URL, projectB), nil, http.StatusNotFound, &apigen.Error{})

	unauthenticated, err := http.Get(fmt.Sprintf("%s/api/v1/projects/%s/workers/api-a/deployments", server.URL, projectA))
	if err != nil {
		t.Fatal(err)
	}
	unauthenticated.Body.Close()
	if unauthenticated.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", unauthenticated.StatusCode)
	}
}
