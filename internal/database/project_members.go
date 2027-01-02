package database

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"
)

var ErrProjectOwner = errors.New("不能移除项目所有者")

func (s *Store) RemoveProjectMember(ctx context.Context, projectID, userID string) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Where("project_id = ? AND user_id = ? AND role <> ?", projectID, userID, "owner").Delete(&ProjectMember{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 1 {
			return disableMemberSchedules(tx, projectID, userID)
		}
		var member ProjectMember
		err := tx.Where("project_id = ? AND user_id = ?", projectID, userID).First(&member).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return gorm.ErrRecordNotFound
		}
		if err != nil {
			return err
		}
		if member.Role == "owner" {
			return ErrProjectOwner
		}
		return gorm.ErrRecordNotFound
	})
}

// Changing access and revoking scheduled work must commit together. A later
// admission of the same account cannot restore its prior queue or lease.
func disableMemberSchedules(tx *gorm.DB, projectID, userID string) error {
	if err := tx.Exec(`UPDATE work_goals SET review_agent='',review_minutes=0,review_next_at=NULL,
		owner_id=NULL, version=version+1, updated_at=clock_timestamp()
		WHERE project_id=? AND owner_id=? AND review_next_at IS NOT NULL`, projectID, userID).Error; err != nil {
		return fmt.Errorf("停用项目 %s 的成员复查计划: %w", projectID, err)
	}
	if err := tx.Exec(`UPDATE work_plans SET state='stopped',version=version+1,updated_at=clock_timestamp()
		WHERE project_id=? AND created_by=? AND state<>'stopped'`, projectID, userID).Error; err != nil {
		return fmt.Errorf("停止项目 %s 的成员任务组: %w", projectID, err)
	}
	if err := tx.Exec("UPDATE work_plan_tasks SET accepted_at=NULL,agent='' WHERE project_id=? AND assignee_id=?", projectID, userID).Error; err != nil {
		return fmt.Errorf("撤销成员 %s 的执行端选择: %w", userID, err)
	}
	const reason = "原负责人已失去项目写入权限，任务等待重新分派"
	err := tx.Exec(`WITH cancelled AS (
		UPDATE work_runs r SET state='cancelled',lease_until=NULL,finished_at=clock_timestamp(),summary=?
		WHERE r.project_id=? AND (r.requested_by=? OR EXISTS (
 SELECT 1 FROM work_plan_tasks n JOIN work_plans p ON p.id=n.plan_id WHERE n.task_id=r.task_id AND p.created_by=?))
		  AND r.state IN ('queued','running')
		  AND (EXISTS (SELECT 1 FROM work_goal_cycles c WHERE c.task_id=r.task_id)
		       OR EXISTS (SELECT 1 FROM work_plan_tasks n WHERE n.task_id=r.task_id))
		RETURNING r.project_id,r.task_id,r.id,r.finished_at
	), released AS (
		UPDATE work_tasks t SET owner_id=NULL,version=version+1,updated_at=c.finished_at,
		 status=CASE WHEN t.status='in_progress' THEN 'ready' ELSE t.status END
		FROM cancelled c WHERE t.project_id=c.project_id AND t.id=c.task_id AND t.owner_id=?
		RETURNING t.id,t.status
	)
	INSERT INTO work_task_events(project_id,task_id,run_id,kind,summary,detail,to_status,created_at)
	SELECT c.project_id,c.task_id,c.id,'run_cancelled',?,'',r.status,c.finished_at
	FROM cancelled c LEFT JOIN released r ON r.id=c.task_id`, reason, projectID, userID, userID, userID, reason).Error
	if err != nil {
		return fmt.Errorf("取消项目 %s 的成员调度任务: %w", projectID, err)
	}
	return nil
}
