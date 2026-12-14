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

const MaxWorkerReplicas = 64

var ErrWorkerReplicasUnsupported = errors.New("Durable Object Worker 不支持多个副本")

// WorkerScale records the desired replica count for one explicit scale
// operation. FailureKind and Failure preserve a terminal result for idempotent
// retries.
type WorkerScale struct {
	OperationID     uuid.UUID `gorm:"primaryKey"`
	ProjectID       uuid.UUID
	WorkerID        uuid.UUID
	DeploymentID    uuid.UUID
	DesiredReplicas int64
	FailureKind     string
	Failure         string
}

func (WorkerScale) TableName() string { return "worker_scales" }

// ActiveWorker returns a named Worker and its active deployment. A Worker
// without an active deployment cannot be scaled.
func (s *Store) ActiveWorker(ctx context.Context, projectID uuid.UUID, name string) (Worker, WorkerDeployment, error) {
	var worker Worker
	if err := s.DB.WithContext(ctx).Where("project_id = ? AND name = ?", projectID, name).Take(&worker).Error; err != nil {
		return Worker{}, WorkerDeployment{}, err
	}
	if worker.ActiveDeploymentID == nil {
		return worker, WorkerDeployment{}, ErrWorkerDeploymentNotReady
	}
	deployment, _, err := s.WorkerDeployment(ctx, projectID, *worker.ActiveDeploymentID)
	return worker, deployment, err
}

// WorkerHasDurableObjects reports whether a Worker owns persistent Durable
// Object namespaces. Such a Worker is not stateless and cannot replicate its
// exclusive storage writer.
func (s *Store) WorkerHasDurableObjects(ctx context.Context, projectID, workerID uuid.UUID) (bool, error) {
	var found bool
	if err := s.DB.WithContext(ctx).Raw(
		"SELECT EXISTS (SELECT 1 FROM worker_durable_namespaces WHERE project_id = ? AND worker_id = ?)",
		projectID, workerID,
	).Row().Scan(&found); err != nil {
		return false, fmt.Errorf("check Durable Object namespaces for Worker %s: %w", workerID, err)
	}
	return found, nil
}

func (s *Store) CreateWorkerScale(ctx context.Context, scale WorkerScale) error {
	if scale.OperationID == uuid.Nil || scale.ProjectID == uuid.Nil || scale.WorkerID == uuid.Nil || scale.DeploymentID == uuid.Nil {
		return fmt.Errorf("create Worker scale requires operation, project, Worker and deployment identifiers: %w", fs.ErrInvalid)
	}
	if scale.DesiredReplicas < 1 || scale.DesiredReplicas > MaxWorkerReplicas {
		return fmt.Errorf("Worker desired replicas must be between 1 and %d: %w", MaxWorkerReplicas, fs.ErrInvalid)
	}
	if err := s.DB.WithContext(ctx).Create(&scale).Error; err != nil {
		return fmt.Errorf("record Worker scale operation %s: %w", scale.OperationID, err)
	}
	return nil
}

func (s *Store) WorkerScaleByOperation(ctx context.Context, projectID, operationID uuid.UUID) (WorkerScale, error) {
	var scale WorkerScale
	if err := s.DB.WithContext(ctx).
		Where("project_id = ? AND operation_id = ?", projectID, operationID).
		Take(&scale).Error; err != nil {
		return WorkerScale{}, err
	}
	return scale, nil
}

func (s *Store) FailWorkerScale(ctx context.Context, projectID, operationID uuid.UUID, kind string, cause error) error {
	if cause == nil {
		return fmt.Errorf("record Worker scale failure requires a cause: %w", fs.ErrInvalid)
	}
	result := s.DB.WithContext(ctx).Model(&WorkerScale{}).
		Where("project_id = ? AND operation_id = ?", projectID, operationID).
		Updates(map[string]any{"failure_kind": kind, "failure": cause.Error()})
	if result.Error != nil {
		return fmt.Errorf("record Worker scale operation %s failure: %w", operationID, result.Error)
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("Worker scale operation %s does not exist", operationID)
	}
	return nil
}

// CreateWorkerReplicaExecutions allocates pending replicas for one scale
// operation. The Worker row lock serializes generation allocation and ensures
// only the current active deployment can gain replicas.
func (s *Store) CreateWorkerReplicaExecutions(ctx context.Context, projectID, workerID, deploymentID, operationID uuid.UUID, count int) ([]WorkerExecution, error) {
	if count <= 0 {
		return nil, fmt.Errorf("create Worker replicas requires a positive count: %w", fs.ErrInvalid)
	}
	var created []WorkerExecution
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var worker Worker
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("project_id = ? AND id = ?", projectID, workerID).Take(&worker).Error; err != nil {
			return err
		}
		if worker.ActiveDeploymentID == nil || *worker.ActiveDeploymentID != deploymentID {
			return ErrWorkerDeploymentNotReady
		}
		var maximum uint64
		if err := tx.Raw("SELECT COALESCE(MAX(generation), 0) FROM worker_executions WHERE worker_id = ?", workerID).Row().Scan(&maximum); err != nil {
			return err
		}
		created = make([]WorkerExecution, 0, count)
		for range count {
			maximum++
			created = append(created, WorkerExecution{
				ID: uuid.New(), ProjectID: projectID, WorkerID: workerID, DeploymentID: deploymentID,
				OperationID: operationID, Generation: maximum, State: "pending",
			})
		}
		if err := tx.Create(&created).Error; err != nil {
			return fmt.Errorf("record Worker deployment %s replicas: %w", deploymentID, err)
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, fmt.Errorf("create Worker replicas for deployment %s: %w", deploymentID, err)
	}
	return created, nil
}

// CommitWorkerScaleUp marks all pending replicas of one scale operation ready
// and replaces the Worker route targets in the same transaction as the desired
// replica count.
func (s *Store) CommitWorkerScaleUp(ctx context.Context, projectID, workerID, deploymentID, operationID uuid.UUID, desired int64, endpoints map[uuid.UUID]string) (int64, error) {
	if desired < 1 || desired > MaxWorkerReplicas {
		return 0, fmt.Errorf("Worker desired replicas must be between 1 and %d: %w", MaxWorkerReplicas, fs.ErrInvalid)
	}
	var version int64
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Raw("SELECT version FROM route_snapshot WHERE id = 1 FOR UPDATE").Row().Scan(&version); err != nil {
			return err
		}
		var worker Worker
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("project_id = ? AND id = ?", projectID, workerID).Take(&worker).Error; err != nil {
			return err
		}
		if worker.ActiveDeploymentID == nil || *worker.ActiveDeploymentID != deploymentID {
			return ErrWorkerDeploymentNotReady
		}
		var deployment WorkerDeployment
		if err := tx.Where("project_id = ? AND id = ?", projectID, deploymentID).Take(&deployment).Error; err != nil {
			return err
		}
		for executionID, endpoint := range endpoints {
			result := tx.Model(&WorkerExecution{}).
				Where("project_id = ? AND deployment_id = ? AND id = ? AND operation_id = ? AND state = 'pending'",
					projectID, deploymentID, executionID, operationID).
				Updates(map[string]any{"target": endpoint, "state": "running"})
			if result.Error != nil {
				return fmt.Errorf("activate Worker replica %s: %w", executionID, result.Error)
			}
			if result.RowsAffected != 1 {
				return fmt.Errorf("Worker replica %s is not pending for operation %s: %w", executionID, operationID, ErrWorkerDeploymentNotReady)
			}
		}
		var running []WorkerExecution
		if err := tx.Where("project_id = ? AND deployment_id = ? AND state = 'running'", projectID, deploymentID).
			Order("generation ASC").Find(&running).Error; err != nil {
			return err
		}
		if len(running) != int(desired) {
			return fmt.Errorf("Worker deployment %s has %d running replicas, desired %d", deploymentID, len(running), desired)
		}
		targets := make([]string, 0, len(running))
		for _, execution := range running {
			if execution.Target == "" {
				return fmt.Errorf("Worker execution %s has no ready upstream", execution.ID)
			}
			targets = append(targets, execution.Target)
		}
		var route ProjectRoute
		err := tx.Where("project_id = ? AND resource = ? AND host = ? AND path_prefix = '/' AND static_site_version_id IS NULL",
			projectID.String(), workerID.String(), deployment.Hostname).Take(&route).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("Worker %s has no owned route for %s: %w", workerID, deployment.Hostname, ErrRouteConflict)
		}
		if err != nil {
			return err
		}
		if err := tx.Model(&route).Updates(map[string]any{"target": targets[0], "updated_at": gorm.Expr("CURRENT_TIMESTAMP")}).Error; err != nil {
			return routeWriteError("update Worker route targets", err)
		}
		if err := replaceRouteTargets(tx, route.ID, targets); err != nil {
			return err
		}
		if err := tx.Model(&WorkerDeployment{}).Where("project_id = ? AND id = ?", projectID, deploymentID).
			Update("desired_replicas", desired).Error; err != nil {
			return fmt.Errorf("record Worker deployment %s desired replicas: %w", deploymentID, err)
		}
		return tx.Raw("UPDATE route_snapshot SET version = version + 1 WHERE id = 1 RETURNING version").Row().Scan(&version)
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return 0, err
	}
	return version, nil
}

// BeginWorkerScaleDown removes excess replicas from the active route and marks
// them draining. Repeated calls return already-draining replicas without
// advancing the route snapshot again.
func (s *Store) BeginWorkerScaleDown(ctx context.Context, projectID, workerID, deploymentID uuid.UUID, desired int64) ([]WorkerExecution, int64, error) {
	if desired < 1 || desired > MaxWorkerReplicas {
		return nil, 0, fmt.Errorf("Worker desired replicas must be between 1 and %d: %w", MaxWorkerReplicas, fs.ErrInvalid)
	}
	var version int64
	var draining []WorkerExecution
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Raw("SELECT version FROM route_snapshot WHERE id = 1 FOR UPDATE").Row().Scan(&version); err != nil {
			return err
		}
		var worker Worker
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("project_id = ? AND id = ?", projectID, workerID).Take(&worker).Error; err != nil {
			return err
		}
		if worker.ActiveDeploymentID == nil || *worker.ActiveDeploymentID != deploymentID {
			return ErrWorkerDeploymentNotReady
		}
		var deployment WorkerDeployment
		if err := tx.Where("project_id = ? AND id = ?", projectID, deploymentID).Take(&deployment).Error; err != nil {
			return err
		}
		var running []WorkerExecution
		if err := tx.Where("project_id = ? AND deployment_id = ? AND state = 'running'", projectID, deploymentID).
			Order("generation ASC").Find(&running).Error; err != nil {
			return err
		}
		if len(running) < int(desired) {
			return fmt.Errorf("Worker deployment %s has %d running replicas, fewer than desired %d", deploymentID, len(running), desired)
		}
		extras := running[desired:]
		changed := len(extras) > 0
		for _, execution := range extras {
			result := tx.Model(&WorkerExecution{}).
				Where("project_id = ? AND id = ? AND state = 'running'", projectID, execution.ID).
				Update("state", "draining")
			if result.Error != nil {
				return fmt.Errorf("mark Worker replica %s draining: %w", execution.ID, result.Error)
			}
			if result.RowsAffected != 1 {
				return fmt.Errorf("Worker replica %s is not running", execution.ID)
			}
		}
		if changed {
			targets := make([]string, 0, desired)
			for _, execution := range running[:desired] {
				if execution.Target == "" {
					return fmt.Errorf("Worker execution %s has no ready upstream", execution.ID)
				}
				targets = append(targets, execution.Target)
			}
			var route ProjectRoute
			err := tx.Where("project_id = ? AND resource = ? AND host = ? AND path_prefix = '/' AND static_site_version_id IS NULL",
				projectID.String(), workerID.String(), deployment.Hostname).Take(&route).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("Worker %s has no owned route for %s: %w", workerID, deployment.Hostname, ErrRouteConflict)
			}
			if err != nil {
				return err
			}
			if err := tx.Model(&route).Updates(map[string]any{"target": targets[0], "updated_at": gorm.Expr("CURRENT_TIMESTAMP")}).Error; err != nil {
				return routeWriteError("replace Worker route targets", err)
			}
			if err := replaceRouteTargets(tx, route.ID, targets); err != nil {
				return err
			}
			if err := tx.Raw("UPDATE route_snapshot SET version = version + 1 WHERE id = 1 RETURNING version").Row().Scan(&version); err != nil {
				return err
			}
		}
		if err := tx.Where("project_id = ? AND deployment_id = ? AND state = 'draining'", projectID, deploymentID).
			Order("generation DESC").Find(&draining).Error; err != nil {
			return err
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, 0, err
	}
	return draining, version, nil
}

func (s *Store) MarkWorkerExecutionStopped(ctx context.Context, projectID, executionID uuid.UUID) error {
	result := s.DB.WithContext(ctx).Model(&WorkerExecution{}).
		Where("project_id = ? AND id = ? AND state <> 'stopped'", projectID, executionID).
		Update("state", "stopped")
	if result.Error != nil {
		return fmt.Errorf("mark Worker execution %s stopped: %w", executionID, result.Error)
	}
	if result.RowsAffected == 1 {
		return nil
	}
	var execution WorkerExecution
	if err := s.DB.WithContext(ctx).Where("project_id = ? AND id = ?", projectID, executionID).Take(&execution).Error; err != nil {
		return err
	}
	if execution.State != "stopped" {
		return fmt.Errorf("Worker execution %s remains %s", executionID, execution.State)
	}
	return nil
}

func (s *Store) FinishWorkerScaleDown(ctx context.Context, projectID, workerID, deploymentID uuid.UUID, desired int64) error {
	if desired < 1 || desired > MaxWorkerReplicas {
		return fmt.Errorf("Worker desired replicas must be between 1 and %d: %w", MaxWorkerReplicas, fs.ErrInvalid)
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var worker Worker
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("project_id = ? AND id = ?", projectID, workerID).Take(&worker).Error; err != nil {
			return err
		}
		if worker.ActiveDeploymentID == nil || *worker.ActiveDeploymentID != deploymentID {
			return ErrWorkerDeploymentNotReady
		}
		var draining int64
		if err := tx.Model(&WorkerExecution{}).
			Where("project_id = ? AND deployment_id = ? AND state = 'draining'", projectID, deploymentID).
			Count(&draining).Error; err != nil {
			return err
		}
		if draining != 0 {
			return fmt.Errorf("Worker deployment %s still has %d draining replicas", deploymentID, draining)
		}
		var running int64
		if err := tx.Model(&WorkerExecution{}).
			Where("project_id = ? AND deployment_id = ? AND state = 'running'", projectID, deploymentID).
			Count(&running).Error; err != nil {
			return err
		}
		if running != desired {
			return fmt.Errorf("Worker deployment %s has %d running replicas, desired %d", deploymentID, running, desired)
		}
		return tx.Model(&WorkerDeployment{}).
			Where("project_id = ? AND id = ?", projectID, deploymentID).
			Update("desired_replicas", desired).Error
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}
