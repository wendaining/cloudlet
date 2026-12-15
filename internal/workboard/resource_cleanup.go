package workboard

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/containerpublish"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func hasBorrowers(tx *gorm.DB, resourceID uuid.UUID) (bool, error) {
	var used bool
	err := tx.Raw(`SELECT EXISTS(SELECT 1 FROM work_resource_loans l
  JOIN work_tasks t ON t.id=l.task_id AND t.project_id=l.project_id
  WHERE l.resource_id=? AND t.status NOT IN ('done','closed'))`, resourceID).Scan(&used).Error
	if err != nil {
		return false, fmt.Errorf("检查资源 %s 的借用关系: %w", resourceID, err)
	}
	return used, nil
}

// The claim is committed before a Docker operation. No new loans or ownership
// changes can be recorded while the external operation is pending.
func (s *Store) collectResources(ctx context.Context) error {
	var items []Resource
	err := s.writeTransaction(ctx, func(tx *gorm.DB) error {
		err := tx.Raw(`SELECT r.* FROM work_resources r JOIN work_tasks owner ON owner.id=r.owner_task_id
    WHERE r.temporary AND (r.state='releasing' OR
     (r.state='attached' AND (owner.status IN ('done','closed') OR
      (owner.status='ready' AND (
        SELECT state IN ('interrupted','cancelled') AND finished_at>=r.owner_since
        FROM work_runs WHERE task_id=owner.id ORDER BY attempt DESC LIMIT 1
      )))
      AND NOT EXISTS (SELECT 1 FROM work_resource_loans l JOIN work_tasks t ON t.id=l.task_id
        WHERE l.resource_id=r.id AND t.status NOT IN ('done','closed'))))
    ORDER BY r.updated_at,r.id LIMIT 10 FOR UPDATE OF r,owner SKIP LOCKED`).Scan(&items).Error
		if err != nil {
			return fmt.Errorf("读取待回收资源: %w", err)
		}
		candidates := items
		items = nil
		for _, item := range candidates {
			if item.State == "releasing" {
				items = append(items, item)
				continue
			}
			// A loan may have committed while the candidate query acquired
			// the row lock. Read it again under that lock before releasing.
			borrowed, err := hasBorrowers(tx, item.ID)
			if err != nil {
				return err
			}
			if borrowed {
				continue
			}
			if err := tx.Model(&item).Updates(map[string]any{"state": "releasing", "version": item.Version + 1}).Error; err != nil {
				return fmt.Errorf("登记资源 %s 回收: %w", item.ID, err)
			}
			items = append(items, item)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, item := range items {
		if err := s.releaseResource(ctx, item); err != nil {
			return fmt.Errorf("回收任务 %s 资源 %s: %w", item.OwnerTaskID, item.ID, err)
		}
	}
	return nil
}

func (s *Store) releaseResource(ctx context.Context, r Resource) error {
	id, err := uuid.Parse(r.Reference)
	if err != nil {
		return err
	}
	state := "released"
	actual := ""
	switch r.Kind {
	case "container":
		if s.runtime.Containers == nil {
			return errors.New("缺少容器执行环境")
		}
		expected, err := uuid.Parse(r.Identity)
		if err != nil {
			return err
		}
		_, err = s.runtime.Containers.StopExecution(ctx, r.ProjectID, id, expected, "work-release-"+r.ID.String())
		switch {
		case errors.Is(err, containerpublish.ErrExecutionChanged):
			state, actual = "changed", "replaced"
		case errors.Is(err, gorm.ErrRecordNotFound):
			state, actual = "missing", "absent"
		case err != nil:
			return err
		default:
			result, err := s.runtime.Containers.Get(ctx, r.ProjectID, id)
			if err != nil {
				return err
			}
			if result.Execution.ID != expected {
				state, actual = "changed", "replaced"
			} else if result.ActualState != containerpublish.ActualStateAbsent || result.Container.State != "stopped" {
				return fmt.Errorf("资源 %s 仍未停止: %s", r.ID, result.ActualState)
			} else {
				actual = result.ActualState
			}
		}
	case "browser":
		if s.runtime.Browser == nil {
			return errors.New("缺少浏览器执行环境")
		}
		session, err := s.runtime.Browser.CloseSession(ctx, r.ProjectID, id)
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			state, actual = "missing", "absent"
		case err != nil:
			return err
		case session.Status == "closed":
			actual = session.Status
		case session.Status == "failed":
			state, actual = "missing", session.Status
		default:
			return fmt.Errorf("浏览器会话 %s 仍未关闭", id)
		}
	default:
		return invalid("不允许自动释放此类资源")
	}
	return s.writeTransaction(ctx, func(tx *gorm.DB) error {
		var current Resource
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&current, "id=?", r.ID).Error; err != nil {
			return err
		}
		if current.State != "releasing" {
			return nil
		}
		now, err := databaseTime(tx)
		if err != nil {
			return err
		}
		if err := tx.Model(&current).Updates(map[string]any{"state": state, "observed": actual, "updated_at": now, "version": current.Version + 1}).Error; err != nil {
			return err
		}
		summary := "已释放临时资源"
		if state != "released" {
			summary = "资源状态发生变化"
		}
		return resourceEvent(tx, r, r.OwnerTaskID, nil, summary, actual, now)
	})
}
