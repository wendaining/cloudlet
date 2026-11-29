package database

import (
	"context"
	"database/sql"
	"fmt"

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
		WHERE r.host_id = ? AND r.container_environment = ?
		  AND (d.state IN ('active', 'ready') OR
		       (e.state <> 'stopped' AND (e.state = 'running' OR r.container_id IS NOT NULL OR e.container_id <> '')))
		ORDER BY e.project_id, e.worker_id, e.generation`, hostID, environment).Scan(&executions).Error
	if err != nil {
		return nil, fmt.Errorf("list Worker executions for host %s: %w", hostID, err)
	}
	return executions, nil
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
