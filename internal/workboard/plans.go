package workboard

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	PlanRunning = "running"
	PlanPaused  = "paused"
	PlanStopped = "stopped"
)

type Plan struct {
	ID           uuid.UUID `gorm:"primaryKey"`
	ProjectID    uuid.UUID
	CreatedBy    uuid.UUID
	RequestID    uuid.UUID
	RequestHash  []byte `json:"-"`
	Title        string
	Instructions string
	Agents       []string `gorm:"type:jsonb;serializer:json"`
	MaxParallel  int
	State        string
	Version      int
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

func (Plan) TableName() string { return "work_plans" }

type PlanTask struct {
	AssigneeID *uuid.UUID
	AcceptedAt *time.Time
	ProjectID  uuid.UUID
	PlanID     uuid.UUID
	TaskID     uuid.UUID `gorm:"primaryKey"`
	TaskKey    string
	Position   int
	Agent      string
	Review     bool
}

func (PlanTask) TableName() string { return "work_plan_tasks" }

// An explicit re-dispatch after a failure or cancellation picks the new
// executor. Automatic recoveries retain the task's original eligibility.
func assignPlanTask(tx *gorm.DB, task Task, actor uuid.UUID, agent string) error {
	plan, err := taskPlan(tx, task.ID)
	if err != nil || plan == nil {
		return err
	}
	if plan.AssigneeID != nil {
		if *plan.AssigneeID != actor {
			return forbidden("只有指定成员可以选择执行端")
		}
		if plan.AcceptedAt == nil {
			return conflict("请先认领任务")
		}
	} else if plan.CreatedBy != actor {
		return forbidden("只有任务组分派人可以重新分派任务")
	}
	if plan.Review && task.Status == TaskStatusHumanReview {
		return conflict("请先处理任务组中的待答复请求")
	}
	if plan.AssigneeID == nil && !slices.Contains(plan.Agents, agent) {
		return invalid("执行端 %q 不在任务组中", agent)
	}
	if err := tx.Model(&PlanTask{}).Where("task_id=?", task.ID).Update("agent", agent).Error; err != nil {
		return fmt.Errorf("分派任务 %s 到执行端 %s: %w", task.ID, agent, err)
	}
	return nil
}

func (s *Store) CreatePlan(ctx context.Context, project, actor uuid.UUID, in CreatePlanInput) (Plan, error) {
	if err := in.validate(); err != nil {
		return Plan{}, err
	}
	body, err := json.Marshal(in)
	if err != nil {
		return Plan{}, fmt.Errorf("编码任务组请求: %w", err)
	}
	hash := sha256.Sum256(body)
	var plan Plan
	err = s.writeTransaction(ctx, func(tx *gorm.DB) error {
		if err := lockExecutorMember(tx, project, actor); err != nil {
			return err
		}
		if err := lockDependencies(tx, project); err != nil {
			return err
		}
		err := tx.Where("project_id=? AND created_by=? AND request_id=?", project, actor, in.RequestID).Take(&plan).Error
		if err == nil {
			if !bytes.Equal(plan.RequestHash, hash[:]) {
				return conflict("任务组请求编号已经用于其他内容")
			}
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("读取任务组请求 %s: %w", in.RequestID, err)
		}
		plan = Plan{
			ID: uuid.New(), ProjectID: project, CreatedBy: actor, RequestID: in.RequestID, RequestHash: hash[:],
			Title: strings.TrimSpace(in.Title), Instructions: strings.TrimSpace(in.Instructions),
			Agents: in.Agents, MaxParallel: in.MaxParallel, State: PlanRunning, Version: 1,
		}
		if in.Paused {
			plan.State = PlanPaused
		}
		if err := tx.Create(&plan).Error; err != nil {
			return fmt.Errorf("创建任务组 %s: %w", plan.Title, err)
		}
		return s.withDB(tx).addPlanTasks(ctx, plan, in.Tasks)
	})
	if err != nil {
		return Plan{}, err
	}
	return plan, nil
}

func planOwner(item PlanTaskInput, actor uuid.UUID) *uuid.UUID {
	if item.AssigneeID != nil {
		return item.AssigneeID
	}
	return &actor
}

func (s *Store) addPlanTasks(ctx context.Context, plan Plan, inputs []PlanTaskInput) error {
	project, actor := plan.ProjectID, plan.CreatedBy
	tasks := make(map[string]Task, len(inputs))
	for _, item := range inputs {
		if item.AssigneeID != nil {
			if err := lockExecutorMember(s.db, project, *item.AssigneeID); err != nil {
				return fmt.Errorf("核对任务 %s 负责人: %w", item.Key, err)
			}
		}
		if item.TaskID == nil {
			continue
		}
		task, err := s.loadEditableTask(s.db, project, *item.TaskID)
		if err != nil {
			return err
		}
		if err := checkDispatch(s.db, task, actor, item.ExpectedVersion); err != nil {
			return fmt.Errorf("检查任务 #%d: %w", task.Number, err)
		}
		var count int64
		if err := s.db.Model(&PlanTask{}).Where("task_id=?", task.ID).Count(&count).Error; err != nil {
			return fmt.Errorf("读取任务 #%d 所属的任务组: %w", task.Number, err)
		}
		if count != 0 {
			return conflict("任务 #%d 已经加入任务组", task.Number)
		}
		tasks[item.Key] = task
	}
	for _, item := range inputs {
		if item.TaskID != nil {
			continue
		}
		task, err := s.CreateTask(ctx, project, actor, CreateTaskInput{
			Title: item.Title, Description: item.Description, Priority: item.Priority, OwnerID: planOwner(item, actor),
		})
		if err != nil {
			return fmt.Errorf("创建任务 %s: %w", item.Key, err)
		}
		tasks[item.Key] = task
	}
	if err := addPlanDependencies(s.db, plan, inputs, tasks); err != nil {
		return err
	}
	links := make([]PlanTask, 0, len(inputs))
	for i, item := range inputs {
		task := tasks[item.Key]
		if item.TaskID != nil {
			if err := s.db.Model(&task).Updates(map[string]any{"owner_id": *planOwner(item, actor), "version": gorm.Expr("version+1")}).Error; err != nil {
				return fmt.Errorf("分配任务 #%d 负责人: %w", task.Number, err)
			}
		}
		if item.AssigneeID == nil {
			agent := item.Agent
			if agent == "" {
				agent = plan.Agents[i%len(plan.Agents)]
			}
			if _, err := enqueue(s.db, task, actor, agent, 1, "等待执行端领取"); err != nil {
				return fmt.Errorf("分派任务 %s: %w", item.Key, err)
			}
		}
		links = append(links, PlanTask{AssigneeID: item.AssigneeID,
			ProjectID: project, PlanID: plan.ID, TaskID: task.ID, TaskKey: item.Key, Position: i + 1, Agent: item.Agent, Review: item.Review,
		})
	}
	if err := s.db.Create(&links).Error; err != nil {
		return fmt.Errorf("保存任务组 %s 的任务: %w", plan.ID, err)
	}
	return nil
}

// The project dependency lock covers both the new edges and any external
// paths through existing tasks. Insert and audit each new edge exactly once.
func addPlanDependencies(tx *gorm.DB, plan Plan, inputs []PlanTaskInput, tasks map[string]Task) error {
	type edge struct {
		Task    uuid.UUID `json:"task"`
		Blocker uuid.UUID `json:"blocker"`
	}
	var edges []edge
	var existing []uuid.UUID
	for _, item := range inputs {
		if item.TaskID != nil {
			existing = append(existing, *item.TaskID)
		}
		for _, key := range item.DependsOn {
			edges = append(edges, edge{tasks[item.Key].ID, tasks[key].ID})
		}
	}
	if len(edges) == 0 {
		return nil
	}
	data, err := json.Marshal(edges)
	if err != nil {
		return fmt.Errorf("编码任务组依赖: %w", err)
	}
	err = tx.Exec(`WITH added AS (
		INSERT INTO work_task_dependencies(project_id,task_id,blocker_task_id,created_by,created_at)
		SELECT ?, task, blocker, ?, statement_timestamp()
		FROM jsonb_to_recordset(?::jsonb) AS edge(task uuid,blocker uuid)
		ON CONFLICT (task_id,blocker_task_id) DO NOTHING
		RETURNING project_id,task_id,blocker_task_id,created_by,created_at
	)
	INSERT INTO work_task_events(project_id,task_id,actor_id,kind,summary,created_at)
	SELECT a.project_id,a.task_id,a.created_by,'dependency_added',
	       '添加前置任务 #' || t.number || ' ' || t.title,a.created_at
	FROM added a JOIN work_tasks t ON t.id=a.blocker_task_id`, plan.ProjectID, plan.CreatedBy, string(data)).Error
	if err != nil {
		return fmt.Errorf("添加任务组 %s 的依赖: %w", plan.ID, err)
	}
	if len(existing) > 0 {
		var cycle bool
		err := tx.Raw(`WITH RECURSIVE paths(start_id,id) AS (
			SELECT task_id,blocker_task_id FROM work_task_dependencies WHERE task_id IN ?
			UNION
			SELECT p.start_id,d.blocker_task_id FROM paths p JOIN work_task_dependencies d ON d.task_id=p.id
		) SELECT EXISTS(SELECT 1 FROM paths WHERE start_id=id)`, existing).Scan(&cycle).Error
		if err != nil {
			return fmt.Errorf("核对已有任务的依赖: %w", err)
		}
		if cycle {
			return ErrDependencyCycle
		}
	}
	now := time.Now().UTC()
	for _, item := range inputs {
		if len(item.DependsOn) > 0 {
			if err := waitForDependency(tx, tasks[item.Key], plan.CreatedBy, now); err != nil {
				return err
			}
		}
	}
	return nil
}

type UpdatePlanInput struct {
	ExpectedVersion int
	State           string
	MaxParallel     *int
}

func (s *Store) UpdatePlan(ctx context.Context, project, id, actor uuid.UUID, in UpdatePlanInput) (Plan, error) {
	if in.ExpectedVersion < 1 || in.State == "" && in.MaxParallel == nil {
		return Plan{}, invalid("请提供任务组版本和需要修改的设置")
	}
	if in.State != "" && in.State != PlanRunning && in.State != PlanPaused && in.State != PlanStopped {
		return Plan{}, invalid("任务组状态无效")
	}
	if in.MaxParallel != nil && (*in.MaxParallel < 1 || *in.MaxParallel > maxPlanAgents) {
		return Plan{}, invalid("并发上限需要在 1 到 %d 之间", maxPlanAgents)
	}
	var plan Plan
	err := s.writeTransaction(ctx, func(tx *gorm.DB) error {
		if err := lockDispatch(tx, project, actor); err != nil {
			return err
		}
		err := tx.Where("project_id=? AND id=?", project, id).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&plan).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("读取任务组 %s: %w", id, err)
		}
		if plan.CreatedBy != actor {
			return forbidden("只有分派人可以调整任务组")
		}
		if plan.Version != in.ExpectedVersion {
			return conflict("任务组已更新到版本 %d", plan.Version)
		}
		if in.State == PlanStopped && plan.State != PlanStopped {
			if err := s.withDB(tx).stopPlan(ctx, plan); err != nil {
				return err
			}
		}
		if in.State != "" {
			plan.State = in.State
		}
		if in.MaxParallel != nil {
			plan.MaxParallel = *in.MaxParallel
		}
		plan.Version++
		if err := tx.Model(&plan).Select("state", "max_parallel", "version", "updated_at").Updates(&plan).Error; err != nil {
			return fmt.Errorf("更新任务组 %s: %w", id, err)
		}
		return nil
	})
	if err != nil {
		return Plan{}, err
	}
	return plan, nil
}

// The dispatch lock excludes new claims. Keep the queued attempts, and give
// interrupted work a fresh attempt so the old lease cannot survive a resume.
func (s *Store) stopPlan(ctx context.Context, plan Plan) error {
	var active []Run
	err := s.db.Raw(`SELECT r.* FROM work_runs r JOIN work_plan_tasks n ON n.task_id=r.task_id
		WHERE n.plan_id=? AND r.state='running' ORDER BY r.id FOR UPDATE OF r`, plan.ID).Scan(&active).Error
	if err != nil {
		return fmt.Errorf("查询任务组 %s 的执行: %w", plan.ID, err)
	}
	for _, run := range active {
		if _, err := s.Cancel(ctx, plan.ProjectID, run.ID, plan.CreatedBy, true, "停止任务组"); err != nil {
			return err
		}
		task, err := s.loadTask(s.db, plan.ProjectID, run.TaskID, true)
		if err != nil {
			return err
		}
		if _, err := enqueue(s.db, task, run.RequestedBy, run.Agent, run.RetriesLeft, "等待任务组继续"); err != nil {
			return err
		}
	}
	return nil
}
