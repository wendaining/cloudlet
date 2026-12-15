package database

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/durableobjects"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrWorkerStorageOwned = errors.New("Worker Durable Object storage already has an execution owner")

type WorkerDurableStorage struct {
	WorkerID         uuid.UUID `gorm:"primaryKey"`
	ProjectID        uuid.UUID
	VolumeName       string
	OwnerExecutionID *uuid.UUID
}

func (WorkerDurableStorage) TableName() string { return "worker_durable_storage" }

type WorkerDurableNamespace struct {
	ID        uuid.UUID
	ProjectID uuid.UUID
	WorkerID  uuid.UUID
	ClassName string
}

// WorkerDurableNamespaceStatus is one namespace together with the execution
// that currently owns the Worker's durable storage and its persisted state.
type WorkerDurableNamespaceStatus struct {
	ID                   uuid.UUID
	ProjectID            uuid.UUID
	WorkerID             uuid.UUID
	ClassName            string
	OwnerExecutionID     *uuid.UUID
	OwnerDeploymentID    *uuid.UUID
	OwnerGeneration      *uint64
	OwnerExecutionState  *string
	OwnerDeploymentState *string
	ActiveDeploymentID   *uuid.UUID
}

// WorkerDurableObjectNamespaces returns every Durable Object namespace of one
// project Worker with its current storage owner. The namespace identifier is
// read from worker_durable_namespaces, so it stays identical across code
// versions. An unknown Worker returns gorm.ErrRecordNotFound; a Worker without
// Durable Object bindings returns an empty slice.
func (s *Store) WorkerDurableObjectNamespaces(ctx context.Context, projectID uuid.UUID, name string) ([]WorkerDurableNamespaceStatus, error) {
	var worker Worker
	if err := s.DB.WithContext(ctx).
		Select("id, project_id").
		Where("project_id = ? AND name = ?", projectID, name).
		Take(&worker).Error; err != nil {
		return nil, fmt.Errorf("find Worker %q in project %s: %w", name, projectID, err)
	}
	namespaces := make([]WorkerDurableNamespaceStatus, 0)
	err := s.DB.WithContext(ctx).
		Table("worker_durable_namespaces AS n").
		Select(`n.id, n.project_id, n.worker_id, n.class_name,
			s.owner_execution_id,
			e.deployment_id AS owner_deployment_id,
			e.generation AS owner_generation,
			e.state AS owner_execution_state,
			d.state AS owner_deployment_state,
			w.active_deployment_id`).
		Joins("JOIN workers AS w ON w.project_id = n.project_id AND w.id = n.worker_id").
		Joins("LEFT JOIN worker_durable_storage AS s ON s.project_id = n.project_id AND s.worker_id = n.worker_id").
		Joins("LEFT JOIN worker_executions AS e ON e.project_id = s.project_id AND e.worker_id = s.worker_id AND e.id = s.owner_execution_id").
		Joins("LEFT JOIN worker_deployments AS d ON d.project_id = e.project_id AND d.worker_id = e.worker_id AND d.id = e.deployment_id").
		Where("n.project_id = ? AND n.worker_id = ?", projectID, worker.ID).
		Order("n.class_name, n.id").
		Scan(&namespaces).Error
	if err != nil {
		return nil, fmt.Errorf("list Durable Object namespaces for Worker %q in project %s: %w", name, projectID, err)
	}
	return namespaces, nil
}

// WorkerDurableNamespaces returns the namespaces already registered for one
// project Worker. A Worker without registered namespaces returns an empty
// slice.
func (s *Store) WorkerDurableNamespaces(ctx context.Context, projectID, workerID uuid.UUID) ([]WorkerDurableNamespace, error) {
	namespaces := make([]WorkerDurableNamespace, 0)
	if err := s.DB.WithContext(ctx).
		Where("project_id = ? AND worker_id = ?", projectID, workerID).
		Order("class_name, id").
		Find(&namespaces).Error; err != nil {
		return nil, fmt.Errorf("list Durable Object namespaces for Worker %s in project %s: %w", workerID, projectID, err)
	}
	return namespaces, nil
}

func (s *Store) WorkerHasDurableStorage(ctx context.Context, projectID, workerID uuid.UUID) (bool, error) {
	var exists bool
	if err := s.DB.WithContext(ctx).
		Raw("SELECT EXISTS (SELECT 1 FROM worker_durable_storage WHERE project_id = ? AND worker_id = ?)", projectID, workerID).
		Row().Scan(&exists); err != nil {
		return false, fmt.Errorf("inspect Durable Object storage for Worker %s in project %s: %w", workerID, projectID, err)
	}
	return exists, nil
}

// ClaimWorkerDurableStorage assigns the storage to one pending execution.
func (s *Store) ClaimWorkerDurableStorage(ctx context.Context, execution WorkerExecution, namespaces []durableobjects.Namespace) (WorkerDurableStorage, error) {
	storage := WorkerDurableStorage{WorkerID: execution.WorkerID, ProjectID: execution.ProjectID, VolumeName: "cloudlet-do-" + execution.WorkerID.String()}
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var pending WorkerExecution
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where(
			"id = ? AND project_id = ? AND worker_id = ? AND state = 'pending'", execution.ID, execution.ProjectID, execution.WorkerID,
		).Take(&pending).Error; err != nil {
			return err
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&storage).Error; err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("project_id = ? AND worker_id = ?", execution.ProjectID, execution.WorkerID).Take(&storage).Error; err != nil {
			return err
		}
		if storage.OwnerExecutionID != nil && *storage.OwnerExecutionID != execution.ID {
			return fmt.Errorf("claim storage %s for execution %s: %w", storage.VolumeName, execution.ID, ErrWorkerStorageOwned)
		}
		for _, namespace := range namespaces {
			record := WorkerDurableNamespace{ID: namespace.ID, ProjectID: execution.ProjectID, WorkerID: execution.WorkerID, ClassName: namespace.ClassName}
			if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoNothing: true}).Create(&record).Error; err != nil {
				return err
			}
			if err := tx.Where("id = ? AND project_id = ? AND worker_id = ? AND class_name = ?", record.ID, record.ProjectID, record.WorkerID, record.ClassName).Take(&record).Error; err != nil {
				return err
			}
		}
		storage.OwnerExecutionID = &execution.ID
		return tx.Model(&storage).Update("owner_execution_id", execution.ID).Error
	})
	if err != nil {
		return WorkerDurableStorage{}, fmt.Errorf("register Durable Object storage for Worker %s: %w", execution.WorkerID, err)
	}
	return storage, nil
}
