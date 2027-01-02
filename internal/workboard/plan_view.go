package workboard

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type PlanSummary struct {
	Plan
	TaskCount    int
	DoneCount    int
	RunningCount int
}

type PlanBlocker struct {
	TaskID uuid.UUID
	ID     uuid.UUID
	Number int64
	Title  string
	Status string
}

type PlanNode struct {
	PlanTask
	Task     Task
	Run      *Run
	Blockers []PlanBlocker
	Requests []TaskRequest
}

type PlanDetail struct {
	Plan  PlanSummary
	Nodes []PlanNode
}

type TaskPlan struct {
	AssigneeID   *uuid.UUID
	AcceptedAt   *time.Time
	Review       bool
	ID           uuid.UUID
	CreatedBy    uuid.UUID
	Title        string
	Instructions string
	TaskKey      string
	Agents       []string `gorm:"type:jsonb;serializer:json"`
}

func taskPlan(tx *gorm.DB, id uuid.UUID) (*TaskPlan, error) {
	var plan TaskPlan
	err := tx.Table("work_plan_tasks n").Select("p.id,p.title,p.created_by,p.instructions,p.agents,n.task_key,n.review,n.assignee_id,n.accepted_at").
		Joins("JOIN work_plans p ON p.id=n.plan_id").Where("n.task_id=?", id).Take(&plan).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取任务 %s 所属的任务组: %w", id, err)
	}
	return &plan, nil
}

func planSummaries(tx *gorm.DB, project uuid.UUID) *gorm.DB {
	return tx.Table("work_plans p").
		Select(`p.*,count(*) AS task_count,count(*) FILTER (WHERE t.status='done') AS done_count,
			    count(*) FILTER (WHERE r.state='running') AS running_count`).
		Joins("JOIN work_plan_tasks n ON n.plan_id=p.id").
		Joins("JOIN work_tasks t ON t.id=n.task_id").
		Joins("LEFT JOIN work_runs r ON r.task_id=t.id AND r.state='running'").
		Where("p.project_id=?", project).Group("p.id")
}

func (s *Store) ListPlans(ctx context.Context, project uuid.UUID, before *uuid.UUID, limit int) ([]PlanSummary, *uuid.UUID, error) {
	size, err := normalizePageLimit(limit)
	if err != nil {
		return nil, nil, err
	}
	tx := s.db.WithContext(ctx)
	query := planSummaries(tx, project)
	if before != nil {
		var cursor Plan
		err := tx.Select("id", "created_at").Where("id=? AND project_id=?", *before, project).Take(&cursor).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, invalid("任务组游标无效")
		}
		if err != nil {
			return nil, nil, fmt.Errorf("读取任务组游标: %w", err)
		}
		query = query.Where("(p.created_at,p.id)<(?,?)", cursor.CreatedAt, cursor.ID)
	}
	var plans []PlanSummary
	if err := query.Order("p.created_at DESC,p.id DESC").Limit(size + 1).Find(&plans).Error; err != nil {
		return nil, nil, fmt.Errorf("列出项目 %s 的任务组: %w", project, err)
	}
	if len(plans) > size {
		return plans[:size], &plans[size-1].ID, nil
	}
	return plans, nil, nil
}

// Use a single snapshot for the counts, dependency graph, attempts and open
// requests. Fetch each collection once, independent of the number of tasks.
func (s *Store) GetPlan(ctx context.Context, project, id uuid.UUID) (PlanDetail, error) {
	var detail PlanDetail
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		err := planSummaries(tx, project).Where("p.id=?", id).Take(&detail.Plan).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("读取任务组 %s: %w", id, err)
		}
		var links []PlanTask
		if err := tx.Where("plan_id=?", id).Order("position").Find(&links).Error; err != nil {
			return fmt.Errorf("读取任务组 %s 的分派记录: %w", id, err)
		}
		detail.Nodes = make([]PlanNode, len(links))
		nodes := make(map[uuid.UUID]*PlanNode, len(links))
		ids := make([]uuid.UUID, len(links))
		for i, link := range links {
			detail.Nodes[i].PlanTask = link
			nodes[link.TaskID] = &detail.Nodes[i]
			ids[i] = link.TaskID
		}
		var tasks []Task
		if err := tx.Where("id IN ?", ids).Find(&tasks).Error; err != nil {
			return fmt.Errorf("读取任务组 %s 的任务: %w", id, err)
		}
		for _, t := range tasks {
			nodes[t.ID].Task = t
		}
		var runs []Run
		if err := tx.Raw(`SELECT DISTINCT ON (task_id) * FROM work_runs
			WHERE task_id IN ? ORDER BY task_id,attempt DESC`, ids).Scan(&runs).Error; err != nil {
			return fmt.Errorf("读取任务组 %s 的最近执行: %w", id, err)
		}
		for i := range runs {
			nodes[runs[i].TaskID].Run = &runs[i]
		}
		var deps []PlanBlocker
		if err := tx.Raw(`SELECT d.task_id,t.id,t.number,t.title,t.status
			FROM work_task_dependencies d JOIN work_tasks t ON t.id=d.blocker_task_id
			WHERE d.task_id IN ? ORDER BY t.number`, ids).Scan(&deps).Error; err != nil {
			return fmt.Errorf("读取任务组 %s 的前置任务: %w", id, err)
		}
		for _, dep := range deps {
			n := nodes[dep.TaskID]
			n.Blockers = append(n.Blockers, dep)
		}
		var requests []TaskRequest
		if err := tx.Where("task_id IN ? AND status='open' AND blocking", ids).Order("created_at,id").Find(&requests).Error; err != nil {
			return fmt.Errorf("读取任务组 %s 的待答复请求: %w", id, err)
		}
		for _, request := range requests {
			n := nodes[request.TaskID]
			n.Requests = append(n.Requests, request)
		}
		return nil
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return PlanDetail{}, err
	}
	return detail, nil
}
