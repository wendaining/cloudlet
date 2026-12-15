//go:build integration

package workerpublish_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/google/uuid"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"github.com/wendaining/cloudlet/internal/artifacts"
	"github.com/wendaining/cloudlet/internal/capacity"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/containers"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/durableobjects"
	"github.com/wendaining/cloudlet/internal/executions"
	"github.com/wendaining/cloudlet/internal/gateway"
	"github.com/wendaining/cloudlet/internal/operations"
	"github.com/wendaining/cloudlet/internal/routes"
	"github.com/wendaining/cloudlet/internal/workerpublish"
	"github.com/wendaining/cloudlet/internal/workers"
)

func TestLegacyWorkerTakeoverPreservesDurableStorage(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	store, docker := openWorkerIntegrationRuntime(t, ctx)
	const instance = "publication"
	const worker = "legacy"
	const host = "legacy.localhost"
	const date = "2026-01-01"
	const module = `import { DurableObject } from "cloudflare:workers";
export class Ledger extends DurableObject {
  async get() { return (await this.ctx.storage.get("value")) ?? "empty"; }
  async put(value) { await this.ctx.storage.put("value", value); }
}
export default { async fetch(request, env) {
  if (new URL(request.url).pathname === "/") return new Response("ready");
  const ledger = env.LEDGER.getByName("ledger");
  if (request.method === "PUT") await ledger.put(await request.text());
  return new Response(await ledger.get());
} };`
	const email = "worker-takeover@cloudlet.local"
	const password = "worker-integration-account-password"
	if err := store.SeedUser(ctx, email, password); err != nil {
		t.Fatal(err)
	}
	user, err := store.Authenticate(ctx, email, password)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, user.ID, "Legacy Worker")
	if err != nil {
		t.Fatal(err)
	}
	projectID := uuid.MustParse(project.ID)
	cfg := config.WorkerRuntime{
		Directory: t.TempDir(), HostID: "worker-takeover-" + uuid.NewString(),
		HostBudget:            config.ResourceBudget{CPUMillis: 1000, MemoryBytes: 256 << 20, Instances: 1},
		ProjectQuota:          config.ResourceBudget{CPUMillis: 1000, MemoryBytes: 256 << 20, Instances: 1},
		ServiceGatewayAddress: freeServiceGatewayAddress(t),
	}
	runtime, err := containers.New(ctx, docker)
	if err != nil {
		t.Fatal(err)
	}
	image, err := runtime.PrepareImage(ctx, workers.RuntimeImage)
	if err != nil {
		t.Fatal(err)
	}
	reservations, err := capacity.NewStore(store.DB)
	if err != nil {
		t.Fatal(err)
	}
	budget := capacity.Resources{CPUMillis: 1000, MemoryBytes: 256 << 20, Instances: 1}
	if _, err := reservations.SetHostCapacity(ctx, cfg.HostID, budget); err != nil {
		t.Fatal(err)
	}
	if _, err := reservations.SetProjectQuota(ctx, projectID, budget); err != nil {
		t.Fatal(err)
	}
	executor, err := executions.NewService(reservations, runtime, cfg.HostID)
	if err != nil {
		t.Fatal(err)
	}
	operationStore, err := operations.NewStore(store.DB)
	if err != nil {
		t.Fatal(err)
	}
	op, _, err := operationStore.Register(ctx, operations.Registration{
		ProjectID: projectID, Action: "worker.deploy:legacy", IdempotencyKey: "before-upgrade", RequestFingerprint: "before-upgrade",
	})
	if err != nil {
		t.Fatal(err)
	}
	namespaces := []durableobjects.Namespace{{
		ID:        uuid.NewSHA1(projectID, []byte("cloudlet/durable-object/"+worker+"/Ledger")),
		ClassName: "Ledger", Bindings: []string{"LEDGER"},
	}}
	prepared, err := workers.PrepareDurableModule([]byte(module), date, namespaces)
	if err != nil {
		t.Fatal(err)
	}
	files, err := artifacts.New(cfg.Directory, workerpublish.MaxModuleBytes)
	if err != nil {
		t.Fatal(err)
	}
	moduleDigest, err := files.Put(bytes.NewReader(prepared.Module))
	if err != nil {
		t.Fatal(err)
	}
	configDigest, err := files.Put(bytes.NewReader(prepared.Config))
	if err != nil {
		t.Fatal(err)
	}
	if err := files.Close(); err != nil {
		t.Fatal(err)
	}
	deployment, execution, err := store.CreateWorkerDeployment(ctx, worker, database.WorkerDeployment{
		ID: uuid.New(), ProjectID: projectID, OperationID: op.ID,
		ArtifactDigest: moduleDigest, ConfigDigest: configDigest,
		Entry: prepared.Entry, CompatibilityDate: date, RuntimeVersion: workers.RuntimeVersion, RuntimeImage: image.Reference,
		Hostname: host, CPUMillis: budget.CPUMillis, MemoryBytes: budget.MemoryBytes, State: "pending",
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	volume, err := store.ClaimWorkerDurableStorage(ctx, execution, namespaces)
	if err != nil {
		t.Fatal(err)
	}
	owner := containers.Ownership{Environment: instance, Project: project.ID, Resource: deployment.WorkerID.String(), Generation: execution.Generation}
	if _, err := docker.VolumeCreate(ctx, client.VolumeCreateOptions{Name: volume.VolumeName, Driver: "local", Labels: map[string]string{
		containers.LabelManaged: "true", containers.LabelEnvironment: instance, containers.LabelComponent: "durable-objects",
		containers.LabelProject: project.ID, containers.LabelResource: deployment.WorkerID.String(),
	}}); err != nil {
		t.Fatal(err)
	}
	// Start a real pre-upgrade workerd with the former default-bridge configuration.
	legacy, err := executor.Start(ctx, executions.StartRequest{
		ExecutionID: execution.ID, ProjectID: projectID, Spec: containers.Spec{
			Ownership: owner, Image: image.Reference, User: "1000:1000", Port: workers.HTTPPort, Access: containers.AccessPublished,
			Command:    workers.ServeArgs(),
			Limits:     containers.Limits{CPUMillis: budget.CPUMillis, MemoryBytes: budget.MemoryBytes, PIDs: 128, OpenFiles: 1024},
			Files:      []containers.File{{Path: "worker/config.capnp", Data: prepared.Config}, {Path: "worker/worker.mjs", Data: prepared.Module}},
			DataVolume: &containers.DataVolume{Name: volume.VolumeName, MountPath: durableobjects.StoragePath, Directory: durableobjects.StorageDirectory},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	execution.ContainerID = legacy.Container.ID
	if err := store.SetWorkerExecutionContainer(ctx, projectID, execution.ID, execution.ContainerID); err != nil {
		t.Fatal(err)
	}
	info, err := docker.ContainerInspect(ctx, execution.ContainerID, client.ContainerInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !info.Container.State.Running || info.Container.NetworkSettings.Networks[network.NetworkBridge] == nil {
		t.Fatal("fixture is not a running legacy Worker on the default bridge")
	}
	ready, err := runtime.WaitReady(ctx, owner, execution.ContainerID, containers.ReadinessProbe{
		Port: workers.HTTPPort, Path: "/", Timeout: 10 * time.Second, Interval: 50 * time.Millisecond, Statuses: []int{http.StatusOK},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ActivateWorkerDeployment(ctx, deployment, execution, ready.Endpoint); err != nil {
		t.Fatal(err)
	}

	newGateway := func() (*httptest.Server, *routes.Publisher) {
		t.Helper()
		front, err := gateway.NewHandler(config.Config{APIAddress: "127.0.0.1:0", GatewayAddress: "127.0.0.1:0"}, slog.Default())
		if err != nil {
			t.Fatal(err)
		}
		publisher, err := routes.NewPublisher(store, front)
		if err != nil {
			t.Fatal(err)
		}
		server := httptest.NewServer(front)
		t.Cleanup(server.Close)
		return server, publisher
	}
	call := func(server *httptest.Server, method, value string, want int) string {
		t.Helper()
		request, err := http.NewRequestWithContext(ctx, method, server.URL+"/value", strings.NewReader(value))
		if err != nil {
			t.Fatal(err)
		}
		request.Host = host
		response, err := server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != want {
			t.Fatalf("Worker %s returned %d, want %d: %s (%v)", method, response.StatusCode, want, body, err)
		}
		return string(body)
	}
	oldGateway, oldPublisher := newGateway()
	if _, err := oldPublisher.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if got := call(oldGateway, http.MethodPut, "kept across upgrade", http.StatusOK); got != "kept across upgrade" {
		t.Fatalf("legacy Worker did not persist its value: %q", got)
	}
	oldGateway.Close()

	newFront, publisher := newGateway()
	service, err := workerpublish.NewService(ctx, store, docker, publisher, cfg, instance, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := service.Close(); err != nil {
			t.Error(err)
		}
	})
	call(newFront, http.MethodGet, "", http.StatusNotFound)
	if _, err := docker.ContainerInspect(ctx, execution.ContainerID, client.ContainerInspectOptions{}); !cerrdefs.IsNotFound(err) {
		t.Fatalf("legacy Worker still exists after upgrade: %v", err)
	}
	failed, stopped, err := store.WorkerDeployment(ctx, projectID, deployment.ID)
	if err != nil || failed.State != "failed" || !strings.Contains(failed.Failure, "项目网桥") || stopped.State != "stopped" {
		t.Fatalf("legacy deployment was not retired from service: %+v / %+v (%v)", failed, stopped, err)
	}
	released, err := reservations.GetReservation(ctx, projectID, execution.ID)
	if err != nil || released.State != capacity.Released {
		t.Fatalf("legacy capacity reservation was not released: %+v (%v)", released, err)
	}
	var preserved database.WorkerDurableStorage
	if err := store.DB.Where("worker_id = ?", deployment.WorkerID).Take(&preserved).Error; err != nil || preserved.OwnerExecutionID != nil || preserved.VolumeName != volume.VolumeName {
		t.Fatalf("legacy storage was lost or still owned by the old execution: %+v (%v)", preserved, err)
	}

	replacement, created, err := service.Deploy(ctx, projectID, worker, "after-upgrade", workerpublish.Request{
		Module: module, CompatibilityDate: date, Hostname: host,
		DurableObjects: []workerpublish.DurableObjectBinding{{ClassName: "Ledger", Bindings: []string{"LEDGER"}}},
	})
	if err != nil || !created || replacement.Deployment.WorkerID != deployment.WorkerID {
		t.Fatalf("republish Worker on its project network: %+v (%v)", replacement, err)
	}
	projectNetwork := (containers.NetworkSpec{Environment: instance, Project: project.ID}).Name()
	info, err = docker.ContainerInspect(ctx, replacement.Execution.ContainerID, client.ContainerInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if networks := info.Container.NetworkSettings.Networks; len(networks) != 1 || networks[projectNetwork] == nil {
		t.Fatalf("replacement Worker is not isolated on %q: %+v", projectNetwork, networks)
	}
	if body := call(newFront, http.MethodGet, "", http.StatusOK); body != "kept across upgrade" {
		t.Fatalf("replacement Worker lost the persisted value: %q", body)
	}
}
