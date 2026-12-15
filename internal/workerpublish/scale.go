package workerpublish

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/capacity"
	"github.com/wendaining/cloudlet/internal/containers"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/executions"
	"github.com/wendaining/cloudlet/internal/operations"
	"github.com/wendaining/cloudlet/internal/workers"
	"gorm.io/gorm"
)

const MaxReplicas = database.MaxWorkerReplicas

// ScaleRequest changes the desired replica count of a Worker's active
// deployment.
type ScaleRequest struct {
	Replicas int64 `json:"replicas"`
}

// ScaleResult reports the durable scale operation and the deployment's
// executions after the operation was applied or replayed.
type ScaleResult struct {
	Scale      database.WorkerScale
	Operation  operations.Operation
	Deployment database.WorkerDeployment
	Executions []database.WorkerExecution
}

// ScaleFailureError preserves a recorded scale failure across idempotent
// retries. Kind is one of capacity, runtime, conflict or internal.
type ScaleFailureError struct {
	Kind    string
	Message string
	Cause   error
}

func (e *ScaleFailureError) Error() string { return e.Message }

func (e *ScaleFailureError) Unwrap() error { return e.Cause }

func ValidateScaleRequest(name, key string, request ScaleRequest) error {
	if err := validateWorkerNameAndKey(name, key); err != nil {
		return err
	}
	if request.Replicas < 1 || request.Replicas > MaxReplicas {
		return fmt.Errorf("Worker replicas must be between 1 and %d: %w", MaxReplicas, fs.ErrInvalid)
	}
	return nil
}

// Scale converges an active stateless Worker deployment to an explicit
// replica count. Scaling up reserves capacity and verifies every new replica
// before changing the route. Scaling down removes excess targets from the
// route, drains their in-flight requests and then stops their containers.
func (s *Service) Scale(ctx context.Context, projectID uuid.UUID, name, key string, request ScaleRequest) (result ScaleResult, err error) {
	if err := ValidateScaleRequest(name, key, request); err != nil {
		return result, err
	}
	if projectID == uuid.Nil {
		return result, fmt.Errorf("Worker scale requires a project identifier: %w", fs.ErrInvalid)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	stopCancellation := context.AfterFunc(s.controlContext, cancel)
	defer stopCancellation()
	if err := s.Ready(ctx); err != nil {
		return result, fmt.Errorf("verify Worker controller ownership: %w", err)
	}

	worker, deployment, err := s.store.ActiveWorker(ctx, projectID, name)
	if err != nil {
		return result, fmt.Errorf("read active Worker %q: %w", name, err)
	}
	if request.Replicas > 1 {
		durable, err := s.store.WorkerHasDurableObjects(ctx, projectID, worker.ID)
		if err != nil {
			return result, err
		}
		if durable {
			return result, database.ErrWorkerReplicasUnsupported
		}
	}

	op, fresh, err := s.operations.Register(ctx, operations.Registration{
		ProjectID: projectID, Action: "worker.scale:" + name, IdempotencyKey: key,
		RequestFingerprint: fmt.Sprintf("worker.scale:%s:%d", name, request.Replicas),
	})
	if err != nil {
		return result, err
	}
	if fresh {
		result.Scale = database.WorkerScale{
			OperationID: op.ID, ProjectID: projectID, WorkerID: worker.ID,
			DeploymentID: deployment.ID, DesiredReplicas: request.Replicas,
		}
		if err := s.store.CreateWorkerScale(ctx, result.Scale); err != nil {
			return ScaleResult{}, err
		}
	} else {
		result.Scale, err = s.store.WorkerScaleByOperation(ctx, projectID, op.ID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if op.Outcome != operations.InProgress {
				return ScaleResult{}, fmt.Errorf("read Worker scale operation %s: %w", op.ID, err)
			}
			result.Scale = database.WorkerScale{
				OperationID: op.ID, ProjectID: projectID, WorkerID: worker.ID,
				DeploymentID: deployment.ID, DesiredReplicas: request.Replicas,
			}
			if err := s.store.CreateWorkerScale(ctx, result.Scale); err != nil {
				return ScaleResult{}, err
			}
		} else if err != nil {
			return ScaleResult{}, err
		}
		if result.Scale.DesiredReplicas != request.Replicas {
			return ScaleResult{}, operations.ErrIdempotencyConflict
		}
	}
	result.Operation = op
	if op.Outcome != operations.InProgress {
		loaded, loadErr := s.loadScaleResult(ctx, projectID, result.Scale, op)
		if loadErr != nil {
			return ScaleResult{}, loadErr
		}
		if op.Outcome == operations.Failed {
			return loaded, &ScaleFailureError{Kind: result.Scale.FailureKind, Message: result.Scale.Failure}
		}
		return loaded, nil
	}
	return s.applyScale(ctx, result)
}

func (s *Service) applyScale(ctx context.Context, result ScaleResult) (ScaleResult, error) {
	deployment, _, err := s.store.WorkerDeployment(ctx, result.Scale.ProjectID, result.Scale.DeploymentID)
	if err != nil {
		return result, err
	}
	result.Deployment = deployment
	worker, err := s.store.WorkerByID(ctx, result.Scale.ProjectID, result.Scale.WorkerID)
	if err != nil {
		return result, err
	}
	if worker.ActiveDeploymentID == nil || *worker.ActiveDeploymentID != result.Scale.DeploymentID {
		return result, fmt.Errorf("Worker deployment %s is no longer active: %w", result.Scale.DeploymentID, database.ErrWorkerDeploymentNotReady)
	}
	executions, err := s.store.WorkerExecutions(ctx, result.Scale.ProjectID, result.Scale.DeploymentID)
	if err != nil {
		return result, err
	}
	result.Executions = executions
	current := deployment.DesiredReplicas
	if current == 0 {
		current = 1
	}
	switch {
	case result.Scale.DesiredReplicas > current:
		return s.scaleUp(ctx, result)
	case result.Scale.DesiredReplicas < current:
		return s.scaleDown(ctx, result)
	default:
		return s.finalizeScale(ctx, result)
	}
}

func (s *Service) scaleUp(ctx context.Context, result ScaleResult) (ScaleResult, error) {
	target := result.Scale.DesiredReplicas
	current := result.Deployment.DesiredReplicas
	if current == 0 {
		current = 1
	}
	needed := int(target - current)
	pending := make([]database.WorkerExecution, 0, needed)
	for _, execution := range result.Executions {
		if execution.OperationID == result.Operation.ID && execution.State == "pending" {
			pending = append(pending, execution)
		}
	}
	if len(pending) > needed {
		return result, fmt.Errorf("Worker scale operation %s has %d pending replicas for %d desired additions", result.Operation.ID, len(pending), needed)
	}
	if len(pending) < needed {
		created, err := s.store.CreateWorkerReplicaExecutions(
			ctx, result.Scale.ProjectID, result.Scale.WorkerID, result.Scale.DeploymentID, result.Operation.ID, needed-len(pending),
		)
		if err != nil {
			cause := fmt.Errorf("create Worker replicas: %w", err)
			return s.failScaleWithCleanup(ctx, result, pending, scaleFailureKind(err), cause)
		}
		pending = append(pending, created...)
		result.Executions = append(result.Executions, created...)
	}
	if result.Operation.Phase == operations.Received || result.Operation.Phase == operations.Saving {
		if err := s.advanceScale(ctx, &result, operations.Progress{Phase: operations.Preparing, Outcome: operations.InProgress}); err != nil {
			return result, err
		}
	}
	files, err := s.deploymentFiles(result.Deployment)
	if err != nil {
		cause := fmt.Errorf("load Worker deployment %s runtime files: %w", result.Deployment.ID, err)
		return s.failScaleWithCleanup(ctx, result, pending, "internal", cause)
	}
	for index := range pending {
		ownership := s.executionOwnership(pending[index])
		_, _, err := s.reservations.Reserve(ctx, capacity.Request{
			ExecutionID: pending[index].ID, HostID: s.configuration.HostID, ProjectID: result.Scale.ProjectID,
			Resources: capacity.Resources{CPUMillis: result.Deployment.CPUMillis, MemoryBytes: result.Deployment.MemoryBytes, Instances: 1},
			Binding: capacity.Binding{
				Environment: ownership.Environment, Project: ownership.Project, Resource: ownership.Resource,
				Generation: ownership.Generation, Image: result.Deployment.RuntimeImage,
			},
		})
		if err != nil {
			cause := fmt.Errorf("reserve capacity for Worker replica %s: %w", pending[index].ID, err)
			return s.failScaleWithCleanup(ctx, result, pending, scaleFailureKind(err), cause)
		}
	}

	endpoints := make(map[uuid.UUID]string, len(pending))
	for index := range pending {
		ownership := s.executionOwnership(pending[index])
		started, err := s.executions.Start(ctx, executions.StartRequest{
			ExecutionID: pending[index].ID, ProjectID: result.Scale.ProjectID,
			Spec: s.workerSpec(result.Deployment, ownership, files),
		})
		if started.Container.ID != "" {
			pending[index].ContainerID = started.Container.ID
			if setErr := s.store.SetWorkerExecutionContainer(ctx, result.Scale.ProjectID, pending[index].ID, started.Container.ID); setErr != nil {
				err = errors.Join(err, setErr)
			}
		}
		if err != nil {
			cause := fmt.Errorf("start Worker replica %s: %w", pending[index].ID, err)
			return s.failScaleWithCleanup(ctx, result, pending, scaleFailureKind(err), cause)
		}
		targetURL, err := s.waitReady(ctx, ownership, pending[index].ContainerID)
		if err != nil {
			cause := fmt.Errorf("wait for Worker replica %s readiness: %w", pending[index].ID, err)
			return s.failScaleWithCleanup(ctx, result, pending, scaleFailureKind(err), cause)
		}
		endpoints[pending[index].ID] = targetURL
	}

	if result.Operation.Phase != operations.Activating {
		if err := s.advanceScale(ctx, &result, operations.Progress{Phase: operations.Activating, Outcome: operations.InProgress}); err != nil {
			return result, err
		}
	}
	if _, err := s.store.CommitWorkerScaleUp(
		ctx, result.Scale.ProjectID, result.Scale.WorkerID, result.Scale.DeploymentID, result.Operation.ID, target, endpoints,
	); err != nil {
		checkCtx, checkCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		actual, _, checkErr := s.store.WorkerDeployment(checkCtx, result.Scale.ProjectID, result.Scale.DeploymentID)
		checkCancel()
		if checkErr == nil && actual.DesiredReplicas == target {
			return result, fmt.Errorf("activate Worker replicas: %w", err)
		}
		if checkErr != nil {
			return result, errors.Join(fmt.Errorf("activate Worker replicas: %w", err), fmt.Errorf("verify Worker scale commit: %w", checkErr))
		}
		cause := fmt.Errorf("activate Worker replicas: %w", err)
		return s.failScaleWithCleanup(ctx, result, pending, scaleFailureKind(err), cause)
	}
	result.Deployment.DesiredReplicas = target
	return s.finalizeScale(ctx, result)
}

func (s *Service) scaleDown(ctx context.Context, result ScaleResult) (ScaleResult, error) {
	target := result.Scale.DesiredReplicas
	switch result.Operation.Phase {
	case operations.Received, operations.Saving, operations.Preparing:
		if err := s.advanceScale(ctx, &result, operations.Progress{Phase: operations.Activating, Outcome: operations.InProgress}); err != nil {
			return result, err
		}
	}
	draining, snapshotVersion, err := s.store.BeginWorkerScaleDown(
		ctx, result.Scale.ProjectID, result.Scale.WorkerID, result.Scale.DeploymentID, target,
	)
	if err != nil {
		return result, fmt.Errorf("remove Worker replicas from the route: %w", err)
	}
	if _, err := s.publisher.Sync(ctx); err != nil {
		return result, fmt.Errorf("apply Worker scale-down route snapshot %d: %w", snapshotVersion, err)
	}
	for _, execution := range draining {
		if execution.Target != "" {
			drainCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			err := s.publisher.DrainProxy(drainCtx, result.Deployment.Hostname, execution.Target)
			cancel()
			if err != nil && (!errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil) {
				return result, fmt.Errorf("drain Worker replica %s upstream %s: %w", execution.ID, execution.Target, err)
			}
		}
		if err := s.executions.Stop(ctx, executions.StopRequest{
			ExecutionID: execution.ID, ProjectID: result.Scale.ProjectID,
			Ownership: s.executionOwnership(execution), ContainerID: execution.ContainerID,
		}); err != nil {
			return result, fmt.Errorf("stop Worker replica %s: %w", execution.ID, err)
		}
		if err := s.store.MarkWorkerExecutionStopped(ctx, result.Scale.ProjectID, execution.ID); err != nil {
			return result, err
		}
	}
	if err := s.store.FinishWorkerScaleDown(ctx, result.Scale.ProjectID, result.Scale.WorkerID, result.Scale.DeploymentID, target); err != nil {
		return result, fmt.Errorf("finish Worker scale down: %w", err)
	}
	result.Deployment.DesiredReplicas = target
	return s.finalizeScale(ctx, result)
}

func (s *Service) finalizeScale(ctx context.Context, result ScaleResult) (ScaleResult, error) {
	if _, err := s.publisher.Sync(ctx); err != nil {
		return result, fmt.Errorf("apply Worker replica route snapshot: %w", err)
	}
	if result.Operation.Phase != operations.Finalizing {
		if err := s.advanceScale(ctx, &result, operations.Progress{Phase: operations.Finalizing, Outcome: operations.InProgress}); err != nil {
			return result, err
		}
	}
	if err := s.advanceScale(ctx, &result, operations.Progress{Phase: operations.Finalizing, Outcome: operations.Succeeded}); err != nil {
		return result, err
	}
	return s.loadScaleResult(ctx, result.Scale.ProjectID, result.Scale, result.Operation)
}

func (s *Service) advanceScale(ctx context.Context, result *ScaleResult, progress operations.Progress) error {
	op, err := s.operations.Advance(ctx, result.Operation.ProjectID, result.Operation.ID, result.Operation.Phase, progress)
	if err == nil {
		result.Operation = op
	}
	return err
}

func (s *Service) loadScaleResult(ctx context.Context, projectID uuid.UUID, scale database.WorkerScale, op operations.Operation) (ScaleResult, error) {
	deployment, _, err := s.store.WorkerDeployment(ctx, projectID, scale.DeploymentID)
	if err != nil {
		return ScaleResult{}, err
	}
	executions, err := s.store.WorkerExecutions(ctx, projectID, scale.DeploymentID)
	if err != nil {
		return ScaleResult{}, err
	}
	return ScaleResult{Scale: scale, Operation: op, Deployment: deployment, Executions: executions}, nil
}

func (s *Service) failScaleWithCleanup(ctx context.Context, result ScaleResult, replicas []database.WorkerExecution, kind string, cause error) (ScaleResult, error) {
	if cleanupErr := s.cleanupScaleExecutions(ctx, result.Scale.ProjectID, replicas); cleanupErr != nil {
		return result, errors.Join(cause, fmt.Errorf("clean up Worker scale replicas: %w", cleanupErr))
	}
	if err := s.store.FailWorkerScale(ctx, result.Scale.ProjectID, result.Operation.ID, kind, cause); err != nil {
		return result, errors.Join(cause, err)
	}
	if err := s.advanceScale(ctx, &result, operations.Progress{Phase: result.Operation.Phase, Outcome: operations.Failed}); err != nil {
		return result, errors.Join(cause, err)
	}
	result.Scale.FailureKind = kind
	result.Scale.Failure = cause.Error()
	loaded, err := s.loadScaleResult(ctx, result.Scale.ProjectID, result.Scale, result.Operation)
	if err != nil {
		return result, errors.Join(cause, err)
	}
	return loaded, &ScaleFailureError{Kind: kind, Message: cause.Error(), Cause: cause}
}

func (s *Service) cleanupScaleExecutions(ctx context.Context, projectID uuid.UUID, replicas []database.WorkerExecution) error {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	var errs []error
	for _, replica := range replicas {
		reservation, err := s.reservations.GetReservation(cleanupCtx, projectID, replica.ID)
		if err != nil && !errors.Is(err, capacity.ErrReservationNotFound) {
			errs = append(errs, fmt.Errorf("read Worker replica %s reservation: %w", replica.ID, err))
			continue
		}
		if err == nil {
			containerID := replica.ContainerID
			if reservation.ContainerID != "" {
				containerID = reservation.ContainerID
			}
			if err := s.executions.Stop(cleanupCtx, executions.StopRequest{
				ExecutionID: replica.ID, ProjectID: projectID, Ownership: s.executionOwnership(replica), ContainerID: containerID,
			}); err != nil {
				errs = append(errs, fmt.Errorf("stop Worker replica %s: %w", replica.ID, err))
				continue
			}
		}
		if err := s.store.MarkWorkerExecutionStopped(cleanupCtx, projectID, replica.ID); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *Service) deploymentFiles(deployment database.WorkerDeployment) ([]containers.File, error) {
	module, err := s.readArtifact(deployment.ArtifactDigest, MaxModuleBytes)
	if err != nil {
		return nil, fmt.Errorf("read Worker deployment %s module: %w", deployment.ID, err)
	}
	config, err := s.readArtifact(deployment.ConfigDigest, MaxModuleBytes)
	if err != nil {
		return nil, fmt.Errorf("read Worker deployment %s config: %w", deployment.ID, err)
	}
	files := []containers.File{
		{Path: "worker/config.capnp", Data: config},
		{Path: "worker/worker.mjs", Data: module},
	}
	for _, name := range slices.Sorted(maps.Keys(deployment.EnvironmentFiles)) {
		if !workers.ValidEnvironmentName(name) {
			return nil, fmt.Errorf("Worker deployment %s has invalid environment binding name %q: %w", deployment.ID, name, fs.ErrInvalid)
		}
		digest := deployment.EnvironmentFiles[name]
		value, err := s.readArtifact(digest, workers.MaxEnvironmentBytes)
		if err != nil {
			return nil, fmt.Errorf("read Worker deployment %s environment binding %q: %w", deployment.ID, name, err)
		}
		files = append(files, containers.File{Path: "worker/" + workers.EnvironmentFilePath(name, digest), Data: value})
	}
	return files, nil
}

func (s *Service) readArtifact(digest string, limit int64) ([]byte, error) {
	file, err := s.artifacts.Open(digest)
	if err != nil {
		return nil, fmt.Errorf("open immutable artifact %s: %w", digest, err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read immutable artifact %s: %w", digest, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("immutable artifact %s exceeds %d bytes", digest, limit)
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != digest {
		return nil, fmt.Errorf("immutable artifact %s content digest does not match its name", digest)
	}
	return data, nil
}

func (s *Service) workerSpec(deployment database.WorkerDeployment, ownership containers.Ownership, files []containers.File) containers.Spec {
	return containers.Spec{
		Ownership: ownership, Image: deployment.RuntimeImage, User: "1000:1000",
		Port: workers.HTTPPort, Access: containers.AccessProjectPublished, Command: workers.ServeArgs(),
		Limits: containers.Limits{CPUMillis: deployment.CPUMillis, MemoryBytes: deployment.MemoryBytes, PIDs: 128, OpenFiles: 1024},
		Files:  files,
	}
}

func scaleFailureKind(err error) string {
	switch {
	case errors.Is(err, capacity.ErrInsufficientCapacity):
		return "capacity"
	case errors.Is(err, ErrRuntimeNotReady), errors.Is(err, containers.ErrNotReady), errors.Is(err, containers.ErrImagePull),
		errors.Is(err, containers.ErrImageDigestMismatch), errors.Is(err, containers.ErrNetworkNotFound),
		errors.Is(err, containers.ErrDataVolume), errors.Is(err, containers.ErrConflict):
		return "runtime"
	case errors.Is(err, database.ErrWorkerDeploymentNotReady), errors.Is(err, database.ErrRouteConflict),
		errors.Is(err, database.ErrWorkerPublicationPending), errors.Is(err, operations.ErrStateConflict),
		errors.Is(err, operations.ErrIdempotencyConflict), errors.Is(err, database.ErrWorkerStorageOwned):
		return "conflict"
	default:
		return "internal"
	}
}
