package workboard

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type CreateTaskInput struct {
	Title       string
	Description string
	NextStep    string
	Priority    string
	OwnerID     *uuid.UUID
	ReviewerID  *uuid.UUID
	DueAt       *time.Time
	EtaAt       *time.Time
	Tags        []string
}

type ListTasksFilter struct {
	Status        string
	Priority      string
	OwnerID       *uuid.UUID
	Mine          bool
	Trial         *bool
	PlanCandidate bool
	Unassigned    bool
	Tag           string
	Query         string
	Before        int64
	Limit         int
}

type UpdateTaskInput struct {
	ExpectedVersion int
	Title           *string
	Description     *string
	NextStep        *string
	Priority        *string
	OwnerID         *uuid.UUID
	ClearOwner      bool
	ReviewerID      *uuid.UUID
	ClearReviewer   bool
	DueAt           *time.Time
	ClearDueAt      bool
	EtaAt           *time.Time
	ClearEtaAt      bool
	Tags            *[]string
}

type TransitionInput struct {
	gitCommit       *string
	verifiedTrial   bool
	approvedReview  bool
	Action          string
	ExpectedVersion int
	Note            string
	NextStep        string
	WaitingReason   string
	Outcome         string
	ClosedReason    string
	ParkedUntil     *time.Time
	ReviewerID      *uuid.UUID
}

type CreateRequestInput struct {
	reviewRunID *uuid.UUID
	Kind        string
	Title       string
	Body        string
	Options     []string
	RecipientID uuid.UUID
	Blocking    bool
}

func (s *Store) CreateTask(ctx context.Context, projectID, actorID uuid.UUID, input CreateTaskInput) (Task, error) {
	title, err := normalizeText(input.Title, "任务标题", 1, 200)
	if err != nil {
		return Task{}, err
	}
	description, err := normalizeText(input.Description, "任务说明", 0, maxKnowledgeBody)
	if err != nil {
		return Task{}, err
	}
	nextStep, err := normalizeText(input.NextStep, "下一步", 0, 2000)
	if err != nil {
		return Task{}, err
	}
	priority := input.Priority
	if priority == "" {
		priority = PriorityNormal
	}
	if !validPriority(priority) {
		return Task{}, invalid("优先级必须是 high、normal 或 low")
	}
	tags, err := normalizeTags(input.Tags)
	if err != nil {
		return Task{}, err
	}
	now := time.Now().UTC()
	var created Task
	err = s.writeTransaction(ctx, func(tx *gorm.DB) error {
		if input.OwnerID != nil {
			if err := ensureProjectMember(tx, projectID, *input.OwnerID); err != nil {
				return err
			}
		}
		if input.ReviewerID != nil {
			if err := ensureProjectMember(tx, projectID, *input.ReviewerID); err != nil {
				return err
			}
		}
		var number int64
		if err := tx.Raw(`
			INSERT INTO work_task_counters (project_id, next_number)
			VALUES (?, 2)
			ON CONFLICT (project_id) DO UPDATE
			SET next_number = work_task_counters.next_number + 1
			RETURNING next_number - 1`, projectID).Scan(&number).Error; err != nil {
			return fmt.Errorf("分配项目 %s 的任务编号: %w", projectID, err)
		}
		created = Task{
			ID: uuid.New(), ProjectID: projectID, Number: number, Title: title, Description: description,
			Status: TaskStatusReady, Priority: priority, NextStep: nextStep, OwnerID: input.OwnerID,
			ReviewerID: input.ReviewerID, CreatedBy: actorID, DueAt: input.DueAt, EtaAt: input.EtaAt,
			Tags: tags, Version: 1, CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(&created).Error; err != nil {
			return fmt.Errorf("创建项目 %s 的任务: %w", projectID, err)
		}
		if err := recordTaskEvent(tx, &created, actorID, "created", "创建任务", description, nil, statusPointer(TaskStatusReady), now); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return Task{}, err
	}
	return created, nil
}

type TaskSource struct {
	ID     uuid.UUID
	Number int64
	Title  string
}

// An execution or check can refer to a task outside the board's current page.
func (s *Store) TaskSources(ctx context.Context, projectID uuid.UUID, ids []uuid.UUID) ([]TaskSource, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var refs []TaskSource
	if err := s.db.WithContext(ctx).Model(&Task{}).Select("id", "number", "title").
		Where("project_id = ? AND id IN ?", projectID, ids).Find(&refs).Error; err != nil {
		return nil, fmt.Errorf("查询项目 %s 的来源任务: %w", projectID, err)
	}
	return refs, nil
}

func (s *Store) ListTasks(ctx context.Context, projectID, actorID uuid.UUID, filter ListTasksFilter) ([]Task, *int64, error) {
	limit, err := normalizePageLimit(filter.Limit)
	if err != nil {
		return nil, nil, err
	}
	if filter.Status != "" && !validTaskStatus(filter.Status) {
		return nil, nil, invalid("任务状态无效")
	}
	if filter.Priority != "" && !validPriority(filter.Priority) {
		return nil, nil, invalid("优先级必须是 high、normal 或 low")
	}
	if (filter.Mine && filter.Unassigned) || (filter.OwnerID != nil && (filter.Mine || filter.Unassigned)) {
		return nil, nil, invalid("每次只能指定一种负责人筛选方式")
	}
	if filter.Before < 0 {
		return nil, nil, invalid("任务分页编号必须为正数")
	}
	query := s.db.WithContext(ctx).Model(&Task{}).Where("project_id = ?", projectID)
	if filter.Trial != nil {
		query = query.Where("EXISTS (SELECT 1 FROM work_trials t WHERE t.task_id = work_tasks.id) = ?", *filter.Trial)
	}
	if filter.PlanCandidate {
		query = query.Where("(owner_id IS NULL OR owner_id=?)", actorID).
			Where(`(status IN ('ready','human_review') OR (status='waiting' AND waiting_reason='')
				OR (status='parked' AND parked_until IS NOT NULL))`).
			Where("NOT EXISTS (SELECT 1 FROM work_trials t WHERE t.task_id=work_tasks.id)").
			Where("NOT EXISTS (SELECT 1 FROM work_plan_tasks n WHERE n.task_id=work_tasks.id)").
			Where("NOT EXISTS (SELECT 1 FROM work_runs r WHERE r.task_id=work_tasks.id AND r.state IN ('queued','running'))")
	}
	if filter.Status != "" {
		query = query.Where("status = ?", filter.Status)
	}
	if filter.Priority != "" {
		query = query.Where("priority = ?", filter.Priority)
	}
	switch {
	case filter.Mine:
		query = query.Where("owner_id = ?", actorID)
	case filter.Unassigned:
		query = query.Where("owner_id IS NULL")
	case filter.OwnerID != nil:
		query = query.Where("owner_id = ?", *filter.OwnerID)
	}
	if tag := strings.TrimSpace(filter.Tag); tag != "" {
		query = query.Where("jsonb_exists(tags, ?)", tag)
	}
	if text := strings.TrimSpace(filter.Query); text != "" {
		pattern := "%" + escapeLike(text) + "%"
		query = query.Where("(title ILIKE ? ESCAPE '\\' OR description ILIKE ? ESCAPE '\\' OR next_step ILIKE ? ESCAPE '\\' OR outcome ILIKE ? ESCAPE '\\')", pattern, pattern, pattern, pattern)
	}
	if filter.Before > 0 {
		query = query.Where("number < ?", filter.Before)
	}
	var tasks []Task
	if err := query.Order("number DESC").Limit(limit + 1).Find(&tasks).Error; err != nil {
		return nil, nil, fmt.Errorf("查询项目 %s 的任务: %w", projectID, err)
	}
	var next *int64
	if len(tasks) > limit {
		tasks = tasks[:limit]
		value := tasks[len(tasks)-1].Number
		next = &value
	}
	if tasks == nil {
		tasks = []Task{}
	}
	return tasks, next, nil
}

func (s *Store) GetTask(ctx context.Context, projectID, taskID uuid.UUID) (TaskDetail, error) {
	task, err := s.loadTask(s.db.WithContext(ctx), projectID, taskID, false)
	if err != nil {
		return TaskDetail{}, err
	}
	detail := TaskDetail{Task: task}
	detail.EvaluationSourceID, err = trialSource(s.db.WithContext(ctx), taskID)
	if err != nil {
		return TaskDetail{}, err
	}
	if detail.EvaluationSourceID == nil {
		detail.Plan, err = taskPlan(s.db.WithContext(ctx), taskID)
		if err != nil {
			return TaskDetail{}, err
		}
		detail.Knowledge, err = taskKnowledge(s.db.WithContext(ctx), projectID, taskID)
		if err != nil {
			return TaskDetail{}, err
		}
	}
	detail.Check, err = s.latestCheck(s.db.WithContext(ctx), task, false)
	if err != nil {
		return TaskDetail{}, err
	}
	detail.Runs, _, err = s.ListRuns(ctx, projectID, RunFilter{TaskID: &taskID, Limit: 20})
	if err != nil {
		return TaskDetail{}, err
	}
	if err := s.db.WithContext(ctx).Where("project_id = ? AND task_id = ?", projectID, taskID).Order("position, id").Find(&detail.Checklist).Error; err != nil {
		return TaskDetail{}, fmt.Errorf("读取任务 %s 的清单: %w", taskID, err)
	}
	if err := s.db.WithContext(ctx).Raw(`
		SELECT dependency.task_id, dependency.blocker_task_id AS blocker_id, blocker.number AS blocker_number,
		       blocker.title AS blocker_title, blocker.status AS blocker_status, blocker.owner_id AS blocker_owner,
		       blocker.outcome AS blocker_outcome, blocker.git_commit AS blocker_commit
		FROM work_task_dependencies AS dependency
		JOIN work_tasks AS blocker ON blocker.project_id = dependency.project_id AND blocker.id = dependency.blocker_task_id
		WHERE dependency.project_id = ? AND dependency.task_id = ?
		ORDER BY blocker.number`, projectID, taskID).Scan(&detail.Dependencies).Error; err != nil {
		return TaskDetail{}, fmt.Errorf("读取任务 %s 的依赖: %w", taskID, err)
	}
	if err := s.db.WithContext(ctx).Where("project_id = ? AND task_id = ?", projectID, taskID).Order("created_at DESC, id").Find(&detail.Requests).Error; err != nil {
		return TaskDetail{}, fmt.Errorf("读取任务 %s 的请求: %w", taskID, err)
	}
	const activityLimit = 50
	activity, err := s.taskActivity(s.db.WithContext(ctx), projectID, taskID, 0, activityLimit)
	if err != nil {
		return TaskDetail{}, err
	}
	detail.Activity = activity
	if len(detail.Runs) > 0 {
		// Activity pages retain their cursor and size even after a long series
		// of tools pushes the handoff checkpoint out of the current window.
		for i := range activity {
			if activity[i].Kind == "checkpoint" && activity[i].RunID != nil {
				detail.LastCheckpoint = &activity[i]
				break
			}
		}
		if detail.LastCheckpoint == nil && len(activity) == activityLimit {
			var checkpoint TaskEvent
			err := s.db.WithContext(ctx).Where("project_id=? AND task_id=? AND kind='checkpoint' AND run_id IS NOT NULL AND id < ?", projectID, taskID, activity[len(activity)-1].ID).Order("id DESC").Take(&checkpoint).Error
			switch {
			case err == nil:
				detail.LastCheckpoint = &checkpoint
			case !errors.Is(err, gorm.ErrRecordNotFound):
				return TaskDetail{}, fmt.Errorf("读取任务 %s 的上次检查点: %w", taskID, err)
			}
		}
	}
	if detail.Checklist == nil {
		detail.Checklist = []ChecklistItem{}
	}
	if detail.Dependencies == nil {
		detail.Dependencies = []Dependency{}
	}
	if detail.Requests == nil {
		detail.Requests = []TaskRequest{}
	}
	if detail.Activity == nil {
		detail.Activity = []TaskEvent{}
	}
	return detail, nil
}

func (s *Store) UpdateTask(ctx context.Context, projectID, taskID, actorID uuid.UUID, input UpdateTaskInput) (Task, error) {
	if input.ExpectedVersion <= 0 {
		return Task{}, invalid("更新任务需要当前版本号")
	}
	if input.OwnerID != nil && input.ClearOwner {
		return Task{}, invalid("不能同时设置和清除负责人")
	}
	if input.ReviewerID != nil && input.ClearReviewer {
		return Task{}, invalid("不能同时设置和清除评审人")
	}
	if input.DueAt != nil && input.ClearDueAt {
		return Task{}, invalid("不能同时设置和清除截止时间")
	}
	if input.EtaAt != nil && input.ClearEtaAt {
		return Task{}, invalid("不能同时设置和清除预计完成时间")
	}
	var changed []string
	updates := make(map[string]any)
	if input.Title != nil {
		value, err := normalizeText(*input.Title, "任务标题", 1, 200)
		if err != nil {
			return Task{}, err
		}
		updates["title"] = value
		changed = append(changed, "标题")
	}
	if input.Description != nil {
		value, err := normalizeText(*input.Description, "任务说明", 0, maxKnowledgeBody)
		if err != nil {
			return Task{}, err
		}
		updates["description"] = value
		changed = append(changed, "说明")
	}
	if input.NextStep != nil {
		value, err := normalizeText(*input.NextStep, "下一步", 0, 2000)
		if err != nil {
			return Task{}, err
		}
		updates["next_step"] = value
		changed = append(changed, "下一步")
	}
	if input.Priority != nil {
		if !validPriority(*input.Priority) {
			return Task{}, invalid("优先级必须是 high、normal 或 low")
		}
		updates["priority"] = *input.Priority
		changed = append(changed, "优先级")
	}
	if input.OwnerID != nil {
		updates["owner_id"] = *input.OwnerID
		changed = append(changed, "负责人")
	}
	if input.ClearOwner {
		updates["owner_id"] = nil
		changed = append(changed, "负责人")
	}
	if input.ReviewerID != nil {
		updates["reviewer_id"] = *input.ReviewerID
		changed = append(changed, "评审人")
	}
	if input.ClearReviewer {
		updates["reviewer_id"] = nil
		changed = append(changed, "评审人")
	}
	if input.DueAt != nil {
		updates["due_at"] = input.DueAt.UTC()
		changed = append(changed, "截止时间")
	}
	if input.ClearDueAt {
		updates["due_at"] = nil
		changed = append(changed, "截止时间")
	}
	if input.EtaAt != nil {
		updates["eta_at"] = input.EtaAt.UTC()
		changed = append(changed, "预计完成时间")
	}
	if input.ClearEtaAt {
		updates["eta_at"] = nil
		changed = append(changed, "预计完成时间")
	}
	if input.Tags != nil {
		tags, err := normalizeTags(*input.Tags)
		if err != nil {
			return Task{}, err
		}
		updates["tags"] = jsonArrayExpression(tags)
		changed = append(changed, "标签")
	}
	if len(updates) == 0 {
		task, err := s.loadTask(s.db.WithContext(ctx), projectID, taskID, false)
		if err != nil {
			return Task{}, err
		}
		if task.Version != input.ExpectedVersion {
			return Task{}, conflict("任务已更新到版本 %d", task.Version)
		}
		return task, nil
	}
	now := time.Now().UTC()
	var updated Task
	err := s.writeTransaction(ctx, func(tx *gorm.DB) error {
		task, err := s.loadEditableTask(tx, projectID, taskID)
		if err != nil {
			return err
		}
		if task.Version != input.ExpectedVersion {
			return conflict("任务已更新到版本 %d", task.Version)
		}
		if err := ensureManual(tx, task); err != nil {
			return err
		}
		if input.OwnerID != nil {
			if err := ensureProjectMember(tx, projectID, *input.OwnerID); err != nil {
				return err
			}
		}
		if input.OwnerID != nil || input.ClearOwner {
			if err := reassignCard(tx, task, actorID, input.OwnerID); err != nil {
				return err
			}
		}
		if input.ReviewerID != nil {
			if err := ensureProjectMember(tx, projectID, *input.ReviewerID); err != nil {
				return err
			}
		}
		updates["version"] = task.Version + 1
		updates["updated_at"] = now
		if err := tx.Model(&Task{}).Where("project_id = ? AND id = ?", projectID, taskID).Updates(updates).Error; err != nil {
			return fmt.Errorf("更新任务 %s: %w", taskID, err)
		}
		updated, err = s.loadTask(tx, projectID, taskID, false)
		if err != nil {
			return err
		}
		return recordTaskEvent(tx, &updated, actorID, "updated", "更新任务", "修改字段："+strings.Join(changed, "、"), nil, nil, now)
	})
	if err != nil {
		return Task{}, err
	}
	return updated, nil
}

func (s *Store) TransitionTask(ctx context.Context, projectID, taskID, actorID uuid.UUID, input TransitionInput) (Task, error) {
	if input.ExpectedVersion <= 0 {
		return Task{}, invalid("状态转换需要当前版本号")
	}
	note, err := normalizeText(input.Note, "操作说明", 0, maxKnowledgeBody)
	if err != nil {
		return Task{}, err
	}
	input.Note = note
	now := time.Now().UTC()
	var updated Task
	err = s.writeTransaction(ctx, func(tx *gorm.DB) error {
		if err := lockDependencies(tx, projectID); err != nil {
			return err
		}
		task, err := s.loadTask(tx, projectID, taskID, true)
		if err != nil {
			return err
		}
		if task.Version != input.ExpectedVersion {
			return conflict("任务已更新到版本 %d", task.Version)
		}
		before := task
		if !input.verifiedTrial {
			if err := ordinaryTask(tx, taskID); err != nil {
				return err
			}
		}
		if err := ensureManual(tx, task); err != nil {
			return err
		}
		if err := checkCardTransition(tx, task, actorID, input, now); err != nil {
			return err
		}
		from := before.Status
		if task.Status == TaskStatusHumanReview && !input.approvedReview {
			return transitionError("请先回答或撤回阻塞请求")
		}
		if input.Action == "resume" || input.Action == "start" || input.Action == "complete" {
			incomplete, err := hasIncompleteBlockers(tx, task)
			if err != nil {
				return err
			}
			if incomplete {
				return transitionError("前置任务尚未完成")
			}
		}
		updates := map[string]any{"version": before.Version + 1, "updated_at": now}
		summary := ""
		detail := strings.TrimSpace(input.Note)
		switch input.Action {
		case "accept_card":
			summary = "已认领任务"
		case "start":
			if task.Status != TaskStatusReady {
				return allowedTransitionError(task.Status, input.Action)
			}
			task.Status = TaskStatusInProgress
			if task.OwnerID == nil {
				task.OwnerID = &actorID
				updates["owner_id"] = actorID
			}
			if task.StartedAt == nil {
				updates["started_at"] = now
				task.StartedAt = &now
			}
			if nextStep := strings.TrimSpace(input.NextStep); nextStep != "" {
				if len([]rune(nextStep)) > 2000 {
					return invalid("下一步最多 2000 个字符")
				}
				task.NextStep = nextStep
				updates["next_step"] = nextStep
			}
			updates["status"] = task.Status
			summary = eventSummary(input.Note, "开始任务")
		case "progress":
			if task.Status != TaskStatusInProgress {
				return allowedTransitionError(task.Status, input.Action)
			}
			if strings.TrimSpace(input.NextStep) == "" && strings.TrimSpace(input.Note) == "" {
				return invalid("记录进展需要进展说明或新的下一步")
			}
			if nextStep := strings.TrimSpace(input.NextStep); nextStep != "" {
				if len([]rune(nextStep)) > 2000 {
					return invalid("下一步最多 2000 个字符")
				}
				task.NextStep = nextStep
				updates["next_step"] = nextStep
			}
			summary = eventSummary(input.Note, "更新任务进展")
		case "wait":
			if task.Status != TaskStatusReady && task.Status != TaskStatusInProgress {
				return allowedTransitionError(task.Status, input.Action)
			}
			reason := strings.TrimSpace(input.WaitingReason)
			if len([]rune(reason)) > 2000 {
				return invalid("等待原因最多 2000 个字符")
			}
			incomplete, err := hasIncompleteBlockers(tx, task)
			if err != nil {
				return err
			}
			if reason == "" && !incomplete {
				return invalid("等待任务需要说明原因或至少一个未完成的前置任务")
			}
			task.Status = TaskStatusWaiting
			task.WaitingReason = reason
			updates["status"] = task.Status
			updates["waiting_reason"] = reason
			if strings.TrimSpace(detail) == "" {
				detail = reason
			}
			summary = eventSummary(input.Note, "任务进入等待")
		case "resume":
			if task.Status != TaskStatusWaiting {
				return allowedTransitionError(task.Status, input.Action)
			}
			task.Status = TaskStatusInProgress
			if task.OwnerID == nil {
				task.OwnerID = &actorID
				updates["owner_id"] = actorID
			}
			if task.StartedAt == nil {
				updates["started_at"] = now
			}
			task.WaitingReason = ""
			updates["status"] = task.Status
			updates["waiting_reason"] = ""
			updates["parked_until"] = nil
			summary = eventSummary(input.Note, "恢复任务")
		case "submit_review":
			if task.Status != TaskStatusInProgress {
				return allowedTransitionError(task.Status, input.Action)
			}
			if input.ReviewerID != nil {
				if err := ensureProjectMember(tx, projectID, *input.ReviewerID); err != nil {
					return err
				}
				task.ReviewerID = input.ReviewerID
				updates["reviewer_id"] = *input.ReviewerID
			}
			if task.ReviewerID == nil {
				return invalid("提交评审需要指定评审人")
			}
			body := input.Note
			if body == "" {
				body = task.Title
			}
			if len([]rune(body)) > 4000 {
				return invalid("评审说明最多 4000 个字符")
			}
			review := TaskRequest{
				ID: uuid.New(), ProjectID: projectID, TaskID: taskID, Kind: RequestKindReview,
				Title: task.Title, Body: body, Options: []string{}, RequesterID: actorID,
				RecipientID: *task.ReviewerID, Blocking: true, Status: RequestStatusOpen, CreatedAt: now, UpdatedAt: now,
			}
			if err := tx.Create(&review).Error; err != nil {
				return fmt.Errorf("创建任务 %s 的评审请求: %w", taskID, err)
			}
			task.Status = TaskStatusHumanReview
			updates["status"] = task.Status
			if nextStep := strings.TrimSpace(input.NextStep); nextStep != "" {
				if len([]rune(nextStep)) > 2000 {
					return invalid("下一步最多 2000 个字符")
				}
				task.NextStep = nextStep
				updates["next_step"] = nextStep
			}
			summary = eventSummary(input.Note, "提交评审")
		case "complete":
			if task.Status != TaskStatusInProgress && !input.approvedReview {
				return allowedTransitionError(task.Status, input.Action)
			}
			if err := s.checkCompletion(tx, task); err != nil {
				return err
			}
			outcome, err := normalizeText(input.Outcome, "完成结果", 1, maxKnowledgeBody)
			if err != nil {
				return err
			}
			task.Status = TaskStatusDone
			task.Outcome = outcome
			task.CompletedAt = &now
			task.WaitingReason = ""
			updates["status"] = task.Status
			updates["outcome"] = outcome
			updates["git_commit"] = input.gitCommit
			updates["completed_at"] = now
			updates["waiting_reason"] = ""
			updates["parked_until"] = nil
			detail = joinDetail(input.Note, "完成结果："+outcome)
			summary = eventSummary(input.Note, "完成任务")
		case "park":
			if task.Status != TaskStatusReady && task.Status != TaskStatusInProgress && task.Status != TaskStatusWaiting {
				return allowedTransitionError(task.Status, input.Action)
			}
			reason := strings.TrimSpace(input.WaitingReason)
			if len([]rune(reason)) > 2000 {
				return invalid("暂缓原因最多 2000 个字符")
			}
			if reason == "" && input.ParkedUntil == nil {
				return invalid("暂缓任务需要原因或恢复时间")
			}
			task.Status = TaskStatusParked
			task.WaitingReason = reason
			updates["status"] = task.Status
			updates["waiting_reason"] = reason
			if input.ParkedUntil != nil {
				value := input.ParkedUntil.UTC()
				if !value.After(now) {
					return invalid("恢复时间必须晚于当前时间")
				}
				task.ParkedUntil = &value
				updates["parked_until"] = value
			}
			if detail == "" {
				detail = reason
			}
			summary = eventSummary(input.Note, "暂缓任务")
		case "unpark":
			if task.Status != TaskStatusParked {
				return allowedTransitionError(task.Status, input.Action)
			}
			task.Status = TaskStatusReady
			task.WaitingReason = ""
			task.ParkedUntil = nil
			updates["status"] = task.Status
			updates["waiting_reason"] = ""
			updates["parked_until"] = nil
			summary = eventSummary(input.Note, "恢复暂缓任务")
		case "close":
			if task.Status != TaskStatusReady && task.Status != TaskStatusInProgress && task.Status != TaskStatusWaiting && task.Status != TaskStatusParked {
				return allowedTransitionError(task.Status, input.Action)
			}
			reason, err := normalizeText(input.ClosedReason, "关闭原因", 1, 2000)
			if err != nil {
				return err
			}
			task.Status = TaskStatusClosed
			task.ClosedReason = reason
			task.CompletedAt = &now
			task.WaitingReason = ""
			updates["status"] = task.Status
			updates["closed_reason"] = reason
			updates["completed_at"] = now
			updates["waiting_reason"] = ""
			updates["parked_until"] = nil
			detail = joinDetail(input.Note, "关闭原因："+reason)
			summary = eventSummary(input.Note, "关闭任务")
		case "reopen":
			if task.Status != TaskStatusDone && task.Status != TaskStatusClosed {
				return allowedTransitionError(task.Status, input.Action)
			}
			task.Status = TaskStatusReady
			task.Outcome = ""
			task.ClosedReason = ""
			task.WaitingReason = ""
			task.ParkedUntil = nil
			task.CompletedAt = nil
			updates["status"] = task.Status
			updates["outcome"] = ""
			updates["git_commit"] = nil
			updates["closed_reason"] = ""
			updates["waiting_reason"] = ""
			updates["parked_until"] = nil
			updates["completed_at"] = nil
			if nextStep := strings.TrimSpace(input.NextStep); nextStep != "" {
				if len([]rune(nextStep)) > 2000 {
					return invalid("下一步最多 2000 个字符")
				}
				task.NextStep = nextStep
				updates["next_step"] = nextStep
			}
			summary = eventSummary(input.Note, "重新打开任务")
		default:
			return invalid("不支持的任务操作 %q", input.Action)
		}
		if task.Status == TaskStatusReady {
			blocked, err := hasIncompleteBlockers(tx, task)
			if err != nil {
				return err
			}
			if blocked {
				updates["status"] = TaskStatusWaiting
			}
		}
		if err := tx.Model(&Task{}).Where("project_id = ? AND id = ?", projectID, taskID).Updates(updates).Error; err != nil {
			return fmt.Errorf("转换任务 %s 的状态: %w", taskID, err)
		}
		updated, err = s.loadTask(tx, projectID, taskID, false)
		if err != nil {
			return err
		}
		if err := recordTaskEvent(tx, &updated, actorID, input.Action, summary, detail, &from, &updated.Status, now); err != nil {
			return err
		}
		if input.Action == "complete" || (input.Action == "reopen" && from == TaskStatusDone) {
			var dependentIDs []uuid.UUID
			if err := tx.Table("work_task_dependencies").
				Where("project_id = ? AND blocker_task_id = ?", projectID, taskID).Order("task_id").
				Pluck("task_id", &dependentIDs).Error; err != nil {
				return fmt.Errorf("查找任务 %s 的下游任务: %w", taskID, err)
			}
			for _, dependentID := range dependentIDs {
				dependent, err := s.loadTask(tx, projectID, dependentID, true)
				if err != nil {
					return err
				}
				if input.Action == "reopen" {
					if err := ensureRunInputsEditable(tx, dependent.ID); err != nil {
						return err
					}
					if err := invalidatePlanReview(tx, dependent, now); err != nil {
						return err
					}
					if err := waitForDependency(tx, dependent, actorID, now); err != nil {
						return err
					}
					continue
				}
				if _, err := resolveWaitingTask(tx, dependent, actorID, "前置任务已完成，任务返回待处理", now); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return Task{}, err
	}
	return updated, nil
}

func (s *Store) checkCompletion(tx *gorm.DB, task Task) error {
	check, err := s.latestCheck(tx, task, true)
	if err != nil {
		return err
	}
	if check != nil && (!check.Passed || len(check.Changes) > 0) {
		return transitionError("请先通过当前版本的站点验收")
	}
	var pending int64
	if err := tx.Model(&ChecklistItem{}).Where("task_id=? AND completed_at IS NULL", task.ID).Count(&pending).Error; err != nil {
		return fmt.Errorf("核对任务 %s 的检查项: %w", task.ID, err)
	}
	if pending > 0 {
		return transitionError("仍有 %d 项检查尚未完成", pending)
	}
	return nil
}

func (s *Store) AddTaskActivity(ctx context.Context, projectID, taskID, actorID uuid.UUID, summary, detail string) (TaskEvent, error) {
	summary, err := normalizeText(summary, "活动摘要", 1, 500)
	if err != nil {
		return TaskEvent{}, err
	}
	detail, err = normalizeText(detail, "活动详情", 0, maxKnowledgeBody)
	if err != nil {
		return TaskEvent{}, err
	}
	now := time.Now().UTC()
	var event TaskEvent
	err = s.writeTransaction(ctx, func(tx *gorm.DB) error {
		task, err := s.loadEditableTask(tx, projectID, taskID)
		if err != nil {
			return err
		}
		if task.Status == TaskStatusClosed {
			return transitionError("已关闭任务不能追加活动")
		}
		event = TaskEvent{ProjectID: projectID, TaskID: taskID, ActorID: &actorID, Kind: "comment", Summary: summary, Detail: detail, CreatedAt: now}
		if err := tx.Create(&event).Error; err != nil {
			return fmt.Errorf("记录任务 %s 的活动: %w", taskID, err)
		}
		if err := tx.Model(&Task{}).Where("project_id = ? AND id = ?", projectID, taskID).Update("updated_at", now).Error; err != nil {
			return fmt.Errorf("更新任务 %s 的修改时间: %w", taskID, err)
		}
		var actor struct {
			Email string `gorm:"column:email"`
		}
		if err := tx.Table("users").Select("email").Where("id = ?", actorID).Take(&actor).Error; err != nil {
			return err
		}
		event.ActorEmail = &actor.Email
		return nil
	})
	if err != nil {
		return TaskEvent{}, err
	}
	return event, nil
}

func (s *Store) ListTaskActivity(ctx context.Context, projectID, taskID uuid.UUID, before int64, limit int) (TaskActivityPage, error) {
	if _, err := s.loadTask(s.db.WithContext(ctx), projectID, taskID, false); err != nil {
		return TaskActivityPage{}, err
	}
	pageLimit, err := normalizePageLimit(limit)
	if err != nil {
		return TaskActivityPage{}, err
	}
	events, err := s.taskActivityPage(s.db.WithContext(ctx), projectID, taskID, before, pageLimit)
	if err != nil {
		return TaskActivityPage{}, err
	}
	return events, nil
}

func (s *Store) taskActivity(tx *gorm.DB, projectID, taskID uuid.UUID, before int64, limit int) ([]TaskEvent, error) {
	page, err := s.taskActivityPage(tx, projectID, taskID, before, limit)
	if err != nil {
		return nil, err
	}
	return page.Events, nil
}

func (s *Store) taskActivityPage(tx *gorm.DB, projectID, taskID uuid.UUID, before int64, limit int) (TaskActivityPage, error) {
	query := tx.Table("work_task_events").
		Select("work_task_events.*, users.email AS actor_email").
		Joins("LEFT JOIN users ON users.id = work_task_events.actor_id").
		Where("work_task_events.project_id = ? AND work_task_events.task_id = ?", projectID, taskID)
	if before > 0 {
		query = query.Where("work_task_events.id < ?", before)
	}
	var events []TaskEvent
	if err := query.Order("work_task_events.id DESC").Limit(limit + 1).Scan(&events).Error; err != nil {
		return TaskActivityPage{}, fmt.Errorf("读取任务 %s 的活动: %w", taskID, err)
	}
	var next *int64
	if len(events) > limit {
		events = events[:limit]
		value := events[len(events)-1].ID
		next = &value
	}
	if events == nil {
		events = []TaskEvent{}
	}
	return TaskActivityPage{Events: events, NextBefore: next}, nil
}

func (s *Store) AddChecklistItem(ctx context.Context, projectID, taskID, actorID uuid.UUID, title string) (ChecklistItem, error) {
	title, err := normalizeText(title, "检查项", 1, 240)
	if err != nil {
		return ChecklistItem{}, err
	}
	now := time.Now().UTC()
	item := ChecklistItem{ID: uuid.New(), ProjectID: projectID, TaskID: taskID, Title: title, CreatedBy: actorID, CreatedAt: now, UpdatedAt: now}
	err = s.writeTransaction(ctx, func(tx *gorm.DB) error {
		task, err := s.loadEditableTask(tx, projectID, taskID)
		if err != nil {
			return err
		}
		if task.Status == TaskStatusDone || task.Status == TaskStatusClosed {
			return transitionError("已完成或关闭的任务不能添加检查项")
		}
		if err := ensureRunInputsEditable(tx, task.ID); err != nil {
			return err
		}
		var maxPosition int
		if err := tx.Model(&ChecklistItem{}).Where("task_id = ?", taskID).Select("COALESCE(MAX(position), 0)").Scan(&maxPosition).Error; err != nil {
			return err
		}
		item.Position = maxPosition + 1
		if err := tx.Create(&item).Error; err != nil {
			return fmt.Errorf("添加任务 %s 的检查项: %w", taskID, err)
		}
		if err := tx.Model(&Task{}).Where("project_id = ? AND id = ?", projectID, taskID).Update("updated_at", now).Error; err != nil {
			return err
		}
		return recordTaskEvent(tx, &task, actorID, "checklist_added", "添加检查项："+title, "", nil, nil, now)
	})
	if err != nil {
		return ChecklistItem{}, err
	}
	return item, nil
}

func (s *Store) UpdateChecklistItem(ctx context.Context, projectID, taskID, itemID, actorID uuid.UUID, title *string, completed *bool) (ChecklistItem, error) {
	var normalizedTitle *string
	if title != nil {
		value, err := normalizeText(*title, "检查项", 1, 240)
		if err != nil {
			return ChecklistItem{}, err
		}
		normalizedTitle = &value
	}
	now := time.Now().UTC()
	var updated ChecklistItem
	err := s.writeTransaction(ctx, func(tx *gorm.DB) error {
		task, err := s.loadEditableTask(tx, projectID, taskID)
		if err != nil {
			return err
		}
		query := tx.Where("project_id = ? AND task_id = ? AND id = ?", projectID, taskID, itemID)
		if task.Status == TaskStatusDone || task.Status == TaskStatusClosed {
			return transitionError("已完成或关闭的任务不能修改检查项")
		}
		if err := ensureRunInputsEditable(tx, task.ID); err != nil {
			return err
		}
		if err := query.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&updated).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		updates := map[string]any{}
		summary := ""
		if normalizedTitle != nil && *normalizedTitle != updated.Title {
			updated.Title = *normalizedTitle
			updates["title"] = updated.Title
			summary = "更新检查项：" + updated.Title
		}
		if completed != nil && *completed != (updated.CompletedAt != nil) {
			if *completed {
				updated.CompletedAt = &now
				updated.CompletedBy = &actorID
				updates["completed_at"] = now
				updates["completed_by"] = actorID
				summary = "完成检查项：" + updated.Title
			} else {
				updated.CompletedAt = nil
				updated.CompletedBy = nil
				updates["completed_at"] = nil
				updates["completed_by"] = nil
				summary = "重新打开检查项：" + updated.Title
			}
		}
		if len(updates) == 0 {
			return nil
		}
		updates["updated_at"] = now
		updated.UpdatedAt = now
		if err := tx.Model(&ChecklistItem{}).Where("id = ?", itemID).Updates(updates).Error; err != nil {
			return err
		}
		if err := tx.Model(&Task{}).Where("project_id = ? AND id = ?", projectID, taskID).Update("updated_at", now).Error; err != nil {
			return err
		}
		return recordTaskEvent(tx, &task, actorID, "checklist_changed", summary, "", nil, nil, now)
	})
	if err != nil {
		return ChecklistItem{}, err
	}
	return updated, nil
}

func (s *Store) DeleteChecklistItem(ctx context.Context, projectID, taskID, itemID, actorID uuid.UUID) error {
	now := time.Now().UTC()
	return s.writeTransaction(ctx, func(tx *gorm.DB) error {
		task, err := s.loadEditableTask(tx, projectID, taskID)
		if err != nil {
			return err
		}
		if task.Status == TaskStatusDone || task.Status == TaskStatusClosed {
			return transitionError("已完成或关闭的任务不能删除检查项")
		}
		if err := ensureRunInputsEditable(tx, task.ID); err != nil {
			return err
		}
		var item ChecklistItem
		if err := tx.Where("project_id = ? AND task_id = ? AND id = ?", projectID, taskID, itemID).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&item).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if err := tx.Delete(&ChecklistItem{}, "id = ?", itemID).Error; err != nil {
			return err
		}
		if err := tx.Model(&Task{}).Where("project_id = ? AND id = ?", projectID, taskID).Update("updated_at", now).Error; err != nil {
			return err
		}
		return recordTaskEvent(tx, &task, actorID, "checklist_removed", "删除检查项："+item.Title, "", nil, nil, now)
	})
}

func lockDependencies(tx *gorm.DB, projectID uuid.UUID) error {
	if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", projectID.String()).Error; err != nil {
		return fmt.Errorf("锁定项目 %s 的依赖图: %w", projectID, err)
	}
	return nil
}

func waitForDependency(tx *gorm.DB, task Task, actorID uuid.UUID, now time.Time) error {
	if task.Status != TaskStatusReady && task.Status != TaskStatusInProgress {
		return nil
	}
	if err := tx.Model(&Task{}).Where("project_id = ? AND id = ?", task.ProjectID, task.ID).Updates(map[string]any{
		"status": TaskStatusWaiting, "version": task.Version + 1, "updated_at": now,
	}).Error; err != nil {
		return fmt.Errorf("设置任务 %s 等待前置任务: %w", task.ID, err)
	}
	return recordTaskEvent(tx, &task, actorID, "blocked", "等待前置任务完成", "", &task.Status, statusPointer(TaskStatusWaiting), now)
}

func (s *Store) AddTaskDependency(ctx context.Context, projectID, taskID, blockerID, actorID uuid.UUID) (Dependency, error) {
	if taskID == blockerID {
		return Dependency{}, invalid("任务不能依赖自身")
	}
	now := time.Now().UTC()
	var dependency Dependency
	err := s.writeTransaction(ctx, func(tx *gorm.DB) error {
		if err := lockDependencies(tx, projectID); err != nil {
			return err
		}
		task, err := s.loadEditableTask(tx, projectID, taskID)
		if err != nil {
			return err
		}
		if task.Status == TaskStatusDone || task.Status == TaskStatusClosed {
			return transitionError("任务结束后不能新增依赖")
		}
		blocker, err := s.loadTask(tx, projectID, blockerID, true)
		if err != nil {
			return err
		}
		dependency = Dependency{
			TaskID: taskID, BlockerID: blockerID, BlockerNumber: blocker.Number, BlockerTitle: blocker.Title,
			BlockerStatus: blocker.Status, BlockerOwner: blocker.OwnerID, BlockerOutcome: blocker.Outcome, BlockerCommit: blocker.GitCommit,
		}
		var createsCycle bool
		if err := tx.Raw(`
			WITH RECURSIVE chain(id) AS (
				SELECT blocker_task_id FROM work_task_dependencies WHERE project_id = ? AND task_id = ?
				UNION
				SELECT dependency.blocker_task_id FROM work_task_dependencies AS dependency
				JOIN chain ON dependency.task_id = chain.id
				WHERE dependency.project_id = ?
			)
			SELECT EXISTS (SELECT 1 FROM chain WHERE id = ?)`, projectID, blockerID, projectID, taskID).Scan(&createsCycle).Error; err != nil {
			return fmt.Errorf("检查任务依赖循环: %w", err)
		}
		if createsCycle {
			return ErrDependencyCycle
		}
		var existing int64
		if err := tx.Table("work_task_dependencies").Where("project_id = ? AND task_id = ? AND blocker_task_id = ?", projectID, taskID, blockerID).Count(&existing).Error; err != nil {
			return err
		}
		if existing == 0 {
			if err := ensureRunInputsEditable(tx, taskID); err != nil {
				return err
			}
			if err := invalidatePlanReview(tx, task, now); err != nil {
				return err
			}
			if err := tx.Exec("INSERT INTO work_task_dependencies (project_id, task_id, blocker_task_id, created_by, created_at) VALUES (?, ?, ?, ?, ?)", projectID, taskID, blockerID, actorID, now).Error; err != nil {
				return fmt.Errorf("添加任务依赖: %w", err)
			}
			summary := fmt.Sprintf("添加前置任务 #%d %s", blocker.Number, blocker.Title)
			if err := recordTaskEvent(tx, &task, actorID, "dependency_added", summary, "", nil, nil, now); err != nil {
				return err
			}
			if blocker.Status != TaskStatusDone {
				return waitForDependency(tx, task, actorID, now)
			}
		}
		return nil
	})
	if err != nil {
		return Dependency{}, err
	}
	return dependency, nil
}

func (s *Store) RemoveTaskDependency(ctx context.Context, projectID, taskID, blockerID, actorID uuid.UUID) error {
	now := time.Now().UTC()
	return s.writeTransaction(ctx, func(tx *gorm.DB) error {
		if err := lockDependencies(tx, projectID); err != nil {
			return err
		}
		task, err := s.loadEditableTask(tx, projectID, taskID)
		if err != nil {
			return err
		}
		if err := ensureRunInputsEditable(tx, taskID); err != nil {
			return err
		}
		result := tx.Exec("DELETE FROM work_task_dependencies WHERE project_id = ? AND task_id = ? AND blocker_task_id = ?", projectID, taskID, blockerID)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return nil
		}
		if err := invalidatePlanReview(tx, task, now); err != nil {
			return err
		}
		var blocker Task
		if err := tx.Where("project_id = ? AND id = ?", projectID, blockerID).Take(&blocker).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		summary := "移除前置任务"
		if blocker.ID != uuid.Nil {
			summary = fmt.Sprintf("移除前置任务 #%d %s", blocker.Number, blocker.Title)
		}
		if err := recordTaskEvent(tx, &task, actorID, "dependency_removed", summary, "", nil, nil, now); err != nil {
			return err
		}
		_, err = resolveWaitingTask(tx, task, actorID, "前置任务已移除，任务返回待处理", now)
		return err
	})
}

func (s *Store) CreateTaskRequest(ctx context.Context, projectID, taskID, actorID uuid.UUID, input CreateRequestInput) (TaskRequest, error) {
	switch input.Kind {
	case RequestKindDecision, RequestKindQuestion, RequestKindReview, RequestKindFYI:
	default:
		return TaskRequest{}, invalid("请求类型必须是 decision、question、review 或 fyi")
	}
	title, err := normalizeText(input.Title, "请求标题", 1, 200)
	if err != nil {
		return TaskRequest{}, err
	}
	body, err := normalizeText(input.Body, "请求内容", 1, 4000)
	if err != nil {
		return TaskRequest{}, err
	}
	if input.Kind == RequestKindFYI && input.Blocking {
		return TaskRequest{}, invalid("通知请求不能阻塞任务")
	}
	if len(input.Options) > 10 {
		return TaskRequest{}, invalid("选项最多 10 个")
	}
	options := make([]string, 0, len(input.Options))
	seen := make(map[string]bool, len(input.Options))
	for _, option := range input.Options {
		option = strings.TrimSpace(option)
		if option == "" || len([]rune(option)) > 200 {
			return TaskRequest{}, invalid("每个选项需要 1 到 200 个字符")
		}
		if seen[option] {
			return TaskRequest{}, invalid("请求选项不能重复")
		}
		seen[option] = true
		options = append(options, option)
	}
	if len(options) > 0 && input.Kind != RequestKindDecision && input.Kind != RequestKindQuestion {
		return TaskRequest{}, invalid("只有决策和问题可以设置选项")
	}
	now := time.Now().UTC()
	request := TaskRequest{
		ID: uuid.New(), ProjectID: projectID, TaskID: taskID, Kind: input.Kind, Title: title, Body: body,
		Options: options, RequesterID: actorID, RecipientID: input.RecipientID, Blocking: input.Blocking,
		Status: RequestStatusOpen, CreatedAt: now, UpdatedAt: now,
	}
	err = s.writeTransaction(ctx, func(tx *gorm.DB) error {
		task, err := s.loadEditableTask(tx, projectID, taskID)
		if err != nil {
			return err
		}
		if task.Status == TaskStatusDone || task.Status == TaskStatusClosed {
			return transitionError("已完成或关闭的任务不能创建请求")
		}
		if input.Blocking && task.Status == TaskStatusParked {
			return transitionError("请先恢复暂缓的任务")
		}
		if input.Blocking && task.Status == TaskStatusInProgress {
			if err := ensureManual(tx, task); err != nil {
				return err
			}
		}
		if err := ensureProjectMember(tx, projectID, input.RecipientID); err != nil {
			return err
		}
		if input.reviewRunID != nil {
			request.ReviewRunID = input.reviewRunID
			request.ReviewVersion = new(task.Version + 1)
		}
		if err := tx.Create(&request).Error; err != nil {
			return fmt.Errorf("创建任务请求: %w", err)
		}
		kindLabel := map[string]string{
			RequestKindDecision: "请求决策", RequestKindQuestion: "提出问题",
			RequestKindReview: "请求评审", RequestKindFYI: "发送通知",
		}[input.Kind]
		if input.Blocking && task.Status != TaskStatusHumanReview {
			from := task.Status
			task.Status = TaskStatusHumanReview
			task.Version++
			task.UpdatedAt = now
			if err := tx.Model(&Task{}).Where("project_id = ? AND id = ?", projectID, taskID).Updates(map[string]any{
				"status": task.Status, "version": task.Version, "updated_at": now,
			}).Error; err != nil {
				return fmt.Errorf("将任务 %s 转为等待评审: %w", taskID, err)
			}
			if err := recordTaskEvent(tx, &task, actorID, "status_changed", kindLabel+"："+title, body, &from, &task.Status, now); err != nil {
				return err
			}
			return nil
		}
		return recordTaskEvent(tx, &task, actorID, "requested", kindLabel+"："+title, body, nil, nil, now)
	})
	if err != nil {
		return TaskRequest{}, err
	}
	return request, nil
}

func (s *Store) AnswerRequest(ctx context.Context, projectID, requestID, actorID uuid.UUID, answer, verdict string) (TaskRequest, error) {
	answer, err := normalizeText(answer, "回答内容", 1, 4000)
	if err != nil {
		return TaskRequest{}, err
	}
	now := time.Now().UTC()
	var updated TaskRequest
	err = s.writeTransaction(ctx, func(tx *gorm.DB) error {
		if verdict != "" {
			if verdict != "approve" && verdict != "revise" {
				return invalid("验收决定无效")
			}
			if err := lockExecutorMember(tx, projectID, actorID); err != nil {
				return err
			}
			if err := lockDependencies(tx, projectID); err != nil {
				return err
			}
		}
		if err := tx.Where("project_id = ? AND id = ?", projectID, requestID).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&updated).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if updated.Status == RequestStatusAnswered && updated.ResolvedBy != nil && *updated.ResolvedBy == actorID && updated.Answer == answer && updated.Verdict == verdict {
			return nil
		}
		if updated.Status != RequestStatusOpen {
			return conflict("请求已经处理")
		}
		if updated.RecipientID != actorID {
			return forbidden("只有指定接收人可以回答请求")
		}
		if (updated.ReviewRunID != nil) != (verdict != "") {
			return invalid("任务组验收请求需要指定通过或退回，其他请求只需答复")
		}
		updated.Verdict = verdict
		updated.Status = RequestStatusAnswered
		updated.Answer = answer
		updated.ResolvedBy = &actorID
		updated.ResolvedAt = &now
		updated.UpdatedAt = now
		if err := tx.Model(&TaskRequest{}).Where("project_id = ? AND id = ?", projectID, requestID).Updates(map[string]any{
			"status": updated.Status, "answer": answer, "verdict": verdict, "resolved_by": actorID, "resolved_at": now, "updated_at": now,
		}).Error; err != nil {
			return fmt.Errorf("回答请求 %s: %w", requestID, err)
		}
		task, err := s.loadTask(tx, projectID, updated.TaskID, true)
		if err != nil {
			return err
		}
		if err := recordTaskEvent(tx, &task, actorID, "request_answered", "已回答请求："+updated.Title, answer, nil, nil, now); err != nil {
			return err
		}
		if updated.ReviewRunID != nil {
			return s.withDB(tx).resolvePlanReview(ctx, task, updated, now)
		}
		return s.releaseTaskAfterRequest(tx, task, actorID, now)
	})
	if err != nil {
		return TaskRequest{}, err
	}
	return updated, nil
}

func (s *Store) WithdrawRequest(ctx context.Context, projectID, requestID, actorID uuid.UUID, resultRole, reason string) (TaskRequest, error) {
	reason, err := normalizeText(reason, "撤回原因", 1, 4000)
	if err != nil {
		return TaskRequest{}, err
	}
	now := time.Now().UTC()
	var updated TaskRequest
	err = s.writeTransaction(ctx, func(tx *gorm.DB) error {
		if err := tx.Where("project_id = ? AND id = ?", projectID, requestID).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&updated).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if updated.Status == RequestStatusWithdrawn && updated.ResolvedBy != nil && *updated.ResolvedBy == actorID && updated.Answer == reason {
			return nil
		}
		if updated.Status != RequestStatusOpen {
			return conflict("请求已经处理")
		}
		if updated.RequesterID != actorID && resultRole != "owner" {
			return forbidden("只有请求发起人或项目所有者可以撤回请求")
		}
		updated.Status = RequestStatusWithdrawn
		updated.Answer = reason
		updated.ResolvedBy = &actorID
		updated.ResolvedAt = &now
		updated.UpdatedAt = now
		if err := tx.Model(&TaskRequest{}).Where("project_id = ? AND id = ?", projectID, requestID).Updates(map[string]any{
			"status": updated.Status, "answer": reason, "resolved_by": actorID, "resolved_at": now, "updated_at": now,
		}).Error; err != nil {
			return fmt.Errorf("撤回请求 %s: %w", requestID, err)
		}
		task, err := s.loadTask(tx, projectID, updated.TaskID, true)
		if err != nil {
			return err
		}
		if err := recordTaskEvent(tx, &task, actorID, "request_withdrawn", "已撤回请求："+updated.Title, reason, nil, nil, now); err != nil {
			return err
		}
		return s.releaseTaskAfterRequest(tx, task, actorID, now)
	})
	if err != nil {
		return TaskRequest{}, err
	}
	return updated, nil
}

func (s *Store) releaseTaskAfterRequest(tx *gorm.DB, task Task, actorID uuid.UUID, now time.Time) error {
	if task.Status != TaskStatusHumanReview {
		return nil
	}
	var remaining int64
	if err := tx.Model(&TaskRequest{}).Where("project_id = ? AND task_id = ? AND status = ? AND blocking = TRUE", task.ProjectID, task.ID, RequestStatusOpen).Count(&remaining).Error; err != nil {
		return err
	}
	if remaining > 0 {
		return nil
	}
	from := task.Status
	task.Status = TaskStatusReady
	blocked, err := hasIncompleteBlockers(tx, task)
	if err != nil {
		return err
	}
	if blocked || task.WaitingReason != "" {
		task.Status = TaskStatusWaiting
	}
	task.Version++
	task.UpdatedAt = now
	if err := tx.Model(&Task{}).Where("project_id = ? AND id = ?", task.ProjectID, task.ID).Updates(map[string]any{
		"status": task.Status, "version": task.Version, "updated_at": now,
	}).Error; err != nil {
		return fmt.Errorf("恢复等待决策的任务 %s: %w", task.ID, err)
	}
	return recordTaskEvent(tx, &task, actorID, "decision_resolved", "阻塞请求已处理", "", &from, &task.Status, now)
}

func AvailableActions(detail TaskDetail, role string) []string {
	if role != "owner" && role != "developer" || slices.ContainsFunc(detail.Runs, func(r Run) bool { return r.State == RunQueued || r.State == RunRunning }) {
		return []string{}
	}
	if detail.EvaluationSourceID != nil {
		return []string{}
	}
	if detail.Plan != nil && detail.Plan.AssigneeID != nil && detail.Plan.AcceptedAt == nil {
		return []string{"accept_card"}
	}
	var actions []string
	switch detail.Task.Status {
	case TaskStatusReady:
		actions = []string{"start", "wait", "park", "close"}
	case TaskStatusInProgress:
		actions = []string{"progress", "wait", "submit_review", "park", "close"}
		if (detail.Check == nil || detail.Check.Passed && len(detail.Check.Changes) == 0) && !slices.ContainsFunc(detail.Checklist, func(item ChecklistItem) bool { return item.CompletedAt == nil }) {
			actions = append(actions, "complete")
		}
	case TaskStatusWaiting:
		actions = []string{"close", "park"}
		for _, dep := range detail.Dependencies {
			if dep.BlockerStatus != TaskStatusDone {
				return actions
			}
		}
		actions = append(actions, "resume")
	case TaskStatusParked:
		actions = []string{"unpark", "close"}
	case TaskStatusDone, TaskStatusClosed:
		actions = []string{"reopen"}
	}
	slices.Sort(actions)
	return actions
}

func joinDetail(note string, parts ...string) string {
	values := make([]string, 0, len(parts)+1)
	if value := strings.TrimSpace(note); value != "" {
		values = append(values, value)
	}
	for _, part := range parts {
		if value := strings.TrimSpace(part); value != "" {
			values = append(values, value)
		}
	}
	return strings.Join(values, "\n\n")
}

func escapeLike(value string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return replacer.Replace(value)
}
