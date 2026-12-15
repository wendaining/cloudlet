package workboard

import (
	"context"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	maxTaskReferences = 5
	maxReferenceChars = 16000
)

// KnowledgeReference copies the selected version. Looking up the latest entry
// at claim time would change the input after an edit or archive.
type KnowledgeReference struct {
	ID           uuid.UUID
	ProjectID    uuid.UUID
	TaskID       uuid.UUID
	EntryID      uuid.UUID
	EntryVersion int
	Title        string
	Body         string
	SourceTaskID *uuid.UUID
	CreatedBy    uuid.UUID
	CreatedAt    time.Time
}

func (KnowledgeReference) TableName() string { return "work_task_knowledge" }

type PinKnowledgeInput struct {
	EntryID         uuid.UUID
	EntryVersion    int
	ExpectedVersion int
}

func taskKnowledge(tx *gorm.DB, projectID, taskID uuid.UUID) ([]KnowledgeReference, error) {
	var refs []KnowledgeReference
	if err := tx.Where("project_id=? AND task_id=?", projectID, taskID).Order("created_at,id").Find(&refs).Error; err != nil {
		return nil, fmt.Errorf("读取任务 %s 引用的知识: %w", taskID, err)
	}
	return refs, nil
}

func (s *Store) lockKnowledgeTask(tx *gorm.DB, projectID, taskID uuid.UUID, version int) (Task, error) {
	if version <= 0 {
		return Task{}, invalid("需要当前任务版本")
	}
	task, err := s.loadEditableTask(tx, projectID, taskID)
	if err != nil {
		return Task{}, err
	}
	if task.Version != version {
		return Task{}, conflict("任务已更新到版本 %d", task.Version)
	}
	if task.Status == TaskStatusDone || task.Status == TaskStatusClosed {
		return Task{}, transitionError("已结束的任务不能变更知识引用")
	}
	if err := ensureManual(tx, task); err != nil {
		return Task{}, err
	}
	return task, nil
}

func validateReference(refs []KnowledgeReference, entry KnowledgeEntry) error {
	if entry.ArchivedAt != nil {
		return conflict("已归档的知识不能新增引用")
	}
	if len(refs) >= maxTaskReferences {
		return invalid("每项任务最多引用 %d 条知识", maxTaskReferences)
	}
	total := utf8.RuneCountInString(entry.Title) + utf8.RuneCountInString(entry.Body)
	for _, ref := range refs {
		if ref.EntryID == entry.ID {
			return conflict("任务已引用该知识的第 %d 版，请先移除原引用", ref.EntryVersion)
		}
		total += utf8.RuneCountInString(ref.Title) + utf8.RuneCountInString(ref.Body)
	}
	if total > maxReferenceChars {
		return invalid("引用的标题与正文合计最多 %d 个字符，当前共 %d 个字符", maxReferenceChars, total)
	}
	return nil
}

func recordKnowledgeChange(tx *gorm.DB, task Task, actor uuid.UUID, ref KnowledgeReference, kind, action string, at time.Time) error {
	if err := tx.Model(&task).Updates(map[string]any{"version": task.Version + 1, "updated_at": at}).Error; err != nil {
		return fmt.Errorf("更新任务 %s 的知识引用: %w", task.ID, err)
	}
	summary := fmt.Sprintf("%s：%s（第 %d 版）", action, firstLine(ref.Title), ref.EntryVersion)
	return recordTaskEvent(tx, &task, actor, kind, summary, "知识编号 "+ref.EntryID.String(), nil, nil, at)
}

func (s *Store) PinKnowledge(ctx context.Context, projectID, taskID, actor uuid.UUID, in PinKnowledgeInput) (KnowledgeReference, error) {
	if in.EntryID == uuid.Nil || in.EntryVersion <= 0 {
		return KnowledgeReference{}, invalid("需要知识编号和已确认的版本")
	}
	var ref KnowledgeReference
	err := s.writeTransaction(ctx, func(tx *gorm.DB) error {
		task, err := s.lockKnowledgeTask(tx, projectID, taskID, in.ExpectedVersion)
		if err != nil {
			return err
		}
		var entry KnowledgeEntry
		err = tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("project_id=? AND id=?", projectID, in.EntryID).Take(&entry).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("读取待引用知识 %s: %w", in.EntryID, err)
		}
		if entry.Version != in.EntryVersion {
			return conflict("知识已更新到第 %d 版，请重新核对正文", entry.Version)
		}
		refs, err := taskKnowledge(tx, projectID, taskID)
		if err != nil {
			return err
		}
		if err := validateReference(refs, entry); err != nil {
			return err
		}
		now, err := databaseTime(tx)
		if err != nil {
			return err
		}
		ref = KnowledgeReference{
			ID: uuid.New(), ProjectID: projectID, TaskID: taskID,
			EntryID: entry.ID, EntryVersion: entry.Version, Title: entry.Title, Body: entry.Body,
			SourceTaskID: entry.SourceTaskID, CreatedBy: actor, CreatedAt: now,
		}
		if err := tx.Create(&ref).Error; err != nil {
			return fmt.Errorf("为任务 %s 保存知识 %s: %w", taskID, entry.ID, err)
		}
		return recordKnowledgeChange(tx, task, actor, ref, "knowledge_pinned", "引用知识", now)
	})
	if err != nil {
		return KnowledgeReference{}, err
	}
	return ref, nil
}

func (s *Store) UnpinKnowledge(ctx context.Context, projectID, taskID, actor, referenceID uuid.UUID, expectedVersion int) error {
	return s.writeTransaction(ctx, func(tx *gorm.DB) error {
		task, err := s.lockKnowledgeTask(tx, projectID, taskID, expectedVersion)
		if err != nil {
			return err
		}
		var ref KnowledgeReference
		err = tx.Where("project_id=? AND task_id=? AND id=?", projectID, taskID, referenceID).Take(&ref).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("读取知识引用 %s: %w", referenceID, err)
		}
		now, err := databaseTime(tx)
		if err != nil {
			return err
		}
		if err := tx.Delete(&ref).Error; err != nil {
			return fmt.Errorf("移除任务 %s 的知识引用 %s: %w", taskID, referenceID, err)
		}
		return recordKnowledgeChange(tx, task, actor, ref, "knowledge_unpinned", "移除知识引用", now)
	})
}
