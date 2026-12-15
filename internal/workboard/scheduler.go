package workboard

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Reconcile uses PostgreSQL time and locks, so a restart or another controller
// cannot wake a task twice. A batch limits time spent holding row locks.
func (s *Store) Reconcile(ctx context.Context) error {
	err := s.writeTransaction(ctx, func(tx *gorm.DB) error {
		now, err := databaseTime(tx)
		if err != nil {
			return err
		}
		lock := clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}
		var expired []Run
		if err := tx.Where("state = 'running' AND lease_until <= ?", now).Order("lease_until,id").Clauses(lock).Limit(50).Find(&expired).Error; err != nil {
			return fmt.Errorf("查询失联的执行端: %w", err)
		}
		for _, run := range expired {
			task, err := s.loadTask(tx, run.ProjectID, run.TaskID, true)
			if err != nil {
				return err
			}
			summary := "执行端失联，恢复次数已用完"
			if run.RetriesLeft > 0 {
				summary = "执行端失联，等待接手"
			}
			if err := finishRun(tx, run, RunInterrupted, summary, now); err != nil {
				return err
			}
			status, err := returnTask(tx, run, now, summary)
			if err != nil {
				return err
			}
			if err := runActivity(tx, run, nil, "run_interrupted", summary, "", statusPointer(TaskStatusInProgress), statusPointer(status)); err != nil {
				return err
			}
			if run.RetriesLeft > 0 {
				if _, err := enqueue(tx, task, run.RequestedBy, run.Agent, run.RetriesLeft-1, "从上次进度继续"); err != nil {
					return err
				}
			}
		}
		var due []Task
		if err := tx.Where("status = 'parked' AND parked_until <= ?", now).Order("parked_until,id").Clauses(lock).Limit(50).Find(&due).Error; err != nil {
			return fmt.Errorf("查询到期任务: %w", err)
		}
		for _, task := range due {
			blocked, err := hasIncompleteBlockers(tx, task)
			if err != nil {
				return err
			}
			status := TaskStatusReady
			if blocked {
				status = TaskStatusWaiting
			}
			if err := tx.Model(&task).Updates(map[string]any{"status": status, "parked_until": nil, "waiting_reason": "", "version": task.Version + 1, "updated_at": now}).Error; err != nil {
				return fmt.Errorf("恢复到期任务 %s: %w", task.ID, err)
			}
			if err := tx.Create(&TaskEvent{TaskID: task.ID, ProjectID: task.ProjectID, Kind: "wake", Summary: "暂缓时间已到", FromStatus: statusPointer(TaskStatusParked), ToStatus: &status, CreatedAt: now}).Error; err != nil {
				return fmt.Errorf("记录到期任务 %s: %w", task.ID, err)
			}
		}
		if err := tx.Exec("DELETE FROM work_agent_contacts WHERE last_seen_at <= ?", now.Add(-24*time.Hour)).Error; err != nil {
			return fmt.Errorf("清理执行端联系记录: %w", err)
		}
		return s.issueReviews(ctx, tx, now)
	})
	if err != nil {
		return err
	}
	return s.collectResources(ctx)
}

func (s *Store) RunScheduler(ctx context.Context) error {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := s.Reconcile(ctx); err != nil {
				if ctx.Err() != nil && errors.Is(err, context.Canceled) {
					return nil
				}
				return fmt.Errorf("调度任务: %w", err)
			}
		}
	}
}
