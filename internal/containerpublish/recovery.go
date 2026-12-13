package containerpublish

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/containers"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/executions"
	"github.com/wendaining/cloudlet/internal/operations"
	"gorm.io/gorm"
)

const (
	// recoveryTimeout bounds one automatic recovery including readiness.
	recoveryTimeout = 3 * time.Minute
	// recoveryMinInterval is the shortest delay between two recovery attempts
	// of the same window. It keeps a crash loop observable and gives the host a
	// pause between attempts; the configured budget still bounds the total.
	recoveryMinInterval = time.Second
	// recoveryCleanupTimeout bounds the cleanup of the exited execution.
	recoveryCleanupTimeout = 30 * time.Second
)

// ErrRecoveryBudgetExhausted reports that a container exited abnormally after
// it already used every automatic recovery allowed in its current window.
var ErrRecoveryBudgetExhausted = errors.New("容器自动恢复预算已用尽")

// recoveryBudgetState is the persisted window read before an attempt.
type recoveryBudgetState struct {
	WindowStart time.Time
	Attempts    int64
}

// recoveryDecision is the result of applying the configured budget to the
// current time and persisted window.
type recoveryDecision struct {
	Allowed     bool
	Exhausted   bool
	Window      time.Duration
	WindowStart time.Time
	Used        int64
	Attempt     int64
}

// decideRecoveryBudget applies max_restarts and window_seconds to one
// container. A missing or expired window starts a new window with the first
// attempt. Reaching max_restarts inside the window exhausts the budget, while a
// window that expired since its first attempt allows a fresh one. The boundary
// is inclusive: an attempt at exactly window_started_at+window starts a new
// window.
func decideRecoveryBudget(maxRestarts int64, window time.Duration, previous *recoveryBudgetState, now time.Time) recoveryDecision {
	if maxRestarts <= 0 || window <= 0 {
		return recoveryDecision{}
	}
	now = now.UTC()
	if previous == nil || previous.WindowStart.IsZero() || !now.Before(previous.WindowStart.Add(window)) {
		return recoveryDecision{Allowed: true, Window: window, WindowStart: now, Attempt: 1}
	}
	if previous.Attempts >= maxRestarts {
		return recoveryDecision{Exhausted: true, Window: window, WindowStart: previous.WindowStart, Used: previous.Attempts}
	}
	return recoveryDecision{
		Allowed: true, Window: window, WindowStart: previous.WindowStart,
		Used: previous.Attempts, Attempt: previous.Attempts + 1,
	}
}

// abnormalContainerExit reports whether an observed execution ended in a way
// the platform treats as a crash. Only exited or dead containers qualify; a
// zero exit code without an OOM kill is a normal completion and is not
// restarted. OOM kills count even when Docker reports exit code zero.
func abnormalContainerExit(observation containers.Observation) bool {
	if observation.Running {
		return false
	}
	switch observation.Status {
	case database.ContainerObservedExited, database.ContainerObservedDead:
		return observation.ExitCode != 0 || observation.OOMKilled
	default:
		return false
	}
}

// recoveryEligible applies the state guards shared by Docker events and
// reconciliation. The execution must still be the running active execution of
// an active container, the observation must belong to that execution's Docker
// container and the exit must be abnormal. A user lifecycle operation waiting
// for the service lock also disables recovery.
func recoveryEligible(container database.Container, execution database.ContainerExecution, observed containers.Observation, userPending bool) bool {
	if userPending {
		return false
	}
	if container.State != "active" || container.ActiveExecutionID == nil || *container.ActiveExecutionID != execution.ID {
		return false
	}
	if execution.State != "running" || execution.DockerContainerID == "" {
		return false
	}
	if observed.ID == "" || observed.ID != execution.DockerContainerID {
		return false
	}
	return abnormalContainerExit(observed)
}

// beginUserLifecycle marks a user-initiated lifecycle operation as accepted
// before it waits for the service lock. Automatic recovery checks the marker, so
// a stop, restart or delete that is queued behind a running recovery does not
// let the recovery trigger first.
func (s *Service) beginUserLifecycle(containerID uuid.UUID) func() {
	s.pendingMu.Lock()
	if s.pending == nil {
		s.pending = make(map[uuid.UUID]int)
	}
	s.pending[containerID]++
	s.pendingMu.Unlock()
	return func() {
		s.pendingMu.Lock()
		s.pending[containerID]--
		if s.pending[containerID] <= 0 {
			delete(s.pending, containerID)
		}
		s.pendingMu.Unlock()
	}
}

func (s *Service) userLifecyclePending(containerID uuid.UUID) bool {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	return s.pending[containerID] > 0
}

// scheduleRecovery starts one background recovery for a container. Events and
// reconciliation only observe and decide; the recovery itself runs outside the
// event loop so a slow image pull or readiness wait cannot block event
// consumption. At most one recovery per container runs at a time. The context
// derives from the controller context, so Close cancels in-flight work and
// waits for it before releasing the controller lock.
func (s *Service) scheduleRecovery(container database.Container, execution database.ContainerExecution, observation containers.Observation) {
	s.recoveryMu.Lock()
	if s.recoveryInFlight == nil {
		s.recoveryInFlight = make(map[uuid.UUID]bool)
	}
	if s.recoveryInFlight[container.ID] {
		s.recoveryMu.Unlock()
		return
	}
	if s.controlContext == nil || s.controlContext.Err() != nil {
		s.recoveryMu.Unlock()
		return
	}
	s.recoveryInFlight[container.ID] = true
	s.recoveryWG.Add(1)
	s.recoveryMu.Unlock()
	go func() {
		defer s.recoveryWG.Done()
		defer func() {
			s.recoveryMu.Lock()
			delete(s.recoveryInFlight, container.ID)
			s.recoveryMu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(s.controlContext, recoveryTimeout)
		defer cancel()
		if err := s.recoverExitedContainer(ctx, container, execution, observation); err != nil && s.controlContext.Err() == nil {
			s.logger.Error("recover exited container",
				"container", container.ID, "execution", execution.ID, "error", err)
		}
	}()
}

// recoverExitedContainer applies the configured restart budget to one abnormal
// exit of an active container. It serializes with every lifecycle operation,
// re-reads the container and execution state and re-observes Docker before
// touching anything, so a stale or duplicated event cannot create a second
// execution. Each attempt consumes a persisted budget slot before cleanup and
// creates a new execution through the same admission, readiness and route path
// as a manual restart.
func (s *Service) recoverExitedContainer(ctx context.Context, container database.Container, execution database.ContainerExecution, observed containers.Observation) error {
	if container.ProjectID == uuid.Nil || container.ID == uuid.Nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, recoveryTimeout)
	defer cancel()
	if s.controlContext != nil {
		if err := s.Ready(ctx); err != nil {
			return fmt.Errorf("verify container controller ownership before recovery: %w", err)
		}
	}

	current, currentExecution, err := s.store.ContainerResult(ctx, container.ProjectID, container.ID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read container %s before recovery: %w", container.ID, err)
	}
	if !recoveryEligible(current, currentExecution, observed, s.userLifecyclePending(container.ID)) {
		return nil
	}
	observation, state, err := s.observeExecution(ctx, current, currentExecution)
	if err != nil {
		return fmt.Errorf("observe container %s before recovery: %w", container.ID, err)
	}
	if (state != ActualStateExited && state != ActualStateDead) || !abnormalContainerExit(observation) {
		return nil
	}
	s.notifyExit(ctx, current, currentExecution, observation)
	budget := s.configuration.RestartBudget
	if budget.MaxRestarts == 0 {
		return nil
	}
	// A live user operation either holds the service lock or has a pending
	// marker, so an in-progress stop/restart/delete without one is a leftover
	// from a controller that exited while the operation was running. Finalize it
	// with a failure cause instead of blocking automatic recovery forever.
	stale, err := s.store.InProgressContainerLifecycle(ctx, current.ProjectID, current.ID)
	if err != nil {
		return err
	}
	for _, operation := range stale {
		age := time.Since(operation.UpdatedAt)
		if age < 0 {
			age = 0
		}
		s.logger.Warn("finalizing stale container lifecycle operation before recovery",
			"container", current.ID, "operation", operation.ID, "action", operation.Action, "age", age)
		cause := fmt.Errorf("自动恢复前清理陈旧的容器生命周期操作 %s（已进行 %s）",
			operation.Action, age.Truncate(time.Second))
		finalized, err := s.store.FailStaleContainerLifecycleOperation(ctx, current.ProjectID, operation.ID, operation.Phase, cause)
		if err != nil {
			return fmt.Errorf("finalize stale container lifecycle operation %s: %w", operation.ID, err)
		}
		if !finalized {
			s.logger.Warn("stale container lifecycle operation changed before finalization",
				"container", current.ID, "operation", operation.ID, "action", operation.Action)
		}
	}
	if s.userLifecyclePending(current.ID) {
		return nil
	}
	previous, found, err := s.store.ContainerRecoveryBudget(ctx, current.ProjectID, current.ID)
	if err != nil {
		return err
	}
	var stateBefore *recoveryBudgetState
	if found {
		stateBefore = &recoveryBudgetState{WindowStart: previous.WindowStartedAt, Attempts: previous.Attempts}
	}
	now := time.Now().UTC()
	decision := decideRecoveryBudget(budget.MaxRestarts, budget.Window(), stateBefore, now)
	if decision.Exhausted {
		return s.exhaustRecoveryBudget(ctx, current, currentExecution, observation, decision)
	}
	if !decision.Allowed {
		return nil
	}
	if found && decision.WindowStart.Equal(previous.WindowStartedAt) {
		if err := waitRecoveryInterval(ctx, previous.UpdatedAt, now); err != nil {
			return err
		}
	}
	return s.startRecovery(ctx, current, currentExecution, observation, decision)
}

// waitRecoveryInterval pauses the recovery when the previous attempt of the same
// window started less than recoveryMinInterval ago. The caller holds the service
// lock, so a concurrent user operation waits for at most this interval.
func waitRecoveryInterval(ctx context.Context, previous, now time.Time) error {
	if previous.IsZero() {
		return nil
	}
	elapsed := now.Sub(previous)
	if elapsed < 0 || elapsed >= recoveryMinInterval {
		// A clock that moved backwards must not block the service lock for the
		// difference; treat the interval as already elapsed.
		return nil
	}
	delay := recoveryMinInterval - elapsed
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// recoveryFinalizeContext is used for the final bookkeeping of a recovery. The
// caller's context may already be cancelled by a shutdown or timeout, but the
// attempt and operation rows must not stay in progress forever.
func recoveryFinalizeContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
}

// startRecovery consumes one budget slot, removes the exited execution and
// launches a new one. The attempt row is written before any Docker operation so
// a controller restart cannot refund the slot.
func (s *Service) startRecovery(ctx context.Context, container database.Container, execution database.ContainerExecution, observation containers.Observation, decision recoveryDecision) error {
	projectID, containerID := container.ProjectID, container.ID
	key := fmt.Sprintf("recover:%s:%s:%d", containerID, execution.ID, decision.Attempt)
	op, fresh, err := s.operations.Register(ctx, operations.Registration{
		ProjectID: projectID, Action: "container.recover:" + containerID.String(),
		IdempotencyKey: key, RequestFingerprint: execution.ID.String(),
	})
	if err != nil {
		return fmt.Errorf("register container %s recovery operation: %w", containerID, err)
	}
	result := Result{Container: container, Execution: execution, Operation: op}
	if !fresh {
		switch op.Outcome {
		case operations.Succeeded:
			return nil
		case operations.Failed:
			return s.lifecycleFailure(ctx, op, "")
		}
		// An operation left in progress without a consumed slot means the
		// controller exited between registering it and recording the attempt.
		// Reusing it is safe because no Docker operation ran yet.
	}
	attempt := database.ContainerRecoveryAttempt{
		ID: uuid.New(), ProjectID: projectID, ContainerID: containerID, OperationID: op.ID,
		Attempt: decision.Attempt, WindowStartedAt: decision.WindowStart,
		OldExecutionID: execution.ID, Outcome: database.ContainerRecoveryInProgress,
		StartedAt: time.Now().UTC(),
	}
	if err := s.store.RecordContainerRecoveryAttempt(ctx, attempt); err != nil {
		// No Docker operation ran and no slot was consumed. Leave the
		// operation in progress so a later event or reconciliation can retry
		// the same attempt.
		return fmt.Errorf("record container %s recovery attempt %d: %w", containerID, decision.Attempt, err)
	}
	s.logger.Info("recovering exited container",
		"container", containerID, "project", projectID,
		"old_execution", execution.ID, "attempt", decision.Attempt,
		"max_restarts", s.configuration.RestartBudget.MaxRestarts,
		"window_seconds", s.configuration.RestartBudget.WindowSeconds,
		"exit_code", observation.ExitCode, "oom_killed", observation.OOMKilled)

	cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), recoveryCleanupTimeout)
	defer cleanupCancel()
	cause := fmt.Errorf("容器执行异常退出（退出码 %d，OOM=%t），开始第 %d 次自动恢复", observation.ExitCode, observation.OOMKilled, decision.Attempt)
	if _, err := s.publisher.RemoveResource(cleanupCtx, projectID.String(), containerID.String()); err != nil {
		cause = errors.Join(cause, fmt.Errorf("revoke container route: %w", err))
		return s.failRecoveryAttempt(ctx, &result, attempt, nil, cause)
	}
	if err := s.executions.Stop(cleanupCtx, executions.StopRequest{
		ExecutionID: execution.ID, ProjectID: projectID,
		Ownership: s.executionOwnership(container, execution), ContainerID: execution.DockerContainerID,
	}); err != nil {
		cause = errors.Join(cause, fmt.Errorf("stop exited container execution %s: %w", execution.ID, err))
		return s.failRecoveryAttempt(ctx, &result, attempt, nil, cause)
	}
	if err := s.store.FailContainerRecoveredExecution(cleanupCtx, projectID, containerID, execution.ID, cause); err != nil {
		return s.failRecoveryAttempt(ctx, &result, attempt, nil, errors.Join(cause, err))
	}
	// A user stop, restart or delete may have been accepted while this recovery
	// held the service lock. Do not create a replacement execution that the
	// queued operation would immediately stop; the queued operation owns the
	// container from here.
	if s.userLifecyclePending(containerID) {
		cause = errors.Join(cause, errors.New("用户发起的容器操作已排队，取消本次自动恢复"))
		return s.failRecoveryAttempt(ctx, &result, attempt, nil, cause)
	}

	launched, launchErr := s.launchContainerExecution(ctx, projectID, container, execution, op)
	var newExecutionID *uuid.UUID
	if launched.Execution.ID != uuid.Nil && launched.Execution.ID != execution.ID {
		id := launched.Execution.ID
		newExecutionID = &id
	}
	if launchErr != nil {
		finishCtx, finishCancel := recoveryFinalizeContext(ctx)
		defer finishCancel()
		finishErr := s.store.FinishContainerRecoveryAttempt(finishCtx, projectID, attempt.ID, database.ContainerRecoveryFailed, newExecutionID, launchErr.Error())
		operationErr := s.failRecoveryOperation(ctx, &result, launchErr)
		s.logger.Error("recover exited container",
			"container", containerID, "old_execution", execution.ID,
			"new_execution", newExecutionID, "attempt", decision.Attempt, "error", launchErr)
		return errors.Join(launchErr, finishErr, operationErr)
	}
	finishCtx, finishCancel := recoveryFinalizeContext(ctx)
	defer finishCancel()
	if err := s.store.FinishContainerRecoveryAttempt(finishCtx, projectID, attempt.ID, database.ContainerRecoverySucceeded, newExecutionID, ""); err != nil {
		return fmt.Errorf("finish container %s recovery attempt %d: %w", containerID, decision.Attempt, err)
	}
	s.logger.Info("recovered exited container",
		"container", containerID, "old_execution", execution.ID,
		"new_execution", launched.Execution.ID, "attempt", decision.Attempt)
	return nil
}

// failRecoveryAttempt finalizes a recovery that could not clean up the exited
// execution. Capacity and the old execution records stay in place so the next
// reconciliation can retry; the consumed budget slot is kept.
func (s *Service) failRecoveryAttempt(ctx context.Context, result *Result, attempt database.ContainerRecoveryAttempt, newExecutionID *uuid.UUID, cause error) error {
	finishCtx, finishCancel := recoveryFinalizeContext(ctx)
	defer finishCancel()
	finishErr := s.store.FinishContainerRecoveryAttempt(finishCtx, attempt.ProjectID, attempt.ID, database.ContainerRecoveryFailed, newExecutionID, cause.Error())
	operationErr := s.failRecoveryOperation(ctx, result, cause)
	s.logger.Error("recover exited container",
		"container", attempt.ContainerID, "old_execution", attempt.OldExecutionID,
		"new_execution", newExecutionID, "attempt", attempt.Attempt, "error", cause)
	return errors.Join(cause, finishErr, operationErr)
}

// failRecoveryOperation records a definite failure on a recovery operation that
// is still in progress. A launch failure already advanced the operation, so an
// already failed operation is left unchanged.
func (s *Service) failRecoveryOperation(ctx context.Context, result *Result, cause error) error {
	failureCtx, cancel := recoveryFinalizeContext(ctx)
	defer cancel()
	current, err := s.operations.Get(failureCtx, result.Operation.ProjectID, result.Operation.ID)
	if err != nil {
		return fmt.Errorf("read container recovery operation %s: %w", result.Operation.ID, err)
	}
	if current.Outcome == operations.Failed {
		// The launch cleanup already advanced the operation. Record the first
		// failure cause so the detail query can report it.
		return s.store.RecordContainerOperationFailure(failureCtx, current.ProjectID, current.ID, cause)
	}
	result.Operation = current
	if err := s.store.RecordContainerOperationFailure(failureCtx, current.ProjectID, current.ID, cause); err != nil {
		return err
	}
	return s.advance(failureCtx, result, operations.Progress{Phase: current.Phase, Outcome: operations.Failed})
}

// exhaustRecoveryBudget records the terminal failure of a container that used
// its whole recovery budget. The route is revoked, the exited container removed
// and its capacity released before the container and execution are marked
// failed; the data volume is preserved for a manual restart. A cleanup failure
// keeps the operation in progress so the same reconciliation can retry it.
func (s *Service) exhaustRecoveryBudget(ctx context.Context, container database.Container, execution database.ContainerExecution, observation containers.Observation, decision recoveryDecision) error {
	projectID, containerID := container.ProjectID, container.ID
	op, fresh, err := s.operations.Register(ctx, operations.Registration{
		ProjectID: projectID, Action: "container.recover:" + containerID.String(),
		IdempotencyKey:     "recover-exhausted:" + execution.ID.String(),
		RequestFingerprint: execution.ID.String(),
	})
	if err != nil {
		return fmt.Errorf("register container %s recovery exhaustion: %w", containerID, err)
	}
	result := Result{Container: container, Execution: execution, Operation: op}
	if !fresh && op.Outcome == operations.Succeeded {
		return nil
	}
	// A failed exhaustion operation with an active execution means its cleanup
	// did not finish. Retry the idempotent cleanup with the same operation.
	cause := fmt.Errorf("%w：%s 内已自动恢复 %d 次，最近一次退出码 %d（OOM=%t）；容器标记为失败并保留数据卷",
		ErrRecoveryBudgetExhausted, decision.Window, decision.Used, observation.ExitCode, observation.OOMKilled)
	cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), recoveryCleanupTimeout)
	defer cleanupCancel()
	if _, err := s.publisher.RemoveResource(cleanupCtx, projectID.String(), containerID.String()); err != nil {
		return errors.Join(cause, fmt.Errorf("revoke container route: %w", err))
	}
	if err := s.executions.Stop(cleanupCtx, executions.StopRequest{
		ExecutionID: execution.ID, ProjectID: projectID,
		Ownership: s.executionOwnership(container, execution), ContainerID: execution.DockerContainerID,
	}); err != nil {
		return errors.Join(cause, fmt.Errorf("stop exited container execution %s: %w", execution.ID, err))
	}
	if err := s.store.FailContainerRecoveredExecution(cleanupCtx, projectID, containerID, execution.ID, cause); err != nil {
		s.logger.Error("mark exhausted container execution failed",
			"container", containerID, "execution", execution.ID, "error", err)
		return errors.Join(cause, err)
	}
	// The container is already terminal, so a bookkeeping failure here cannot
	// be retried by the recovery path. Record the cause on the operation with a
	// context that survives the recovery timeout and log a finalization error;
	// the known limitation is documented in docs/containers.md.
	if op.Outcome != operations.Failed {
		finalizeCtx, finalizeCancel := recoveryFinalizeContext(ctx)
		defer finalizeCancel()
		if err := s.store.RecordContainerOperationFailure(finalizeCtx, projectID, op.ID, cause); err != nil {
			s.logger.Error("finalize exhausted container recovery operation",
				"container", containerID, "execution", execution.ID, "operation", op.ID, "error", err)
			return errors.Join(cause, err)
		}
		if err := s.advance(finalizeCtx, &result, operations.Progress{Phase: result.Operation.Phase, Outcome: operations.Failed}); err != nil {
			s.logger.Error("finalize exhausted container recovery operation",
				"container", containerID, "execution", execution.ID, "operation", op.ID, "error", err)
			return errors.Join(cause, err)
		}
	}
	s.logger.Warn("container recovery budget exhausted",
		"container", containerID, "execution", execution.ID,
		"attempts", decision.Used, "window_seconds", s.configuration.RestartBudget.WindowSeconds,
		"exit_code", observation.ExitCode, "oom_killed", observation.OOMKilled)
	return nil
}

func (s *Service) notifyExit(ctx context.Context, current database.Container, currentExecution database.ContainerExecution, observation containers.Observation) {
	if err := s.store.NotifyContainerExit(ctx, current.ProjectID, current.ID, currentExecution.ID, observation.ExitCode, observation.OOMKilled); err != nil {
		s.logger.Error("记录容器异常退出通知", "execution", currentExecution.ID, "error", err)
	}
}
