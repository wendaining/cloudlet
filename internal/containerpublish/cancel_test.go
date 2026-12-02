package containerpublish

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/operations"
)

func TestValidateCancelRequest(t *testing.T) {
	projectID, operationID := uuid.New(), uuid.New()
	if err := validateCancelRequest(projectID, operationID, "cancel-key"); err != nil {
		t.Fatalf("valid request: %v", err)
	}
	tests := map[string]struct {
		projectID, operationID uuid.UUID
		key                    string
	}{
		"missing project": {operationID: operationID, key: "key"},
		"missing operation": {
			projectID: projectID, key: "key",
		},
		"missing key":        {projectID: projectID, operationID: operationID},
		"blank key":          {projectID: projectID, operationID: operationID, key: "  "},
		"key with NUL":       {projectID: projectID, operationID: operationID, key: "bad\x00key"},
		"invalid UTF-8 key":  {projectID: projectID, operationID: operationID, key: string([]byte{0xff})},
		"key over 256 bytes": {projectID: projectID, operationID: operationID, key: string(make([]byte, 257))},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if err := validateCancelRequest(test.projectID, test.operationID, test.key); !errors.Is(err, fs.ErrInvalid) {
				t.Fatalf("validation returned %v", err)
			}
		})
	}
}

func TestCancelTargetState(t *testing.T) {
	tests := map[string]struct {
		action   string
		outcome  operations.Outcome
		terminal bool
		wantErr  error
	}{
		"in-progress creation": {action: "container.create:web", outcome: operations.InProgress},
		"succeeded creation":   {action: "container.create:web", outcome: operations.Succeeded, terminal: true},
		"failed creation":      {action: "container.create:web", outcome: operations.Failed, terminal: true},
		"stop operation":       {action: "container.stop:" + uuid.NewString(), outcome: operations.InProgress, wantErr: ErrCancelNotStartable},
		"restart operation":    {action: "container.restart:" + uuid.NewString(), outcome: operations.Failed, wantErr: ErrCancelNotStartable},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			terminal, err := cancelTargetState(operations.Operation{
				Registration: operations.Registration{Action: test.action},
				Progress:     operations.Progress{Outcome: test.outcome},
			})
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("error = %v, want %v", err, test.wantErr)
			}
			if terminal != test.terminal {
				t.Fatalf("terminal = %t, want %t", terminal, test.terminal)
			}
		})
	}
}

func TestStartCancellationsSignalsRegisteredCreation(t *testing.T) {
	cancellations := newStartCancellations()
	operationID := uuid.New()
	var cause error
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	cancellations.install(operationID, func(err error) {
		cause = err
		cancel(err)
	})
	if !cancellations.signal(operationID) {
		t.Fatal("registered creation was not signaled")
	}
	if !errors.Is(cause, ErrStartCanceled) {
		t.Fatalf("cancel cause = %v", cause)
	}
	if !errors.Is(context.Cause(ctx), ErrStartCanceled) {
		t.Fatalf("context cause = %v", context.Cause(ctx))
	}
}

func TestStartCancellationsRemembersPendingSignal(t *testing.T) {
	cancellations := newStartCancellations()
	operationID := uuid.New()
	if cancellations.signal(operationID) {
		t.Fatal("unregistered creation reported as signaled")
	}
	var cause error
	if !cancellations.install(operationID, func(err error) { cause = err }) {
		t.Fatal("pending cancellation was not reported on install")
	}
	if cause != nil {
		t.Fatalf("install invoked the cancellation function: %v", cause)
	}
	// The creation itself checks the returned pending flag and cancels. A
	// second signal must reach the now registered function.
	if !cancellations.signal(operationID) {
		t.Fatal("installed creation was not signaled")
	}
	if !errors.Is(cause, ErrStartCanceled) {
		t.Fatalf("cancel cause = %v", cause)
	}
}

func TestStartCancellationsRemoveClearsPending(t *testing.T) {
	cancellations := newStartCancellations()
	operationID := uuid.New()
	cancellations.signal(operationID)
	cancellations.remove(operationID)
	var cause error
	if cancellations.install(operationID, func(err error) { cause = err }) {
		t.Fatal("removed pending marker was reported on install")
	}
	if cause != nil {
		t.Fatalf("removed marker invoked cancellation: %v", cause)
	}
}

func TestStartCancellationsClearPending(t *testing.T) {
	cancellations := newStartCancellations()
	operationID := uuid.New()
	cancellations.signal(operationID)
	cancellations.clearPending(operationID)
	var cause error
	if cancellations.install(operationID, func(err error) { cause = err }) {
		t.Fatal("cleared pending marker was reported on install")
	}
	if cause != nil {
		t.Fatalf("cleared marker invoked cancellation: %v", cause)
	}
}

func TestStartFailureCause(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(ErrStartCanceled)
	if cause := startFailureCause(ctx, context.Canceled); !errors.Is(cause, ErrStartCanceled) {
		t.Fatalf("canceled start cause = %v", cause)
	}
	plain, plainCancel := context.WithCancel(context.Background())
	plainCancel()
	original := fmt.Errorf("wait for readiness: %w", context.Canceled)
	if cause := startFailureCause(plain, original); cause != original {
		t.Fatalf("plain cancellation cause = %v, want original error", cause)
	}
}

func TestWaitForOperationReturnsImmediatelyForTerminalTarget(t *testing.T) {
	var calls atomic.Int32
	op, err := waitForOperation(context.Background(), time.Hour, func(context.Context) (operations.Operation, error) {
		calls.Add(1)
		return operations.Operation{Progress: operations.Progress{Outcome: operations.Succeeded}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if op.Outcome != operations.Succeeded || calls.Load() != 1 {
		t.Fatalf("terminal target polled %d times, outcome %s", calls.Load(), op.Outcome)
	}
}

func TestWaitForOperationReturnsTerminalOutcome(t *testing.T) {
	operationID := uuid.New()
	var calls atomic.Int32
	get := func(context.Context) (operations.Operation, error) {
		if calls.Add(1) == 1 {
			return operations.Operation{ID: operationID, Progress: operations.Progress{Outcome: operations.InProgress}}, nil
		}
		return operations.Operation{ID: operationID, Progress: operations.Progress{Outcome: operations.Failed}}, nil
	}
	op, err := waitForOperation(context.Background(), time.Millisecond, get)
	if err != nil {
		t.Fatal(err)
	}
	if op.Outcome != operations.Failed {
		t.Fatalf("outcome = %s", op.Outcome)
	}
	if calls.Load() < 2 {
		t.Fatalf("operation polled %d times", calls.Load())
	}
}

func TestWaitForOperationReportsTimeoutCause(t *testing.T) {
	ctx, cancel := context.WithTimeoutCause(context.Background(), 20*time.Millisecond, ErrCancelTimeout)
	defer cancel()
	_, err := waitForOperation(ctx, time.Millisecond, func(context.Context) (operations.Operation, error) {
		return operations.Operation{Progress: operations.Progress{Outcome: operations.InProgress}}, nil
	})
	if !errors.Is(err, ErrCancelTimeout) {
		t.Fatalf("wait returned %v", err)
	}
}

func TestWaitForOperationPropagatesReadFailure(t *testing.T) {
	readErr := errors.New("database unavailable")
	_, err := waitForOperation(context.Background(), time.Millisecond, func(context.Context) (operations.Operation, error) {
		return operations.Operation{}, readErr
	})
	if !errors.Is(err, readErr) {
		t.Fatalf("wait returned %v", err)
	}
}
