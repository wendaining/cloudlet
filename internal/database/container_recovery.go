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

// Container recovery outcomes stored in container_recovery_attempts.
const (
	ContainerRecoveryInProgress = "in_progress"
	ContainerRecoverySucceeded  = "succeeded"
	ContainerRecoveryFailed     = "failed"
)

func recoveryTime() time.Time {
	return time.Now().UTC().Truncate(time.Microsecond)
}

// ContainerRecoveryBudget is the current automatic recovery window of one
// container. WindowStartedAt is the time of the first attempt in the window and
// Attempts is the number of recoveries already started in it.
type ContainerRecoveryBudget struct {
	ProjectID       uuid.UUID `gorm:"column:project_id"`
	ContainerID     uuid.UUID `gorm:"column:container_id;primaryKey"`
	WindowStartedAt time.Time `gorm:"column:window_started_at"`
	Attempts        int64     `gorm:"column:attempts"`
	UpdatedAt       time.Time `gorm:"column:updated_at"`
}

func (ContainerRecoveryBudget) TableName() string { return "container_recovery_budgets" }

// ContainerRecoveryAttempt is one automatic recovery of a container. The
// previous execution exited abnormally; NewExecutionID records the replacement
// execution when one was created, and Failure keeps the reason of a failed
// attempt.
type ContainerRecoveryAttempt struct {
	ID              uuid.UUID  `gorm:"column:id;primaryKey"`
	ProjectID       uuid.UUID  `gorm:"column:project_id"`
	ContainerID     uuid.UUID  `gorm:"column:container_id"`
	OperationID     uuid.UUID  `gorm:"column:operation_id"`
	Attempt         int64      `gorm:"column:attempt"`
	WindowStartedAt time.Time  `gorm:"column:window_started_at"`
	OldExecutionID  uuid.UUID  `gorm:"column:old_execution_id"`
	NewExecutionID  *uuid.UUID `gorm:"column:new_execution_id"`
	Outcome         string     `gorm:"column:outcome"`
	Failure         string     `gorm:"column:failure"`
	StartedAt       time.Time  `gorm:"column:started_at"`
	FinishedAt      *time.Time `gorm:"column:finished_at"`
}

func (ContainerRecoveryAttempt) TableName() string { return "container_recovery_attempts" }

func (a ContainerRecoveryAttempt) validate() error {
	if a.ID == uuid.Nil || a.ProjectID == uuid.Nil || a.ContainerID == uuid.Nil ||
		a.OperationID == uuid.Nil || a.OldExecutionID == uuid.Nil {
		return fmt.Errorf("record container recovery attempt: identifiers are required: %w", fs.ErrInvalid)
	}
	if a.Attempt <= 0 {
		return fmt.Errorf("record container recovery attempt: attempt must be positive: %w", fs.ErrInvalid)
	}
	if a.WindowStartedAt.IsZero() || a.StartedAt.IsZero() {
		return fmt.Errorf("record container recovery attempt: window and start times are required: %w", fs.ErrInvalid)
	}
	if a.Outcome != ContainerRecoveryInProgress {
		return fmt.Errorf("record container recovery attempt: a new attempt must be in progress: %w", fs.ErrInvalid)
	}
	return nil
}

// ContainerRecoveryBudget returns the current recovery window of one container.
// found is false when no automatic recovery has run since the last user stop or
// restart.
func (s *Store) ContainerRecoveryBudget(ctx context.Context, projectID, containerID uuid.UUID) (ContainerRecoveryBudget, bool, error) {
	if projectID == uuid.Nil || containerID == uuid.Nil {
		return ContainerRecoveryBudget{}, false, fmt.Errorf("read container recovery budget: project and container IDs are required: %w", fs.ErrInvalid)
	}
	var budget ContainerRecoveryBudget
	err := s.DB.WithContext(ctx).
		Where("project_id = ? AND container_id = ?", projectID, containerID).Take(&budget).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ContainerRecoveryBudget{}, false, nil
	}
	if err != nil {
		return ContainerRecoveryBudget{}, false, fmt.Errorf("read container %s recovery budget: %w", containerID, err)
	}
	return budget, true, nil
}

// RecordContainerRecoveryAttempt consumes one recovery slot and records the
// attempt before any Docker operation. Attempts left in progress by a controller
// that exited during recovery are finalized as failed so the audit trail never
// keeps an attempt that cannot finish. The budget row and the attempt are
// written in one transaction, so a consumed slot survives a controller restart.
func (s *Store) RecordContainerRecoveryAttempt(ctx context.Context, attempt ContainerRecoveryAttempt) error {
	if err := attempt.validate(); err != nil {
		return err
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := recoveryTime()
		if err := tx.Model(&ContainerRecoveryAttempt{}).
			Where("project_id = ? AND container_id = ? AND outcome = ?", attempt.ProjectID, attempt.ContainerID, ContainerRecoveryInProgress).
			Updates(map[string]any{
				"outcome":     ContainerRecoveryFailed,
				"failure":     "恢复被中断：控制器在恢复过程中退出",
				"finished_at": now,
			}).Error; err != nil {
			return fmt.Errorf("finalize interrupted recovery attempts of container %s: %w", attempt.ContainerID, err)
		}
		row := attempt
		if row.StartedAt.IsZero() {
			row.StartedAt = now
		}
		row.StartedAt = row.StartedAt.UTC().Truncate(time.Microsecond)
		if err := tx.Create(&row).Error; err != nil {
			return fmt.Errorf("record container %s recovery attempt %d: %w", attempt.ContainerID, attempt.Attempt, err)
		}
		budget := ContainerRecoveryBudget{
			ProjectID:       attempt.ProjectID,
			ContainerID:     attempt.ContainerID,
			WindowStartedAt: attempt.WindowStartedAt.UTC().Truncate(time.Microsecond),
			Attempts:        attempt.Attempt,
			UpdatedAt:       now,
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "container_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"project_id", "window_started_at", "attempts", "updated_at"}),
		}).Create(&budget).Error; err != nil {
			return fmt.Errorf("record container %s recovery budget: %w", attempt.ContainerID, err)
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}

// FinishContainerRecoveryAttempt records the terminal result of one attempt. A
// repeated call with the same outcome is idempotent.
func (s *Store) FinishContainerRecoveryAttempt(ctx context.Context, projectID, attemptID uuid.UUID, outcome string, newExecutionID *uuid.UUID, failure string) error {
	if projectID == uuid.Nil || attemptID == uuid.Nil {
		return fmt.Errorf("finish container recovery attempt: project and attempt IDs are required: %w", fs.ErrInvalid)
	}
	if outcome != ContainerRecoverySucceeded && outcome != ContainerRecoveryFailed {
		return fmt.Errorf("finish container recovery attempt: invalid outcome %q: %w", outcome, fs.ErrInvalid)
	}
	if outcome == ContainerRecoverySucceeded && newExecutionID == nil {
		return fmt.Errorf("finish container recovery attempt: a successful attempt requires the new execution: %w", fs.ErrInvalid)
	}
	now := recoveryTime()
	updates := map[string]any{
		"outcome":     outcome,
		"failure":     failure,
		"finished_at": now,
	}
	if newExecutionID != nil {
		updates["new_execution_id"] = *newExecutionID
	}
	result := s.DB.WithContext(ctx).Model(&ContainerRecoveryAttempt{}).
		Where("project_id = ? AND id = ? AND outcome = ?", projectID, attemptID, ContainerRecoveryInProgress).
		Updates(updates)
	if result.Error != nil {
		return fmt.Errorf("finish container recovery attempt %s: %w", attemptID, result.Error)
	}
	if result.RowsAffected == 1 {
		return nil
	}
	var current ContainerRecoveryAttempt
	if err := s.DB.WithContext(ctx).Where("project_id = ? AND id = ?", projectID, attemptID).Take(&current).Error; err != nil {
		return fmt.Errorf("reload container recovery attempt %s: %w", attemptID, err)
	}
	if current.Outcome == outcome {
		return nil
	}
	return fmt.Errorf("container recovery attempt %s is already %s", attemptID, current.Outcome)
}

// ResetContainerRecoveryBudget starts a fresh budget window after a user stop or
// restart. Attempt history is kept for audit; only the current window is
// removed. An attempt left in progress by an interrupted controller is
// finalized as failed first.
func (s *Store) ResetContainerRecoveryBudget(ctx context.Context, projectID, containerID uuid.UUID, reason string) error {
	if projectID == uuid.Nil || containerID == uuid.Nil {
		return fmt.Errorf("reset container recovery budget: project and container IDs are required: %w", fs.ErrInvalid)
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return resetContainerRecoveryBudget(tx, projectID, containerID, reason)
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}

func resetContainerRecoveryBudget(tx *gorm.DB, projectID, containerID uuid.UUID, reason string) error {
	if reason == "" {
		reason = "用户停止容器，自动恢复预算已重置"
	}
	if err := tx.Model(&ContainerRecoveryAttempt{}).
		Where("project_id = ? AND container_id = ? AND outcome = ?", projectID, containerID, ContainerRecoveryInProgress).
		Updates(map[string]any{
			"outcome":     ContainerRecoveryFailed,
			"failure":     reason,
			"finished_at": recoveryTime(),
		}).Error; err != nil {
		return fmt.Errorf("finalize interrupted recovery attempts of container %s: %w", containerID, err)
	}
	if err := tx.Where("project_id = ? AND container_id = ?", projectID, containerID).
		Delete(&ContainerRecoveryBudget{}).Error; err != nil {
		return fmt.Errorf("reset container %s recovery budget: %w", containerID, err)
	}
	return nil
}

// ContainerLifecycleOperation is one user-initiated stop, restart or delete
// operation of a container that is still in progress.
type ContainerLifecycleOperation struct {
	ID        uuid.UUID        `gorm:"column:id"`
	Action    string           `gorm:"column:action"`
	Phase     operations.Phase `gorm:"column:phase"`
	CreatedAt time.Time        `gorm:"column:created_at"`
	UpdatedAt time.Time        `gorm:"column:updated_at"`
}

// InProgressContainerLifecycle lists the user-initiated lifecycle operations of
// one container that have not reached a terminal outcome. A live operation
// holds the service lock or has a pending marker, so an entry without one is a
// leftover from a controller that exited while the operation was running.
func (s *Store) InProgressContainerLifecycle(ctx context.Context, projectID, containerID uuid.UUID) ([]ContainerLifecycleOperation, error) {
	if projectID == uuid.Nil || containerID == uuid.Nil {
		return nil, fmt.Errorf("list container lifecycle operations: project and container IDs are required: %w", fs.ErrInvalid)
	}
	var rows []ContainerLifecycleOperation
	err := s.DB.WithContext(ctx).Raw(`
		SELECT id, action, phase, created_at, updated_at FROM operations
		WHERE project_id = ? AND outcome = 'in_progress'
		  AND split_part(action, ':', 1) IN ('container.stop', 'container.restart', 'container.delete')
		  AND split_part(action, ':', 2) = ?
		ORDER BY created_at, id`, projectID, containerID.String()).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list container %s lifecycle operations: %w", containerID, err)
	}
	return rows, nil
}

// FailStaleContainerLifecycleOperation finalizes one leftover lifecycle
// operation. The compare-and-swap on the expected phase and the in-progress
// outcome keeps a concurrent completion from being overwritten. The first
// recorded failure cause is kept when another writer already stored one.
func (s *Store) FailStaleContainerLifecycleOperation(ctx context.Context, projectID, operationID uuid.UUID, phase operations.Phase, cause error) (bool, error) {
	if projectID == uuid.Nil || operationID == uuid.Nil {
		return false, fmt.Errorf("fail stale container lifecycle operation: project and operation IDs are required: %w", fs.ErrInvalid)
	}
	if phase == "" {
		return false, fmt.Errorf("fail stale container lifecycle operation: phase is required: %w", fs.ErrInvalid)
	}
	if cause == nil {
		return false, fmt.Errorf("fail stale container lifecycle operation: cause is required: %w", fs.ErrInvalid)
	}
	message := cause.Error()
	if message == "" {
		message = "container lifecycle operation was interrupted"
	}
	changed := false
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Exec(`
			UPDATE operations SET outcome = 'failed', updated_at = CURRENT_TIMESTAMP
			WHERE project_id = ? AND id = ? AND outcome = 'in_progress' AND phase = ?`,
			projectID, operationID, string(phase))
		if result.Error != nil {
			return fmt.Errorf("fail stale container lifecycle operation %s: %w", operationID, result.Error)
		}
		if result.RowsAffected == 0 {
			return nil
		}
		if err := tx.Exec(`
			INSERT INTO container_operation_failures (operation_id, project_id, failure)
			VALUES (?, ?, ?) ON CONFLICT (operation_id) DO NOTHING`,
			operationID, projectID, message).Error; err != nil {
			return fmt.Errorf("record stale container lifecycle operation %s failure: %w", operationID, err)
		}
		changed = true
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return false, err
	}
	return changed, nil
}

// FailContainerRecoveredExecution records the old execution of a recovered
// container as failed after its route was revoked, its Docker container removed
// and its capacity released. The container returns to failed so a later manual
// restart can create a new execution from the saved configuration.
func (s *Store) FailContainerRecoveredExecution(ctx context.Context, projectID, containerID, executionID uuid.UUID, cause error) error {
	if projectID == uuid.Nil || containerID == uuid.Nil || executionID == uuid.Nil {
		return fmt.Errorf("fail recovered container execution: identifiers are required: %w", fs.ErrInvalid)
	}
	if cause == nil {
		return fmt.Errorf("fail recovered container execution: cause is required: %w", fs.ErrInvalid)
	}
	message := cause.Error()
	if message == "" {
		message = "container execution exited abnormally"
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&ContainerExecution{}).
			Where("project_id = ? AND container_id = ? AND id = ? AND state = 'running'", projectID, containerID, executionID).
			Updates(map[string]any{
				"state":               "failed",
				"failure":             message,
				"target":              "",
				"observed_state":      ContainerObservedAbsent,
				"observed_at":         gorm.Expr("CURRENT_TIMESTAMP"),
				"observation_version": gorm.Expr("observation_version + 1"),
			})
		if result.Error != nil {
			return fmt.Errorf("fail container execution %s: %w", executionID, result.Error)
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("container execution %s is not running", executionID)
		}
		result = tx.Model(&Container{}).
			Where("project_id = ? AND id = ? AND active_execution_id = ?", projectID, containerID, executionID).
			Updates(map[string]any{"active_execution_id": nil, "state": "failed", "failure": message})
		if result.Error != nil {
			return fmt.Errorf("fail container %s: %w", containerID, result.Error)
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("container %s is no longer active", containerID)
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}
