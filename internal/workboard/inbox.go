package workboard

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

func (s *Store) Inbox(ctx context.Context, userID uuid.UUID) (Inbox, error) {
	var result Inbox
	if err := s.db.WithContext(ctx).
		Table("work_tasks AS task").
		Select("task.*").
		Joins("JOIN project_members AS member ON member.project_id = task.project_id AND member.user_id = ?", userID).
		Where("task.owner_id = ? AND task.status NOT IN (?, ?)", userID, TaskStatusDone, TaskStatusClosed).
		Order("CASE task.priority WHEN 'high' THEN 0 WHEN 'normal' THEN 1 ELSE 2 END, task.due_at NULLS LAST, task.updated_at DESC, task.id").
		Limit(100).Find(&result.Tasks).Error; err != nil {
		return Inbox{}, fmt.Errorf("读取当前用户的任务: %w", err)
	}
	if err := inboxRequests(s.db.WithContext(ctx), userID).
		Where("request.recipient_id = ? AND request.status = ?", userID, RequestStatusOpen).
		Order("request.created_at DESC, request.id").
		Scan(&result.Requests).Error; err != nil {
		return Inbox{}, fmt.Errorf("读取当前用户的请求: %w", err)
	}
	if err := s.goalQuery(s.db.WithContext(ctx)).
		Joins("JOIN project_members AS member ON member.project_id = goal.project_id AND member.user_id = ?", userID).
		Where("goal.owner_id = ? AND goal.status = ?", userID, GoalStatusActive).
		Order("goal.due_at NULLS LAST, goal.created_at DESC").
		Limit(50).Find(&result.Goals).Error; err != nil {
		return Inbox{}, fmt.Errorf("读取当前用户的目标: %w", err)
	}
	if result.Tasks == nil {
		result.Tasks = []Task{}
	}
	if result.Requests == nil {
		result.Requests = []InboxRequest{}
	}
	if result.Goals == nil {
		result.Goals = []Goal{}
	}
	if err := watchedEvents(s.db.WithContext(ctx), userID).Where("e.id > w.read_through").Count(&result.UnreadUpdates).Error; err != nil {
		return Inbox{}, fmt.Errorf("统计关注任务的未读活动: %w", err)
	}
	return result, nil
}

func inboxRequests(db *gorm.DB, userID uuid.UUID) *gorm.DB {
	return db.Table("work_requests AS request").
		Select(`request.*, project.name AS project_name, task.number AS task_number, task.title AS task_title,
			task.status AS task_status, requester.email AS requester_email`).
		Joins("JOIN work_tasks AS task ON task.project_id = request.project_id AND task.id = request.task_id").
		Joins("JOIN projects AS project ON project.id = request.project_id").
		Joins("JOIN project_members AS member ON member.project_id = request.project_id AND member.user_id = ?", userID).
		Joins("JOIN users AS requester ON requester.id = request.requester_id")
}
