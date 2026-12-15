package database

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/operations"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrWorkerStopConflict = errors.New("当前版本无法停止，请核对活动版本、候选版本及未完成的操作")
	ErrWorkerInUse        = errors.New("仍有其他 Worker 版本绑定该服务")
)

type WorkerStop struct {
	OperationID  uuid.UUID `gorm:"primaryKey"`
	ProjectID    uuid.UUID
	WorkerID     uuid.UUID
	DeploymentID uuid.UUID
	HostID       string
	Environment  string
	Hostname     string
	Targets      []string `gorm:"serializer:json;type:jsonb"`
}

// BeginWorkerStop retires exactly one version. The drain list, operation and
// route deletion commit together. No Docker call occurs inside the transaction.
func (s *Store) BeginWorkerStop(ctx context.Context, projectID, deploymentID uuid.UUID, hostID, environment string) (WorkerStop, error) {
	var stop WorkerStop
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var version int64
		if err := tx.Raw("SELECT version FROM route_snapshot WHERE id=1 FOR UPDATE").Row().Scan(&version); err != nil {
			return err
		}
		err := tx.Where("project_id=? AND deployment_id=?", projectID, deploymentID).Take(&stop).Error
		if err == nil {
			if stop.HostID != hostID || stop.Environment != environment {
				return ErrWorkerStopConflict
			}
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var d WorkerDeployment
		if err := tx.Where("project_id=? AND id=?", projectID, deploymentID).Take(&d).Error; err != nil {
			return err
		}
		var worker Worker
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("project_id=? AND id=?", projectID, d.WorkerID).Take(&worker).Error; err != nil {
			return err
		}
		if !canStopVersion(worker.ActiveDeploymentID, d.ID, d.State) {
			return ErrWorkerStopConflict
		}
		if err := checkStopDependencies(tx, d, hostID, environment); err != nil {
			return err
		}
		stop = WorkerStop{
			ProjectID: projectID, WorkerID: d.WorkerID, DeploymentID: d.ID,
			HostID: hostID, Environment: environment, Hostname: d.Hostname, Targets: []string{},
		}
		if d.State == "active" {
			if err := stop.withdraw(tx, &worker); err != nil {
				return err
			}
		}
		if err := changeWorkerDeploymentState(tx, projectID, d.ID, d.State, "retired"); err != nil {
			return err
		}
		ops, err := operations.NewStore(tx)
		if err != nil {
			return err
		}
		op, created, err := ops.Register(ctx, operations.Registration{ProjectID: projectID, Action: "worker.stop", IdempotencyKey: d.ID.String(), RequestFingerprint: d.ID.String()})
		if err != nil {
			return err
		}
		if !created {
			return ErrWorkerStopConflict
		}
		stop.OperationID = op.ID
		if _, err := ops.Advance(ctx, projectID, op.ID, op.Phase, operations.Progress{Phase: operations.Finalizing, Outcome: operations.InProgress}); err != nil {
			return err
		}
		return tx.Create(&stop).Error
	})
	if err != nil {
		return WorkerStop{}, fmt.Errorf("停止 Worker 版本 %s: %w", deploymentID, err)
	}
	return stop, nil
}

func canStopVersion(active *uuid.UUID, id uuid.UUID, state string) bool {
	if active == nil || *active == uuid.Nil || id == uuid.Nil {
		return false
	}
	return state == "active" && *active == id || state == "ready" && *active != id
}

func checkStopDependencies(tx *gorm.DB, d WorkerDeployment, hostID, environment string) error {
	var blocked bool
	// A candidate may be discarded separately. Require its disposal before
	// withdrawing the serving version, so it never becomes stranded.
	if err := tx.Raw(`SELECT EXISTS (
		SELECT 1 FROM worker_deployments d JOIN operations o ON o.id=d.operation_id
		 WHERE d.worker_id=? AND (o.outcome='in_progress' OR (d.id<>? AND d.state IN ('pending','ready')))
		UNION ALL SELECT 1 FROM worker_scales s JOIN operations o ON o.id=s.operation_id
		 WHERE s.worker_id=? AND o.outcome='in_progress'
		UNION ALL SELECT 1 FROM worker_activations a JOIN operations o ON o.id=a.operation_id
		 WHERE a.worker_id=? AND o.outcome='in_progress'
		UNION ALL SELECT 1 FROM worker_stops s JOIN operations o ON o.id=s.operation_id
		 WHERE s.worker_id=? AND o.outcome='in_progress'
		UNION ALL SELECT 1 FROM worker_executions e
		 LEFT JOIN capacity_reservations r ON r.project_id=e.project_id AND r.execution_id=e.id
		 WHERE e.deployment_id=? AND (e.state<>'stopped' OR e.container_id<>'')
		 AND (r.host_id IS DISTINCT FROM ? OR r.container_environment IS DISTINCT FROM ?)
	)`, d.WorkerID, d.ID, d.WorkerID, d.WorkerID, d.WorkerID, d.ID, hostID, environment).Row().Scan(&blocked); err != nil {
		return err
	}
	if blocked {
		return ErrWorkerStopConflict
	}
	if d.State == "active" {
		if err := tx.Raw(`SELECT EXISTS (
			SELECT 1 FROM worker_deployment_service_bindings b
			JOIN worker_deployments d ON d.id=b.deployment_id AND d.project_id=b.project_id
			WHERE b.project_id=? AND b.target_worker_id=? AND d.state IN ('active','ready','pending')
		)`, d.ProjectID, d.WorkerID).Row().Scan(&blocked); err != nil {
			return err
		}
		if blocked {
			return ErrWorkerInUse
		}
	}
	return nil
}

func (stop *WorkerStop) withdraw(tx *gorm.DB, worker *Worker) error {
	var route ProjectRoute
	err := tx.Where("project_id=? AND resource=? AND host=? AND path_prefix='/' AND static_site_version_id IS NULL",
		stop.ProjectID, stop.WorkerID.String(), stop.Hostname).Take(&route).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrRouteConflict
	}
	if err != nil {
		return err
	}
	stop.Targets, err = routeTargets(tx, route)
	if err != nil {
		return err
	}
	if len(stop.Targets) == 0 {
		return ErrRouteConflict
	}
	if err := tx.Where("id=? AND project_id=?", route.ID, stop.ProjectID).Delete(&ProjectRoute{}).Error; err != nil {
		return err
	}
	if err := tx.Model(worker).Update("active_deployment_id", nil).Error; err != nil {
		return err
	}
	return tx.Exec("UPDATE route_snapshot SET version=version+1 WHERE id=1").Error
}

func (s *Store) PendingWorkerStops(ctx context.Context, hostID, environment string) ([]WorkerStop, error) {
	var stops []WorkerStop
	err := s.DB.WithContext(ctx).Model(&WorkerStop{}).Joins("JOIN operations o ON o.id=worker_stops.operation_id").
		Where("worker_stops.host_id=? AND worker_stops.environment=? AND o.outcome='in_progress'", hostID, environment).
		Order("o.created_at,o.id").Find(&stops).Error
	return stops, err
}

// CompleteWorkerStop releases a durable volume only after its owner was removed.
// A retry can never release an execution from a more recent deployment.
func (s *Store) CompleteWorkerStop(ctx context.Context, stop WorkerStop) (operations.Operation, error) {
	var result operations.Operation
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var pending int64
		if err := tx.Model(&WorkerExecution{}).Where("project_id=? AND deployment_id=? AND state<>'stopped'", stop.ProjectID, stop.DeploymentID).Count(&pending).Error; err != nil {
			return err
		}
		if pending != 0 {
			return ErrWorkerStopConflict
		}
		if err := tx.Model(&WorkerDurableStorage{}).Where(`project_id=? AND worker_id=? AND owner_execution_id IN (
			SELECT id FROM worker_executions WHERE deployment_id=?
		)`, stop.ProjectID, stop.WorkerID, stop.DeploymentID).Update("owner_execution_id", nil).Error; err != nil {
			return err
		}
		ops, err := operations.NewStore(tx)
		if err != nil {
			return err
		}
		result, err = ops.Advance(ctx, stop.ProjectID, stop.OperationID, operations.Finalizing, operations.Progress{Phase: operations.Finalizing, Outcome: operations.Succeeded})
		return err
	})
	return result, err
}
