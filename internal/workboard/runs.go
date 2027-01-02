package workboard

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	RunQueued      = "queued"
	RunRunning     = "running"
	RunInterrupted = "interrupted"
	RunWaiting     = "waiting"
	RunSucceeded   = "succeeded"
	RunFailed      = "failed"
	RunCancelled   = "cancelled"
	LeaseDuration  = 45 * time.Second
)

type Run struct {
	GitCommit   *string
	ID          uuid.UUID `gorm:"primaryKey"`
	ProjectID   uuid.UUID
	TaskID      uuid.UUID
	RequestedBy uuid.UUID
	Agent       string
	Attempt     int
	RetriesLeft int
	State       string
	Summary     string
	LeaseHash   []byte `json:"-"`
	LeaseUntil  *time.Time
	StartedAt   *time.Time
	FinishedAt  *time.Time
	CreatedAt   time.Time
}

func (Run) TableName() string { return "work_runs" }

type Claim struct {
	Run    Run
	Token  string
	Detail TaskDetail
}

type ClaimInput struct {
	Agent     string
	PlanID    *uuid.UUID
	PlansOnly bool
}

type QueueInput struct {
	Agent           string
	ExpectedVersion int
	Retries         int
}

var agentName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

type RunFilter struct {
	TaskID, Before, RequestedBy *uuid.UUID
	ActiveOnly                  bool
	Limit                       int
}

func (s *Store) ListRuns(ctx context.Context, projectID uuid.UUID, filter RunFilter) ([]Run, *uuid.UUID, error) {
	size, err := normalizePageLimit(filter.Limit)
	if err != nil {
		return nil, nil, err
	}
	db := s.db.WithContext(ctx)
	q := db.Model(&Run{}).Omit("lease_hash").Where("project_id = ?", projectID)
	if filter.TaskID != nil {
		q = q.Where("task_id = ?", *filter.TaskID)
	}
	if filter.RequestedBy != nil {
		q = q.Where("requested_by = ?", *filter.RequestedBy)
	}
	if filter.ActiveOnly {
		q = q.Where("state IN ('queued','running')")
	}
	if filter.Before != nil {
		var cursor Run
		read := db.Select("task_id", "requested_by", "created_at", "id").Where("id = ? AND project_id = ?", *filter.Before, projectID).Take(&cursor)
		if errors.Is(read.Error, gorm.ErrRecordNotFound) {
			return nil, nil, invalid("执行记录游标无效")
		}
		if read.Error != nil {
			return nil, nil, fmt.Errorf("读取执行记录游标: %w", read.Error)
		}
		if filter.TaskID != nil && cursor.TaskID != *filter.TaskID {
			return nil, nil, invalid("游标与任务不符")
		}
		if filter.RequestedBy != nil && cursor.RequestedBy != *filter.RequestedBy {
			return nil, nil, invalid("游标与分派人不符")
		}
		q = q.Where("(created_at,id) < (?,?)", cursor.CreatedAt, cursor.ID)
	}
	var runs []Run
	if err := q.Order("created_at DESC,id DESC").Limit(size + 1).Find(&runs).Error; err != nil {
		return nil, nil, fmt.Errorf("读取项目 %s 执行历史: %w", projectID, err)
	}
	if len(runs) > size {
		return runs[:size], &runs[size-1].ID, nil
	}
	return runs, nil, nil
}

// Task mutations take the task lock first. A run holds the task until its
// final event, so ordinary actions cannot race an executor's result.
func ensureManual(tx *gorm.DB, task Task) error {
	var count int64
	if err := tx.Model(&Run{}).Where("task_id = ? AND state IN ('queued','running')", task.ID).Count(&count).Error; err != nil {
		return fmt.Errorf("检查任务 %s 执行状态: %w", task.ID, err)
	}
	if count > 0 {
		return conflict("请先取消当前执行")
	}
	return nil
}

func checkDispatch(tx *gorm.DB, task Task, actorID uuid.UUID, version int) error {
	if task.Version != version {
		return conflict("任务已更新到版本 %d", task.Version)
	}
	if task.OwnerID != nil && *task.OwnerID != actorID {
		return forbidden("只有任务负责人可以分派执行")
	}
	switch task.Status {
	case TaskStatusReady, TaskStatusHumanReview:
	case TaskStatusWaiting:
		if task.WaitingReason != "" {
			return transitionError("任务仍在等待人工处理")
		}
	case TaskStatusParked:
		if task.ParkedUntil == nil {
			return transitionError("暂缓的任务需要先设置恢复时间")
		}
	default:
		return transitionError("当前任务无法分派执行")
	}
	return ensureManual(tx, task)
}

func (s *Store) Queue(ctx context.Context, projectID, taskID, actorID uuid.UUID, input QueueInput) (Run, error) {
	if !validExecutorName(input.Agent) || input.Retries < 0 || input.Retries > 5 || input.ExpectedVersion <= 0 {
		return Run{}, invalid("请检查执行端名称、任务版本和恢复次数")
	}
	var run Run
	err := s.writeTransaction(ctx, func(tx *gorm.DB) error {
		if err := lockExecutorMember(tx, projectID, actorID); err != nil {
			return err
		}
		task, err := s.loadEditableTask(tx, projectID, taskID)
		if err != nil {
			return err
		}
		if err := checkDispatch(tx, task, actorID, input.ExpectedVersion); err != nil {
			return err
		}
		if err := assignPlanTask(tx, task, actorID, input.Agent); err != nil {
			return err
		}
		if err := tx.Model(&task).Updates(map[string]any{"owner_id": actorID, "version": task.Version + 1}).Error; err != nil {
			return fmt.Errorf("分配任务 %s 负责人: %w", taskID, err)
		}
		run, err = enqueue(tx, task, actorID, input.Agent, input.Retries, "等待执行端领取")
		return err
	})
	if err != nil {
		return Run{}, err
	}
	return run, nil
}

func enqueue(tx *gorm.DB, task Task, actor uuid.UUID, agent string, retries int, summary string) (Run, error) {
	var attempt int
	if err := tx.Model(&Run{}).Where("task_id = ?", task.ID).Select("COALESCE(MAX(attempt),0)+1").Scan(&attempt).Error; err != nil {
		return Run{}, fmt.Errorf("分配任务 %s 执行序号: %w", task.ID, err)
	}
	r := Run{ID: uuid.New(), TaskID: task.ID, ProjectID: task.ProjectID, Agent: agent, Attempt: attempt, RequestedBy: actor, RetriesLeft: retries, State: RunQueued, Summary: summary, CreatedAt: time.Now().UTC()}
	if err := tx.Create(&r).Error; err != nil {
		return Run{}, fmt.Errorf("任务 %s 加入队列: %w", task.ID, err)
	}
	if err := runActivity(tx, r, &actor, "run_queued", summary, "", nil, nil); err != nil {
		return Run{}, err
	}
	return r, nil
}

func runActivity(tx *gorm.DB, r Run, actor *uuid.UUID, kind, summary, detail string, from, to *string) error {
	event := TaskEvent{ProjectID: r.ProjectID, TaskID: r.TaskID, RunID: &r.ID, ActorID: actor, Kind: kind, Summary: summary, Detail: detail, FromStatus: from, ToStatus: to, CreatedAt: time.Now().UTC()}
	if err := tx.Create(&event).Error; err != nil {
		return fmt.Errorf("记录执行 %s 活动: %w", r.ID, err)
	}
	return nil
}

func (s *Store) Claim(ctx context.Context, projectID, actorID uuid.UUID, agent string) (Claim, error) {
	return s.ClaimNext(ctx, projectID, actorID, ClaimInput{Agent: agent})
}

func (s *Store) ClaimNext(ctx context.Context, projectID, actorID uuid.UUID, input ClaimInput) (Claim, error) {
	agent, planID := input.Agent, input.PlanID
	if !agentName.MatchString(agent) {
		return Claim{}, invalid("执行端名称无效")
	}
	if planID != nil && *planID == uuid.Nil {
		return Claim{}, invalid("任务组编号无效")
	}
	if input.PlansOnly && planID != nil {
		return Claim{}, invalid("请选择所有任务组或指定一个任务组")
	}
	var result Claim
	err := s.writeTransaction(ctx, func(tx *gorm.DB) error {
		if err := lockDispatch(tx, projectID, actorID); err != nil {
			return err
		}
		var run Run
		// Count occupied slots once and discard full or paused groups before
		// joining the dependency graph. Recheck the queue state when locking.
		err := tx.Raw(`WITH eligible AS MATERIALIZED (
        SELECT q.id FROM work_runs q
        LEFT JOIN work_plan_tasks n ON n.task_id=q.task_id
        LEFT JOIN work_plans p ON p.id=n.plan_id
        LEFT JOIN (
            SELECT slot.plan_id,count(*) AS running
            FROM work_runs busy JOIN work_plan_tasks slot ON slot.task_id=busy.task_id
            WHERE busy.project_id=? AND busy.state='running'
            GROUP BY slot.plan_id
        ) occupied ON occupied.plan_id=p.id
        WHERE q.project_id=? AND q.requested_by=? AND q.state='queued'
          AND (?::uuid IS NULL OR n.plan_id=?)
          AND ((NOT ? AND n.task_id IS NULL AND q.agent=?) OR (
              p.state='running' AND ((n.assignee_id IS NULL AND p.created_by=q.requested_by)
              OR (n.assignee_id=q.requested_by AND n.accepted_at IS NOT NULL))
              AND (n.agent=? OR (n.agent='' AND p.agents @> jsonb_build_array(?::text)))
              AND COALESCE(occupied.running,0) < p.max_parallel
          ))
    )
    SELECT r.* FROM eligible e JOIN work_runs r ON r.id=e.id AND r.state='queued'
    JOIN work_tasks t ON t.id=r.task_id AND t.project_id=r.project_id
    WHERE t.status='ready' AND t.owner_id=r.requested_by
      AND NOT EXISTS (SELECT 1 FROM work_task_dependencies d JOIN work_tasks b ON b.id=d.blocker_task_id
                      WHERE d.task_id=t.id AND b.status<>'done')
      AND NOT EXISTS (SELECT 1 FROM work_requests q WHERE q.task_id=t.id AND q.blocking AND q.status='open')
    ORDER BY CASE t.priority WHEN 'high' THEN 0 WHEN 'normal' THEN 1 ELSE 2 END,
             t.due_at NULLS LAST,r.created_at,r.id
    LIMIT 1 FOR UPDATE OF t,r SKIP LOCKED`, projectID, projectID, actorID, planID, planID, input.PlansOnly, agent, agent, agent).Scan(&run).Error
		if err != nil {
			return fmt.Errorf("领取项目 %s 任务: %w", projectID, err)
		}
		if err := recordContact(tx, projectID, actorID, agent); err != nil {
			return err
		}
		if run.ID == uuid.Nil {
			return nil
		}
		now, err := databaseTime(tx)
		if err != nil {
			return err
		}
		var secret [32]byte
		if _, err := rand.Read(secret[:]); err != nil {
			return fmt.Errorf("生成执行凭据: %w", err)
		}
		token := base64.RawURLEncoding.EncodeToString(secret[:])
		digest := sha256.Sum256([]byte(token))
		expires := now.Add(LeaseDuration)
		run.LeaseHash = digest[:]
		run.StartedAt = &now
		run.LeaseUntil = &expires
		run.State = RunRunning
		run.Agent = agent
		run.Summary = agent + " 开始执行"
		if err := tx.Model(&run).Select("agent", "state", "summary", "lease_hash", "started_at", "lease_until").Updates(&run).Error; err != nil {
			return fmt.Errorf("登记执行 %s: %w", run.ID, err)
		}
		if err := tx.Model(&Task{}).Where("id = ?", run.TaskID).Updates(map[string]any{
			"status": TaskStatusInProgress, "started_at": gorm.Expr("COALESCE(started_at, ?)", now),
			"version": gorm.Expr("version+1"), "updated_at": now,
		}).Error; err != nil {
			return fmt.Errorf("启动任务 %s: %w", run.TaskID, err)
		}
		if err := runActivity(tx, run, &actorID, "run_started", run.Summary, "", statusPointer(TaskStatusReady), statusPointer(TaskStatusInProgress)); err != nil {
			return err
		}
		detail, err := s.withDB(tx).GetTask(ctx, projectID, run.TaskID)
		if err != nil {
			return err
		}
		result = Claim{Run: run, Token: token, Detail: detail}
		return nil
	})
	if err != nil {
		return Claim{}, err
	}
	return result, nil
}

func databaseTime(tx *gorm.DB) (time.Time, error) {
	var now time.Time
	if err := tx.Raw("SELECT clock_timestamp()").Scan(&now).Error; err != nil {
		return time.Time{}, fmt.Errorf("读取执行时钟: %w", err)
	}
	return now.UTC(), nil
}

func lockRun(tx *gorm.DB, projectID, runID uuid.UUID) (Run, error) {
	var r Run
	err := tx.Where("id = ? AND project_id = ?", runID, projectID).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Run{}, ErrNotFound
	}
	if err != nil {
		return Run{}, fmt.Errorf("读取执行 %s: %w", runID, err)
	}
	return r, nil
}

func (r Run) authenticate(actor uuid.UUID, token string) error {
	digest := sha256.Sum256([]byte(token))
	if r.RequestedBy != actor || token == "" || subtle.ConstantTimeCompare(r.LeaseHash, digest[:]) != 1 {
		return forbidden("没有本次任务的执行权")
	}
	return nil
}

func (r Run) active(now time.Time) error {
	if r.State != RunRunning || r.LeaseUntil == nil || !r.LeaseUntil.After(now) {
		return conflict("执行已结束或执行权已到期")
	}
	return nil
}

func (s *Store) Renew(ctx context.Context, projectID, runID, actorID uuid.UUID, token string) (Run, error) {
	var result Run
	err := s.writeTransaction(ctx, func(tx *gorm.DB) error {
		if err := lockExecutorMember(tx, projectID, actorID); err != nil {
			return err
		}
		r, err := lockRun(tx, projectID, runID)
		if err != nil {
			return err
		}
		if err := r.authenticate(actorID, token); err != nil {
			return err
		}
		now, err := databaseTime(tx)
		if err != nil {
			return err
		}
		if err := r.active(now); err != nil {
			return err
		}
		until := now.Add(LeaseDuration)
		if err := tx.Model(&r).Update("lease_until", until).Error; err != nil {
			return fmt.Errorf("续约执行 %s: %w", r.ID, err)
		}
		if err := recordContact(tx, projectID, actorID, r.Agent); err != nil {
			return err
		}
		result = r
		return nil
	})
	return result, err
}
