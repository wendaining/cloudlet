package workboard

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type FeedItem struct {
	TaskEvent
	ProjectName string
	TaskNumber  int64
	TaskTitle   string
	Unread      bool
}

type FeedOptions struct {
	Before        int64
	Limit         int
	DecisionsOnly bool
	UnreadOnly    bool
}

// A member's own answer or withdrawal and its automatic task release
// remain in the history without generating additional unread notifications.
const unreadEvent = `e.id>w.read_through AND (e.actor_id IS DISTINCT FROM w.user_id
    OR e.kind NOT IN ('request_answered','request_withdrawn','decision_resolved'))`

func watchedEvents(db *gorm.DB, userID uuid.UUID) *gorm.DB {
	return db.Table("work_task_events AS e").
		Joins("JOIN work_task_watches w ON w.project_id=e.project_id AND w.task_id=e.task_id AND w.user_id=?", userID).
		Joins("JOIN project_members m ON m.project_id=e.project_id AND m.user_id=w.user_id").
		Where("e.id>w.after_event_id AND e.kind<>'tool'")
}

// A project feed shows the shared timeline. An inbox feed spans the caller's
// watches in current projects, using the original event ID as both link and cursor.
func (s *Store) ActivityFeed(ctx context.Context, userID uuid.UUID, projectID *uuid.UUID, in FeedOptions) ([]FeedItem, *int64, error) {
	size, err := normalizePageLimit(in.Limit)
	if err != nil {
		return nil, nil, err
	}
	if in.Before < 0 {
		return nil, nil, invalid("活动分页编号必须为正数")
	}
	db := s.db.WithContext(ctx)
	const fields = `e.id,e.project_id,e.task_id,e.actor_id,e.run_id,e.kind,e.summary,e.detail,e.from_status,e.to_status,e.created_at,
		a.email AS actor_email,t.number AS task_number,t.title AS task_title,p.name AS project_name`
	var q *gorm.DB
	if projectID != nil {
		q = db.Table("work_task_events AS e").
			Joins("JOIN project_members m ON m.project_id=e.project_id AND m.user_id=?", userID).
			Where("e.project_id=?", *projectID).Select(fields + ", false AS unread")
		if in.DecisionsOnly {
			q = q.Where("e.kind IN ?", []string{"decision", "requested", "request_answered", "request_withdrawn", "submit_review", "status_changed", "decision_resolved"})
		}
	} else {
		q = watchedEvents(db, userID).Select(fields + ", (" + unreadEvent + ") AS unread")
		if in.UnreadOnly {
			q = q.Where(unreadEvent)
		}
	}
	q = q.Joins("JOIN work_tasks t ON t.project_id=e.project_id AND t.id=e.task_id").
		Joins("JOIN projects p ON p.id=e.project_id").
		Joins("LEFT JOIN users a ON a.id=e.actor_id")
	if in.Before > 0 {
		q = q.Where("e.id<?", in.Before)
	}
	var items []FeedItem
	if err := q.Order("e.id DESC").Limit(size + 1).Scan(&items).Error; err != nil {
		return nil, nil, fmt.Errorf("读取任务活动流: %w", err)
	}
	if len(items) > size {
		return items[:size], &items[size-1].ID, nil
	}
	return items, nil, nil
}

func personalHistory(db *gorm.DB, userID uuid.UUID) *gorm.DB {
	return inboxRequests(db, userID).
		Where("request.resolved_at IS NOT NULL AND request.status IN ('answered','withdrawn')").
		Where("(request.recipient_id=? OR request.resolved_by=?)", userID, userID)
}

func (s *Store) InboxHistory(ctx context.Context, userID uuid.UUID, before *uuid.UUID, limit int) ([]InboxRequest, *uuid.UUID, error) {
	size, err := normalizePageLimit(limit)
	if err != nil {
		return nil, nil, err
	}
	db := s.db.WithContext(ctx)
	q := personalHistory(db, userID)
	if before != nil {
		var cursor struct{ ResolvedAt time.Time }
		err := personalHistory(db, userID).Select("request.resolved_at").Where("request.id=?", *before).Take(&cursor).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, invalid("请求历史的分页编号无效")
		}
		if err != nil {
			return nil, nil, fmt.Errorf("读取请求历史的分页时间: %w", err)
		}
		q = q.Where("(request.resolved_at,request.id)<(?,?)", cursor.ResolvedAt, *before)
	}
	var items []InboxRequest
	if err := q.Order("request.resolved_at DESC,request.id DESC").Limit(size + 1).Scan(&items).Error; err != nil {
		return nil, nil, fmt.Errorf("读取已处理请求: %w", err)
	}
	if len(items) > size {
		return items[:size], &items[size-1].ID, nil
	}
	return items, nil, nil
}
