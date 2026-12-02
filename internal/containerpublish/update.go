package containerpublish

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/capacity"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/containers"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/executions"
	"github.com/wendaining/cloudlet/internal/operations"
	"gorm.io/gorm"
)

// ErrOnlineUpdateUnsupported reports a container whose writable data volume
// cannot be shared by the previous and the candidate execution at the same
// time. The platform keeps the single-writer constraint.
var ErrOnlineUpdateUnsupported = errors.New("可写数据卷容器的在线配置更新尚未接入")

// UpdateRequest replaces the environment, the command or both of an active
// container. An omitted field keeps the value of the current execution; an
// empty array clears it.
type UpdateRequest struct {
	Env     *[]string `json:"env,omitempty"`
	Command *[]string `json:"command,omitempty"`
}

// ValidateUpdateRequest validates one configuration update without contacting
// Docker Engine. At least one field must be present.
func ValidateUpdateRequest(request UpdateRequest) (UpdateRequest, error) {
	if request.Env == nil && request.Command == nil {
		return UpdateRequest{}, fmt.Errorf("container update requires env or command: %w", fs.ErrInvalid)
	}
	if request.Command != nil {
		if len(*request.Command) > 64 {
			return UpdateRequest{}, fmt.Errorf("container command exceeds its item limit: %w", fs.ErrInvalid)
		}
		if err := containers.ValidateCommand(*request.Command); err != nil {
			return UpdateRequest{}, fmt.Errorf("validate container command: %w: %w", fs.ErrInvalid, err)
		}
		command := append([]string{}, (*request.Command)...)
		request.Command = &command
	}
	if request.Env != nil {
		if len(*request.Env) > 128 {
			return UpdateRequest{}, fmt.Errorf("container environment exceeds its item limit: %w", fs.ErrInvalid)
		}
		if err := containers.ValidateEnvironment(*request.Env); err != nil {
			return UpdateRequest{}, fmt.Errorf("validate container environment: %w: %w", fs.ErrInvalid, err)
		}
		env := append([]string{}, (*request.Env)...)
		request.Env = &env
	}
	return request, nil
}

// validateUpdateTarget reports whether the container state, its active
// execution and the data volume declaration allow an online update.
func validateUpdateTarget(container database.Container, execution database.ContainerExecution) error {
	if container.State == "pending" {
		return database.ErrContainerPublicationPending
	}
	if container.State != "active" {
		return fmt.Errorf("%w: %s", ErrLifecycleState, container.State)
	}
	if execution.State != "running" {
		return fmt.Errorf("%w: active execution is %s", ErrLifecycleState, execution.State)
	}
	if execution.VolumeName != "" && !execution.VolumeReadOnly {
		return fmt.Errorf("%w: container %s", ErrOnlineUpdateUnsupported, container.ID)
	}
	return nil
}

func updateRequestFingerprint(request UpdateRequest) (string, error) {
	encoded, err := json.Marshal(request)
	if err != nil {
		return "", fmt.Errorf("encode container update request: %w", err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(encoded)), nil
}

// Update prepares a new execution of one active container with the requested
// environment and command, starts it, waits for HTTP readiness and switches the
// active execution and route target in one transaction. Only then is the
// previous Docker container stopped, its capacity released and its execution
// recorded as stopped. A failure before activation removes the candidate and
// keeps the previous execution active and routable.
func (s *Service) Update(ctx context.Context, projectID, containerID uuid.UUID, key string, request UpdateRequest) (result Result, err error) {
	prepared, err := ValidateUpdateRequest(request)
	if err != nil {
		return result, err
	}
	if err := validateLifecycleRequest(projectID, containerID, key); err != nil {
		return result, err
	}
	endPending := s.beginUserLifecycle(containerID)
	defer endPending()
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	stopCancellation := context.AfterFunc(s.controlContext, cancel)
	defer stopCancellation()
	if err := s.Ready(ctx); err != nil {
		return result, fmt.Errorf("verify container controller ownership: %w", err)
	}
	fingerprint, err := updateRequestFingerprint(prepared)
	if err != nil {
		return result, err
	}
	op, fresh, err := s.operations.Register(ctx, operations.Registration{
		ProjectID: projectID, Action: "container.update:" + containerID.String(),
		IdempotencyKey: key, RequestFingerprint: fingerprint,
	})
	if err != nil {
		return result, err
	}
	result.Operation = op
	container, execution, err := s.store.ContainerResult(ctx, projectID, containerID)
	if err != nil {
		if fresh && errors.Is(err, gorm.ErrRecordNotFound) {
			err = errors.Join(err, s.advance(ctx, &result, operations.Progress{Phase: result.Operation.Phase, Outcome: operations.Failed}))
		}
		return result, err
	}
	result.Container, result.Execution = container, execution
	if op.Outcome == operations.Succeeded {
		// A later update may already own the active execution. Replay the
		// execution recorded by this operation so the idempotent result keeps
		// its original generation while the container state stays current.
		storedContainer, storedExecution, lookupErr := s.store.ContainerByOperation(ctx, projectID, op.ID)
		if lookupErr == nil {
			result.Container, result.Execution = storedContainer, storedExecution
		} else if !errors.Is(lookupErr, gorm.ErrRecordNotFound) {
			return result, lookupErr
		}
		return result, nil
	}
	if op.Outcome == operations.Failed {
		_, candidate, lookupErr := s.store.ContainerByOperation(ctx, projectID, op.ID)
		if lookupErr == nil && candidate.Failure != "" {
			return result, &RecordedLifecycleFailure{Failure: candidate.Failure}
		}
		if lookupErr != nil && !errors.Is(lookupErr, gorm.ErrRecordNotFound) {
			return result, lookupErr
		}
		return result, s.lifecycleFailure(ctx, op, container.Failure)
	}
	if !fresh {
		return s.resumeUpdate(ctx, projectID, &result)
	}
	if err := validateUpdateTarget(container, execution); err != nil {
		return result, s.rejectLifecycle(ctx, &result, err)
	}
	inProgress, err := s.store.ContainerOperationInProgress(ctx, projectID, containerID, container.Name, op.ID)
	if err != nil {
		return result, err
	}
	if inProgress {
		return result, s.rejectLifecycle(ctx, &result, fmt.Errorf("%w: another container operation is in progress", ErrLifecycleState))
	}
	return s.applyContainerUpdate(ctx, projectID, container, execution, op, prepared)
}

// applyContainerUpdate runs the candidate execution and switches the active
// configuration. The candidate is only removed when the activation is known not
// to have committed; an unknown activation result keeps the candidate, its
// capacity and the in-progress operation for a retry.
func (s *Service) applyContainerUpdate(ctx context.Context, projectID uuid.UUID, container database.Container, previous database.ContainerExecution, op operations.Operation, request UpdateRequest) (result Result, err error) {
	result = Result{Container: container, Execution: previous, Operation: op}
	recorded, reserved, activated, preserveScene := false, false, false, false
	defer func() {
		if err != nil && s.controlContext != nil && context.Cause(s.controlContext) != nil {
			err = errors.Join(err, context.Cause(s.controlContext))
		}
		if err == nil || activated || preserveScene {
			return
		}
		cause := err
		cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cleanupCancel()
		cleaned := !reserved
		if reserved {
			cleanupErr := s.executions.Stop(cleanupCtx, executions.StopRequest{
				ExecutionID: result.Execution.ID, ProjectID: projectID,
				Ownership: s.ownership(result), ContainerID: result.Execution.DockerContainerID,
			})
			cleaned = cleanupErr == nil
			err = errors.Join(err, cleanupErr)
		}
		if recorded && cleaned {
			err = errors.Join(err, s.store.FailContainerUpdateExecution(cleanupCtx, projectID, container.ID, result.Execution.ID, cause))
			result.Execution.State, result.Execution.Failure = "failed", cause.Error()
		}
		if cleaned {
			if !recorded {
				err = errors.Join(err, s.store.RecordContainerOperationFailure(cleanupCtx, projectID, result.Operation.ID, cause))
			}
			err = errors.Join(err, s.advance(cleanupCtx, &result, operations.Progress{Phase: result.Operation.Phase, Outcome: operations.Failed}))
		}
	}()
	binding, err := s.resolvePostgresBinding(ctx, projectID, previous.PostgresBindingName, previous.PostgresSecretVersionID)
	if err != nil {
		return result, err
	}
	s3, err := s.resolveS3Binding(ctx, projectID, previous.S3BindingName, previous.S3SecretVersionID)
	if err != nil {
		return result, err
	}
	if result.Operation.Phase == operations.Received {
		if err = s.advance(ctx, &result, operations.Progress{Phase: operations.Preparing, Outcome: operations.InProgress}); err != nil {
			return result, err
		}
	}
	image, err := s.containers.PrepareImage(ctx, previous.Image)
	if err != nil {
		return result, err
	}
	if image.Digest != previous.ImageDigest {
		return result, fmt.Errorf("prepared image digest %s does not match stored digest %s: %w", image.Digest, previous.ImageDigest, containers.ErrImageDigestMismatch)
	}
	command := append([]string(nil), previous.Command...)
	if request.Command != nil {
		command = append([]string(nil), (*request.Command)...)
	}
	env := append([]string(nil), previous.Env...)
	if request.Env != nil {
		env = append([]string(nil), (*request.Env)...)
	}
	next := database.ContainerExecution{
		ID: uuid.New(), ProjectID: projectID, OperationID: op.ID,
		Image: previous.Image, ImageDigest: previous.ImageDigest, Port: previous.Port,
		Hostname: previous.Hostname, PathPrefix: previous.PathPrefix,
		CPUMillis: previous.CPUMillis, MemoryBytes: previous.MemoryBytes,
		PIDs: previous.PIDs, OpenFiles: previous.OpenFiles, UserName: previous.UserName,
		Command: command, Env: env,
		PostgresBindingName: binding.name, PostgresSecretVersionID: binding.secretVersionID,
		S3BindingName: s3.name, S3SecretVersionID: s3.secretVersionID,
		HealthPath: previous.HealthPath, HealthTimeoutMS: previous.HealthTimeoutMS,
		VolumeName: previous.VolumeName, VolumeMountPath: previous.VolumeMountPath,
		VolumeDirectory: previous.VolumeDirectory, VolumeReadOnly: previous.VolumeReadOnly,
		VolumeSourceContainer: previous.VolumeSourceContainer,
	}
	updated, execution, err := s.store.CreateContainerUpdateExecution(ctx, projectID, container.ID, previous.ID, next)
	if err != nil {
		return result, err
	}
	result.Container, result.Execution = updated, execution
	recorded = true
	var dataVolume *containers.DataVolume
	if previous.VolumeName != "" {
		dataVolume = &containers.DataVolume{
			Name: previous.VolumeName, MountPath: previous.VolumeMountPath,
			Directory: previous.VolumeDirectory, ReadOnly: previous.VolumeReadOnly,
		}
		if dataVolume.ReadOnly {
			resolved, resolveErr := s.resolveReadOnlyVolume(ctx, projectID, previous.VolumeName, previous.VolumeSourceContainer, previous.VolumeMountPath)
			if resolveErr != nil {
				return result, resolveErr
			}
			dataVolume = resolved
		} else {
			return result, fmt.Errorf("%w: container %s", ErrOnlineUpdateUnsupported, container.ID)
		}
	}
	ownership := s.ownership(result)
	if err = s.reservations.EnsureProjectQuota(ctx, projectID, resources(s.configuration.ProjectQuota)); err != nil {
		return result, err
	}
	_, _, err = s.reservations.Reserve(ctx, capacity.Request{
		ExecutionID: result.Execution.ID, HostID: s.configuration.HostID, ProjectID: projectID,
		Resources: capacity.Resources{CPUMillis: previous.CPUMillis, MemoryBytes: previous.MemoryBytes, Instances: 1},
		Binding: capacity.Binding{
			Environment: ownership.Environment, Project: ownership.Project, Resource: ownership.Resource,
			Generation: ownership.Generation, Image: image.Reference,
		},
	})
	if err != nil {
		return result, err
	}
	reserved = true
	executionResult, err := s.executions.Start(ctx, executions.StartRequest{ExecutionID: result.Execution.ID, ProjectID: projectID, Spec: containers.Spec{
		Ownership: ownership, Image: image.Reference, User: previous.UserName,
		Command: command, Env: s3.environment(binding.environment(env)), Files: append(binding.files, s3.files...), Port: previous.Port,
		Access: containers.AccessProjectPublished, DataVolume: dataVolume,
		Limits: containers.Limits{CPUMillis: previous.CPUMillis, MemoryBytes: previous.MemoryBytes, PIDs: previous.PIDs, OpenFiles: previous.OpenFiles},
	}})
	result.Execution.DockerContainerID = executionResult.Container.ID
	if result.Execution.DockerContainerID != "" {
		err = errors.Join(err, s.store.SetContainerExecutionDockerID(ctx, projectID, result.Execution.ID, result.Execution.DockerContainerID))
	}
	if err != nil {
		return result, fmt.Errorf("%w: %w", ErrRuntimeNotReady, err)
	}
	if dataVolume != nil && !executionResult.Observation.VolumeMounted(*dataVolume) {
		return result, fmt.Errorf("container data volume %s is not mounted at %s: %w", dataVolume.Name, dataVolume.MountPath, fs.ErrInvalid)
	}
	readiness, err := s.containers.WaitReady(ctx, ownership, executionResult.Container.ID, containers.ReadinessProbe{
		Port: previous.Port, Path: previous.HealthPath, Timeout: time.Duration(previous.HealthTimeoutMS) * time.Millisecond,
		Interval: healthInterval, Statuses: acceptedStatuses(),
	})
	if err != nil {
		return result, fmt.Errorf("%w: %w", ErrRuntimeNotReady, err)
	}
	target, err := publishedTarget(readiness.Observation, previous.Port)
	if err != nil {
		return result, err
	}
	if err := config.ValidateRoutes([]config.Route{{Host: previous.Hostname, Target: target}}); err != nil {
		return result, fmt.Errorf("validate container route target: %w: %w", fs.ErrInvalid, err)
	}
	if result.Operation.Phase != operations.Activating {
		if err = s.advance(ctx, &result, operations.Progress{Phase: operations.Activating, Outcome: operations.InProgress}); err != nil {
			return result, err
		}
	}
	if _, err = s.store.ActivateContainerUpdate(ctx, result.Container, previous, result.Execution, target); err != nil {
		// A commit response may be lost. Keep the candidate until the committed
		// active pointer is known not to reference it.
		checkCtx, checkCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer checkCancel()
		actual, actualExecution, checkErr := s.store.ContainerResult(checkCtx, projectID, container.ID)
		if checkErr != nil || actual.ActiveExecutionID == nil || *actual.ActiveExecutionID != result.Execution.ID {
			preserveScene = true
			return result, errors.Join(fmt.Errorf("activate container update: %w", err), checkErr)
		}
		activated = true
		result.Container, result.Execution = actual, actualExecution
		result.Execution.Target = target
		err = nil
	} else {
		activated = true
	}
	result.Container.State, result.Execution.State = "active", "running"
	result.Execution.Target = target
	result.ActualState = ActualStateRunning
	if err := s.cleanupUpdatePredecessor(ctx, projectID, container.ID, result.Execution); err != nil {
		return result, err
	}
	return result, s.finish(ctx, &result)
}

// resumeUpdate continues an update operation that was accepted before. If the
// new execution already owns the active pointer, only the predecessor cleanup
// and the operation finalization remain. Otherwise the candidate is removed and
// the operation records a failure while the previous execution stays active.
func (s *Service) resumeUpdate(ctx context.Context, projectID uuid.UUID, result *Result) (Result, error) {
	container, execution, err := s.store.ContainerByOperation(ctx, projectID, result.Operation.ID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			failure, found, lookupErr := s.store.ContainerOperationFailure(ctx, projectID, result.Operation.ID)
			if lookupErr != nil {
				return *result, errors.Join(ErrLifecycleFailed, lookupErr)
			}
			if found {
				return *result, &RecordedLifecycleFailure{Failure: failure}
			}
			return *result, s.failLifecycleOperation(ctx, result, fmt.Errorf("%w: update execution is missing", ErrLifecycleFailed))
		}
		return *result, err
	}
	result.Container, result.Execution = container, execution
	if container.ActiveExecutionID != nil && *container.ActiveExecutionID == execution.ID {
		if execution.State != "running" {
			return *result, fmt.Errorf("%w: active update execution is %s", ErrLifecycleFailed, execution.State)
		}
		if err := s.cleanupUpdatePredecessor(ctx, projectID, container.ID, execution); err != nil {
			return *result, err
		}
		result.Container.State, result.Execution.State = "active", "running"
		return *result, s.finish(ctx, result)
	}
	var cause error = fmt.Errorf("%w: update did not activate a new execution", ErrLifecycleFailed)
	if execution.State == "failed" && execution.Failure != "" {
		cause = &RecordedLifecycleFailure{Failure: execution.Failure}
	}
	if execution.State == "pending" || execution.State == "running" {
		if err := s.abortUpdateExecution(ctx, projectID, container, execution, cause); err != nil {
			return *result, err
		}
	}
	return *result, s.failLifecycleOperation(ctx, result, cause)
}

// cleanupUpdatePredecessor stops and removes the Docker container of the
// execution that was running before the newly active one, releases its capacity
// and records it as stopped. The predecessor is located by its running state,
// not by generation: a failed candidate created by an earlier update must not be
// mistaken for the execution that is still serving. A missing predecessor means
// an earlier attempt already finished the cleanup.
func (s *Service) cleanupUpdatePredecessor(ctx context.Context, projectID, containerID uuid.UUID, next database.ContainerExecution) error {
	previous, found, err := s.store.RunningContainerPredecessor(ctx, projectID, containerID, next.ID)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	container := database.Container{ID: containerID, ProjectID: projectID}
	if err := s.executions.Stop(ctx, executions.StopRequest{
		ExecutionID: previous.ID, ProjectID: projectID,
		Ownership: s.executionOwnership(container, previous), ContainerID: previous.DockerContainerID,
	}); err != nil {
		return fmt.Errorf("%w: stop previous container execution %s: %w", ErrRuntimeStop, previous.ID, err)
	}
	return s.store.MarkContainerUpdateExecutionStopped(ctx, projectID, containerID, previous.ID)
}

// abortUpdateExecution removes the Docker container of a candidate execution,
// releases its capacity and records the execution as failed without changing
// the container's active execution.
func (s *Service) abortUpdateExecution(ctx context.Context, projectID uuid.UUID, container database.Container, execution database.ContainerExecution, cause error) error {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := s.executions.Stop(cleanupCtx, executions.StopRequest{
		ExecutionID: execution.ID, ProjectID: projectID,
		Ownership: s.executionOwnership(container, execution), ContainerID: execution.DockerContainerID,
	}); err != nil && !errors.Is(err, capacity.ErrReservationNotFound) {
		// A candidate interrupted between its execution record and capacity
		// reservation never reached Docker, so there is nothing to clean.
		return fmt.Errorf("%w: stop abandoned update execution %s: %w", ErrRuntimeStop, execution.ID, err)
	}
	return s.store.FailContainerUpdateExecution(cleanupCtx, projectID, container.ID, execution.ID, cause)
}
