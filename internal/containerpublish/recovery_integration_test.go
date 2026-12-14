//go:build integration

package containerpublish_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/google/uuid"
	"github.com/moby/moby/client"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/wendaining/cloudlet/internal/capacity"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/containerpublish"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/gateway"
	"github.com/wendaining/cloudlet/internal/operations"
	"github.com/wendaining/cloudlet/internal/routes"
)

// recoveryPlatform is one real PostgreSQL database and Docker engine shared by a
// recovery test and the controller restarts inside it.
type recoveryPlatform struct {
	ctx           context.Context
	store         *database.Store
	docker        *client.Client
	projectID     uuid.UUID
	configuration config.ContainerRuntime
	instance      string
	secretKey     []byte
	images        struct {
		Postgres      string `json:"postgres"`
		ContainerHTTP string `json:"container_http"`
	}
}

func newRecoveryPlatform(t *testing.T, ctx context.Context, maxRestarts, windowSeconds int64) *recoveryPlatform {
	t.Helper()
	images := readContainerImages(t)
	platform, err := postgres.Run(ctx, images.Postgres,
		postgres.WithDatabase("cloudlet"), postgres.WithUsername("cloudlet"),
		postgres.WithPassword("container-recovery-password"),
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
	instance := "recovery-" + uuid.NewString()[:8]
	configuration := config.ContainerRuntime{
		HostID:       "recovery-host-" + uuid.NewString()[:8],
		HostBudget:   config.ResourceBudget{CPUMillis: 4000, MemoryBytes: 4 << 30, Instances: 4},
		ProjectQuota: config.ResourceBudget{CPUMillis: 4000, MemoryBytes: 4 << 30, Instances: 4},
		RestartBudget: config.RestartBudget{
			MaxRestarts: maxRestarts, WindowSeconds: windowSeconds,
		},
	}
	t.Cleanup(func() {
		cleanupCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		cleanContainers(t, cleanupCtx, docker, instance)
	})
	email := "recovery-" + uuid.NewString()[:8] + "@cloudlet.local"
	const password = "container-recovery-owner-password"
	if err := store.SeedUser(ctx, email, password); err != nil {
		t.Fatal(err)
	}
	owner, err := store.Authenticate(ctx, email, password)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, owner.ID, "Container recovery")
	if err != nil {
		t.Fatal(err)
	}
	projectID := uuid.MustParse(project.ID)
	return &recoveryPlatform{
		ctx: ctx, store: store, docker: docker, projectID: projectID,
		configuration: configuration, instance: instance, secretKey: make([]byte, 32), images: images,
	}
}

func (p *recoveryPlatform) startService(t *testing.T) (*containerpublish.Service, string, func()) {
	t.Helper()
	front, err := gateway.NewHandler(config.Config{
		APIAddress: "127.0.0.1:0", GatewayAddress: "127.0.0.1:0",
	}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	publisher, err := routes.NewPublisher(p.store, front)
	if err != nil {
		t.Fatal(err)
	}
	service, err := containerpublish.NewService(p.ctx, p.store, p.docker, publisher, p.configuration, p.instance, p.secretKey, slog.Default())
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
	return service, public.URL, stop
}

func (p *recoveryPlatform) createCrashingContainer(t *testing.T, service *containerpublish.Service, name, hostname string, sleepSeconds int, withVolume bool) containerpublish.Result {
	t.Helper()
	request := containerpublish.Request{
		Name: name, Image: p.images.ContainerHTTP, Port: 8080, Hostname: hostname,
		CPUMillis: 500, MemoryBytes: 128 << 20, User: "101:101",
		Command: []string{"/bin/sh", "-c", fmt.Sprintf("nginx -g 'daemon off;' & sleep %d; kill -TERM $!; exit 1", sleepSeconds)},
	}
	if withVolume {
		request.DataVolume = &containerpublish.DataVolumeRequest{MountPath: "/data", Directory: "state"}
	}
	created, _, err := service.Create(p.ctx, p.projectID, "recovery-create-"+name, request)
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func waitRecoveryAttempts(t *testing.T, ctx context.Context, store *database.Store, projectID, containerID uuid.UUID, want int, timeout time.Duration) []database.ContainerRecoveryAttempt {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		var attempts []database.ContainerRecoveryAttempt
		if err := store.DB.WithContext(ctx).
			Where("project_id = ? AND container_id = ?", projectID, containerID).
			Order("started_at, id").Find(&attempts).Error; err != nil {
			t.Fatal(err)
		}
		terminal := len(attempts) >= want
		for _, attempt := range attempts {
			if attempt.Outcome == database.ContainerRecoveryInProgress {
				terminal = false
			}
		}
		if terminal {
			return attempts
		}
		if time.Now().After(deadline) {
			t.Fatalf("recovery attempts for container %s = %d, want %d terminal (last: %+v)", containerID, len(attempts), want, attempts)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func waitContainerState(t *testing.T, ctx context.Context, store *database.Store, projectID, containerID uuid.UUID, want string, timeout time.Duration) database.Container {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		var container database.Container
		if err := store.DB.WithContext(ctx).
			Where("project_id = ? AND id = ?", projectID, containerID).Take(&container).Error; err != nil {
			t.Fatal(err)
		}
		if container.State == want {
			return container
		}
		if time.Now().After(deadline) {
			t.Fatalf("container %s state = %q, want %q", containerID, container.State, want)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func waitDockerExited(t *testing.T, ctx context.Context, docker *client.Client, containerID string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		inspect, err := docker.ContainerInspect(ctx, containerID, client.ContainerInspectOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if inspect.Container.State != nil && !inspect.Container.State.Running {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("Docker container %s did not exit", containerID)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func publicStatus(t *testing.T, ctx context.Context, base, host string) int {
	t.Helper()
	client := &http.Client{Timeout: 5 * time.Second}
	t.Cleanup(client.CloseIdleConnections)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Host = host
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	return response.StatusCode
}

func projectUsage(t *testing.T, ctx context.Context, store *database.Store, projectID uuid.UUID) capacity.Resources {
	t.Helper()
	capacityStore, err := capacity.NewStore(store.DB)
	if err != nil {
		t.Fatal(err)
	}
	usage, err := capacityStore.ProjectUsage(ctx, projectID)
	if err != nil {
		t.Fatal(err)
	}
	return usage.Used
}

func volumeExists(t *testing.T, ctx context.Context, docker *client.Client, name string) bool {
	t.Helper()
	if name == "" {
		t.Fatal("volume name is empty")
	}
	_, err := docker.VolumeInspect(ctx, name, client.VolumeInspectOptions{})
	if cerrdefs.IsNotFound(err) {
		return false
	}
	if err != nil {
		t.Fatal(err)
	}
	return true
}

func containerExecutions(t *testing.T, ctx context.Context, store *database.Store, projectID, containerID uuid.UUID) []database.ContainerExecution {
	t.Helper()
	var executions []database.ContainerExecution
	if err := store.DB.WithContext(ctx).
		Where("project_id = ? AND container_id = ?", projectID, containerID).
		Order("generation").Find(&executions).Error; err != nil {
		t.Fatal(err)
	}
	return executions
}

func assertNoRecoveryBudget(t *testing.T, ctx context.Context, store *database.Store, projectID, containerID uuid.UUID) {
	t.Helper()
	_, found, err := store.ContainerRecoveryBudget(ctx, projectID, containerID)
	if err != nil {
		t.Fatal(err)
	}
	if found {
		t.Fatalf("container %s still has a recovery budget", containerID)
	}
}

// TestContainerRecoveryBudgetExhaustion drives a real crash loop until the
// configured budget is used. Each automatic recovery must create a new
// execution and Docker container, then the container must be marked failed with
// its route revoked, capacity released and data volume kept. A platform stop
// must not start another recovery.
func TestContainerRecoveryBudgetExhaustion(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
	defer cancel()
	platform := newRecoveryPlatform(t, ctx, 2, 120)
	service, publicURL, stop := platform.startService(t)
	defer stop()

	if err := platform.store.DB.Exec("INSERT INTO webhook_subscriptions(project_id,endpoint) VALUES(?,?)", platform.projectID, "https://receiver.invalid").Error; err != nil {
		t.Fatal(err)
	}
	const hostname = "recovery-exhaust.localhost"
	created := platform.createCrashingContainer(t, service, "exhaust", hostname, 6, true)
	if created.Execution.Generation != 1 {
		t.Fatalf("initial generation = %d", created.Execution.Generation)
	}
	if status := publicStatus(t, ctx, publicURL, hostname); status != http.StatusOK {
		t.Fatalf("initial public status = %d", status)
	}

	attempts := waitRecoveryAttempts(t, ctx, platform.store, platform.projectID, created.Container.ID, 2, 90*time.Second)
	failed := waitContainerState(t, ctx, platform.store, platform.projectID, created.Container.ID, "failed", 90*time.Second)
	var notifications int
	if err := platform.store.SQL.QueryRowContext(ctx, "SELECT count(*) FROM webhook_events WHERE kind='container.exited' AND resource=$1", created.Container.ID.String()).Scan(&notifications); err != nil {
		t.Fatal(err)
	}
	if notifications != 3 {
		t.Fatalf("exit events = %d, want 3", notifications)
	}
	if len(attempts) != 2 {
		t.Fatalf("recovery attempts = %d, want 2", len(attempts))
	}
	for index, attempt := range attempts {
		if attempt.Outcome != database.ContainerRecoverySucceeded {
			t.Fatalf("attempt %d outcome = %q", index+1, attempt.Outcome)
		}
		if attempt.Attempt != int64(index+1) {
			t.Fatalf("attempt number = %d, want %d", attempt.Attempt, index+1)
		}
		if attempt.NewExecutionID == nil || *attempt.NewExecutionID == attempt.OldExecutionID {
			t.Fatalf("attempt %d did not record a new execution: %+v", index+1, attempt)
		}
		if index > 0 && !attempt.WindowStartedAt.Equal(attempts[0].WindowStartedAt) {
			t.Fatalf("attempt %d window = %s, want %s", index+1, attempt.WindowStartedAt, attempts[0].WindowStartedAt)
		}
	}
	executions := containerExecutions(t, ctx, platform.store, platform.projectID, created.Container.ID)
	if len(executions) != 3 {
		t.Fatalf("executions = %d, want 3", len(executions))
	}
	for index, execution := range executions {
		if execution.Generation != uint64(index+1) {
			t.Fatalf("execution %d generation = %d", index, execution.Generation)
		}
		if execution.State != "failed" {
			t.Fatalf("execution generation %d state = %q, want failed", execution.Generation, execution.State)
		}
	}
	if failed.ActiveExecutionID != nil {
		t.Fatalf("failed container still has an active execution")
	}
	if !strings.Contains(failed.Failure, "预算") {
		t.Fatalf("container failure = %q, want the recovery budget reason", failed.Failure)
	}
	if status := publicStatus(t, ctx, publicURL, hostname); status != http.StatusNotFound {
		t.Fatalf("public status after exhaustion = %d, want 404", status)
	}
	if used := projectUsage(t, ctx, platform.store, platform.projectID); used != (capacity.Resources{}) {
		t.Fatalf("project capacity after exhaustion = %+v, want zero", used)
	}
	assertContainerCount(t, ctx, platform.docker, created.Container.ID, 0)
	if !volumeExists(t, ctx, platform.docker, created.Execution.VolumeName) {
		t.Fatalf("data volume %s was removed", created.Execution.VolumeName)
	}
	var operation struct {
		Outcome string `gorm:"column:outcome"`
		Failure string `gorm:"column:failure"`
	}
	if err := platform.store.DB.WithContext(ctx).Raw(`
		SELECT o.outcome, COALESCE(f.failure, '') AS failure
		FROM operations o LEFT JOIN container_operation_failures f ON f.operation_id = o.id
		WHERE o.project_id = ? AND o.action = ? ORDER BY o.created_at DESC LIMIT 1`,
		platform.projectID, "container.recover:"+created.Container.ID.String()).Scan(&operation).Error; err != nil {
		t.Fatal(err)
	}
	if operation.Outcome != "failed" || !strings.Contains(operation.Failure, "预算") {
		t.Fatalf("recovery operation = %+v", operation)
	}

	// The exhausted container must not create another execution.
	time.Sleep(2 * time.Second)
	after := waitRecoveryAttempts(t, ctx, platform.store, platform.projectID, created.Container.ID, 2, time.Second)
	if len(after) != 2 {
		t.Fatalf("attempts after exhaustion = %d, want 2", len(after))
	}
	assertContainerCount(t, ctx, platform.docker, created.Container.ID, 0)

	// A manual restart resets the budget and starts a new execution. Its next
	// crash must start a fresh window at attempt one, proving the reset while
	// keeping the old attempt history.
	restarted, err := service.Restart(ctx, platform.projectID, created.Container.ID, "manual-restart")
	if err != nil {
		t.Fatal(err)
	}
	if restarted.Execution.Generation != 4 || restarted.Container.State != "active" {
		t.Fatalf("restarted container = %s generation %d", restarted.Container.State, restarted.Execution.Generation)
	}
	assertNoRecoveryBudget(t, ctx, platform.store, platform.projectID, created.Container.ID)
	if history := waitRecoveryAttempts(t, ctx, platform.store, platform.projectID, created.Container.ID, 2, time.Second); len(history) != 2 {
		t.Fatalf("manual restart removed the attempt history: %d attempts", len(history))
	}
	attempts = waitRecoveryAttempts(t, ctx, platform.store, platform.projectID, created.Container.ID, 3, 60*time.Second)
	if attempts[2].Attempt != 1 || !attempts[2].WindowStartedAt.After(attempts[0].WindowStartedAt) {
		t.Fatalf("manual restart did not start a fresh budget window: %+v", attempts[2])
	}
	if attempts[2].Outcome != database.ContainerRecoverySucceeded {
		t.Fatalf("fresh-window recovery outcome = %q", attempts[2].Outcome)
	}

	// A platform stop must not trigger another recovery and resets the budget.
	stopped, err := service.Stop(ctx, platform.projectID, created.Container.ID, "manual-stop")
	if err != nil {
		t.Fatal(err)
	}
	if stopped.Container.State != "stopped" {
		t.Fatalf("stopped container state = %q", stopped.Container.State)
	}
	assertNoRecoveryBudget(t, ctx, platform.store, platform.projectID, created.Container.ID)
	time.Sleep(2 * time.Second)
	afterStop := waitRecoveryAttempts(t, ctx, platform.store, platform.projectID, created.Container.ID, 3, time.Second)
	if len(afterStop) != 3 {
		t.Fatalf("platform stop triggered %d recovery attempts, want 3", len(afterStop))
	}
	if state := waitContainerState(t, ctx, platform.store, platform.projectID, created.Container.ID, "stopped", time.Second); state.State != "stopped" {
		t.Fatalf("container state after stop = %q", state.State)
	}
	assertContainerCount(t, ctx, platform.docker, created.Container.ID, 0)
}

// TestContainerRecoverySurvivesControllerRestart stops the controller while a
// crash loop is running and restarts it after the container exited. The new
// controller must consume the same persisted budget, create exactly one new
// execution for the missed exit and reach the configured limit without
// resetting the window.
func TestContainerRecoverySurvivesControllerRestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
	defer cancel()
	platform := newRecoveryPlatform(t, ctx, 2, 120)
	service, publicURL, stop := platform.startService(t)
	defer func() { stop() }()

	const hostname = "recovery-restart.localhost"
	created := platform.createCrashingContainer(t, service, "restart", hostname, 6, false)
	first := waitRecoveryAttempts(t, ctx, platform.store, platform.projectID, created.Container.ID, 1, 60*time.Second)
	if first[0].Outcome != database.ContainerRecoverySucceeded || first[0].NewExecutionID == nil {
		t.Fatalf("first attempt = %+v", first[0])
	}
	executions := containerExecutions(t, ctx, platform.store, platform.projectID, created.Container.ID)
	if len(executions) != 2 || executions[1].State != "running" {
		t.Fatalf("executions after first recovery = %+v", executions)
	}
	secondDockerID := executions[1].DockerContainerID
	if status := publicStatus(t, ctx, publicURL, hostname); status != http.StatusOK {
		t.Fatalf("public status after first recovery = %d", status)
	}

	stop()
	waitDockerExited(t, ctx, platform.docker, secondDockerID, 30*time.Second)

	service, publicURL, stop = platform.startService(t)
	// NewService restores active executions synchronously, so the missed exit
	// must already be the second budgeted recovery.
	attempts := waitRecoveryAttempts(t, ctx, platform.store, platform.projectID, created.Container.ID, 2, 60*time.Second)
	if len(attempts) != 2 || attempts[1].Outcome != database.ContainerRecoverySucceeded {
		t.Fatalf("attempts after controller restart = %+v", attempts)
	}
	if !attempts[0].WindowStartedAt.Equal(attempts[1].WindowStartedAt) {
		t.Fatalf("controller restart reset the budget window: %s -> %s", attempts[0].WindowStartedAt, attempts[1].WindowStartedAt)
	}
	if attempts[1].OldExecutionID != executions[1].ID {
		t.Fatalf("second attempt old execution = %s, want %s", attempts[1].OldExecutionID, executions[1].ID)
	}
	if status := publicStatus(t, ctx, publicURL, hostname); status != http.StatusOK {
		t.Fatalf("public status after restart recovery = %d", status)
	}

	waitContainerState(t, ctx, platform.store, platform.projectID, created.Container.ID, "failed", 90*time.Second)
	final := containerExecutions(t, ctx, platform.store, platform.projectID, created.Container.ID)
	if len(final) != 3 {
		t.Fatalf("executions after exhaustion = %d, want 3", len(final))
	}
	for _, execution := range final {
		if execution.State != "failed" {
			t.Fatalf("execution generation %d state = %q", execution.Generation, execution.State)
		}
	}
	if used := projectUsage(t, ctx, platform.store, platform.projectID); used != (capacity.Resources{}) {
		t.Fatalf("project capacity after exhaustion = %+v", used)
	}
	if status := publicStatus(t, ctx, publicURL, hostname); status != http.StatusNotFound {
		t.Fatalf("public status after exhaustion = %d", status)
	}
	assertContainerCount(t, ctx, platform.docker, created.Container.ID, 0)
}

// TestContainerRecoveryFailureCleanup makes the replacement execution fail its
// HTTP readiness check. The failed recovery must remove the new container,
// release its capacity, keep the data volume and record the failure on the
// attempt, execution, container and operation.
func TestContainerRecoveryFailureCleanup(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	platform := newRecoveryPlatform(t, ctx, 2, 120)
	service, publicURL, stop := platform.startService(t)
	defer stop()

	const hostname = "recovery-readiness.localhost"
	created, _, err := service.Create(ctx, platform.projectID, "recovery-readiness-create", containerpublish.Request{
		Name: "readiness", Image: platform.images.ContainerHTTP, Port: 8080, Hostname: hostname,
		CPUMillis: 500, MemoryBytes: 128 << 20, User: "101:101",
		Command: []string{"/bin/sh", "-c",
			"if [ -f /data/state/fail ]; then exit 1; fi; touch /data/state/fail; nginx -g 'daemon off;' & sleep 2; kill -TERM $!; exit 1"},
		DataVolume: &containerpublish.DataVolumeRequest{MountPath: "/data", Directory: "state"},
	})
	if err != nil {
		t.Fatal(err)
	}
	attempts := waitRecoveryAttempts(t, ctx, platform.store, platform.projectID, created.Container.ID, 1, 60*time.Second)
	if len(attempts) != 1 || attempts[0].Outcome != database.ContainerRecoveryFailed {
		t.Fatalf("failed recovery attempts = %+v", attempts)
	}
	if attempts[0].NewExecutionID == nil {
		t.Fatal("failed attempt did not record the replacement execution")
	}
	if !strings.Contains(attempts[0].Failure, "就绪") && !strings.Contains(attempts[0].Failure, "not ready") {
		t.Fatalf("attempt failure = %q, want a readiness failure", attempts[0].Failure)
	}
	container := waitContainerState(t, ctx, platform.store, platform.projectID, created.Container.ID, "stopped", 30*time.Second)
	if container.Failure == "" {
		t.Fatal("container failure reason is empty")
	}
	executions := containerExecutions(t, ctx, platform.store, platform.projectID, created.Container.ID)
	if len(executions) != 2 || executions[1].ID != *attempts[0].NewExecutionID || executions[1].State != "failed" {
		t.Fatalf("executions after failed recovery = %+v", executions)
	}
	if executions[1].Failure == "" {
		t.Fatal("replacement execution failure reason is empty")
	}
	if used := projectUsage(t, ctx, platform.store, platform.projectID); used != (capacity.Resources{}) {
		t.Fatalf("project capacity after failed recovery = %+v", used)
	}
	if status := publicStatus(t, ctx, publicURL, hostname); status != http.StatusNotFound {
		t.Fatalf("public status after failed recovery = %d", status)
	}
	assertContainerCount(t, ctx, platform.docker, created.Container.ID, 0)
	if !volumeExists(t, ctx, platform.docker, created.Execution.VolumeName) {
		t.Fatalf("data volume %s was removed", created.Execution.VolumeName)
	}
	var failure string
	err = platform.store.DB.WithContext(ctx).Raw(`
		SELECT COALESCE(f.failure, '')
		FROM operations o LEFT JOIN container_operation_failures f ON f.operation_id = o.id
		WHERE o.project_id = ? AND o.action = ? ORDER BY o.created_at DESC LIMIT 1`,
		platform.projectID, "container.recover:"+created.Container.ID.String()).Row().Scan(&failure)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if failure == "" {
		t.Fatal("recovery operation failure reason is empty")
	}
	// A stopped container is not retried automatically.
	time.Sleep(2 * time.Second)
	after := waitRecoveryAttempts(t, ctx, platform.store, platform.projectID, created.Container.ID, 1, time.Second)
	if len(after) != 1 {
		t.Fatalf("failed recovery was retried: %d attempts", len(after))
	}
	// Deleting the container removes the budget and attempt history and the
	// preserved data volume.
	if err := service.Delete(ctx, platform.projectID, created.Container.ID, "delete-after-failure"); err != nil {
		t.Fatal(err)
	}
	assertNoRecoveryBudget(t, ctx, platform.store, platform.projectID, created.Container.ID)
	var attemptsLeft int64
	if err := platform.store.DB.WithContext(ctx).Model(&database.ContainerRecoveryAttempt{}).
		Where("container_id = ?", created.Container.ID).Count(&attemptsLeft).Error; err != nil {
		t.Fatal(err)
	}
	if attemptsLeft != 0 {
		t.Fatalf("container deletion kept %d recovery attempts", attemptsLeft)
	}
	if volumeExists(t, ctx, platform.docker, created.Execution.VolumeName) {
		t.Fatalf("container deletion kept data volume %s", created.Execution.VolumeName)
	}
}

// TestContainerRecoveryBudgetResetOnRecreate verifies that creating a container
// again with the same name after its budget was exhausted starts a fresh
// recovery window, so the first crash of the new execution is attempt one.
func TestContainerRecoveryBudgetResetOnRecreate(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	platform := newRecoveryPlatform(t, ctx, 1, 120)
	service, publicURL, stop := platform.startService(t)
	defer stop()

	const hostname = "recovery-recreate.localhost"
	created := platform.createCrashingContainer(t, service, "recreate", hostname, 4, false)
	first := waitRecoveryAttempts(t, ctx, platform.store, platform.projectID, created.Container.ID, 1, 60*time.Second)
	if first[0].Outcome != database.ContainerRecoverySucceeded {
		t.Fatalf("first recovery = %+v", first[0])
	}
	waitContainerState(t, ctx, platform.store, platform.projectID, created.Container.ID, "failed", 60*time.Second)
	if status := publicStatus(t, ctx, publicURL, hostname); status != http.StatusNotFound {
		t.Fatalf("public status after exhaustion = %d", status)
	}

	// The same request with a new idempotency key recreates the failed container
	// and must reset the consumed budget.
	recreated, _, err := service.Create(ctx, platform.projectID, "recovery-recreate-again", containerpublish.Request{
		Name: "recreate", Image: platform.images.ContainerHTTP, Port: 8080, Hostname: hostname,
		CPUMillis: 500, MemoryBytes: 128 << 20, User: "101:101",
		Command: []string{"/bin/sh", "-c", "nginx -g 'daemon off;' & sleep 4; kill -TERM $!; exit 1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if recreated.Container.ID != created.Container.ID || recreated.Execution.Generation != 3 {
		t.Fatalf("recreated container = %s generation %d", recreated.Container.ID, recreated.Execution.Generation)
	}
	assertNoRecoveryBudget(t, ctx, platform.store, platform.projectID, created.Container.ID)
	attempts := waitRecoveryAttempts(t, ctx, platform.store, platform.projectID, created.Container.ID, 2, 60*time.Second)
	if attempts[1].Attempt != 1 || !attempts[1].WindowStartedAt.After(attempts[0].WindowStartedAt) {
		t.Fatalf("same-name create did not start a fresh window: %+v", attempts[1])
	}
	if attempts[1].Outcome != database.ContainerRecoverySucceeded {
		t.Fatalf("fresh-window recovery outcome = %q", attempts[1].Outcome)
	}
	if _, err := service.Stop(ctx, platform.projectID, created.Container.ID, "recreate-stop"); err != nil {
		t.Fatal(err)
	}
}

// TestContainerRecoveryFinalizesStaleLifecycleOperation verifies that an
// in-progress stop operation left by a controller crash does not block
// automatic recovery. It is finalized with a failure cause and the recovery
// still creates a new execution.
func TestContainerRecoveryFinalizesStaleLifecycleOperation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	platform := newRecoveryPlatform(t, ctx, 1, 120)
	service, _, stop := platform.startService(t)
	defer stop()

	created := platform.createCrashingContainer(t, service, "stale", "recovery-stale.localhost", 4, false)
	operationStore, err := operations.NewStore(platform.store.DB)
	if err != nil {
		t.Fatal(err)
	}
	stale, _, err := operationStore.Register(ctx, operations.Registration{
		ProjectID: platform.projectID, Action: "container.stop:" + created.Container.ID.String(),
		IdempotencyKey: "stale-stop", RequestFingerprint: created.Container.ID.String(),
	})
	if err != nil {
		t.Fatal(err)
	}
	attempts := waitRecoveryAttempts(t, ctx, platform.store, platform.projectID, created.Container.ID, 1, 60*time.Second)
	if attempts[0].Outcome != database.ContainerRecoverySucceeded {
		t.Fatalf("recovery with a stale lifecycle operation = %+v", attempts[0])
	}
	var outcome, failure string
	if err := platform.store.DB.WithContext(ctx).Raw(`
		SELECT o.outcome, COALESCE(f.failure, '') FROM operations o
		LEFT JOIN container_operation_failures f ON f.operation_id = o.id
		WHERE o.project_id = ? AND o.id = ?`, platform.projectID, stale.ID).Row().Scan(&outcome, &failure); err != nil {
		t.Fatal(err)
	}
	if outcome != string(operations.Failed) || !strings.Contains(failure, "陈旧") {
		t.Fatalf("stale lifecycle operation = %q %q", outcome, failure)
	}
	container := waitContainerState(t, ctx, platform.store, platform.projectID, created.Container.ID, "active", 10*time.Second)
	if container.ActiveExecutionID == nil || *container.ActiveExecutionID == created.Execution.ID {
		t.Fatalf("recovery did not activate a new execution: %+v", container)
	}
	if _, err := service.Stop(ctx, platform.projectID, created.Container.ID, "stale-stop-cleanup"); err != nil {
		t.Fatal(err)
	}
}

// TestContainerTakeoverFailsAbnormalExitWithoutBudget verifies that with
// automatic recovery disabled a controller restart records an abnormally exited
// container as failed instead of starting the crashed container in place.
func TestContainerTakeoverFailsAbnormalExitWithoutBudget(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	platform := newRecoveryPlatform(t, ctx, 0, 0)
	service, publicURL, stop := platform.startService(t)

	const hostname = "recovery-disabled.localhost"
	created := platform.createCrashingContainer(t, service, "disabled", hostname, 4, true)
	waitDockerExited(t, ctx, platform.docker, created.Execution.DockerContainerID, 30*time.Second)
	if status := publicStatus(t, ctx, publicURL, hostname); status != http.StatusOK {
		// The route is still published until the controller restarts; the
		// container is exited, so the gateway may return 502. Do not depend on
		// the exact upstream failure.
		t.Logf("public status before takeover = %d", status)
	}
	stop()
	service, publicURL, stop = platform.startService(t)
	defer stop()
	container := waitContainerState(t, ctx, platform.store, platform.projectID, created.Container.ID, "failed", 30*time.Second)
	if container.ActiveExecutionID != nil || !strings.Contains(container.Failure, "自动恢复已关闭") {
		t.Fatalf("container after disabled takeover = %+v", container)
	}
	if status := publicStatus(t, ctx, publicURL, hostname); status != http.StatusNotFound {
		t.Fatalf("public status after failed takeover = %d", status)
	}
	if used := projectUsage(t, ctx, platform.store, platform.projectID); used != (capacity.Resources{}) {
		t.Fatalf("project capacity after failed takeover = %+v", used)
	}
	assertContainerCount(t, ctx, platform.docker, created.Container.ID, 0)
	if !volumeExists(t, ctx, platform.docker, created.Execution.VolumeName) {
		t.Fatalf("data volume %s was removed", created.Execution.VolumeName)
	}
}
