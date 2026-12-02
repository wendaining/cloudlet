package containerpublish

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/operations"
)

const (
	// cancelPollInterval is how often a cancellation waits for the target
	// operation to reach a terminal outcome.
	cancelPollInterval = 100 * time.Millisecond
	// cancelWaitTimeout bounds how long one cancellation request waits for the
	// target creation to finish its cleanup. It is longer than the readiness
	// deadline because Docker cleanup runs after the canceled start returns.
	cancelWaitTimeout = 60 * time.Second
	// cancelFinishTimeout bounds the bookkeeping writes after the target
	// operation reached a terminal outcome.
	cancelFinishTimeout = 10 * time.Second

	createOperationPrefix = "container.create:"
	cancelOperationPrefix = "container.cancel:"
)

var (
	// ErrStartCanceled is the failure reason recorded when a user cancels a
	// container start that has not become ready yet.
	ErrStartCanceled = errors.New("容器启动操作已取消")
	// ErrCancelNotStartable rejects cancellation of any operation other than an
	// in-progress container creation.
	ErrCancelNotStartable = errors.New("只有尚未就绪的容器启动操作可以取消")
	// ErrCancelTimeout reports that the target creation did not reach a
	// terminal outcome before the cancellation deadline.
	ErrCancelTimeout = errors.New("等待容器启动操作结束超时")
	// ErrCancelFailed marks a cancellation that could not be completed. The
	// original message is kept in RecordedCancelFailure.
	ErrCancelFailed = errors.New("容器启动取消失败")
)

// RecordedCancelFailure replays a failed cancellation for a repeated
// idempotency key. The original message is preserved.
type RecordedCancelFailure struct {
	Failure string
}

func (e *RecordedCancelFailure) Error() string { return e.Failure }

func (e *RecordedCancelFailure) Unwrap() error { return ErrCancelFailed }

// CancelResult is the durable result of one cancellation request. Operation is
// the cancellation operation, Target is the canceled container creation and
// Container is the creation's container when an execution record exists.
type CancelResult struct {
	Operation operations.Operation
	Target    operations.Operation
	Container database.Container
	Execution database.ContainerExecution
}

// startCancellations tracks the cancellation functions of container creations
// that hold the service lock. It never takes the service lock, so a cancel
// request can signal a creation that is still preparing or waiting for
// readiness. A cancellation that arrives before the creation installed its
// function is remembered until the creation checks it.
type startCancellations struct {
	mu      sync.Mutex
	active  map[uuid.UUID]context.CancelCauseFunc
	pending map[uuid.UUID]struct{}
}

func newStartCancellations() *startCancellations {
	return &startCancellations{
		active:  make(map[uuid.UUID]context.CancelCauseFunc),
		pending: make(map[uuid.UUID]struct{}),
	}
}

// install registers the cancellation function of one creation and reports
// whether a cancellation arrived before it was registered.
func (c *startCancellations) install(operationID uuid.UUID, cancel context.CancelCauseFunc) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.active[operationID] = cancel
	if _, pending := c.pending[operationID]; pending {
		delete(c.pending, operationID)
		return true
	}
	return false
}

// remove forgets one creation. It also drops a pending marker so a signal that
// arrived after the creation stopped accepting cancellation does not leak.
func (c *startCancellations) remove(operationID uuid.UUID) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.active, operationID)
	delete(c.pending, operationID)
}

// signal cancels a registered creation. It reports false when the creation has
// not installed its cancellation function yet and records a pending marker.
func (c *startCancellations) signal(operationID uuid.UUID) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	cancel, registered := c.active[operationID]
	if registered {
		c.mu.Unlock()
		cancel(ErrStartCanceled)
		return true
	}
	c.pending[operationID] = struct{}{}
	c.mu.Unlock()
	return false
}

// clearPending drops a marker written for a creation that already recorded an
// execution and therefore cannot observe a new pending cancellation.
func (c *startCancellations) clearPending(operationID uuid.UUID) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.pending, operationID)
}

func validateCancelRequest(projectID, operationID uuid.UUID, key string) error {
	if projectID == uuid.Nil || operationID == uuid.Nil ||
		len(key) > 256 || strings.TrimSpace(key) == "" || strings.ContainsRune(key, 0) || !utf8.ValidString(key) {
		return fmt.Errorf("取消容器启动需要项目、操作与 Idempotency-Key: %w", fs.ErrInvalid)
	}
	return nil
}

// cancelTargetState classifies one target operation. Only a container creation
// can be canceled; a creation that already reached a terminal outcome is
// reported as terminal so the request returns its current result.
func cancelTargetState(target operations.Operation) (terminal bool, err error) {
	if !strings.HasPrefix(target.Action, createOperationPrefix) {
		return false, ErrCancelNotStartable
	}
	return target.Outcome != operations.InProgress, nil
}

// CancelContainerStart cancels an in-progress container creation and waits
// until its cleanup recorded a terminal operation. It does not take the service
// lock: the creation owns that lock and performs the actual Docker cleanup in
// its deferred path. Cancelling an already terminal target returns its current
// state; cancelling a non-creation operation is a conflict.
func (s *Service) CancelContainerStart(ctx context.Context, projectID, operationID uuid.UUID, key string) (result CancelResult, err error) {
	if err := validateCancelRequest(projectID, operationID, key); err != nil {
		return result, err
	}
	target, err := s.operations.Get(ctx, projectID, operationID)
	if err != nil {
		return result, err
	}
	result.Target = target
	op, fresh, err := s.operations.Register(ctx, operations.Registration{
		ProjectID: projectID, Action: cancelOperationPrefix + operationID.String(),
		IdempotencyKey: key, RequestFingerprint: operationID.String(),
	})
	if err != nil {
		return result, err
	}
	result.Operation = op
	if !fresh {
		switch op.Outcome {
		case operations.Succeeded:
			result = s.loadCancelContainer(ctx, result)
			return result, nil
		case operations.Failed:
			failure, found, lookupErr := s.store.ContainerOperationFailure(ctx, projectID, op.ID)
			if lookupErr != nil {
				return result, lookupErr
			}
			if found {
				return result, &RecordedCancelFailure{Failure: failure}
			}
			return result, ErrCancelFailed
		}
	}

	terminal, stateErr := cancelTargetState(target)
	if stateErr != nil {
		return result, s.failCancel(ctx, &result, stateErr)
	}
	result = s.loadCancelContainer(ctx, result)
	if terminal {
		s.starts.remove(operationID)
		return result, s.finishCancel(ctx, &result, operations.Succeeded, nil)
	}
	// The waiting context survives a client disconnect: the cancellation was
	// accepted and the platform still has to confirm that cleanup released the
	// reservation. It respects controller shutdown and has its own deadline.
	waitCtx, stopWait := context.WithCancelCause(context.WithoutCancel(ctx))
	defer stopWait(nil)
	timer := time.AfterFunc(cancelWaitTimeout, func() { stopWait(ErrCancelTimeout) })
	defer timer.Stop()
	stopControl := context.AfterFunc(s.controlContext, func() { stopWait(context.Cause(s.controlContext)) })
	defer stopControl()

	if !s.starts.signal(operationID) && result.Container.ID != uuid.Nil {
		// The creation already recorded its execution, so it either installed
		// its function or has stopped accepting cancellation.
		s.starts.clearPending(operationID)
	}

	waited, err := waitForOperation(waitCtx, cancelPollInterval, func(ctx context.Context) (operations.Operation, error) {
		return s.operations.Get(ctx, projectID, operationID)
	})
	if err != nil {
		// The wait ended before the creation installed a cancellation function
		// or before its cleanup finished. Drop a marker that no creation will
		// observe; a registered function stays so a later cancel can still
		// signal the running creation.
		s.starts.clearPending(operationID)
		if errors.Is(err, ErrCancelTimeout) {
			return result, s.failCancel(ctx, &result, ErrCancelTimeout)
		}
		return result, err
	}
	result.Target = waited
	result = s.loadCancelContainer(context.WithoutCancel(ctx), result)
	s.starts.remove(operationID)
	return result, s.finishCancel(ctx, &result, operations.Succeeded, nil)
}

// loadCancelContainer attaches the candidate execution of the target operation
// when one exists. A creation that has not written an execution yet has no
// container to return.
func (s *Service) loadCancelContainer(ctx context.Context, result CancelResult) CancelResult {
	container, execution, err := s.store.ContainerByOperation(ctx, result.Target.ProjectID, result.Target.ID)
	if err != nil {
		return result
	}
	result.Container, result.Execution = container, execution
	return result
}

// finishCancel records the terminal outcome of the cancellation operation. The
// bookkeeping uses a context independent of the canceled request so a client
// disconnect cannot leave the operation in progress.
func (s *Service) finishCancel(ctx context.Context, result *CancelResult, outcome operations.Outcome, cause error) error {
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cancelFinishTimeout)
	defer cancel()
	if outcome == operations.Failed {
		if err := s.store.RecordContainerOperationFailure(finishCtx, result.Operation.ProjectID, result.Operation.ID, cause); err != nil {
			return errors.Join(cause, err)
		}
	}
	op, err := s.operations.Advance(finishCtx, result.Operation.ProjectID, result.Operation.ID, result.Operation.Phase,
		operations.Progress{Phase: result.Operation.Phase, Outcome: outcome})
	if err != nil {
		// A concurrent request with the same idempotency key may have finished
		// this cancellation first. Report the durable terminal state instead of
		// failing the duplicate.
		if errors.Is(err, operations.ErrStateConflict) {
			current, readErr := s.operations.Get(finishCtx, result.Operation.ProjectID, result.Operation.ID)
			if readErr == nil && current.Outcome == outcome {
				result.Operation = current
				return cause
			}
		}
		return errors.Join(cause, err)
	}
	result.Operation = op
	return cause
}

// failCancel records a definite cancellation failure and moves the
// cancellation operation to its failed terminal state.
func (s *Service) failCancel(ctx context.Context, result *CancelResult, cause error) error {
	return s.finishCancel(ctx, result, operations.Failed, cause)
}

// startFailureCause replaces a generic context cancellation with the explicit
// user cancellation reason. Other failures keep their original cause.
func startFailureCause(ctx context.Context, err error) error {
	if errors.Is(context.Cause(ctx), ErrStartCanceled) {
		return ErrStartCanceled
	}
	return err
}

// waitForOperation polls one operation until it leaves the in-progress state.
// It checks immediately, then every interval, and returns the context cause
// when the wait context ends first.
func waitForOperation(ctx context.Context, interval time.Duration, get func(context.Context) (operations.Operation, error)) (operations.Operation, error) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		op, err := get(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return op, context.Cause(ctx)
			}
			return op, err
		}
		if op.Outcome != operations.InProgress {
			return op, nil
		}
		select {
		case <-ctx.Done():
			return op, context.Cause(ctx)
		case <-ticker.C:
		}
	}
}
