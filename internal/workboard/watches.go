package workboard

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// TaskWatch is private to the viewing member. Its cursor never modifies
// task versions or emits a project event.
type TaskWatch struct {
	ProjectID     uuid.UUID
	ProjectName   string
	TaskID        uuid.UUID
	TaskNumber    int64
	TaskTitle     string
	Watching      bool
	SubscribedAt  *time.Time
	UnreadCount   int64
	LatestEventID *int64
}

type WatchInput struct {
	Action         string
	ThroughEventID *int64
}

func (in WatchInput) validate() error {
	switch in.Action {
	case "watch", "unwatch":
		if in.ThroughEventID != nil {
			return invalid("仅标记已读时需要活动编号")
		}
	case "read":
		if in.ThroughEventID == nil || *in.ThroughEventID < 1 {
			return invalid("请指定要读到的活动编号")
		}
	default:
		return invalid("不支持的关注操作")
	}
	return nil
}

func watchQuery(db *gorm.DB, userID uuid.UUID) *gorm.DB {
	return db.Table("work_tasks AS t").
		Select(`t.project_id, p.name AS project_name, t.id AS task_id, t.number AS task_number, t.title AS task_title,
		  w.task_id IS NOT NULL AS watching, w.created_at AS subscribed_at,
		  (SELECT count(*) FROM work_task_events e WHERE e.task_id=t.id AND e.id>w.read_through AND e.kind<>'tool') AS unread_count,
		  (SELECT max(e.id) FROM work_task_events e WHERE e.task_id=t.id AND e.id>w.after_event_id AND e.kind<>'tool') AS latest_event_id`).
		Joins("JOIN project_members m ON m.project_id=t.project_id AND m.user_id=?", userID).
		Joins("JOIN projects p ON p.id=t.project_id").
		Joins("LEFT JOIN work_task_watches w ON w.project_id=t.project_id AND w.task_id=t.id AND w.user_id=m.user_id")
}

func (s *Store) GetWatch(ctx context.Context, projectID, taskID, userID uuid.UUID) (TaskWatch, error) {
	var result TaskWatch
	err := watchQuery(s.db.WithContext(ctx), userID).Where("t.project_id=? AND t.id=?", projectID, taskID).Take(&result).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return TaskWatch{}, ErrNotFound
	}
	if err != nil {
		return TaskWatch{}, fmt.Errorf("查询任务 %s 的关注状态: %w", taskID, err)
	}
	return result, nil
}

func (s *Store) ChangeWatch(ctx context.Context, projectID, taskID, userID uuid.UUID, in WatchInput) (TaskWatch, error) {
	if err := in.validate(); err != nil {
		return TaskWatch{}, err
	}
	var result TaskWatch
	err := s.writeTransaction(ctx, func(tx *gorm.DB) error {
		// Serialize the subscription boundary with task edits. Check membership
		// again in the transaction before writing the personal cursor.
		if _, err := s.loadTask(tx, projectID, taskID, true); err != nil {
			return err
		}
		var member struct{ UserID uuid.UUID }
		check := tx.Raw("SELECT user_id FROM project_members WHERE project_id=? AND user_id=? FOR KEY SHARE", projectID, userID).Scan(&member)
		if check.Error != nil {
			return fmt.Errorf("核对任务 %s 的项目成员: %w", taskID, check.Error)
		}
		if check.RowsAffected != 1 {
			return ErrNotFound
		}
		switch in.Action {
		case "watch":
			// Repeated requests must preserve unread updates and the first
			// subscription date. Re-subscribing after deletion starts anew.
			if err := tx.Exec(`INSERT INTO work_task_watches(project_id,task_id,user_id,after_event_id,read_through)
				SELECT ?,?,?,coalesce(max(id),0),coalesce(max(id),0)
				FROM work_task_events WHERE project_id=? AND task_id=?
				ON CONFLICT (user_id,task_id) DO NOTHING`, projectID, taskID, userID, projectID, taskID).Error; err != nil {
				return fmt.Errorf("关注任务 %s: %w", taskID, err)
			}
		case "unwatch":
			if err := tx.Exec("DELETE FROM work_task_watches WHERE project_id=? AND task_id=? AND user_id=?", projectID, taskID, userID).Error; err != nil {
				return fmt.Errorf("停止关注任务 %s: %w", taskID, err)
			}
		case "read":
			updated := tx.Exec(`UPDATE work_task_watches w SET read_through=greatest(w.read_through,e.id)
				FROM work_task_events e
				WHERE w.project_id=? AND w.task_id=? AND w.user_id=?
				AND e.id=? AND e.project_id=w.project_id AND e.task_id=w.task_id
				AND e.id>w.after_event_id AND e.kind<>'tool'`, projectID, taskID, userID, *in.ThroughEventID)
			if updated.Error != nil {
				return fmt.Errorf("标记任务 %s 的活动已读: %w", taskID, updated.Error)
			}
			if updated.RowsAffected != 1 {
				return ErrNotFound
			}
		}
		state, loadErr := s.withDB(tx).GetWatch(ctx, projectID, taskID, userID)
		result = state
		return loadErr
	})
	if err != nil {
		return TaskWatch{}, err
	}
	return result, nil
}

func (s *Store) ListWatches(ctx context.Context, userID uuid.UUID, before *uuid.UUID, limit int) ([]TaskWatch, *uuid.UUID, error) {
	size, err := normalizePageLimit(limit)
	if err != nil {
		return nil, nil, err
	}
	db := s.db.WithContext(ctx)
	q := watchQuery(db, userID).Where("w.task_id IS NOT NULL")
	if before != nil {
		var cursor struct{ CreatedAt time.Time }
		err := db.Table("work_task_watches").Select("created_at").Where("task_id=? AND user_id=?", *before, userID).Take(&cursor).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, invalid("关注任务的分页编号无效")
		}
		if err != nil {
			return nil, nil, fmt.Errorf("读取关注任务的分页时间: %w", err)
		}
		q = q.Where("(w.created_at,w.task_id)<(?,?)", cursor.CreatedAt, *before)
	}
	var list []TaskWatch
	if err := q.Order("w.created_at DESC,w.task_id DESC").Limit(size + 1).Scan(&list).Error; err != nil {
		return nil, nil, fmt.Errorf("读取关注任务: %w", err)
	}
	if len(list) > size {
		return list[:size], &list[size-1].TaskID, nil
	}
	return list, nil, nil
}
