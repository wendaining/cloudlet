//go:build integration

package workerpublish_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/containerpublish"
	"github.com/wendaining/cloudlet/internal/gateway"
	"github.com/wendaining/cloudlet/internal/routes"
	"github.com/wendaining/cloudlet/internal/workerpublish"
)

func TestWorkerRoutesSurviveControllerRestarts(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	store, docker := openWorkerIntegrationRuntime(t, ctx)
	const owner = "observer@cloudlet.local"
	pass := uuid.NewString()
	if err := store.SeedUser(ctx, owner, pass); err != nil {
		t.Fatal(err)
	}
	user, err := store.Authenticate(ctx, owner, pass)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, user.ID, "Worker recovery")
	if err != nil {
		t.Fatal(err)
	}
	front, err := gateway.NewHandler(config.Config{APIAddress: "127.0.0.1:0", GatewayAddress: "127.0.0.1:0"}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	publisher, err := routes.NewPublisher(store, front)
	if err != nil {
		t.Fatal(err)
	}
	public := httptest.NewServer(front)
	defer public.Close()
	budget := config.ResourceBudget{CPUMillis: 4000, MemoryBytes: 2 << 30, Instances: 4}
	runtime := config.WorkerRuntime{Directory: t.TempDir(), HostID: "mixed-" + uuid.NewString(), HostBudget: budget, ProjectQuota: budget, ServiceGatewayAddress: freeServiceGatewayAddress(t)}
	key := make([]byte, 32)
	start := func() *workerpublish.Service {
		service, err := workerpublish.NewService(ctx, store, docker, publisher, runtime, "publication", key)
		if err != nil {
			t.Fatal(err)
		}
		return service
	}
	service := start()
	defer func() {
		if err := service.Close(); err != nil {
			t.Error(err)
		}
	}()
	const hostname = "shared-test.localhost"
	worker, _, err := service.Deploy(ctx, uuid.MustParse(project.ID), "shared", "initial", workerpublish.Request{
		Hostname: hostname, CompatibilityDate: "2026-10-12", Module: `export default {fetch(request) {return new Response(request.method+" "+new URL(request.url).pathname)}}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	check := func(want int) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, public.URL+"/release", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = hostname
		res, err := public.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != want || want == 200 && string(data) != "GET /release" {
			t.Fatalf("expected HTTP %d, got HTTP %d: %s (%v)", want, res.StatusCode, data, err)
		}
	}
	check(200)
	projectID := worker.Deployment.ProjectID
	if _, err := service.Scale(ctx, projectID, "shared", "expand", workerpublish.ScaleRequest{Replicas: 2}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Scale(ctx, projectID, "shared", "contract", workerpublish.ScaleRequest{Replicas: 1}); err != nil {
		t.Fatal(err)
	}
	app, err := containerpublish.NewService(ctx, store, docker, publisher, config.ContainerRuntime{
		HostID: runtime.HostID, HostBudget: budget, ProjectQuota: budget,
	}, "publication", key, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := app.Close(); err != nil {
			t.Error(err)
		}
	}()
	check(200)
	orphans, err := app.ReportOrphans(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range orphans {
		if item.DockerContainerID == worker.Execution.ContainerID {
			t.Fatalf("Worker classified as an orphan: %+v", item)
		}
	}
	if _, err := publisher.RemoveResource(ctx, project.ID, worker.Deployment.WorkerID.String()); err != nil {
		t.Fatal(err)
	}
	check(404)
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	service = start()
	check(200)
	restored, err := service.Get(ctx, uuid.MustParse(project.ID), worker.Deployment.ID)
	if err != nil || restored.Execution.ContainerID != worker.Execution.ContainerID {
		t.Fatalf("lost original execution: %v %v", restored.Execution, err)
	}
	if _, err := service.Stop(ctx, worker.Deployment.ProjectID, worker.Deployment.ID); err != nil {
		t.Fatal(err)
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	service = start()
	check(404)
	t.Logf("verified Worker %s retained its serving route and then stayed stopped", worker.Deployment.ID)
}
