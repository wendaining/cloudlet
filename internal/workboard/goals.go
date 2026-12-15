package workboard

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type CreateGoalInput struct {
	Title       string
	Description string
	Outcome     string
	OwnerID     *uuid.UUID
	DueAt       *time.Time
	Tags        []string
}

type ListGoalsFilter struct {
	Status string
	Query  string
}

type UpdateGoalInput struct {
	ReviewPlan      *ReviewPlan
	StopReviews     bool
	ExpectedVersion int
	Title           *string
	Description     *string
	Outcome         *string
	Status          *string
	OwnerID         *uuid.UUID
	DueAt           *time.Time
	ClearDueAt      bool
	Tags            *[]string
}

type CreateGoalReviewInput struct {
	Assessment string
	Summary    string
	NextAction string
}

func (s *Store) goalQuery(tx *gorm.DB) *gorm.DB {
	return tx.Table("work_goals AS goal").
		Select(`goal.*,
			COUNT(link.task_id) AS task_count,
			COUNT(link.task_id) FILTER (WHERE task.status = 'done') AS completed_task_count`).
		Joins("LEFT JOIN work_goal_tasks AS link ON link.project_id = goal.project_id AND link.goal_id = goal.id").
		Joins("LEFT JOIN work_tasks AS task ON task.project_id = link.project_id AND task.id = link.task_id").
		Group("goal.id")
}

func (s *Store) ListGoals(ctx context.Context, projectID uuid.UUID, filter ListGoalsFilter) ([]Goal, error) {
	if filter.Status != "" && !validGoalStatus(filter.Status) {
		return nil, invalid("目标状态无效")
	}
	query := s.goalQuery(s.db.WithContext(ctx)).Where("goal.project_id = ?", projectID)
	if filter.Status != "" {
		query = query.Where("goal.status = ?", filter.Status)
	}
	if text := strings.TrimSpace(filter.Query); text != "" {
		pattern := "%" + escapeLike(text) + "%"
		query = query.Where("(goal.title ILIKE ? ESCAPE '\\' OR goal.description ILIKE ? ESCAPE '\\' OR goal.outcome ILIKE ? ESCAPE '\\')", pattern, pattern, pattern)
	}
	var goals []Goal
	if err := query.Order("goal.due_at NULLS LAST, goal.created_at DESC, goal.id").Find(&goals).Error; err != nil {
		return nil, fmt.Errorf("查询项目 %s 的目标: %w", projectID, err)
	}
	if goals == nil {
		goals = []Goal{}
	}
	return goals, nil
}

func (s *Store) CreateGoal(ctx context.Context, projectID, actorID uuid.UUID, input CreateGoalInput) (Goal, error) {
	title, err := normalizeText(input.Title, "目标名称", 1, 200)
	if err != nil {
		return Goal{}, err
	}
	description, err := normalizeText(input.Description, "目标说明", 0, maxKnowledgeBody)
	if err != nil {
		return Goal{}, err
	}
	outcome, err := normalizeText(input.Outcome, "目标结果", 0, maxKnowledgeBody)
	if err != nil {
		return Goal{}, err
	}
	tags, err := normalizeTags(input.Tags)
	if err != nil {
		return Goal{}, err
	}
	ownerID := actorID
	if input.OwnerID != nil {
		ownerID = *input.OwnerID
	}
	now := time.Now().UTC()
	goal := Goal{
		ID: uuid.New(), ProjectID: projectID, Title: title, Description: description, Outcome: outcome,
		Status: GoalStatusActive, OwnerID: &ownerID, DueAt: input.DueAt, Tags: tags,
		Version: 1, CreatedBy: actorID, CreatedAt: now, UpdatedAt: now,
	}
	err = s.writeTransaction(ctx, func(tx *gorm.DB) error {
		if err := ensureProjectMember(tx, projectID, ownerID); err != nil {
			return err
		}
		if err := tx.Create(&goal).Error; err != nil {
			return fmt.Errorf("创建项目 %s 的目标: %w", projectID, err)
		}
		return nil
	})
	if err != nil {
		return Goal{}, err
	}
	return goal, nil
}

func (s *Store) loadGoal(tx *gorm.DB, projectID, goalID uuid.UUID, lock bool) (Goal, error) {
	query := tx.Where("project_id = ? AND id = ?", projectID, goalID)
	if lock {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var goal Goal
	if err := query.Take(&goal).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return Goal{}, ErrNotFound
		}
		return Goal{}, fmt.Errorf("读取目标 %s: %w", goalID, err)
	}
	var counts struct {
		TaskCount          int `gorm:"column:task_count"`
		CompletedTaskCount int `gorm:"column:completed_task_count"`
	}
	if err := tx.Table("work_goal_tasks AS link").
		Select(`COUNT(link.task_id) AS task_count,
			COUNT(link.task_id) FILTER (WHERE task.status = 'done') AS completed_task_count`).
		Joins("LEFT JOIN work_tasks AS task ON task.project_id = link.project_id AND task.id = link.task_id").
		Where("link.project_id = ? AND link.goal_id = ?", projectID, goalID).
		Scan(&counts).Error; err != nil {
		return Goal{}, fmt.Errorf("统计目标 %s 的任务: %w", goalID, err)
	}
	goal.TaskCount = counts.TaskCount
	goal.CompletedTaskCount = counts.CompletedTaskCount
	return goal, nil
}

func (s *Store) GetGoal(ctx context.Context, projectID, goalID uuid.UUID) (GoalDetail, error) {
	goal, err := s.loadGoal(s.db.WithContext(ctx), projectID, goalID, false)
	if err != nil {
		return GoalDetail{}, err
	}
	detail := GoalDetail{Goal: goal, ReviewTaskIDs: []uuid.UUID{}}
	if err := s.db.WithContext(ctx).Table("work_goal_cycles").
		Where("project_id=? AND goal_id=?", projectID, goalID).Order("cycle").
		Pluck("task_id", &detail.ReviewTaskIDs).Error; err != nil {
		return GoalDetail{}, fmt.Errorf("获取目标 %s 的复查任务: %w", goalID, err)
	}
	if err := s.db.WithContext(ctx).Table("work_tasks AS task").
		Select("task.*").
		Joins("JOIN work_goal_tasks AS link ON link.project_id = task.project_id AND link.task_id = task.id").
		Where("link.project_id = ? AND link.goal_id = ?", projectID, goalID).
		Order("task.number DESC").Find(&detail.Tasks).Error; err != nil {
		return GoalDetail{}, fmt.Errorf("读取目标 %s 的任务: %w", goalID, err)
	}
	if err := s.db.WithContext(ctx).Where("project_id = ? AND goal_id = ?", projectID, goalID).Order("created_at DESC, id").Limit(50).Find(&detail.Reviews).Error; err != nil {
		return GoalDetail{}, fmt.Errorf("读取目标 %s 的评审: %w", goalID, err)
	}
	if detail.Tasks == nil {
		detail.Tasks = []Task{}
	}
	if detail.Reviews == nil {
		detail.Reviews = []GoalReview{}
	}
	return detail, nil
}

func (s *Store) UpdateGoal(ctx context.Context, projectID, goalID, actorID uuid.UUID, input UpdateGoalInput) (Goal, error) {
	if input.ExpectedVersion <= 0 {
		return Goal{}, invalid("更新目标需要当前版本号")
	}
	if input.DueAt != nil && input.ClearDueAt {
		return Goal{}, invalid("不能同时设置和清除截止时间")
	}
	updates := make(map[string]any)
	if input.Title != nil {
		value, err := normalizeText(*input.Title, "目标名称", 1, 200)
		if err != nil {
			return Goal{}, err
		}
		updates["title"] = value
	}
	if input.Description != nil {
		value, err := normalizeText(*input.Description, "目标说明", 0, maxKnowledgeBody)
		if err != nil {
			return Goal{}, err
		}
		updates["description"] = value
	}
	if input.Outcome != nil {
		value, err := normalizeText(*input.Outcome, "目标结果", 0, maxKnowledgeBody)
		if err != nil {
			return Goal{}, err
		}
		updates["outcome"] = value
	}
	if input.Status != nil {
		if !validGoalStatus(*input.Status) {
			return Goal{}, invalid("目标状态无效")
		}
		updates["status"] = *input.Status
	}
	if input.OwnerID != nil {
		updates["owner_id"] = *input.OwnerID
	}
	if input.DueAt != nil {
		updates["due_at"] = input.DueAt.UTC()
	}
	if input.ClearDueAt {
		updates["due_at"] = nil
	}
	if input.Tags != nil {
		tags, err := normalizeTags(*input.Tags)
		if err != nil {
			return Goal{}, err
		}
		updates["tags"] = jsonArrayExpression(tags)
	}
	now := time.Now().UTC()
	var updated Goal
	err := s.writeTransaction(ctx, func(tx *gorm.DB) error {
		if input.ReviewPlan != nil {
			var allowed bool
			if err := tx.Raw(`SELECT EXISTS(SELECT 1 FROM project_members
				WHERE project_id=? AND user_id=? AND role IN ('owner','developer') FOR SHARE)`, projectID, actorID).Row().Scan(&allowed); err != nil {
				return err
			}
			if !allowed {
				return forbidden("只有具备写入权限的负责人可以安排复查")
			}
		}
		var goal Goal
		if err := tx.Where("project_id = ? AND id = ?", projectID, goalID).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&goal).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if goal.Version != input.ExpectedVersion {
			return conflict("目标已更新到版本 %d", goal.Version)
		}
		if err := planChanges(goal, actorID, input, updates); err != nil {
			return err
		}
		if input.OwnerID != nil {
			if err := ensureProjectMember(tx, projectID, *input.OwnerID); err != nil {
				return err
			}
		}
		status := goal.Status
		if value, ok := updates["status"].(string); ok {
			status = value
		}
		outcome := goal.Outcome
		if value, ok := updates["outcome"].(string); ok {
			outcome = value
		}
		if status == GoalStatusAchieved && strings.TrimSpace(outcome) == "" {
			return invalid("达成目标需要填写目标结果")
		}
		if len(updates) == 0 {
			updated = goal
			return nil
		}
		updates["version"] = goal.Version + 1
		updates["updated_at"] = now
		if err := tx.Model(&Goal{}).Where("project_id = ? AND id = ?", projectID, goalID).Updates(updates).Error; err != nil {
			return fmt.Errorf("更新目标 %s: %w", goalID, err)
		}
		var err error
		updated, err = s.loadGoal(tx, projectID, goalID, false)
		return err
	})
	if err != nil {
		return Goal{}, err
	}
	return updated, nil
}

func (s *Store) LinkGoalTask(ctx context.Context, projectID, goalID, taskID, actorID uuid.UUID) error {
	now := time.Now().UTC()
	return s.writeTransaction(ctx, func(tx *gorm.DB) error {
		if _, err := s.loadGoal(tx, projectID, goalID, false); err != nil {
			return err
		}
		if _, err := s.loadTask(tx, projectID, taskID, false); err != nil {
			return err
		}
		return tx.Exec(`
			INSERT INTO work_goal_tasks (project_id, goal_id, task_id, added_by, created_at)
			VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (goal_id, task_id) DO NOTHING`, projectID, goalID, taskID, actorID, now).Error
	})
}

func (s *Store) UnlinkGoalTask(ctx context.Context, projectID, goalID, taskID uuid.UUID) error {
	return s.writeTransaction(ctx, func(tx *gorm.DB) error {
		if _, err := s.loadGoal(tx, projectID, goalID, false); err != nil {
			return err
		}
		var count int64
		if err := tx.Table("work_goal_cycles").Where("goal_id = ? AND task_id = ?", goalID, taskID).Count(&count).Error; err != nil {
			return fmt.Errorf("查询目标复查来源: %w", err)
		}
		if count > 0 {
			return conflict("自动复查任务需要保留目标关联")
		}
		return tx.Exec("DELETE FROM work_goal_tasks WHERE project_id = ? AND goal_id = ? AND task_id = ?", projectID, goalID, taskID).Error
	})
}

func (s *Store) CreateGoalReview(ctx context.Context, projectID, goalID, actorID uuid.UUID, input CreateGoalReviewInput) (GoalReview, error) {
	if !validAssessment(input.Assessment) {
		return GoalReview{}, invalid("评审结论必须是 on_track、at_risk 或 off_track")
	}
	summary, err := normalizeText(input.Summary, "评审摘要", 1, 2000)
	if err != nil {
		return GoalReview{}, err
	}
	nextAction, err := normalizeText(input.NextAction, "下一步", 0, 4000)
	if err != nil {
		return GoalReview{}, err
	}
	now := time.Now().UTC()
	review := GoalReview{
		ID: uuid.New(), ProjectID: projectID, GoalID: goalID, ReviewerID: actorID,
		Assessment: input.Assessment, Summary: summary, NextAction: nextAction, CreatedAt: now,
	}
	err = s.writeTransaction(ctx, func(tx *gorm.DB) error {
		if _, err := s.loadGoal(tx, projectID, goalID, false); err != nil {
			return err
		}
		if err := tx.Create(&review).Error; err != nil {
			return fmt.Errorf("记录目标 %s 的评审: %w", goalID, err)
		}
		return nil
	})
	if err != nil {
		return GoalReview{}, err
	}
	return review, nil
}
