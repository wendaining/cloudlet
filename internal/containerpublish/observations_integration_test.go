//go:build integration

package containerpublish_test

import (
	"context"
	"log/slog"
	"os/exec"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/moby/moby/client"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/containerpublish"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/gateway"
	"github.com/wendaining/cloudlet/internal/routes"
)

// TestContainerEventObservation verifies that a real Docker stop event updates
// the recorded Docker state, and that reconciliation after a simulated event
// disconnect observes the same exit again. The lifecycle state stays running,
// as #120 only maintains the observed Docker state; restart policy is a later
// task.
func TestContainerEventObservation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()

	images := readContainerImages(t)
	platform, err := postgres.Run(ctx, images.Postgres,
		postgres.WithDatabase("cloudlet"), postgres.WithUsername("cloudlet"),
		postgres.WithPassword("container-observation-password"),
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

	instance := "observation-" + uuid.NewString()[:8]
	configuration := config.ContainerRuntime{
		HostID:       "observation-host-" + uuid.NewString()[:8],
		HostBudget:   config.ResourceBudget{CPUMillis: 4000, MemoryBytes: 4 << 30, Instances: 4},
		ProjectQuota: config.ResourceBudget{CPUMillis: 4000, MemoryBytes: 4 << 30, Instances: 4},
	}
	t.Cleanup(func() {
		cleanupCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		cleanContainers(t, cleanupCtx, docker, instance)
	})

	const email = "observation-owner@cloudlet.local"
	const password = "container-observation-owner-password"
	if err := store.SeedUser(ctx, email, password); err != nil {
		t.Fatal(err)
	}
	owner, err := store.Authenticate(ctx, email, password)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, owner.ID, "Container observation")
	if err != nil {
		t.Fatal(err)
	}
	projectID := uuid.MustParse(project.ID)

	front, err := gateway.NewHandler(config.Config{
		APIAddress: "127.0.0.1:0", GatewayAddress: "127.0.0.1:0",
	}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	publisher, err := routes.NewPublisher(store, front)
	if err != nil {
		t.Fatal(err)
	}
	service, err := containerpublish.NewService(ctx, store, docker, publisher, configuration, instance, make([]byte, 32), slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := service.Close(); err != nil {
			t.Error(err)
		}
	})

	created, _, err := service.Create(ctx, projectID, "observation-create", containerpublish.Request{
		Name: "web", Image: images.ContainerHTTP, Port: 8080,
		Hostname:  "observation-" + uuid.NewString()[:8] + ".localhost",
		CPUMillis: 500, MemoryBytes: 128 << 20, User: "101:101",
	})
	if err != nil {
		t.Fatal(err)
	}
	if output, err := exec.CommandContext(ctx, "docker", "stop", created.Execution.DockerContainerID).CombinedOutput(); err != nil {
		t.Fatalf("stop container outside the platform: %v\n%s", err, output)
	}
	listed, err := service.List(ctx, projectID)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].Container.State != "active" ||
		listed[0].Execution.State != "running" || listed[0].ActualState != containerpublish.ActualStateExited {
		t.Fatalf("listed container after outside stop = %+v", listed)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		var execution database.ContainerExecution
		if err := store.DB.Where("id = ?", created.Execution.ID).Take(&execution).Error; err != nil {
			t.Fatal(err)
		}
		if execution.ObservedState == database.ContainerObservedExited {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("event observed state = %q, want exited", execution.ObservedState)
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Simulate an event missed while the stream was disconnected, then let the
	// reconnect reconciliation observe the exited container again.
	if err := store.DB.Exec(
		"UPDATE container_executions SET observed_state = 'running', observed_at = NULL, observation_version = observation_version + 1 WHERE id = ?",
		created.Execution.ID,
	).Error; err != nil {
		t.Fatal(err)
	}
	if err := service.ReconcileObservations(ctx); err != nil {
		t.Fatal(err)
	}
	var execution database.ContainerExecution
	if err := store.DB.Where("id = ?", created.Execution.ID).Take(&execution).Error; err != nil {
		t.Fatal(err)
	}
	if execution.ObservedState != database.ContainerObservedExited || execution.ObservedAt == nil {
		t.Fatalf("reconciled observation = %q/%v, want exited with a time", execution.ObservedState, execution.ObservedAt)
	}
	if execution.State != "running" {
		t.Fatalf("event observation changed the lifecycle state to %q", execution.State)
	}
	if err := service.Delete(ctx, projectID, created.Container.ID, "observation-cleanup"); err != nil {
		t.Fatal(err)
	}
}
