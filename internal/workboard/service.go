package workboard

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	defaultPageLimit = 50
	maxPageLimit     = 100
	maxKnowledgeBody = 50000
)

type Store struct {
	db *gorm.DB
}

func NewStore(db *gorm.DB) (*Store, error) {
	if db == nil {
		return nil, errors.New("任务板存储需要 PostgreSQL 连接")
	}
	return &Store{db: db}, nil
}

func (s *Store) writeTransaction(ctx context.Context, fn func(*gorm.DB) error) error {
	return s.db.WithContext(ctx).Transaction(fn, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}

func normalizePageLimit(limit int) (int, error) {
	if limit == 0 {
		return defaultPageLimit, nil
	}
	if limit < 1 || limit > maxPageLimit {
		return 0, invalid("每页数量需要在 1 到 %d 之间", maxPageLimit)
	}
	return limit, nil
}

func normalizeText(value, field string, minRunes, maxRunes int) (string, error) {
	value = strings.TrimSpace(value)
	length := utf8.RuneCountInString(value)
	if length < minRunes || length > maxRunes {
		return "", invalid("%s需要 %d 到 %d 个字符", field, minRunes, maxRunes)
	}
	if strings.ContainsRune(value, '\x00') {
		return "", invalid("%s包含无效字符", field)
	}
	return value, nil
}

func normalizeTags(tags []string) ([]string, error) {
	if len(tags) > 20 {
		return nil, invalid("标签最多 20 个")
	}
	normalized := make([]string, 0, len(tags))
	seen := make(map[string]bool, len(tags))
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			return nil, invalid("标签不能为空")
		}
		if utf8.RuneCountInString(tag) > 40 || strings.ContainsRune(tag, '\x00') {
			return nil, invalid("每个标签需要 1 到 40 个字符")
		}
		key := strings.ToLower(tag)
		if seen[key] {
			continue
		}
		seen[key] = true
		normalized = append(normalized, tag)
	}
	return normalized, nil
}

func validTaskStatus(status string) bool {
	switch status {
	case TaskStatusReady, TaskStatusInProgress, TaskStatusWaiting, TaskStatusHumanReview, TaskStatusParked, TaskStatusDone, TaskStatusClosed:
		return true
	}
	return false
}

func validPriority(priority string) bool {
	return priority == PriorityHigh || priority == PriorityNormal || priority == PriorityLow
}

func validGoalStatus(status string) bool {
	return status == GoalStatusActive || status == GoalStatusPaused || status == GoalStatusAchieved || status == GoalStatusClosed
}

func validAssessment(assessment string) bool {
	return assessment == AssessmentOnTrack || assessment == AssessmentAtRisk || assessment == AssessmentOffTrack
}

func ensureProjectMember(tx *gorm.DB, projectID, userID uuid.UUID) error {
	var count int64
	if err := tx.Table("project_members").Where("project_id = ? AND user_id = ?", projectID, userID).Count(&count).Error; err != nil {
		return fmt.Errorf("verify project member %s for project %s: %w", userID, projectID, err)
	}
	if count == 0 {
		return invalid("指定用户不是项目成员")
	}
	return nil
}

func nullableUUID(value *uuid.UUID) any {
	if value == nil {
		return nil
	}
	return *value
}

func jsonArrayExpression(values []string) any {
	encoded, err := json.Marshal(values)
	if err != nil {
		panic(err)
	}
	return gorm.Expr("?::jsonb", string(encoded))
}

func firstLine(value string) string {
	value = strings.TrimSpace(value)
	if index := strings.IndexByte(value, '\n'); index >= 0 {
		value = value[:index]
	}
	runes := []rune(strings.TrimSpace(value))
	if len(runes) > 160 {
		return string(runes[:160]) + "…"
	}
	return string(runes)
}

func eventSummary(note, fallback string) string {
	if summary := firstLine(note); summary != "" {
		return summary
	}
	return fallback
}

func recordTaskEvent(tx *gorm.DB, task *Task, actorID uuid.UUID, kind, summary, detail string, from, to *string, at time.Time) error {
	if summary == "" {
		return invalid("活动摘要不能为空")
	}
	event := TaskEvent{
		ProjectID:  task.ProjectID,
		TaskID:     task.ID,
		ActorID:    &actorID,
		Kind:       kind,
		Summary:    summary,
		Detail:     detail,
		FromStatus: from,
		ToStatus:   to,
		CreatedAt:  at,
	}
	if err := tx.Create(&event).Error; err != nil {
		return fmt.Errorf("记录任务 %s 的活动 %s: %w", task.ID, kind, err)
	}
	return nil
}

func (s *Store) loadTask(tx *gorm.DB, projectID, taskID uuid.UUID, lock bool) (Task, error) {
	query := tx.Where("project_id = ? AND id = ?", projectID, taskID)
	if lock {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var task Task
	if err := query.Take(&task).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return Task{}, ErrNotFound
		}
		return Task{}, fmt.Errorf("读取任务 %s: %w", taskID, err)
	}
	return task, nil
}

func (s *Store) loadTasks(tx *gorm.DB, projectID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]Task, error) {
	result := make(map[uuid.UUID]Task, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	var tasks []Task
	if err := tx.Where("project_id = ? AND id IN ?", projectID, ids).Find(&tasks).Error; err != nil {
		return nil, fmt.Errorf("批量读取项目 %s 的任务: %w", projectID, err)
	}
	for _, task := range tasks {
		result[task.ID] = task
	}
	return result, nil
}

func allowedTransitionError(status, action string) error {
	return transitionError("任务处于 %s 状态，不能执行 %s 操作", status, action)
}

func statusPointer(status string) *string {
	if status == "" {
		return nil
	}
	return &status
}

func hasIncompleteBlockers(tx *gorm.DB, task Task) (bool, error) {
	var count int64
	err := tx.Table("work_task_dependencies AS dependency").
		Joins("JOIN work_tasks AS blocker ON blocker.project_id = dependency.project_id AND blocker.id = dependency.blocker_task_id").
		Where("dependency.project_id = ? AND dependency.task_id = ? AND blocker.status <> ?", task.ProjectID, task.ID, TaskStatusDone).
		Count(&count).Error
	if err != nil {
		return false, fmt.Errorf("检查任务 %s 的依赖: %w", task.ID, err)
	}
	return count > 0, nil
}

func resolveWaitingTask(tx *gorm.DB, task Task, actorID uuid.UUID, reason string, at time.Time) (bool, error) {
	if task.Status != TaskStatusWaiting || strings.TrimSpace(task.WaitingReason) != "" {
		return false, nil
	}
	incomplete, err := hasIncompleteBlockers(tx, task)
	if err != nil {
		return false, err
	}
	if incomplete {
		return false, nil
	}
	from := task.Status
	task.Status = TaskStatusReady
	task.Version++
	task.UpdatedAt = at
	if err := tx.Model(&Task{}).Where("project_id = ? AND id = ?", task.ProjectID, task.ID).Updates(map[string]any{
		"status": task.Status, "version": task.Version, "updated_at": at,
	}).Error; err != nil {
		return false, fmt.Errorf("恢复等待任务 %s: %w", task.ID, err)
	}
	if err := recordTaskEvent(tx, &task, actorID, "unblocked", reason, "", &from, &task.Status, at); err != nil {
		return false, err
	}
	return true, nil
}
