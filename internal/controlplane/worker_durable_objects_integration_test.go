//go:build integration

package controlplane_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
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
	"github.com/wendaining/cloudlet/internal/durableobjects"
	"github.com/wendaining/cloudlet/internal/operations"
)

func TestWorkerDurableObjectNamespaceStatus(t *testing.T) {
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
		postgres.WithPassword("durable-status-integration-password"),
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

	const ownerAEmail = "durable-owner-a@cloudlet.local"
	const ownerBEmail = "durable-owner-b@cloudlet.local"
	const password = "durable-status-integration-password"
	for _, email := range []string{ownerAEmail, ownerBEmail} {
		if err := store.SeedUser(ctx, email, password); err != nil {
			t.Fatal(err)
		}
	}
	ownerA, err := store.Authenticate(ctx, ownerAEmail, password)
	if err != nil {
		t.Fatal(err)
	}
	ownerB, err := store.Authenticate(ctx, ownerBEmail, password)
	if err != nil {
		t.Fatal(err)
	}
	projectA := createProject(t, ctx, store, ownerA.ID, "命名空间状态项目 A")
	projectB := createProject(t, ctx, store, ownerB.ID, "命名空间状态项目 B")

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
	namespaceIdentity := func(projectID uuid.UUID, worker, className string) uuid.UUID {
		return uuid.NewSHA1(projectID, []byte("cloudlet/durable-object/"+worker+"/"+className))
	}
	active := func(projectID uuid.UUID, worker, hostname, digest string, namespaces []durableobjects.Namespace) (database.WorkerDeployment, database.WorkerExecution) {
		t.Helper()
		dep, exec, err := store.CreateWorkerDeployment(ctx, worker, deployment(projectID, registerOp(projectID, "worker.deploy:"+worker, worker+"-active").ID, hostname, digest), false)
		if err != nil {
			t.Fatal(err)
		}
		if len(namespaces) > 0 {
			if _, err := store.ClaimWorkerDurableStorage(ctx, exec, namespaces); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := store.ActivateWorkerDeployment(ctx, dep, exec, "http://127.0.0.1:9100"); err != nil {
			t.Fatal(err)
		}
		return dep, exec
	}

	counterID := namespaceIdentity(projectA, "counter", "Counter")
	counter, counterExec := active(projectA, "counter", "counter.localhost", "a", []durableobjects.Namespace{{ID: counterID, ClassName: "Counter"}})

	// A candidate has taken the storage but the previous version is still the
	// active route: the namespace reports a migration in progress.
	staged, _ := active(projectA, "staged", "staged.localhost", "b", []durableobjects.Namespace{{ID: namespaceIdentity(projectA, "staged", "Staged"), ClassName: "Staged"}})
	candidate, candidateExec, err := store.CreateWorkerDeployment(ctx, "staged",
		deployment(projectA, registerOp(projectA, "worker.deploy:staged", "staged-candidate").ID, "staged.localhost", "c"), true)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.DB.Model(&database.WorkerDurableStorage{}).Where("worker_id = ?", candidate.WorkerID).
		Update("owner_execution_id", candidateExec.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.ReadyWorkerDeployment(ctx, candidate, candidateExec); err != nil {
		t.Fatal(err)
	}

	// A stopped owner leaves the namespace stale.
	stale, staleExec := active(projectA, "stale", "stale.localhost", "d", []durableobjects.Namespace{{ID: namespaceIdentity(projectA, "stale", "Stale"), ClassName: "Stale"}})
	if err := store.DB.Model(&database.WorkerExecution{}).Where("id = ?", staleExec.ID).Update("state", "stopped").Error; err != nil {
		t.Fatal(err)
	}

	// A cleared owner is unowned.
	_, unownedExec := active(projectA, "unowned", "unowned.localhost", "e", []durableobjects.Namespace{{ID: namespaceIdentity(projectA, "unowned", "Unowned"), ClassName: "Unowned"}})
	if err := store.DB.Model(&database.WorkerDurableStorage{}).Where("worker_id = ?", unownedExec.WorkerID).
		Update("owner_execution_id", nil).Error; err != nil {
		t.Fatal(err)
	}

	// A Worker without Durable Object bindings returns an empty namespace list.
	active(projectA, "plain", "plain.localhost", "f", nil)

	// An isolated project B Worker proves cross-project reads do not leak.
	secretID := namespaceIdentity(projectB, "secret", "Secret")
	active(projectB, "secret", "secret.localhost", "0", []durableobjects.Namespace{{ID: secretID, ClassName: "Secret"}})

	handler, cleanup := controlplane.NewHandler(store, config.Config{
		Instance: "durable-status-api-test", PublicOrigin: "http://localhost",
	}, slog.Default())
	defer cleanup()
	server := httptest.NewServer(handler)
	defer server.Close()

	ownerAClient := login(t, server, ownerAEmail, password)
	ownerBClient := login(t, server, ownerBEmail, password)

	list := func(client *http.Client, projectID uuid.UUID, name string) apigen.WorkerDurableObjectNamespaceList {
		t.Helper()
		endpoint := fmt.Sprintf("%s/api/v1/projects/%s/workers/%s/durable-object-namespaces", server.URL, projectID, name)
		var namespaces apigen.WorkerDurableObjectNamespaceList
		requestJSON(t, client, http.MethodGet, endpoint, nil, http.StatusOK, &namespaces)
		return namespaces
	}

	t.Run("active owner", func(t *testing.T) {
		namespaces := list(ownerAClient, projectA, "counter")
		if len(namespaces.Namespaces) != 1 {
			t.Fatalf("namespaces = %+v", namespaces.Namespaces)
		}
		namespace := namespaces.Namespaces[0]
		if namespace.Id != counterID {
			t.Fatalf("namespace ID = %s, want stable identity %s", namespace.Id, counterID)
		}
		if namespace.ClassName != "Counter" || namespace.ProjectId != projectA || namespace.WorkerId != counter.WorkerID {
			t.Fatalf("namespace identity = %+v", namespace)
		}
		if namespace.OwnerExecutionId == nil || *namespace.OwnerExecutionId != counterExec.ID {
			t.Fatalf("owner execution = %v, want %s", namespace.OwnerExecutionId, counterExec.ID)
		}
		if namespace.OwnerDeploymentId == nil || *namespace.OwnerDeploymentId != counter.ID {
			t.Fatalf("owner deployment = %v, want %s", namespace.OwnerDeploymentId, counter.ID)
		}
		if namespace.OwnerGeneration == nil || *namespace.OwnerGeneration != int64(counterExec.Generation) {
			t.Fatalf("owner generation = %v, want %d", namespace.OwnerGeneration, counterExec.Generation)
		}
		if namespace.MigrationStatus != apigen.WorkerDurableObjectNamespaceMigrationStatus("active") {
			t.Fatalf("migration status = %q, want active", namespace.MigrationStatus)
		}
	})

	t.Run("migrating candidate", func(t *testing.T) {
		namespace := list(ownerAClient, projectA, "staged").Namespaces[0]
		if namespace.MigrationStatus != apigen.WorkerDurableObjectNamespaceMigrationStatus("migrating") {
			t.Fatalf("migration status = %q, want migrating", namespace.MigrationStatus)
		}
		if namespace.OwnerExecutionId == nil || *namespace.OwnerExecutionId != candidateExec.ID {
			t.Fatalf("owner execution = %v, want candidate %s", namespace.OwnerExecutionId, candidateExec.ID)
		}
		if namespace.OwnerDeploymentId == nil || *namespace.OwnerDeploymentId != candidate.ID {
			t.Fatalf("owner deployment = %v, want candidate %s", namespace.OwnerDeploymentId, candidate.ID)
		}
		if staged.ID == candidate.ID {
			t.Fatal("candidate unexpectedly replaced the active deployment")
		}
	})

	t.Run("stale owner", func(t *testing.T) {
		namespace := list(ownerAClient, projectA, "stale").Namespaces[0]
		if namespace.MigrationStatus != apigen.WorkerDurableObjectNamespaceMigrationStatus("stale") {
			t.Fatalf("migration status = %q, want stale", namespace.MigrationStatus)
		}
		if namespace.OwnerExecutionId == nil || *namespace.OwnerExecutionId != staleExec.ID {
			t.Fatalf("owner execution = %v, want %s", namespace.OwnerExecutionId, staleExec.ID)
		}
		if stale.ID == uuid.Nil {
			t.Fatal("stale deployment missing")
		}
	})

	t.Run("unowned namespace", func(t *testing.T) {
		namespace := list(ownerAClient, projectA, "unowned").Namespaces[0]
		if namespace.MigrationStatus != apigen.WorkerDurableObjectNamespaceMigrationStatus("unowned") {
			t.Fatalf("migration status = %q, want unowned", namespace.MigrationStatus)
		}
		if namespace.OwnerExecutionId != nil || namespace.OwnerDeploymentId != nil || namespace.OwnerGeneration != nil {
			t.Fatalf("unowned namespace exposed owner fields: %+v", namespace)
		}
	})

	t.Run("no durable object bindings", func(t *testing.T) {
		if namespaces := list(ownerAClient, projectA, "plain").Namespaces; len(namespaces) != 0 {
			t.Fatalf("namespaces = %+v, want empty", namespaces)
		}
	})

	t.Run("cross-project and unknown workers", func(t *testing.T) {
		requestJSON(t, ownerBClient, http.MethodGet,
			fmt.Sprintf("%s/api/v1/projects/%s/workers/counter/durable-object-namespaces", server.URL, projectA),
			nil, http.StatusNotFound, &apigen.Error{})
		requestJSON(t, ownerAClient, http.MethodGet,
			fmt.Sprintf("%s/api/v1/projects/%s/workers/secret/durable-object-namespaces", server.URL, projectB),
			nil, http.StatusNotFound, &apigen.Error{})
		requestJSON(t, ownerAClient, http.MethodGet,
			fmt.Sprintf("%s/api/v1/projects/%s/workers/missing/durable-object-namespaces", server.URL, projectA),
			nil, http.StatusNotFound, &apigen.Error{})
		response, err := http.Get(fmt.Sprintf("%s/api/v1/projects/%s/workers/counter/durable-object-namespaces", server.URL, projectA))
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusUnauthorized {
			t.Fatalf("unauthenticated status = %d, want 401", response.StatusCode)
		}
	})
}
