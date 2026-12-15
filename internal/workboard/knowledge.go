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

type ListKnowledgeFilter struct {
	Query           string
	Tag             string
	IncludeArchived bool
	Limit           int
	Cursor          *uuid.UUID
}

type CreateKnowledgeInput struct {
	Title        string
	Body         string
	Tags         []string
	OwnerID      *uuid.UUID
	SourceTaskID *uuid.UUID
}

type UpdateKnowledgeInput struct {
	ExpectedVersion int
	Title           *string
	Body            *string
	Tags            *[]string
	OwnerID         *uuid.UUID
	Archived        *bool
}

func (s *Store) ListKnowledge(ctx context.Context, projectID uuid.UUID, filter ListKnowledgeFilter) (KnowledgePage, error) {
	limit, err := normalizePageLimit(filter.Limit)
	if err != nil {
		return KnowledgePage{}, err
	}
	query := s.db.WithContext(ctx).Model(&KnowledgeEntry{}).Where("project_id = ?", projectID)
	if !filter.IncludeArchived {
		query = query.Where("archived_at IS NULL")
	}
	if tag := strings.TrimSpace(filter.Tag); tag != "" {
		query = query.Where("jsonb_exists(tags, ?)", tag)
	}
	if text := strings.TrimSpace(filter.Query); text != "" {
		pattern := "%" + escapeLike(text) + "%"
		query = query.Where("(title ILIKE ? ESCAPE '\\' OR body ILIKE ? ESCAPE '\\')", pattern, pattern)
	}
	if filter.Cursor != nil {
		var cursor KnowledgeEntry
		if err := s.db.WithContext(ctx).Where("project_id = ? AND id = ?", projectID, *filter.Cursor).Take(&cursor).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return KnowledgePage{}, invalid("知识库分页游标无效")
			}
			return KnowledgePage{}, err
		}
		query = query.Where("(updated_at, id) < (?, ?)", cursor.UpdatedAt, cursor.ID)
	}
	var entries []KnowledgeEntry
	if err := query.Order("updated_at DESC, id DESC").Limit(limit + 1).Find(&entries).Error; err != nil {
		return KnowledgePage{}, fmt.Errorf("查询项目 %s 的知识库: %w", projectID, err)
	}
	var next *uuid.UUID
	if len(entries) > limit {
		entries = entries[:limit]
		value := entries[len(entries)-1].ID
		next = &value
	}
	if entries == nil {
		entries = []KnowledgeEntry{}
	}
	return KnowledgePage{Entries: entries, NextCursor: next}, nil
}

func (s *Store) CreateKnowledge(ctx context.Context, projectID, actorID uuid.UUID, input CreateKnowledgeInput) (KnowledgeEntry, error) {
	title, err := normalizeText(input.Title, "知识标题", 1, 200)
	if err != nil {
		return KnowledgeEntry{}, err
	}
	body, err := normalizeText(input.Body, "知识正文", 1, maxKnowledgeBody)
	if err != nil {
		return KnowledgeEntry{}, err
	}
	tags, err := normalizeTags(input.Tags)
	if err != nil {
		return KnowledgeEntry{}, err
	}
	ownerID := actorID
	if input.OwnerID != nil {
		ownerID = *input.OwnerID
	}
	now := time.Now().UTC()
	entry := KnowledgeEntry{
		ID: uuid.New(), ProjectID: projectID, Title: title, Body: body, Tags: tags, OwnerID: &ownerID,
		SourceTaskID: input.SourceTaskID, Version: 1, CreatedBy: actorID, UpdatedBy: actorID,
		CreatedAt: now, UpdatedAt: now,
	}
	err = s.writeTransaction(ctx, func(tx *gorm.DB) error {
		if err := ensureProjectMember(tx, projectID, ownerID); err != nil {
			return err
		}
		if input.SourceTaskID != nil {
			if _, err := s.loadTask(tx, projectID, *input.SourceTaskID, false); err != nil {
				return err
			}
		}
		if err := tx.Create(&entry).Error; err != nil {
			return fmt.Errorf("创建知识条目: %w", err)
		}
		return nil
	})
	if err != nil {
		return KnowledgeEntry{}, err
	}
	return entry, nil
}

func (s *Store) GetKnowledge(ctx context.Context, projectID, entryID uuid.UUID) (KnowledgeEntry, error) {
	var entry KnowledgeEntry
	if err := s.db.WithContext(ctx).Where("project_id = ? AND id = ?", projectID, entryID).Take(&entry).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return KnowledgeEntry{}, ErrNotFound
		}
		return KnowledgeEntry{}, err
	}
	return entry, nil
}

func (s *Store) UpdateKnowledge(ctx context.Context, projectID, entryID, actorID uuid.UUID, input UpdateKnowledgeInput) (KnowledgeEntry, error) {
	if input.ExpectedVersion <= 0 {
		return KnowledgeEntry{}, invalid("更新知识需要当前版本号")
	}
	updates := make(map[string]any)
	if input.Title != nil {
		value, err := normalizeText(*input.Title, "知识标题", 1, 200)
		if err != nil {
			return KnowledgeEntry{}, err
		}
		updates["title"] = value
	}
	if input.Body != nil {
		value, err := normalizeText(*input.Body, "知识正文", 1, maxKnowledgeBody)
		if err != nil {
			return KnowledgeEntry{}, err
		}
		updates["body"] = value
	}
	if input.Tags != nil {
		tags, err := normalizeTags(*input.Tags)
		if err != nil {
			return KnowledgeEntry{}, err
		}
		updates["tags"] = jsonArrayExpression(tags)
	}
	if input.OwnerID != nil {
		updates["owner_id"] = *input.OwnerID
	}
	now := time.Now().UTC()
	var updated KnowledgeEntry
	err := s.writeTransaction(ctx, func(tx *gorm.DB) error {
		var current KnowledgeEntry
		if err := tx.Where("project_id = ? AND id = ?", projectID, entryID).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&current).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if current.Version != input.ExpectedVersion {
			return conflict("知识条目已更新到版本 %d", current.Version)
		}
		if input.OwnerID != nil {
			if err := ensureProjectMember(tx, projectID, *input.OwnerID); err != nil {
				return err
			}
		}
		if input.Archived != nil && *input.Archived != (current.ArchivedAt != nil) {
			if *input.Archived {
				updates["archived_at"] = now
			} else {
				updates["archived_at"] = nil
			}
		}
		if len(updates) == 0 {
			updated = current
			return nil
		}
		updates["version"] = current.Version + 1
		updates["updated_by"] = actorID
		updates["updated_at"] = now
		if err := tx.Model(&KnowledgeEntry{}).Where("project_id = ? AND id = ?", projectID, entryID).Updates(updates).Error; err != nil {
			return fmt.Errorf("更新知识条目 %s: %w", entryID, err)
		}
		if err := tx.Where("project_id = ? AND id = ?", projectID, entryID).Take(&updated).Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return KnowledgeEntry{}, err
	}
	return updated, nil
}
