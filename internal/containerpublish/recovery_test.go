package containerpublish

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/containers"
	"github.com/wendaining/cloudlet/internal/database"
)

func TestDecideRecoveryBudget(t *testing.T) {
	window := 300 * time.Second
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name      string
		max       int64
		window    time.Duration
		previous  *recoveryBudgetState
		now       time.Time
		allowed   bool
		exhausted bool
		used      int64
		attempt   int64
		windowAt  time.Time
	}{
		{
			name: "disabled", max: 0, window: window, now: start,
		},
		{
			name: "missing window starts the first attempt", max: 3, window: window, now: start,
			allowed: true, attempt: 1, windowAt: start,
		},
		{
			name: "second attempt keeps the window", max: 3, window: window,
			previous: &recoveryBudgetState{WindowStart: start, Attempts: 1},
			now:      start.Add(30 * time.Second),
			allowed:  true, used: 1, attempt: 2, windowAt: start,
		},
		{
			name: "last allowed attempt", max: 3, window: window,
			previous: &recoveryBudgetState{WindowStart: start, Attempts: 2},
			now:      start.Add(299 * time.Second),
			allowed:  true, used: 2, attempt: 3, windowAt: start,
		},
		{
			name: "attempt beyond the count is exhausted", max: 3, window: window,
			previous:  &recoveryBudgetState{WindowStart: start, Attempts: 3},
			now:       start.Add(299 * time.Second),
			exhausted: true, used: 3, windowAt: start,
		},
		{
			name: "future window from a clock rollback keeps its attempts", max: 3, window: window,
			previous: &recoveryBudgetState{WindowStart: start.Add(time.Minute), Attempts: 1},
			now:      start,
			allowed:  true, used: 1, attempt: 2, windowAt: start.Add(time.Minute),
		},
		{
			name: "exact window boundary starts a new window", max: 3, window: window,
			previous: &recoveryBudgetState{WindowStart: start, Attempts: 3},
			now:      start.Add(window),
			allowed:  true, attempt: 1, windowAt: start.Add(window),
		},
		{
			name: "expired window starts a new window", max: 3, window: window,
			previous: &recoveryBudgetState{WindowStart: start, Attempts: 2},
			now:      start.Add(window + time.Second),
			allowed:  true, attempt: 1, windowAt: start.Add(window + time.Second),
		},
		{
			name: "zero window cannot be used", max: 3, window: 0,
			previous: &recoveryBudgetState{WindowStart: start, Attempts: 1},
			now:      start,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			decision := decideRecoveryBudget(test.max, test.window, test.previous, test.now)
			if decision.Allowed != test.allowed || decision.Exhausted != test.exhausted {
				t.Fatalf("decision = %+v, want allowed=%t exhausted=%t", decision, test.allowed, test.exhausted)
			}
			if decision.Used != test.used || decision.Attempt != test.attempt {
				t.Fatalf("decision = %+v, want used=%d attempt=%d", decision, test.used, test.attempt)
			}
			if test.allowed && !decision.WindowStart.Equal(test.windowAt) {
				t.Fatalf("window start = %s, want %s", decision.WindowStart, test.windowAt)
			}
		})
	}
}

func TestAbnormalContainerExit(t *testing.T) {
	tests := []struct {
		name        string
		observation containers.Observation
		abnormal    bool
	}{
		{"running with an old exit code", containers.Observation{Status: "running", Running: true, ExitCode: 1}, false},
		{"normal completion", containers.Observation{Status: "exited", ExitCode: 0}, false},
		{"non-zero exit", containers.Observation{Status: "exited", ExitCode: 1}, true},
		{"signal exit", containers.Observation{Status: "exited", ExitCode: 143}, true},
		{"oom kill with zero code", containers.Observation{Status: "exited", ExitCode: 0, OOMKilled: true}, true},
		{"dead container", containers.Observation{Status: "dead", ExitCode: 137}, true},
		{"created", containers.Observation{Status: "created"}, false},
		{"paused", containers.Observation{Status: "paused"}, false},
		{"absent", containers.Observation{}, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := abnormalContainerExit(test.observation); got != test.abnormal {
				t.Fatalf("abnormalContainerExit(%+v) = %t, want %t", test.observation, got, test.abnormal)
			}
		})
	}
}

func TestRecoveryEligible(t *testing.T) {
	containerID := uuid.New()
	executionID := uuid.New()
	execution := database.ContainerExecution{
		ID: executionID, ContainerID: containerID, State: "running", DockerContainerID: "docker-1",
	}
	container := database.Container{
		ID: containerID, State: "active", ActiveExecutionID: &executionID,
	}
	exited := containers.Observation{ID: "docker-1", Status: "exited", ExitCode: 1}
	otherExecution := uuid.New()
	tests := []struct {
		name        string
		container   database.Container
		execution   database.ContainerExecution
		observation containers.Observation
		pending     bool
		eligible    bool
	}{
		{"active abnormal execution", container, execution, exited, false, true},
		{"user lifecycle pending", container, execution, exited, true, false},
		{"stopped container", database.Container{ID: containerID, State: "stopped", ActiveExecutionID: &executionID}, execution, exited, false, false},
		{"no active execution", database.Container{ID: containerID, State: "active"}, execution, exited, false, false},
		{"another active execution", database.Container{ID: containerID, State: "active", ActiveExecutionID: &otherExecution}, execution, exited, false, false},
		{"execution already failed", container, database.ContainerExecution{ID: executionID, ContainerID: containerID, State: "failed", DockerContainerID: "docker-1"}, exited, false, false},
		{"missing docker id", container, database.ContainerExecution{ID: executionID, ContainerID: containerID, State: "running"}, exited, false, false},
		{"observation of another container", container, execution, containers.Observation{ID: "docker-2", Status: "exited", ExitCode: 1}, false, false},
		{"observation without id", container, execution, containers.Observation{Status: "exited", ExitCode: 1}, false, false},
		{"running observation", container, execution, containers.Observation{ID: "docker-1", Status: "running", Running: true}, false, false},
		{"normal completion", container, execution, containers.Observation{ID: "docker-1", Status: "exited"}, false, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := recoveryEligible(test.container, test.execution, test.observation, test.pending); got != test.eligible {
				t.Fatalf("recoveryEligible = %t, want %t", got, test.eligible)
			}
		})
	}
}

func TestRecoveryFinalizeContextSurvivesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	finalize, done := recoveryFinalizeContext(ctx)
	defer done()
	if err := finalize.Err(); err != nil {
		t.Fatalf("finalize context is already cancelled: %v", err)
	}
}

func TestWaitRecoveryInterval(t *testing.T) {
	now := time.Now().UTC()
	if err := waitRecoveryInterval(context.Background(), now.Add(-time.Minute), now); err != nil {
		t.Fatalf("elapsed interval returned %v", err)
	}
	if err := waitRecoveryInterval(context.Background(), now.Add(time.Hour), now); err != nil {
		t.Fatalf("future interval returned %v", err)
	}
	start := time.Now()
	if err := waitRecoveryInterval(context.Background(), now, now); err != nil {
		t.Fatalf("wait returned %v", err)
	}
	if elapsed := time.Since(start); elapsed < recoveryMinInterval-time.Second/10 {
		t.Fatalf("wait returned after %s, want at least %s", elapsed, recoveryMinInterval)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := waitRecoveryInterval(ctx, now, now); err == nil {
		t.Fatal("cancelled wait returned nil")
	}
}
