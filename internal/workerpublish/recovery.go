package workerpublish

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/capacity"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/executions"
	"github.com/wendaining/cloudlet/internal/operations"
)

const (
	workerExecutionCPUMillis   int64 = 1000
	workerExecutionMemoryBytes int64 = 256 << 20
	workerExecutionPIDs        int64 = 128
	workerExecutionOpenFiles   int64 = 1024
	workerRecoveryCleanupLimit       = 30 * time.Second
)

type workerRecoveryAction int

const (
	workerRecoveryNone workerRecoveryAction = iota
	workerRecoveryReady
	workerRecoveryActivate
	workerRecoveryFinish
	workerRecoveryFail
)

func chooseWorkerRecoveryAction(deploymentState string, hasActive bool, op operations.Operation) workerRecoveryAction {
	if op.Outcome != operations.InProgress {
		return workerRecoveryNone
	}
	switch deploymentState {
	case "pending":
		if hasActive {
			return workerRecoveryReady
		}
		return workerRecoveryActivate
	case "ready", "active":
		return workerRecoveryFinish
	case "failed":
		return workerRecoveryFail
	default:
		return workerRecoveryNone
	}
}

func (s *Service) recoverWorkerDeployment(ctx context.Context, projectID, deploymentID uuid.UUID) error {
	deployment, execution, err := s.store.WorkerDeployment(ctx, projectID, deploymentID)
	if err != nil {
		return fmt.Errorf("read Worker deployment %s for recovery: %w", deploymentID, err)
	}
	op, err := s.operations.Get(ctx, projectID, deployment.OperationID)
	if err != nil {
		return fmt.Errorf("read operation for Worker deployment %s: %w", deploymentID, err)
	}
	if op.Outcome != operations.InProgress {
		return nil
	}
	worker, err := s.store.WorkerByID(ctx, projectID, deployment.WorkerID)
	if err != nil {
		return fmt.Errorf("read Worker for deployment %s: %w", deploymentID, err)
	}
	switch chooseWorkerRecoveryAction(deployment.State, worker.ActiveDeploymentID != nil, op) {
	case workerRecoveryNone:
		return nil
	case workerRecoveryReady:
		return s.recoverReadyCandidate(ctx, deployment, execution, op)
	case workerRecoveryActivate:
		return s.recoverInitialActivation(ctx, deployment, execution, op)
	case workerRecoveryFinish:
		return s.recoverCompletedDeployment(ctx, deployment, execution, op)
	case workerRecoveryFail:
		return s.abortInterruptedDeployment(ctx, deployment, execution,
			fmt.Errorf("%w: deployment %s failed before its operation completed", ErrPublicationIncomplete, deployment.ID))
	default:
		return fmt.Errorf("recover Worker deployment %s: unknown recovery action", deployment.ID)
	}
}

func (s *Service) recoverReadyCandidate(ctx context.Context, deployment database.WorkerDeployment, execution database.WorkerExecution, op operations.Operation) error {
	if _, err := s.verifyRunnableWorkerExecution(ctx, deployment, execution); err != nil {
		cause := fmt.Errorf("%w: Worker deployment %s cannot be taken over: %w", ErrPublicationIncomplete, deployment.ID, err)
		return s.abortInterruptedDeployment(ctx, deployment, execution, cause)
	}
	if err := s.store.ReadyWorkerDeployment(ctx, deployment, execution); err != nil {
		return fmt.Errorf("mark recovered Worker deployment %s ready: %w", deployment.ID, err)
	}
	result := Result{Deployment: deployment, Execution: execution, Operation: op}
	result.Deployment.State, result.Execution.State = "ready", "running"
	return s.finish(ctx, &result)
}

func (s *Service) recoverInitialActivation(ctx context.Context, deployment database.WorkerDeployment, execution database.WorkerExecution, op operations.Operation) error {
	target, err := s.verifyRunnableWorkerExecution(ctx, deployment, execution)
	if err != nil {
		cause := fmt.Errorf("%w: Worker deployment %s cannot be activated after restart: %w", ErrPublicationIncomplete, deployment.ID, err)
		return s.abortInterruptedDeployment(ctx, deployment, execution, cause)
	}
	if op.Phase != operations.Activating && op.Phase != operations.Finalizing {
		updated, err := s.operations.Advance(ctx, op.ProjectID, op.ID, op.Phase, operations.Progress{Phase: operations.Activating, Outcome: operations.InProgress})
		if err != nil {
			return fmt.Errorf("advance recovered Worker deployment %s to activation: %w", deployment.ID, err)
		}
		op = updated
	}
	if _, err := s.store.ActivateWorkerDeployment(ctx, deployment, execution, target); err != nil {
		current, _, checkErr := s.store.WorkerDeployment(ctx, deployment.ProjectID, deployment.ID)
		if checkErr == nil && current.State == "active" {
			result := Result{Deployment: current, Execution: execution, Operation: op}
			result.Execution.State = "running"
			return s.finish(ctx, &result)
		}
		if errors.Is(err, database.ErrRouteConflict) ||
			errors.Is(err, database.ErrWorkerAlreadyActive) ||
			errors.Is(err, database.ErrWorkerDeploymentNotReady) {
			cause := fmt.Errorf("%w: activate recovered Worker deployment %s: %w", ErrPublicationIncomplete, deployment.ID, err)
			return s.abortInterruptedDeployment(ctx, deployment, execution, cause)
		}
		return fmt.Errorf("activate recovered Worker deployment %s: %w", deployment.ID, errors.Join(err, checkErr))
	}
	result := Result{Deployment: deployment, Execution: execution, Operation: op}
	result.Deployment.State, result.Execution.State = "active", "running"
	return s.finish(ctx, &result)
}

func (s *Service) recoverCompletedDeployment(ctx context.Context, deployment database.WorkerDeployment, execution database.WorkerExecution, op operations.Operation) error {
	if deployment.State == "ready" {
		if _, err := s.verifyRunnableWorkerExecution(ctx, deployment, execution); err != nil {
			cause := fmt.Errorf("%w: ready Worker deployment %s is unavailable after restart: %w", ErrPublicationIncomplete, deployment.ID, err)
			return s.abortInterruptedDeployment(ctx, deployment, execution, cause)
		}
	}
	result := Result{Deployment: deployment, Execution: execution, Operation: op}
	return s.finish(ctx, &result)
}

func (s *Service) verifyRunnableWorkerExecution(ctx context.Context, deployment database.WorkerDeployment, execution database.WorkerExecution) (string, error) {
	for _, digest := range []string{deployment.ArtifactDigest, deployment.ConfigDigest} {
		file, err := s.artifacts.Open(digest)
		if err != nil {
			return "", fmt.Errorf("open Worker artifact %s: %w", digest, err)
		}
		if err := file.Close(); err != nil {
			return "", fmt.Errorf("close Worker artifact %s: %w", digest, err)
		}
	}
	reservation, err := s.reservations.GetReservation(ctx, deployment.ProjectID, execution.ID)
	if err != nil {
		return "", fmt.Errorf("read Worker execution %s reservation: %w", execution.ID, err)
	}
	if reservation.State != capacity.Active || reservation.Binding.Environment == "" ||
		reservation.Binding.Project == "" || reservation.Binding.Resource == "" ||
		reservation.Binding.Generation == 0 || reservation.Binding.Image == "" {
		return "", fmt.Errorf("Worker execution %s has no active container binding", execution.ID)
	}
	ownership := s.executionOwnership(execution)
	if reservation.Binding.Environment != ownership.Environment ||
		reservation.Binding.Project != ownership.Project ||
		reservation.Binding.Resource != ownership.Resource ||
		reservation.Binding.Generation != ownership.Generation {
		return "", fmt.Errorf("Worker execution %s reservation belongs to %s/%s/%s/%d",
			execution.ID, reservation.Binding.Environment, reservation.Binding.Project,
			reservation.Binding.Resource, reservation.Binding.Generation)
	}
	if reservation.Resources.CPUMillis != workerExecutionCPUMillis ||
		reservation.Resources.MemoryBytes != workerExecutionMemoryBytes ||
		reservation.Resources.Instances != 1 {
		return "", fmt.Errorf("Worker execution %s has unexpected reserved resources: %+v", execution.ID, reservation.Resources)
	}
	containerID := reservation.ContainerID
	if containerID == "" {
		containerID = execution.ContainerID
	} else if execution.ContainerID != "" && execution.ContainerID != containerID {
		return "", fmt.Errorf("Worker execution %s container %s differs from reserved container %s", execution.ID, execution.ContainerID, containerID)
	}
	if containerID == "" {
		return "", fmt.Errorf("Worker execution %s has no container", execution.ID)
	}
	observation, err := s.containers.Observe(ctx, ownership, containerID)
	if err != nil {
		return "", fmt.Errorf("observe Worker execution %s: %w", execution.ID, err)
	}
	if !observation.Running || observation.Restarting {
		return "", fmt.Errorf("Worker execution %s is not running", execution.ID)
	}
	if observation.Image != reservation.Binding.Image ||
		observation.CPUMillis != reservation.Resources.CPUMillis ||
		observation.MemoryBytes != reservation.Resources.MemoryBytes ||
		observation.PIDs != workerExecutionPIDs ||
		observation.OpenFiles != workerExecutionOpenFiles {
		return "", fmt.Errorf("Worker execution %s container does not match its reserved configuration", execution.ID)
	}
	if observation.FilesDigest == "" {
		return "", fmt.Errorf("Worker execution %s container has no prepared files", execution.ID)
	}
	if err := s.containers.VerifyProjectNetwork(ctx, ownership, containerID); err != nil {
		return "", fmt.Errorf("verify Worker execution %s project network: %w", execution.ID, err)
	}
	target, err := s.waitReady(ctx, ownership, containerID)
	if err != nil {
		return "", fmt.Errorf("wait for Worker execution %s readiness: %w", execution.ID, err)
	}
	return target, nil
}

func (s *Service) abortInterruptedDeployment(ctx context.Context, deployment database.WorkerDeployment, execution database.WorkerExecution, cause error) error {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), workerRecoveryCleanupLimit)
	defer cancel()
	reservation, err := s.reservations.GetReservation(cleanupCtx, deployment.ProjectID, execution.ID)
	if err != nil {
		if !errors.Is(err, capacity.ErrReservationNotFound) {
			return fmt.Errorf("read interrupted Worker execution %s reservation: %w", execution.ID, err)
		}
		if execution.ContainerID != "" {
			return fmt.Errorf("interrupted Worker execution %s has container %s without a reservation: %w", execution.ID, execution.ContainerID, err)
		}
	} else {
		containerID := reservation.ContainerID
		if containerID == "" {
			containerID = execution.ContainerID
		} else if execution.ContainerID != "" && execution.ContainerID != containerID {
			return fmt.Errorf("Worker execution %s container %s differs from reserved container %s", execution.ID, execution.ContainerID, containerID)
		}
		if err := s.executions.Stop(cleanupCtx, executions.StopRequest{
			ExecutionID: execution.ID, ProjectID: deployment.ProjectID,
			Ownership: s.executionOwnership(execution), ContainerID: containerID,
		}); err != nil {
			return fmt.Errorf("clean up interrupted Worker execution %s: %w", execution.ID, errors.Join(cause, err))
		}
	}
	if err := s.store.FailWorkerTakeover(cleanupCtx, execution, cause); err != nil {
		return fmt.Errorf("record failed interrupted Worker execution %s: %w", execution.ID, errors.Join(cause, err))
	}
	op, err := s.operations.Get(cleanupCtx, deployment.ProjectID, deployment.OperationID)
	if err != nil {
		return fmt.Errorf("read interrupted Worker deployment %s operation: %w", deployment.ID, err)
	}
	if op.Outcome != operations.InProgress {
		return nil
	}
	if _, err := s.operations.Advance(cleanupCtx, deployment.ProjectID, op.ID, op.Phase,
		operations.Progress{Phase: op.Phase, Outcome: operations.Failed}); err != nil {
		return fmt.Errorf("fail interrupted Worker operation %s: %w", op.ID, errors.Join(cause, err))
	}
	return nil
}

func (s *Service) recoverWorkerActivations(ctx context.Context) error {
	activations, err := s.store.WorkerActivationsForTakeover(ctx, s.configuration.HostID, s.instance)
	if err != nil {
		return err
	}
	for _, activation := range activations {
		op, err := s.operations.Get(ctx, activation.ProjectID, activation.OperationID)
		if err != nil {
			return fmt.Errorf("read committed Worker activation %s: %w", activation.OperationID, err)
		}
		if op.Outcome != operations.InProgress {
			continue
		}
		deployment, _, err := s.store.WorkerDeployment(ctx, activation.ProjectID, activation.DeploymentID)
		if err != nil {
			return fmt.Errorf("read Worker deployment %s for committed activation: %w", activation.DeploymentID, err)
		}
		if deployment.State != "active" {
			return fmt.Errorf("recover Worker activation %s: deployment %s is %s, want active", activation.OperationID, deployment.ID, deployment.State)
		}
		if _, err := s.finishActivation(ctx, deployment.Hostname, activation, op); err != nil {
			return fmt.Errorf("finish recovered Worker activation %s: %w", activation.OperationID, err)
		}
	}
	pending, err := s.store.PendingWorkerActivationsForTakeover(ctx, s.configuration.HostID, s.instance)
	if err != nil {
		return err
	}
	for _, candidate := range pending {
		if err := s.recoverPendingWorkerActivation(ctx, candidate); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) recoverPendingWorkerActivation(ctx context.Context, candidate database.WorkerActivationCandidate) error {
	op, err := s.operations.Get(ctx, candidate.ProjectID, candidate.OperationID)
	if err != nil {
		return fmt.Errorf("read pending Worker activation %s: %w", candidate.OperationID, err)
	}
	if op.Outcome != operations.InProgress {
		return nil
	}
	deployment, execution, err := s.store.WorkerDeployment(ctx, candidate.ProjectID, candidate.DeploymentID)
	if err != nil {
		return fmt.Errorf("read pending Worker activation deployment %s: %w", candidate.DeploymentID, err)
	}
	if deployment.State != "ready" {
		return s.failWorkerOperation(ctx, candidate.ProjectID, op.ID,
			fmt.Errorf("%w: activation deployment %s is %s", ErrPublicationIncomplete, deployment.ID, deployment.State))
	}
	target, err := s.verifyRunnableWorkerExecution(ctx, deployment, execution)
	if err != nil {
		cause := fmt.Errorf("%w: activation candidate %s is unavailable: %w", ErrPublicationIncomplete, deployment.ID, err)
		if abortErr := s.abortInterruptedDeployment(ctx, deployment, execution, cause); abortErr != nil {
			return abortErr
		}
		return s.failWorkerOperation(ctx, candidate.ProjectID, op.ID, cause)
	}
	worker, err := s.store.WorkerByID(ctx, candidate.ProjectID, deployment.WorkerID)
	if err != nil {
		return fmt.Errorf("read Worker for pending activation %s: %w", candidate.OperationID, err)
	}
	if worker.ActiveDeploymentID == nil {
		return s.failWorkerOperation(ctx, candidate.ProjectID, op.ID,
			fmt.Errorf("%w: Worker %s has no active deployment", database.ErrWorkerDeploymentNotReady, worker.ID))
	}
	if *worker.ActiveDeploymentID == deployment.ID {
		result := Result{Deployment: deployment, Execution: execution, Operation: op}
		result.Execution.State = "running"
		return s.finish(ctx, &result)
	}
	if op.Phase != operations.Activating && op.Phase != operations.Finalizing {
		updated, err := s.operations.Advance(ctx, candidate.ProjectID, op.ID, op.Phase,
			operations.Progress{Phase: operations.Activating, Outcome: operations.InProgress})
		if err != nil {
			return fmt.Errorf("advance recovered Worker activation %s: %w", op.ID, err)
		}
		op = updated
	}
	activation, err := s.store.SwitchWorkerDeployment(ctx, deployment, op.ID, target)
	if err != nil {
		if errors.Is(err, database.ErrRouteConflict) || errors.Is(err, database.ErrWorkerDeploymentNotReady) {
			return s.failWorkerOperation(ctx, candidate.ProjectID, op.ID,
				fmt.Errorf("activate recovered Worker deployment %s: %w", deployment.ID, err))
		}
		return fmt.Errorf("activate recovered Worker deployment %s: %w", deployment.ID, err)
	}
	if _, err := s.finishActivation(ctx, deployment.Hostname, activation, op); err != nil {
		return fmt.Errorf("finish recovered Worker activation %s: %w", op.ID, err)
	}
	return nil
}

func (s *Service) failWorkerOperation(ctx context.Context, projectID, operationID uuid.UUID, cause error) error {
	op, err := s.operations.Get(ctx, projectID, operationID)
	if err != nil {
		return fmt.Errorf("read Worker operation %s: %w", operationID, err)
	}
	if op.Outcome != operations.InProgress {
		return nil
	}
	if _, err := s.operations.Advance(ctx, projectID, op.ID, op.Phase,
		operations.Progress{Phase: op.Phase, Outcome: operations.Failed}); err != nil {
		return fmt.Errorf("fail Worker operation %s: %w", op.ID, errors.Join(cause, err))
	}
	return nil
}
