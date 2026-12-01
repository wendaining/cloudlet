//go:build integration

package containerpublish_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/moby/moby/client"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/containerpublish"
	"github.com/wendaining/cloudlet/internal/containers"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/gateway"
	"github.com/wendaining/cloudlet/internal/routes"
)

// TestContainerOrphanReportAndRouteIsolation starts a real controller with a
// recorded container and managed containers without resource records. The
// report must include the orphans of this environment only, observe their real
// Docker state, and remove their project routes while keeping the recorded
// container reachable. A controller restart must produce the same report and
// isolation before the Gateway serves requests.
func TestContainerOrphanReportAndRouteIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
	defer cancel()
	images := readContainerImages(t)
	platform, err := postgres.Run(ctx, images.Postgres,
		postgres.WithDatabase("cloudlet"), postgres.WithUsername("cloudlet"),
		postgres.WithPassword("orphan-report-integration-password"),
		testcontainers.WithCmd("postgres"), postgres.BasicWaitStrategies())
	testcontainers.CleanupContainer(t, platform)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := platform.ConnectionString(ctx, "sslmode=disable")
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
	instance := "orphan-report-" + uuid.NewString()[:8]
	configuration := config.ContainerRuntime{
		HostID:       "orphan-report-host-" + uuid.NewString()[:8],
		HostBudget:   config.ResourceBudget{CPUMillis: 4000, MemoryBytes: 4 << 30, Instances: 4},
		ProjectQuota: config.ResourceBudget{CPUMillis: 4000, MemoryBytes: 4 << 30, Instances: 4},
	}
	secretKey := make([]byte, 32)
	t.Cleanup(func() {
		cleanupCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		cleanContainers(t, cleanupCtx, docker, instance)
		cleanContainers(t, cleanupCtx, docker, instance+"-other")
	})

	const email = "orphan-report-owner@cloudlet.local"
	const password = "orphan-report-integration-password"
	if err := store.SeedUser(ctx, email, password); err != nil {
		t.Fatal(err)
	}
	owner, err := store.Authenticate(ctx, email, password)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, owner.ID, "Orphan container report")
	if err != nil {
		t.Fatal(err)
	}
	projectID := uuid.MustParse(project.ID)

	start := func(logger *slog.Logger) (*containerpublish.Service, *routes.Publisher, string, func()) {
		t.Helper()
		front, err := gateway.NewHandler(config.Config{
			APIAddress: "127.0.0.1:0", GatewayAddress: "127.0.0.1:0",
		}, logger)
		if err != nil {
			t.Fatal(err)
		}
		publisher, err := routes.NewPublisher(store, front)
		if err != nil {
			t.Fatal(err)
		}
		service, err := containerpublish.NewService(ctx, store, docker, publisher, configuration, instance, secretKey, logger)
		if err != nil {
			t.Fatal(err)
		}
		public := httptest.NewServer(front)
		var once sync.Once
		stop := func() {
			once.Do(func() {
				public.Close()
				if err := service.Close(); err != nil {
					t.Error(err)
				}
			})
		}
		return service, publisher, public.URL, stop
	}

	var reportLogs bytes.Buffer
	service, publisher, publicURL, stop := start(slog.New(slog.NewTextHandler(&reportLogs, nil)))
	defer func() { stop() }()

	recorded, _, err := service.Create(ctx, projectID, "orphan-report-recorded", containerpublish.Request{
		Name: "recorded", Image: images.ContainerHTTP, Port: 8080, Hostname: "recorded.localhost",
		CPUMillis: 500, MemoryBytes: 128 << 20, User: "101:101",
	})
	if err != nil {
		t.Fatal(err)
	}
	publicClient := &http.Client{Timeout: 10 * time.Second}
	t.Cleanup(publicClient.CloseIdleConnections)
	getPublic := func(host string) (int, string) {
		t.Helper()
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, publicURL+"/", nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Host = host
		response, err := publicClient.Do(request)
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
	assertRecordedReachable := func() {
		t.Helper()
		status, body := getPublic("recorded.localhost")
		if status != http.StatusOK || !strings.Contains(strings.ToLower(body), "nginx") {
			t.Fatalf("recorded container: HTTP %d %q", status, body)
		}
	}
	assertRecordedReachable()

	adapter, err := containers.New(ctx, docker)
	if err != nil {
		t.Fatal(err)
	}
	createOrphan := func(environment, projectLabel string) (containers.Container, containers.Ownership) {
		t.Helper()
		ownership := containers.Ownership{
			Environment: environment, Project: projectLabel,
			Resource: uuid.NewString(), Generation: 3,
		}
		created, err := adapter.Create(ctx, containers.Spec{
			Ownership: ownership, Image: images.ContainerHTTP, User: "1000:1000",
			Port: 8080, Access: containers.AccessPublished,
			Limits: containers.Limits{CPUMillis: 100, MemoryBytes: 64 << 20, PIDs: 64, OpenFiles: 128},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := adapter.Start(ctx, ownership, created.ID); err != nil {
			t.Fatal(err)
		}
		return created, ownership
	}
	running, runningOwnership := createOrphan(instance, project.ID)
	stopped, stoppedOwnership := createOrphan(instance, project.ID)
	if err := adapter.Stop(ctx, stoppedOwnership, stopped.ID); err != nil {
		t.Fatal(err)
	}
	invalid, _ := createOrphan(instance, "not-a-uuid")
	other, _ := createOrphan(instance+"-other", project.ID)

	var recordedRoute database.ProjectRoute
	if err := store.DB.WithContext(ctx).
		Where("project_id = ? AND resource = ?", project.ID, recorded.Container.ID.String()).
		Take(&recordedRoute).Error; err != nil {
		t.Fatal(err)
	}
	staleRoute := database.ProjectRoute{
		ID: uuid.NewString(), ProjectID: project.ID, Resource: runningOwnership.Resource,
		Host: "orphan.localhost", PathPrefix: "/", Target: "http://127.0.0.1:1",
	}
	publishStaleRoute := func() {
		t.Helper()
		if _, err := store.ReplaceProjectRoutes(ctx, project.ID, []database.ProjectRoute{recordedRoute, staleRoute}); err != nil {
			t.Fatal(err)
		}
		if _, err := publisher.Sync(ctx); err != nil {
			t.Fatal(err)
		}
	}
	publishStaleRoute()

	orphans, err := service.ReportOrphans(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(orphans) != 3 {
		t.Fatalf("orphans = %+v, want the running, stopped and invalid-label containers", orphans)
	}
	byDockerID := make(map[string]containerpublish.Orphan, len(orphans))
	for _, orphan := range orphans {
		byDockerID[orphan.DockerContainerID] = orphan
	}
	if orphan, found := byDockerID[running.ID]; !found || orphan.State != "running" || orphan.Error != "" {
		t.Fatalf("running orphan = %+v, found=%t", orphan, found)
	}
	if orphan, found := byDockerID[stopped.ID]; !found || orphan.State != "exited" || orphan.Error != "" {
		t.Fatalf("stopped orphan = %+v, found=%t", orphan, found)
	}
	if orphan, found := byDockerID[invalid.ID]; !found || !strings.Contains(orphan.Error, "not a UUID") {
		t.Fatalf("invalid-label orphan = %+v, found=%t", orphan, found)
	}
	if _, found := byDockerID[other.ID]; found {
		t.Fatal("another environment's container was reported")
	}
	if _, found := byDockerID[recorded.Execution.DockerContainerID]; found {
		t.Fatal("recorded container was reported as an orphan")
	}
	var routeCount int64
	if err := store.DB.Model(&database.ProjectRoute{}).
		Where("project_id = ? AND resource = ?", project.ID, runningOwnership.Resource).
		Count(&routeCount).Error; err != nil {
		t.Fatal(err)
	}
	if routeCount != 0 {
		t.Fatalf("orphan route rows = %d, want 0", routeCount)
	}
	if err := store.DB.Model(&database.ProjectRoute{}).
		Where("project_id = ? AND resource = ?", project.ID, recorded.Container.ID.String()).
		Count(&routeCount).Error; err != nil {
		t.Fatal(err)
	}
	if routeCount != 1 {
		t.Fatalf("recorded route rows = %d, want 1", routeCount)
	}
	if _, err := docker.ContainerInspect(ctx, running.ID, client.ContainerInspectOptions{}); err != nil {
		t.Fatalf("orphan container was removed by the report: %v", err)
	}
	if _, err := docker.ContainerInspect(ctx, other.ID, client.ContainerInspectOptions{}); err != nil {
		t.Fatalf("another environment's container was removed: %v", err)
	}
	assertRecordedReachable()
	logs := reportLogs.String()
	for _, containerID := range []string{running.ID, stopped.ID, invalid.ID} {
		if !strings.Contains(logs, "managed container has no resource record") ||
			!strings.Contains(logs, containerID) {
			t.Fatalf("report for container %s missing from logs:\n%s", containerID, logs)
		}
	}
	if strings.Contains(logs, other.ID) {
		t.Fatalf("another environment's container appeared in logs:\n%s", logs)
	}

	// Restart the controller with the stale route restored. Startup must report
	// and isolate the orphan before the new Gateway serves requests.
	publishStaleRoute()
	stop()
	var startupLogs bytes.Buffer
	_, restartedPublisher, restartedURL, stopRestarted := start(slog.New(slog.NewTextHandler(&startupLogs, nil)))
	defer func() { stopRestarted() }()
	if _, err := restartedPublisher.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.Model(&database.ProjectRoute{}).
		Where("project_id = ? AND resource = ?", project.ID, runningOwnership.Resource).
		Count(&routeCount).Error; err != nil {
		t.Fatal(err)
	}
	if routeCount != 0 {
		t.Fatalf("orphan route rows after restart = %d, want 0", routeCount)
	}
	if err := store.DB.Model(&database.ProjectRoute{}).
		Where("project_id = ? AND resource = ?", project.ID, recorded.Container.ID.String()).
		Count(&routeCount).Error; err != nil {
		t.Fatal(err)
	}
	if routeCount != 1 {
		t.Fatalf("recorded route rows after restart = %d, want 1", routeCount)
	}
	publicURL = restartedURL
	assertRecordedReachable()
	if logs := startupLogs.String(); !strings.Contains(logs, "managed container has no resource record") ||
		!strings.Contains(logs, running.ID) {
		t.Fatalf("startup report missing from logs:\n%s", logs)
	}
}
