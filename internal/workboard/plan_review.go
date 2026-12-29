package workboard

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// Changing an input invalidates the submitted result even when the parent
// finishes again before the reviewer opens the request.
func invalidatePlanReview(tx *gorm.DB, task Task, now time.Time) error {
	if task.Status != TaskStatusHumanReview {
		return nil
	}
	err := tx.Exec(`UPDATE work_tasks SET version=version+1,updated_at=?
		WHERE id=? AND EXISTS (SELECT 1 FROM work_requests WHERE task_id=work_tasks.id
		 AND review_run_id IS NOT NULL AND status='open')`, now, task.ID).Error
	if err != nil {
		return fmt.Errorf("更新任务 %s 的验收版本: %w", task.ID, err)
	}
	return nil
}

func (s *Store) submitPlanReview(ctx context.Context, task Task, run Run, summary, proof string, now time.Time) error {
	if err := s.checkCompletion(s.db, task); err != nil {
		return err
	}
	if err := finishRun(s.db, run, RunWaiting, summary, now); err != nil {
		return err
	}
	_, err := s.CreateTaskRequest(ctx, task.ProjectID, task.ID, run.RequestedBy, CreateRequestInput{
		Kind: RequestKindReview, Title: task.Title, Body: joinDetail(summary, proof),
		RecipientID: run.RequestedBy, Blocking: true, reviewRunID: &run.ID,
	})
	return err
}

// The answer, attempt and task transition commit together. A revision uses
// the same queue and carries the reviewer’s feedback in the task history.
func (s *Store) resolvePlanReview(ctx context.Context, task Task, request TaskRequest, now time.Time) error {
	run, err := lockRun(s.db, task.ProjectID, *request.ReviewRunID)
	if err != nil {
		return err
	}
	if run.State != RunWaiting || task.Status != TaskStatusHumanReview || task.OwnerID == nil || *task.OwnerID != run.RequestedBy {
		return conflict("任务状态或负责人已变化，请重新分派")
	}
	if err := ensureManual(s.db, task); err != nil {
		return err
	}
	if request.Verdict == "revise" {
		if err := s.releaseTaskAfterRequest(s.db, task, request.RecipientID, now); err != nil {
			return err
		}
		_, err := enqueue(s.db, task, run.RequestedBy, run.Agent, run.RetriesLeft, "根据验收意见修改")
		return err
	}
	if request.ReviewVersion == nil || task.Version != *request.ReviewVersion {
		return conflict("验收期间任务已修改，请退回并重新验收")
	}
	var remaining int64
	if err := s.db.Model(&TaskRequest{}).Where("task_id=? AND blocking AND status='open'", task.ID).Count(&remaining).Error; err != nil {
		return fmt.Errorf("读取任务 %s 的待答复请求: %w", task.ID, err)
	}
	if remaining > 0 {
		return conflict("请先处理其他阻塞请求")
	}
	if err := s.db.Model(&run).Update("state", RunSucceeded).Error; err != nil {
		return fmt.Errorf("保存执行 %s 的验收结果: %w", run.ID, err)
	}
	_, err = s.TransitionTask(ctx, task.ProjectID, task.ID, request.RecipientID, TransitionInput{
		Action: "complete", ExpectedVersion: task.Version, Outcome: run.Summary, approvedReview: true, gitCommit: run.GitCommit,
	})
	return err
}
