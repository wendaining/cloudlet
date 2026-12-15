package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/operations"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrWorkerAlreadyActive = errors.New("Worker already has an active deployment")
var ErrWorkerPublicationPending = errors.New("Worker already has a pending or ready publication")
var ErrWorkerHostnameChanged = errors.New("Worker candidate must use the active hostname")
var ErrWorkerDeploymentNotReady = errors.New("Worker deployment is not ready for activation")
var ErrWorkerServiceTargetNotFound = errors.New("Worker service target does not exist in the project")
var ErrWorkerServiceTargetUnavailable = errors.New("Worker service target is not active")

type Worker struct {
	ID                 uuid.UUID
	ProjectID          uuid.UUID
	Name               string
	ActiveDeploymentID *uuid.UUID
	CreatedAt          time.Time
}

func (s *Store) WorkerByID(ctx context.Context, projectID, workerID uuid.UUID) (Worker, error) {
	if projectID == uuid.Nil || workerID == uuid.Nil {
		return Worker{}, fmt.Errorf("读取 Worker 需要项目和 Worker 标识: %w", fs.ErrInvalid)
	}
	var worker Worker
	if err := s.DB.WithContext(ctx).Where("project_id = ? AND id = ?", projectID, workerID).Take(&worker).Error; err != nil {
		return Worker{}, fmt.Errorf("读取项目 %s 的 Worker %s: %w", projectID, workerID, err)
	}
	return worker, nil
}

// WorkerDeployment contains the immutable deployment inputs and its outcome.
type WorkerDeployment struct {
	ID                 uuid.UUID
	ProjectID          uuid.UUID
	WorkerID           uuid.UUID
	OperationID        uuid.UUID
	ArtifactDigest     string
	ConfigDigest       string
	ManifestDigest     string
	Entry              string
	CompatibilityDate  string
	CompatibilityFlags []string `gorm:"serializer:json;type:jsonb"`
	RuntimeVersion     string
	RuntimeImage       string
	Hostname           string
	CPUMillis          int64
	MemoryBytes        int64
	DesiredReplicas    int64
	EnvironmentFiles   map[string]string `gorm:"serializer:json;type:jsonb"`
	State              string
	Failure            string
	CreatedAt          time.Time
	Secrets            []WorkerDeploymentSecret         `gorm:"-"`
	ServiceBindings    []WorkerDeploymentServiceBinding `gorm:"-"`
}

// WorkerDeploymentCursor identifies a position in the Worker deployment order.
type WorkerDeploymentCursor struct {
	CreatedAt time.Time
	ID        uuid.UUID
}

// WorkerDeploymentSecret fixes a project secret version to one deployment.
// Only the binding metadata is stored; the value stays in project_secret_versions.
type WorkerDeploymentSecret struct {
	DeploymentID    uuid.UUID `gorm:"primaryKey"`
	Name            string    `gorm:"primaryKey"`
	SecretVersionID uuid.UUID
}

// WorkerDeploymentServiceBinding records one authorized reference to another
// Worker in the same project. TargetHostname is the immutable public host
// resolved when the referencing deployment was created.
type WorkerDeploymentServiceBinding struct {
	ProjectID        uuid.UUID `gorm:"primaryKey"`
	DeploymentID     uuid.UUID `gorm:"primaryKey"`
	Name             string    `gorm:"primaryKey"`
	TargetWorkerID   uuid.UUID
	TargetWorkerName string
	TargetHostname   string
}

// WorkerServiceTarget contains the active deployment and running execution of
// a Worker referenced by a service binding.
type WorkerServiceTarget struct {
	Worker     Worker
	Deployment WorkerDeployment
	Execution  WorkerExecution
}

type WorkerExecution struct {
	ID                 uuid.UUID
	ProjectID          uuid.UUID
	WorkerID           uuid.UUID
	DeploymentID       uuid.UUID
	OperationID        uuid.UUID
	Generation         uint64
	ContainerID        string
	Target             string
	State              string
	ObservationVersion int64
	LastExit           WorkerExit `gorm:"embedded;embeddedPrefix:last_exit_"`
}

// CheckWorkerPublication validates the deployment before writing artifacts.
func (s *Store) CheckWorkerPublication(ctx context.Context, projectID uuid.UUID, name, hostname string, stage bool) error {
	db := s.DB.WithContext(ctx)
	var worker Worker
	err := db.Where("project_id = ? AND name = ?", projectID, name).Take(&worker).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if stage {
			return ErrWorkerDeploymentNotReady
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect Worker %s/%s: %w", projectID, name, err)
	}
	return checkWorkerPublication(db, worker, hostname, stage)
}

func checkWorkerPublication(db *gorm.DB, worker Worker, hostname string, stage bool) error {
	if worker.ActiveDeploymentID != nil {
		if !stage {
			return ErrWorkerAlreadyActive
		}
		var active WorkerDeployment
		if err := db.Where("id = ? AND project_id = ?", *worker.ActiveDeploymentID, worker.ProjectID).Take(&active).Error; err != nil {
			return err
		}
		if active.Hostname != hostname {
			return ErrWorkerHostnameChanged
		}
	} else if stage {
		return ErrWorkerDeploymentNotReady
	}
	var pending bool
	err := db.Raw(`SELECT EXISTS (
		SELECT 1 FROM worker_deployments d JOIN worker_executions e ON e.deployment_id = d.id
		WHERE d.worker_id = ? AND (d.state IN ('pending', 'ready') OR (d.state = 'retired' AND e.state IN ('running','draining')))
		UNION ALL
		SELECT 1 FROM worker_stops s JOIN operations o ON o.id=s.operation_id
		WHERE s.worker_id = ? AND o.outcome = 'in_progress'
	)`, worker.ID, worker.ID).Row().Scan(&pending)
	if err != nil {
		return err
	}
	if pending {
		return ErrWorkerPublicationPending
	}
	return nil
}

// CreateWorkerDeployment records a complete artifact before starting runtime work.
func (s *Store) CreateWorkerDeployment(ctx context.Context, name string, deployment WorkerDeployment, stage bool) (WorkerDeployment, WorkerExecution, error) {
	if deployment.CompatibilityFlags == nil {
		deployment.CompatibilityFlags = []string{}
	}
	if deployment.DesiredReplicas == 0 {
		deployment.DesiredReplicas = 1
	}
	if deployment.EnvironmentFiles == nil {
		deployment.EnvironmentFiles = map[string]string{}
	}
	worker := Worker{ID: uuid.New(), ProjectID: deployment.ProjectID, Name: name}
	execution := WorkerExecution{ID: uuid.New(), ProjectID: deployment.ProjectID, DeploymentID: deployment.ID, OperationID: deployment.OperationID, State: "pending"}
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "project_id"}, {Name: "name"}}, DoNothing: true}).Create(&worker).Error; err != nil {
			return fmt.Errorf("create Worker %s/%s: %w", deployment.ProjectID, name, err)
		}
		worker = Worker{}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("project_id = ? AND name = ?", deployment.ProjectID, name).Take(&worker).Error; err != nil {
			return err
		}
		if err := checkWorkerPublication(tx, worker, deployment.Hostname, stage); err != nil {
			return err
		}
		deployment.WorkerID = worker.ID
		execution.WorkerID = worker.ID
		if err := tx.Raw("SELECT COALESCE(MAX(generation), 0) + 1 FROM worker_executions WHERE worker_id = ?", worker.ID).Row().Scan(&execution.Generation); err != nil {
			return err
		}
		if err := tx.Create(&deployment).Error; err != nil {
			return fmt.Errorf("record Worker deployment %s: %w", deployment.ID, err)
		}
		if len(deployment.Secrets) > 0 {
			bindings := make([]WorkerDeploymentSecret, len(deployment.Secrets))
			for i, secret := range deployment.Secrets {
				secret.DeploymentID = deployment.ID
				bindings[i] = secret
			}
			if err := tx.Create(&bindings).Error; err != nil {
				return fmt.Errorf("record Worker deployment %s secret bindings: %w", deployment.ID, err)
			}
			deployment.Secrets = bindings
		}
		if len(deployment.ServiceBindings) > 0 {
			bindings := make([]WorkerDeploymentServiceBinding, len(deployment.ServiceBindings))
			for i, binding := range deployment.ServiceBindings {
				binding.ProjectID = deployment.ProjectID
				binding.DeploymentID = deployment.ID
				bindings[i] = binding
			}
			if err := tx.Create(&bindings).Error; err != nil {
				return fmt.Errorf("record Worker deployment %s service bindings: %w", deployment.ID, err)
			}
			deployment.ServiceBindings = bindings
		}
		return tx.Create(&execution).Error
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	return deployment, execution, err
}

// ListWorkerDeployments returns one project Worker and its immutable versions
// newest first, starting after the given cursor position.
func (s *Store) ListWorkerDeployments(ctx context.Context, projectID uuid.UUID, name string, after *WorkerDeploymentCursor, limit int) (Worker, []WorkerDeployment, error) {
	var worker Worker
	if err := s.DB.WithContext(ctx).
		Select("id, project_id, name, active_deployment_id, created_at").
		Where("project_id = ? AND name = ?", projectID, name).
		Take(&worker).Error; err != nil {
		return Worker{}, nil, fmt.Errorf("find Worker %q in project %s: %w", name, projectID, err)
	}
	items := make([]WorkerDeployment, 0)
	query := s.DB.WithContext(ctx).
		Select("id, project_id, worker_id, operation_id, artifact_digest, config_digest, entry, compatibility_date, compatibility_flags, runtime_version, runtime_image, hostname, cpu_millis, memory_bytes, state, failure, created_at").
		Where("project_id = ? AND worker_id = ?", projectID, worker.ID)
	if after != nil {
		query = query.Where("(created_at, id) < (?, ?)", after.CreatedAt, after.ID)
	}
	if err := query.Order("created_at DESC, id DESC").Limit(limit).Find(&items).Error; err != nil {
		return Worker{}, nil, fmt.Errorf("list deployments for Worker %s in project %s: %w", worker.ID, projectID, err)
	}
	return worker, items, nil
}

// WorkerResourceRecord pairs a project Worker with its active or latest
// deployment, execution and most recent operation.
type WorkerResourceRecord struct {
	Worker             Worker
	Deployment         WorkerDeployment
	Execution          WorkerExecution
	LatestDeploymentID uuid.UUID
	Operation          operations.Operation
}

// ProjectWorkerResources returns every Worker in one project ordered by
// creation time along with its active or latest deployment, execution and most
// recent operation across deployments and activations.
func (s *Store) ProjectWorkerResources(ctx context.Context, projectID uuid.UUID) ([]WorkerResourceRecord, error) {
	if projectID == uuid.Nil {
		return nil, fmt.Errorf("查询项目 Worker 列表需要项目标识: %w", fs.ErrInvalid)
	}
	var list []Worker
	if err := s.DB.WithContext(ctx).Where("project_id = ?", projectID).Order("created_at, id").Find(&list).Error; err != nil {
		return nil, fmt.Errorf("查询项目 %s 的 Worker 列表: %w", projectID, err)
	}
	records := make([]WorkerResourceRecord, 0, len(list))
	for _, worker := range list {
		var latestExecution WorkerExecution
		if err := s.DB.WithContext(ctx).
			Where("project_id = ? AND worker_id = ?", projectID, worker.ID).
			Order("generation DESC, id DESC").
			Take(&latestExecution).Error; err != nil {
			return nil, fmt.Errorf("读取 Worker %s 最新执行记录: %w", worker.ID, err)
		}
		targetDeploymentID := latestExecution.DeploymentID
		if worker.ActiveDeploymentID != nil {
			targetDeploymentID = *worker.ActiveDeploymentID
		}
		deployment, execution, err := s.WorkerDeployment(ctx, projectID, targetDeploymentID)
		if err != nil {
			return nil, fmt.Errorf("读取 Worker %s 部署版本 %s: %w", worker.ID, targetDeploymentID, err)
		}
		op, err := s.LatestWorkerOperation(ctx, projectID, worker.ID)
		if err != nil {
			return nil, err
		}
		records = append(records, WorkerResourceRecord{
			Worker:             worker,
			Deployment:         deployment,
			Execution:          execution,
			LatestDeploymentID: latestExecution.DeploymentID,
			Operation:          op,
		})
	}
	return records, nil
}

// LatestWorkerOperation reads the most recent operation of one Worker across
// its deployments, activations, replica changes and stops.
func (s *Store) LatestWorkerOperation(ctx context.Context, projectID, workerID uuid.UUID) (operations.Operation, error) {
	if projectID == uuid.Nil || workerID == uuid.Nil {
		return operations.Operation{}, fmt.Errorf("读取 Worker 最近操作需要项目和 Worker 标识: %w", fs.ErrInvalid)
	}
	var op operations.Operation
	err := s.DB.WithContext(ctx).Raw(`
		SELECT * FROM operations
		WHERE project_id = ?
		  AND id IN (
			SELECT operation_id FROM worker_deployments WHERE project_id = ? AND worker_id = ?
			UNION
			SELECT operation_id FROM worker_activations WHERE project_id = ? AND worker_id = ?
			UNION
			SELECT operation_id FROM worker_scales WHERE project_id = ? AND worker_id = ?
			UNION
			SELECT operation_id FROM worker_stops WHERE project_id = ? AND worker_id = ?
		  )
		ORDER BY created_at DESC, id DESC
		LIMIT 1`,
		projectID, projectID, workerID, projectID, workerID, projectID, workerID, projectID, workerID,
	).Take(&op).Error
	if err != nil {
		return operations.Operation{}, fmt.Errorf("读取 Worker %s 的最近操作: %w", workerID, err)
	}
	return op, nil
}

func (s *Store) WorkerDeployment(ctx context.Context, projectID, deploymentID uuid.UUID) (WorkerDeployment, WorkerExecution, error) {
	var deployment WorkerDeployment
	if err := s.DB.WithContext(ctx).Where("project_id = ? AND id = ?", projectID, deploymentID).Take(&deployment).Error; err != nil {
		return deployment, WorkerExecution{}, err
	}
	if err := s.DB.WithContext(ctx).Where("deployment_id = ?", deployment.ID).Order("name").Find(&deployment.Secrets).Error; err != nil {
		return deployment, WorkerExecution{}, fmt.Errorf("read Worker deployment %s secret bindings: %w", deployment.ID, err)
	}
	if err := s.DB.WithContext(ctx).Where("deployment_id = ?", deployment.ID).Order("name").Find(&deployment.ServiceBindings).Error; err != nil {
		return deployment, WorkerExecution{}, fmt.Errorf("read Worker deployment %s service bindings: %w", deployment.ID, err)
	}
	var execution WorkerExecution
	err := s.DB.WithContext(ctx).Where("project_id = ? AND deployment_id = ?", projectID, deploymentID).Order("generation ASC").Take(&execution).Error
	return deployment, execution, err
}

// WorkerServiceTarget resolves one Worker reference inside its project and
// requires an active deployment with a running execution.
func (s *Store) WorkerServiceTarget(ctx context.Context, projectID, workerID uuid.UUID) (WorkerServiceTarget, error) {
	if projectID == uuid.Nil || workerID == uuid.Nil {
		return WorkerServiceTarget{}, fmt.Errorf("resolve Worker service target: project and Worker IDs are required: %w", fs.ErrInvalid)
	}
	var worker Worker
	err := s.DB.WithContext(ctx).Where("project_id = ? AND id = ?", projectID, workerID).Take(&worker).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return WorkerServiceTarget{}, fmt.Errorf("%w: %s", ErrWorkerServiceTargetNotFound, workerID)
	}
	if err != nil {
		return WorkerServiceTarget{}, fmt.Errorf("read Worker service target %s in project %s: %w", workerID, projectID, err)
	}
	if worker.ActiveDeploymentID == nil {
		return WorkerServiceTarget{}, fmt.Errorf("%w: %s", ErrWorkerServiceTargetUnavailable, workerID)
	}
	var deployment WorkerDeployment
	if err := s.DB.WithContext(ctx).
		Where("project_id = ? AND id = ? AND state = 'active'", projectID, *worker.ActiveDeploymentID).
		Take(&deployment).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return WorkerServiceTarget{}, fmt.Errorf("%w: %s", ErrWorkerServiceTargetUnavailable, workerID)
		}
		return WorkerServiceTarget{}, fmt.Errorf("read active deployment %s for Worker service target %s: %w", *worker.ActiveDeploymentID, workerID, err)
	}
	var execution WorkerExecution
	if err := s.DB.WithContext(ctx).
		Where("project_id = ? AND deployment_id = ?", projectID, deployment.ID).
		Take(&execution).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return WorkerServiceTarget{}, fmt.Errorf("%w: %s", ErrWorkerServiceTargetUnavailable, workerID)
		}
		return WorkerServiceTarget{}, fmt.Errorf("read execution for Worker service target %s: %w", workerID, err)
	}
	if execution.State != "running" {
		return WorkerServiceTarget{}, fmt.Errorf("%w: %s", ErrWorkerServiceTargetUnavailable, workerID)
	}
	return WorkerServiceTarget{Worker: worker, Deployment: deployment, Execution: execution}, nil
}

// CurrentWorkerExecutions omits replicas whose containers and reservations
// were released. An observed exit can still have an active reservation.
func (s *Store) CurrentWorkerExecutions(ctx context.Context, projectID, deploymentID uuid.UUID) ([]WorkerExecution, error) {
	var current []WorkerExecution
	err := s.DB.WithContext(ctx).Raw(`SELECT e.* FROM worker_executions e
		WHERE e.project_id=? AND e.deployment_id=?
		AND (e.state <> 'stopped' OR EXISTS (
			SELECT 1 FROM capacity_reservations r WHERE r.project_id=e.project_id
			AND r.execution_id=e.id AND r.state='active'
		)) ORDER BY e.generation`, projectID, deploymentID).Scan(&current).Error
	if err != nil {
		return nil, fmt.Errorf("read Worker replicas for deployment %s: %w", deploymentID, err)
	}
	return current, nil
}

// WorkerExecutions returns every execution created for one immutable
// deployment, ordered by generation. A deployment can own several replicas
// over its lifetime as it scales up and down.
func (s *Store) WorkerExecutions(ctx context.Context, projectID, deploymentID uuid.UUID) ([]WorkerExecution, error) {
	var executions []WorkerExecution
	if err := s.DB.WithContext(ctx).
		Where("project_id = ? AND deployment_id = ?", projectID, deploymentID).
		Order("generation ASC").
		Find(&executions).Error; err != nil {
		return nil, fmt.Errorf("list executions for Worker deployment %s: %w", deploymentID, err)
	}
	return executions, nil
}

func (s *Store) WorkerDeploymentByOperation(ctx context.Context, projectID, operationID uuid.UUID) (WorkerDeployment, WorkerExecution, error) {
	var deployment WorkerDeployment
	if err := s.DB.WithContext(ctx).Where("project_id = ? AND operation_id = ?", projectID, operationID).Take(&deployment).Error; err != nil {
		return deployment, WorkerExecution{}, err
	}
	return s.WorkerDeployment(ctx, projectID, deployment.ID)
}

func (s *Store) SetWorkerExecutionContainer(ctx context.Context, projectID, executionID uuid.UUID, containerID string) error {
	result := s.DB.WithContext(ctx).Model(&WorkerExecution{}).Where("project_id = ? AND id = ? AND state = 'pending'", projectID, executionID).Update("container_id", containerID)
	if result.Error != nil {
		return fmt.Errorf("record Worker execution %s container %s: %w", executionID, containerID, result.Error)
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("Worker execution %s is not pending", executionID)
	}
	return nil
}

// ActivateWorkerDeployment atomically commits the first active version and its route.
// Existing project routes remain intact. All route writers lock the snapshot first.
func (s *Store) ActivateWorkerDeployment(ctx context.Context, deployment WorkerDeployment, execution WorkerExecution, target string) (int64, error) {
	var version int64
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Raw("SELECT version FROM route_snapshot WHERE id = 1 FOR UPDATE").Row().Scan(&version); err != nil {
			return err
		}
		var worker Worker
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("project_id = ? AND id = ?", deployment.ProjectID, deployment.WorkerID).Take(&worker).Error; err != nil {
			return err
		}
		if worker.ActiveDeploymentID != nil {
			return ErrWorkerAlreadyActive
		}
		var conflict bool
		if err := tx.Raw("SELECT EXISTS (SELECT 1 FROM project_routes WHERE host = ? AND (project_id <> ? OR path_prefix = '/'))", deployment.Hostname, deployment.ProjectID).Row().Scan(&conflict); err != nil {
			return err
		}
		if conflict {
			return ErrRouteConflict
		}
		result := tx.Model(&WorkerDeployment{}).Where("id = ? AND project_id = ? AND state = 'pending'", deployment.ID, deployment.ProjectID).Update("state", "active")
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("deployment %s is not pending", deployment.ID)
		}
		if err := tx.Model(&worker).Update("active_deployment_id", deployment.ID).Error; err != nil {
			return err
		}
		if err := tx.Model(&WorkerExecution{}).Where("id = ? AND deployment_id = ?", execution.ID, deployment.ID).Updates(map[string]any{"container_id": execution.ContainerID, "target": target, "state": "running"}).Error; err != nil {
			return err
		}
		route := ProjectRoute{ID: uuid.NewString(), ProjectID: deployment.ProjectID.String(), Resource: deployment.WorkerID.String(), Host: deployment.Hostname, PathPrefix: "/", Target: target}
		if err := tx.Create(&route).Error; err != nil {
			return routeWriteError("activate Worker route", err)
		}
		return tx.Raw("UPDATE route_snapshot SET version = version + 1 WHERE id = 1 RETURNING version").Row().Scan(&version)
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	return version, err
}

// FailWorkerDeployment preserves immutable inputs and the original failure.
func (s *Store) FailWorkerDeployment(ctx context.Context, deploymentID uuid.UUID, cause error, cleaned bool) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&WorkerDeployment{}).Where("id = ? AND state = 'pending'", deploymentID).Updates(map[string]any{"state": "failed", "failure": cause.Error()}).Error; err != nil {
			return err
		}
		if cleaned {
			if err := tx.Model(&WorkerExecution{}).Where("deployment_id = ?", deploymentID).Update("state", "stopped").Error; err != nil {
				return err
			}
			return tx.Exec("UPDATE worker_durable_storage SET owner_execution_id = NULL WHERE owner_execution_id IN (SELECT id FROM worker_executions WHERE deployment_id = ?)", deploymentID).Error
		}
		return nil
	})
}
