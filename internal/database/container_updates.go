package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrContainerUpdateState reports that a container configuration update no
// longer matches the execution that was active when the request was accepted.
var ErrContainerUpdateState = errors.New("容器活动执行已变化")

// CreateContainerUpdateExecution records the next immutable configuration of an
// active container while its previous execution keeps serving. Unlike
// CreateContainerExecution it does not move the container to pending and it
// accepts an existing active execution. The new execution starts pending.
func (s *Store) CreateContainerUpdateExecution(ctx context.Context, projectID, containerID, previousExecutionID uuid.UUID, execution ContainerExecution) (Container, ContainerExecution, error) {
	if projectID == uuid.Nil || containerID == uuid.Nil || previousExecutionID == uuid.Nil {
		return Container{}, ContainerExecution{}, fmt.Errorf("create container update execution: project, container and previous execution IDs are required: %w", fs.ErrInvalid)
	}
	if execution.Command == nil {
		execution.Command = []string{}
	}
	if execution.Env == nil {
		execution.Env = []string{}
	}
	var container Container
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("project_id = ? AND id = ?", projectID, containerID).Take(&container).Error; err != nil {
			return fmt.Errorf("lock container %s for configuration update: %w", containerID, err)
		}
		if container.State != "active" || container.ActiveExecutionID == nil || *container.ActiveExecutionID != previousExecutionID {
			return fmt.Errorf("%w: container %s is %s", ErrContainerUpdateState, containerID, container.State)
		}
		var previousState string
		if err := tx.Raw("SELECT state FROM container_executions WHERE project_id = ? AND container_id = ? AND id = ?",
			projectID, containerID, previousExecutionID).Row().Scan(&previousState); err != nil {
			return fmt.Errorf("read active container execution %s: %w", previousExecutionID, err)
		}
		if previousState != "running" {
			return fmt.Errorf("%w: active execution %s is %s", ErrContainerUpdateState, previousExecutionID, previousState)
		}
		var pending bool
		if err := tx.Raw("SELECT EXISTS (SELECT 1 FROM container_executions WHERE project_id = ? AND container_id = ? AND state = 'pending')",
			projectID, containerID).Row().Scan(&pending); err != nil {
			return fmt.Errorf("inspect pending container execution %s: %w", containerID, err)
		}
		if pending {
			return ErrContainerPublicationPending
		}
		if err := tx.Raw("SELECT COALESCE(MAX(generation), 0) + 1 FROM container_executions WHERE container_id = ?", containerID).
			Row().Scan(&execution.Generation); err != nil {
			return fmt.Errorf("allocate container execution generation: %w", err)
		}
		execution.ProjectID = projectID
		execution.ContainerID = containerID
		execution.State = "pending"
		execution.Failure = ""
		if err := tx.Create(&execution).Error; err != nil {
			return fmt.Errorf("record container update execution %s: %w", execution.ID, err)
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	return container, execution, err
}

// ActivateContainerUpdate switches the active execution and the resource route
// target in one transaction while the previous execution keeps its record.
// The new execution must still be pending. If the container already points at
// the new execution the call reports the already committed result without
// advancing the route snapshot again.
func (s *Store) ActivateContainerUpdate(ctx context.Context, container Container, previous, next ContainerExecution, target string) (int64, error) {
	if container.ProjectID == uuid.Nil || container.ID == uuid.Nil || previous.ID == uuid.Nil || next.ID == uuid.Nil || target == "" {
		return 0, fmt.Errorf("activate container update: identifiers and target are required: %w", fs.ErrInvalid)
	}
	var version int64
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Raw("SELECT version FROM route_snapshot WHERE id = 1 FOR UPDATE").Row().Scan(&version); err != nil {
			return fmt.Errorf("lock route snapshot version: %w", err)
		}
		var current Container
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("project_id = ? AND id = ?", container.ProjectID, container.ID).Take(&current).Error; err != nil {
			return fmt.Errorf("lock container %s: %w", container.ID, err)
		}
		if current.ActiveExecutionID == nil {
			return fmt.Errorf("%w: container %s has no active execution", ErrContainerUpdateState, container.ID)
		}
		if *current.ActiveExecutionID == next.ID {
			return nil
		}
		if *current.ActiveExecutionID != previous.ID {
			return fmt.Errorf("%w: container %s active execution is %s", ErrContainerUpdateState, container.ID, *current.ActiveExecutionID)
		}
		result := tx.Model(&ContainerExecution{}).
			Where("project_id = ? AND container_id = ? AND id = ? AND state = 'pending'", next.ProjectID, next.ContainerID, next.ID).
			Updates(map[string]any{
				"docker_container_id": next.DockerContainerID,
				"target":              target,
				"state":               "running",
				"failure":             "",
				"observed_state":      ContainerObservedRunning,
				"observed_at":         gorm.Expr("CURRENT_TIMESTAMP"),
				"observation_version": gorm.Expr("observation_version + 1"),
			})
		if result.Error != nil {
			return fmt.Errorf("activate container update execution %s: %w", next.ID, result.Error)
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("container update execution %s is not pending", next.ID)
		}
		if err := tx.Model(&Container{}).
			Where("project_id = ? AND id = ?", container.ProjectID, container.ID).
			Updates(map[string]any{"active_execution_id": next.ID, "state": "active", "failure": ""}).Error; err != nil {
			return fmt.Errorf("activate container %s: %w", container.ID, err)
		}
		route := tx.Model(&ProjectRoute{}).
			Where("project_id = ? AND resource = ?", container.ProjectID.String(), container.ID.String()).
			Updates(map[string]any{"target": target, "updated_at": gorm.Expr("CURRENT_TIMESTAMP")})
		if route.Error != nil {
			return fmt.Errorf("update container route target: %w", route.Error)
		}
		if route.RowsAffected == 0 {
			var conflict bool
			if err := tx.Raw("SELECT EXISTS (SELECT 1 FROM project_routes WHERE host = ? AND (project_id <> ? OR path_prefix = '/'))",
				next.Hostname, container.ProjectID).Row().Scan(&conflict); err != nil {
				return fmt.Errorf("check container host %q: %w", next.Hostname, err)
			}
			if conflict {
				return ErrRouteConflict
			}
			restored := ProjectRoute{
				ID:         uuid.NewString(),
				ProjectID:  container.ProjectID.String(),
				Resource:   container.ID.String(),
				Host:       next.Hostname,
				PathPrefix: next.PathPrefix,
				Target:     target,
			}
			if err := tx.Create(&restored).Error; err != nil {
				return routeWriteError("restore container route", err)
			}
		}
		return tx.Raw("UPDATE route_snapshot SET version = version + 1 WHERE id = 1 RETURNING version").Row().Scan(&version)
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	return version, err
}

// MarkContainerUpdateExecutionStopped records the previous execution as stopped
// after its Docker container is removed and its capacity is released. The
// container's active pointer belongs to the new execution and is not changed.
func (s *Store) MarkContainerUpdateExecutionStopped(ctx context.Context, projectID, containerID, executionID uuid.UUID) error {
	if projectID == uuid.Nil || containerID == uuid.Nil || executionID == uuid.Nil {
		return fmt.Errorf("stop container update execution: identifiers are required: %w", fs.ErrInvalid)
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var container Container
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("project_id = ? AND id = ?", projectID, containerID).Take(&container).Error; err != nil {
			return fmt.Errorf("lock container %s: %w", containerID, err)
		}
		if container.ActiveExecutionID != nil && *container.ActiveExecutionID == executionID {
			return fmt.Errorf("%w: execution %s is still active", ErrContainerUpdateState, executionID)
		}
		result := tx.Model(&ContainerExecution{}).
			Where("project_id = ? AND container_id = ? AND id = ?", projectID, containerID, executionID).
			Updates(map[string]any{
				"state":               "stopped",
				"failure":             "",
				"target":              "",
				"observed_state":      ContainerObservedAbsent,
				"observed_at":         gorm.Expr("CURRENT_TIMESTAMP"),
				"observation_version": gorm.Expr("observation_version + 1"),
			})
		if result.Error != nil {
			return fmt.Errorf("stop container update execution %s: %w", executionID, result.Error)
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("container update execution %s does not exist", executionID)
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}

// FailContainerUpdateExecution records a failed candidate execution after its
// Docker container is removed and its capacity is released. The active
// execution of the container is never changed.
func (s *Store) FailContainerUpdateExecution(ctx context.Context, projectID, containerID, executionID uuid.UUID, cause error) error {
	if projectID == uuid.Nil || containerID == uuid.Nil || executionID == uuid.Nil {
		return fmt.Errorf("fail container update execution: identifiers are required: %w", fs.ErrInvalid)
	}
	if cause == nil {
		return fmt.Errorf("fail container update execution: cause is required: %w", fs.ErrInvalid)
	}
	message := cause.Error()
	if message == "" {
		message = "container configuration update failed"
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var container Container
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("project_id = ? AND id = ?", projectID, containerID).Take(&container).Error; err != nil {
			return fmt.Errorf("lock container %s: %w", containerID, err)
		}
		if container.ActiveExecutionID != nil && *container.ActiveExecutionID == executionID {
			return fmt.Errorf("%w: execution %s is still active", ErrContainerUpdateState, executionID)
		}
		result := tx.Model(&ContainerExecution{}).
			Where("project_id = ? AND container_id = ? AND id = ?", projectID, containerID, executionID).
			Updates(map[string]any{
				"state":               "failed",
				"failure":             message,
				"target":              "",
				"observed_state":      ContainerObservedAbsent,
				"observed_at":         gorm.Expr("CURRENT_TIMESTAMP"),
				"observation_version": gorm.Expr("observation_version + 1"),
			})
		if result.Error != nil {
			return fmt.Errorf("fail container update execution %s: %w", executionID, result.Error)
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("container update execution %s does not exist", executionID)
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}

// RunningContainerPredecessor returns the running execution that still has to
// be stopped after a configuration update activated the excluded execution.
// Failed or stopped candidates are not predecessors. found is false when the
// predecessor was already cleaned up, which makes a repeated cleanup safe.
func (s *Store) RunningContainerPredecessor(ctx context.Context, projectID, containerID, excludeExecutionID uuid.UUID) (ContainerExecution, bool, error) {
	if projectID == uuid.Nil || containerID == uuid.Nil || excludeExecutionID == uuid.Nil {
		return ContainerExecution{}, false, fmt.Errorf("read running container predecessor: identifiers are required: %w", fs.ErrInvalid)
	}
	var execution ContainerExecution
	err := s.DB.WithContext(ctx).
		Where("project_id = ? AND container_id = ? AND state = 'running' AND id <> ?", projectID, containerID, excludeExecutionID).
		Order("generation DESC").Take(&execution).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ContainerExecution{}, false, nil
	}
	if err != nil {
		return ContainerExecution{}, false, fmt.Errorf("read running container %s predecessor: %w", containerID, err)
	}
	return execution, true, nil
}

// ContainerOperationInProgress reports whether a container still has an
// in-progress operation other than exclude. Create operations are keyed by the
// container name and lifecycle operations by the container identifier.
func (s *Store) ContainerOperationInProgress(ctx context.Context, projectID, containerID uuid.UUID, name string, exclude uuid.UUID) (bool, error) {
	if projectID == uuid.Nil || containerID == uuid.Nil || name == "" {
		return false, fmt.Errorf("inspect container operations: project, container and name are required: %w", fs.ErrInvalid)
	}
	var exists bool
	err := s.DB.WithContext(ctx).Raw(`
		SELECT EXISTS (
			SELECT 1 FROM operations
			WHERE project_id = ? AND outcome = 'in_progress' AND id <> ?
			  AND (action = ? OR split_part(action, ':', 2) = ?)
		)`, projectID, exclude, "container.create:"+name, containerID.String()).Row().Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("inspect container %s operations: %w", containerID, err)
	}
	return exists, nil
}
