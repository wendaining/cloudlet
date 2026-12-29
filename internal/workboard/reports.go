package workboard

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type Verification struct {
	GitCommit        *string `json:",omitempty"`
	InitialDigest    string
	OutputResourceID *uuid.UUID
	Name             string
	ExitCode         int
	SHA256           string
}

type ReportInput struct {
	ReplayKey    uuid.UUID
	Kind         string
	Summary      string
	Detail       string
	NextStep     string
	RecipientID  *uuid.UUID
	Options      []string
	Verification *Verification
}

func (in ReportInput) validate() error {
	if in.ReplayKey == uuid.Nil {
		return invalid("事件编号不能为空")
	}
	if _, err := normalizeText(in.Summary, "执行摘要", 1, 500); err != nil {
		return err
	}
	if _, err := normalizeText(in.Detail, "执行详情", 0, maxKnowledgeBody); err != nil {
		return err
	}
	if _, err := normalizeText(in.NextStep, "下一步", 0, 2000); err != nil {
		return err
	}
	if in.Kind != "decision" && (in.RecipientID != nil || len(in.Options) > 0) {
		return invalid("接收人和选项只能用于决策")
	}
	if in.Kind != "complete" && in.Verification != nil {
		return invalid("验收记录只能用于完成操作")
	}
	switch in.Kind {
	case "checkpoint", "tool", "artifact", "fail":
	case "decision":
		if in.RecipientID == nil || *in.RecipientID == uuid.Nil {
			return invalid("决策需要接收人")
		}
		if _, err := normalizeText(in.Summary, "决策标题", 1, 200); err != nil {
			return err
		}
		if _, err := normalizeText(in.Detail, "决策说明", 1, 4000); err != nil {
			return err
		}
	case "complete":
		if in.Verification == nil {
			return invalid("完成任务需要提供验收记录")
		}
		if _, err := normalizeText(in.Verification.Name, "验收名称", 1, 200); err != nil {
			return err
		}
		if in.Verification.ExitCode != 0 {
			return conflict("验收程序没有通过")
		}
		if commit := in.Verification.GitCommit; commit != nil {
			if _, err := hex.DecodeString(*commit); err != nil || len(*commit) != 40 && len(*commit) != 64 || strings.ToLower(*commit) != *commit {
				return invalid("请提供完整的 Git 提交编号")
			}
			if in.Verification.OutputResourceID != nil {
				return invalid("对照评测不能提交 Git 版本")
			}
		}
		if digest, err := hex.DecodeString(in.Verification.SHA256); err != nil || len(digest) != sha256.Size || strings.ToLower(in.Verification.SHA256) != in.Verification.SHA256 {
			return invalid("验收输出摘要必须是 SHA-256 小写十六进制字符串")
		}
	default:
		return invalid("执行事件类型无效")
	}
	return nil
}

func finishRun(tx *gorm.DB, r Run, state, summary string, now time.Time) error {
	if err := tx.Model(&Run{}).Where("id = ?", r.ID).Updates(map[string]any{
		"state": state, "summary": summary, "finished_at": now, "lease_until": nil, "git_commit": r.GitCommit,
	}).Error; err != nil {
		return fmt.Errorf("结束执行 %s: %w", r.ID, err)
	}
	return nil
}

// Stopped trials remain unscored. Closing the task also ends its loan of
// the original file. A new comparison always has its own pair of tasks.
func returnTask(tx *gorm.DB, r Run, now time.Time, reason string) (string, error) {
	source, err := trialSource(tx, r.TaskID)
	if err != nil {
		return "", err
	}
	before := TaskStatusInProgress
	status := TaskStatusReady
	changes := map[string]any{"updated_at": now, "version": gorm.Expr("version+1")}
	if source != nil {
		if r.State == RunQueued {
			before = TaskStatusReady
		}
		status = TaskStatusClosed
		changes["closed_reason"] = reason
		changes["completed_at"] = now
	} else if r.State != RunRunning {
		return "", nil
	}
	changes["status"] = status
	result := tx.Model(&Task{}).Where("id = ? AND status = ?", r.TaskID, before).Updates(changes)
	if result.Error != nil {
		return "", fmt.Errorf("归还任务 %s: %w", r.TaskID, result.Error)
	}
	if result.RowsAffected != 1 {
		return "", conflict("任务 %s 状态与执行不符", r.TaskID)
	}
	return status, nil
}

func (s *Store) Report(ctx context.Context, projectID, runID, actorID uuid.UUID, token string, in ReportInput) (TaskEvent, error) {
	if err := in.validate(); err != nil {
		return TaskEvent{}, err
	}
	encoded, err := json.Marshal(in)
	if err != nil {
		return TaskEvent{}, fmt.Errorf("编码执行事件: %w", err)
	}
	digest := sha256.Sum256(encoded)
	var event TaskEvent
	err = s.writeTransaction(ctx, func(tx *gorm.DB) error {
		if err := lockExecutorMember(tx, projectID, actorID); err != nil {
			return err
		}
		if in.Kind == "complete" {
			if err := lockDependencies(tx, projectID); err != nil {
				return err
			}
		}
		run, err := lockRun(tx, projectID, runID)
		if err != nil {
			return err
		}
		if err := run.authenticate(actorID, token); err != nil {
			return err
		}
		err = tx.Where("run_id = ? AND replay_key = ?", run.ID, in.ReplayKey).Take(&event).Error
		if err == nil {
			if !bytes.Equal(event.ReplayHash, digest[:]) {
				return conflict("同一个事件编号已用于其他内容")
			}
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("查询执行 %s 事件: %w", runID, err)
		}
		task, err := s.loadTask(tx, projectID, run.TaskID, true)
		if err != nil {
			return err
		}
		now, err := databaseTime(tx)
		if err != nil {
			return err
		}
		if err := run.active(now); err != nil {
			return err
		}
		if task.Status != TaskStatusInProgress {
			return conflict("任务已不在执行中")
		}
		event = TaskEvent{ProjectID: projectID, TaskID: run.TaskID, ActorID: &actorID, RunID: &runID, ReplayKey: &in.ReplayKey, ReplayHash: digest[:], Kind: in.Kind, Summary: strings.TrimSpace(in.Summary), Detail: strings.TrimSpace(in.Detail), CreatedAt: now}
		if step := strings.TrimSpace(in.NextStep); step != "" {
			if err := tx.Model(&task).Updates(map[string]any{"next_step": step, "updated_at": now, "version": task.Version + 1}).Error; err != nil {
				return fmt.Errorf("保存任务 %s 下一步: %w", task.ID, err)
			}
		}
		board := s.withDB(tx)
		if in.Kind == "complete" {
			if err := board.scoreTrial(ctx, run, *in.Verification, &event); err != nil {
				return err
			}
		}
		switch event.Kind {
		case "decision":
			if err := finishRun(tx, run, RunWaiting, event.Summary, now); err != nil {
				return err
			}
			_, err := board.CreateTaskRequest(ctx, projectID, task.ID, actorID, CreateRequestInput{
				Kind: RequestKindDecision, Title: event.Summary, Body: event.Detail, RecipientID: *in.RecipientID, Options: in.Options, Blocking: true,
			})
			if err != nil {
				return err
			}
			if _, err := enqueue(tx, task, actorID, run.Agent, run.RetriesLeft, "收到答复后继续"); err != nil {
				return err
			}
		case "complete":
			run.GitCommit = in.Verification.GitCommit
			proof := fmt.Sprintf("验收程序 %s\n退出码 %d\nSHA-256 %s", in.Verification.Name, in.Verification.ExitCode, in.Verification.SHA256)
			if run.GitCommit != nil {
				proof = joinDetail(proof, "Git "+*run.GitCommit)
			}
			event.Detail = joinDetail(event.Detail, proof)
			var review bool
			if err := tx.Model(&PlanTask{}).Select("review").Where("task_id=?", task.ID).Scan(&review).Error; err != nil {
				return fmt.Errorf("读取任务 %s 的验收要求: %w", task.ID, err)
			}
			if review {
				event.Kind = "review_submitted"
				if err := board.submitPlanReview(ctx, task, run, event.Summary, proof, now); err != nil {
					return err
				}
				break
			}
			if err := finishRun(tx, run, RunSucceeded, event.Summary, now); err != nil {
				return err
			}
			if _, err := board.TransitionTask(ctx, projectID, task.ID, actorID, TransitionInput{
				Action: "complete", ExpectedVersion: task.Version, Outcome: event.Summary, gitCommit: run.GitCommit, verifiedTrial: in.Verification.OutputResourceID != nil,
			}); err != nil {
				return err
			}
		case "fail":
			if err := finishRun(tx, run, RunFailed, event.Summary, now); err != nil {
				return err
			}
			event.FromStatus = statusPointer(TaskStatusInProgress)
			status, err := returnTask(tx, run, now, event.Summary)
			if err != nil {
				return err
			}
			event.ToStatus = statusPointer(status)
		default:
			if err := tx.Model(&run).Update("summary", event.Summary).Error; err != nil {
				return fmt.Errorf("更新执行 %s 的进展: %w", runID, err)
			}
		}
		if err := tx.Create(&event).Error; err != nil {
			return fmt.Errorf("保存执行 %s 事件: %w", runID, err)
		}
		return nil
	})
	if err != nil {
		return TaskEvent{}, err
	}
	return event, nil
}

func (s *Store) Cancel(ctx context.Context, projectID, runID, actorID uuid.UUID, owner bool, reason string) (Run, error) {
	reason, err := normalizeText(reason, "取消原因", 1, 2000)
	if err != nil {
		return Run{}, err
	}
	var result Run
	err = s.writeTransaction(ctx, func(tx *gorm.DB) error {
		run, err := lockRun(tx, projectID, runID)
		if err != nil {
			return err
		}
		if !owner && actorID != run.RequestedBy {
			return forbidden("只有分派人或项目所有者可以取消执行")
		}
		if run.State == RunCancelled {
			result = run
			return nil
		}
		if run.State != RunRunning && run.State != RunQueued {
			return conflict("执行已经结束")
		}
		now, err := databaseTime(tx)
		if err != nil {
			return err
		}
		if err := finishRun(tx, run, RunCancelled, reason, now); err != nil {
			return err
		}
		status, err := returnTask(tx, run, now, reason)
		if err != nil {
			return err
		}
		var from *string
		if run.State == RunRunning {
			from = statusPointer(TaskStatusInProgress)
		} else if status != "" {
			from = statusPointer(TaskStatusReady)
		}
		if err := runActivity(tx, run, &actorID, "run_cancelled", "取消执行", reason, from, statusPointer(status)); err != nil {
			return err
		}
		result, err = lockRun(tx, projectID, runID)
		return err
	})
	return result, err
}
