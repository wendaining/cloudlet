package workboard

import (
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

func checkCardTransition(tx *gorm.DB, task Task, actor uuid.UUID, in TransitionInput, now time.Time) error {
	plan, err := taskPlan(tx, task.ID)
	if err != nil {
		return err
	}
	if plan == nil || plan.AssigneeID == nil {
		if in.Action == "accept_card" {
			return invalid("该任务不需要认领")
		}
		return nil
	}
	if actor != *plan.AssigneeID || task.OwnerID == nil || actor != *task.OwnerID {
		return forbidden("只有指定成员可以处理这张卡片")
	}
	if in.Action != "accept_card" {
		if plan.AcceptedAt == nil {
			return conflict("请先认领任务")
		}
		return nil
	}
	if err := lockExecutorMember(tx, task.ProjectID, actor); err != nil {
		return err
	}
	if plan.AcceptedAt != nil || task.Status == TaskStatusClosed || task.Status == TaskStatusDone {
		return conflict("该卡片已经认领或结束")
	}
	if err := tx.Model(&PlanTask{}).Where("task_id=?", task.ID).Update("accepted_at", now).Error; err != nil {
		return fmt.Errorf("认领任务 %s: %w", task.ID, err)
	}
	return nil
}

func reassignCard(tx *gorm.DB, task Task, actor uuid.UUID, owner *uuid.UUID) error {
	if owner != nil && task.OwnerID != nil && *owner == *task.OwnerID {
		return nil
	}
	plan, err := taskPlan(tx, task.ID)
	if err != nil || plan == nil {
		return err
	}
	if actor != plan.CreatedBy {
		return forbidden("只有任务组创建者可以改派卡片")
	}
	if owner == nil || task.Status == TaskStatusHumanReview || task.Status == TaskStatusDone || task.Status == TaskStatusClosed {
		return conflict("改派需要有效的新负责人和未结束的任务")
	}
	if err := lockExecutorMember(tx, task.ProjectID, *owner); err != nil {
		return err
	}
	if err := tx.Model(&PlanTask{}).Where("task_id=?", task.ID).Updates(map[string]any{"assignee_id": owner, "accepted_at": nil, "agent": ""}).Error; err != nil {
		return fmt.Errorf("改派任务 %s: %w", task.ID, err)
	}
	return nil
}
