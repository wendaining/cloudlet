package database

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// WorkerExecutionsForTakeover uses capacity bindings to scope startup checks to
// this host and environment. Previously released reservations also identify an
// execution whose Docker cleanup finished before its metadata update.
func (s *Store) WorkerExecutionsForTakeover(ctx context.Context, hostID, environment string) ([]WorkerExecution, error) {
	var executions []WorkerExecution
	err := s.DB.WithContext(ctx).Raw(`
		SELECT e.* FROM worker_executions e
		JOIN worker_deployments d ON d.id = e.deployment_id AND d.project_id = e.project_id
		JOIN capacity_reservations r ON r.execution_id = e.id AND r.project_id = e.project_id
		JOIN operations o ON o.id = d.operation_id AND o.project_id = d.project_id
		WHERE r.host_id = ? AND r.container_environment = ?
		  AND NOT (e.state = 'stopped' AND r.state = 'released' AND d.state = 'active')
		  AND (d.state IN ('pending', 'ready', 'active')
		       OR (d.state = 'retired' AND e.state <> 'stopped')
		       OR (d.state = 'failed' AND o.outcome = 'in_progress'))
		ORDER BY e.project_id, e.worker_id, e.generation`, hostID, environment).Scan(&executions).Error
	if err != nil {
		return nil, fmt.Errorf("list Worker executions for host %s: %w", hostID, err)
	}
	return executions, nil
}

type WorkerActivationCandidate struct {
	ProjectID    uuid.UUID
	DeploymentID uuid.UUID
	OperationID  uuid.UUID
}

// WorkerActivationsForTakeover returns committed Worker activations whose
// operation still needs final cleanup on this host.
func (s *Store) WorkerActivationsForTakeover(ctx context.Context, hostID, environment string) ([]WorkerActivation, error) {
	var activations []WorkerActivation
	err := s.DB.WithContext(ctx).Raw(`
		SELECT DISTINCT a.operation_id, a.project_id, a.worker_id, a.deployment_id,
		       a.previous_deployment_id, a.previous_target
		FROM worker_activations a
		JOIN worker_executions e ON e.project_id = a.project_id AND e.deployment_id = a.deployment_id
		JOIN capacity_reservations r ON r.execution_id = e.id AND r.project_id = e.project_id
		JOIN operations o ON o.id = a.operation_id AND o.project_id = a.project_id
		WHERE r.host_id = ? AND r.container_environment = ? AND o.outcome = 'in_progress'
		ORDER BY a.deployment_id`, hostID, environment).Scan(&activations).Error
	if err != nil {
		return nil, fmt.Errorf("list Worker activations for host %s: %w", hostID, err)
	}
	return activations, nil
}

// PendingWorkerActivationsForTakeover returns activation operations that had
// not committed their route switch when the controller stopped.
func (s *Store) PendingWorkerActivationsForTakeover(ctx context.Context, hostID, environment string) ([]WorkerActivationCandidate, error) {
	var candidates []WorkerActivationCandidate
	err := s.DB.WithContext(ctx).Raw(`
		SELECT o.project_id, d.id AS deployment_id, o.id AS operation_id
		FROM operations o
		JOIN worker_deployments d ON d.project_id = o.project_id AND d.id::text = o.idempotency_key
		JOIN worker_executions e ON e.project_id = d.project_id AND e.deployment_id = d.id
		JOIN capacity_reservations r ON r.execution_id = e.id AND r.project_id = d.project_id
		WHERE o.action = 'worker.activate' AND o.outcome = 'in_progress'
		  AND r.host_id = ? AND r.container_environment = ?
		  AND NOT EXISTS (SELECT 1 FROM worker_activations a WHERE a.operation_id = o.id)
		ORDER BY o.created_at, o.id`, hostID, environment).Scan(&candidates).Error
	if err != nil {
		return nil, fmt.Errorf("list pending Worker activations for host %s: %w", hostID, err)
	}
	return candidates, nil
}

// FailWorkerTakeover clears the route and active version together after
// Docker cleanup. The durable volume and namespace records remain available.
func (s *Store) FailWorkerTakeover(ctx context.Context, execution WorkerExecution, cause error) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var snapshot int64
		if err := tx.Raw("SELECT version FROM route_snapshot WHERE id = 1 FOR UPDATE").Row().Scan(&snapshot); err != nil {
			return fmt.Errorf("lock route snapshot: %w", err)
		}
		var worker Worker
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("project_id = ? AND id = ?", execution.ProjectID, execution.WorkerID).Take(&worker).Error; err != nil {
			return err
		}
		if worker.ActiveDeploymentID != nil && *worker.ActiveDeploymentID == execution.DeploymentID {
			if err := tx.Model(&worker).Update("active_deployment_id", nil).Error; err != nil {
				return err
			}
			removed := tx.Where("project_id = ? AND resource = ? AND static_site_version_id IS NULL",
				execution.ProjectID, execution.WorkerID.String()).Delete(&ProjectRoute{})
			if removed.Error != nil {
				return removed.Error
			}
			if removed.RowsAffected > 0 {
				if err := tx.Exec("UPDATE route_snapshot SET version = version + 1 WHERE id = 1").Error; err != nil {
					return err
				}
			}
		}
		if err := tx.Model(&WorkerDeployment{}).
			Where("project_id = ? AND id = ? AND state IN ('pending', 'ready', 'active')", execution.ProjectID, execution.DeploymentID).
			Updates(map[string]any{"state": "failed", "failure": cause.Error()}).Error; err != nil {
			return err
		}
		if err := tx.Model(&WorkerExecution{}).Where("project_id = ? AND id = ?", execution.ProjectID, execution.ID).
			Update("state", "stopped").Error; err != nil {
			return err
		}
		return tx.Model(&WorkerDurableStorage{}).
			Where("project_id = ? AND worker_id = ? AND owner_execution_id = ?", execution.ProjectID, execution.WorkerID, execution.ID).
			Update("owner_execution_id", nil).Error
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}

// WorkersMissingRoutes returns only active versions with live reservations
// on this controller. A stopped version or a route claimed by another owner
// must never be reactivated.
func (s *Store) WorkersMissingRoutes(ctx context.Context, hostID, environment string) ([]WorkerDeployment, error) {
	var items []WorkerDeployment
	err := s.DB.WithContext(ctx).Model(&WorkerDeployment{}).
		Joins("JOIN workers w ON w.id=worker_deployments.worker_id AND w.active_deployment_id=worker_deployments.id").
		Where(`worker_deployments.state='active' AND EXISTS (
			SELECT 1 FROM worker_executions e JOIN capacity_reservations r ON r.execution_id=e.id AND r.project_id=e.project_id
			WHERE e.deployment_id=worker_deployments.id AND e.state='running' AND r.state='active'
			AND r.host_id=? AND r.container_environment=?
		) AND NOT EXISTS (
			SELECT 1 FROM project_routes p WHERE p.host=worker_deployments.hostname AND p.path_prefix='/'
		)`, hostID, environment).Find(&items).Error
	if err != nil {
		return nil, fmt.Errorf("list active Workers without a route: %w", err)
	}
	return items, nil
}

func (s *Store) RestoreWorkerRoute(ctx context.Context, d WorkerDeployment, endpoints map[uuid.UUID]string) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var snapshot int64
		if err := tx.Raw("SELECT version FROM route_snapshot WHERE id=1 FOR UPDATE").Row().Scan(&snapshot); err != nil {
			return err
		}
		var owner Worker
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("project_id=? AND id=?", d.ProjectID, d.WorkerID).Take(&owner).Error; err != nil {
			return err
		}
		if owner.ActiveDeploymentID == nil || *owner.ActiveDeploymentID != d.ID {
			return ErrWorkerDeploymentNotReady
		}
		var active WorkerDeployment
		if err := tx.Where("project_id=? AND id=? AND state='active'", d.ProjectID, d.ID).Take(&active).Error; err != nil {
			return err
		}
		if int64(len(endpoints)) != active.DesiredReplicas || len(endpoints) == 0 {
			return ErrWorkerDeploymentNotReady
		}
		var conflict bool
		if err := tx.Raw("SELECT EXISTS (SELECT 1 FROM project_routes WHERE host=? AND (project_id<>? OR path_prefix='/'))", active.Hostname, d.ProjectID).Row().Scan(&conflict); err != nil {
			return err
		}
		if conflict {
			return ErrRouteConflict
		}
		var running []WorkerExecution
		if err := tx.Where("project_id=? AND deployment_id=? AND state='running'", d.ProjectID, d.ID).Order("generation ASC").Find(&running).Error; err != nil {
			return err
		}
		if len(running) != len(endpoints) {
			return ErrWorkerDeploymentNotReady
		}
		targets := make([]string, 0, len(running))
		for _, execution := range running {
			target := endpoints[execution.ID]
			if target == "" {
				return ErrWorkerDeploymentNotReady
			}
			if target != execution.Target {
				if err := tx.Model(&execution).Update("target", target).Error; err != nil {
					return err
				}
			}
			targets = append(targets, target)
		}
		route := ProjectRoute{ID: uuid.NewString(), ProjectID: d.ProjectID.String(), Resource: owner.ID.String(), Host: active.Hostname, PathPrefix: "/", Target: targets[0]}
		if err := tx.Create(&route).Error; err != nil {
			return routeWriteError("restore Worker route", err)
		}
		if len(targets) > 1 {
			if err := replaceRouteTargets(tx, route.ID, targets); err != nil {
				return err
			}
		}
		return tx.Exec("UPDATE route_snapshot SET version=version+1 WHERE id=1").Error
	})
}
