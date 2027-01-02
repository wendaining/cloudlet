package workboard

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/browser"
	"github.com/wendaining/cloudlet/internal/containerpublish"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/staticdeploy"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Runtime struct {
	ArchiveDir string
	Containers *containerpublish.Service
	Browser    *browser.Service
	Sites      *staticdeploy.Service
}

func (s *Store) WithRuntime(runtime Runtime) *Store {
	copy := *s
	copy.runtime = runtime
	return &copy
}

type Resource struct {
	ID           uuid.UUID `gorm:"primaryKey"`
	ProjectID    uuid.UUID
	SourceTaskID uuid.UUID
	OwnerTaskID  uuid.UUID
	OwnerSince   time.Time
	ActorID      uuid.UUID
	Kind         string
	Reference    string
	Identity     string
	Label        string
	Reason       string
	Temporary    bool
	State        string
	Observed     string
	Version      int
	CreatedAt    time.Time
	UpdatedAt    time.Time
	Loans        []Loan `gorm:"-"`
}

func (Resource) TableName() string { return "work_resources" }

type Loan struct {
	ProjectID  uuid.UUID
	ResourceID uuid.UUID
	TaskID     uuid.UUID
	Reason     string
	CreatedAt  time.Time
}

func (Loan) TableName() string { return "work_resource_loans" }

type AttachInput struct {
	Kind      string
	Reference string
	Reason    string
	Temporary bool
}

type ResourceChange struct {
	Action          string
	TaskID          *uuid.UUID
	ExpectedVersion int
	Reason          string
}

func canonicalResource(kind, ref string, temporary bool) (string, error) {
	if temporary && kind != "container" && kind != "browser" {
		return "", invalid("数据库绑定和站点文件需要保留")
	}
	switch kind {
	case "browser", "container", "file":
		id, err := uuid.Parse(ref)
		if err != nil || id == uuid.Nil {
			return "", invalid("请填写资源的 UUID")
		}
		return id.String(), nil
	case "postgres":
		return normalizeText(ref, "绑定名称", 1, 200)
	default:
		return "", invalid("不支持的任务资源类型")
	}
}

func (s *Store) observeResource(ctx context.Context, r *Resource) error {
	var id uuid.UUID
	if r.Kind != "postgres" {
		var err error
		id, err = uuid.Parse(r.Reference)
		if err != nil {
			return fmt.Errorf("解析资源 %s 标识: %w", r.ID, err)
		}
	}
	var identity, label, state string
	switch r.Kind {
	case "browser":
		if s.runtime.Browser == nil {
			return conflict("此环境未启用浏览器会话")
		}
		session, err := s.runtime.Browser.Session(ctx, r.ProjectID, id)
		if err != nil {
			return err
		}
		view, err := s.runtime.Browser.Describe(ctx, session)
		if err != nil {
			return err
		}
		identity, label, state = session.ID.String(), "浏览器会话 "+session.ID.String()[:8], view.ActualStatus
	case "container":
		if s.runtime.Containers == nil {
			return conflict("此环境未启用应用容器")
		}
		result, err := s.runtime.Containers.Get(ctx, r.ProjectID, id)
		if err != nil {
			return err
		}
		identity, label, state = result.Execution.ID.String(), result.Container.Name, result.ActualState
	case "postgres":
		var binding database.PostgresBinding
		if err := s.db.WithContext(ctx).Select("name", "verified_at").Where("project_id=? AND name=?", r.ProjectID, r.Reference).Take(&binding).Error; err != nil {
			return err
		}
		identity, label, state = binding.VerifiedAt.UTC().Format(time.RFC3339Nano), binding.Name, "registered"
	case "file":
		if s.runtime.Sites == nil {
			return conflict("此环境未启用站点文件")
		}
		var site string
		err := s.db.WithContext(ctx).Table("static_sites AS s").Select("s.name").
			Joins("JOIN static_site_versions AS v ON v.site_id=s.id").Where("s.project_id=? AND v.id=? AND NOT v.cleanup_pending", r.ProjectID, id).Take(&site).Error
		if err != nil {
			return err
		}
		f, hash, err := s.runtime.Sites.OpenArchive(ctx, r.ProjectID.String(), site, id)
		if err != nil {
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
		identity, label, state = hash, site+".zip", "available"
	default:
		return invalid("不支持的资源类型")
	}
	if r.Identity != "" && r.Identity != identity {
		r.State = "changed"
	} else {
		r.Identity, r.Label = identity, label
		if state == "failed" || state == "absent" || state == "closed" || state == "exited" || state == "dead" {
			r.State = "missing"
		}
	}
	r.Observed = state
	return nil
}

func (s *Store) ListResources(ctx context.Context, projectID uuid.UUID, taskID *uuid.UUID) ([]Resource, error) {
	db := s.db.WithContext(ctx)
	q := db.Where("project_id = ?", projectID)
	if taskID != nil {
		if _, err := s.loadTask(db, projectID, *taskID, false); err != nil {
			return nil, err
		}
		q = q.Where("source_task_id=? OR owner_task_id=? OR id IN (SELECT resource_id FROM work_resource_loans WHERE project_id=? AND task_id=?)", *taskID, *taskID, projectID, *taskID)
	}
	var items []Resource
	if err := q.Order("updated_at DESC,id DESC").Find(&items).Error; err != nil {
		return nil, fmt.Errorf("查询项目 %s 的任务资源: %w", projectID, err)
	}
	if len(items) == 0 {
		return items, nil
	}
	ids := make([]uuid.UUID, len(items))
	for i, r := range items {
		ids[i] = r.ID
	}
	var loans []Loan
	if err := db.Table("work_resource_loans AS l").Select("l.*").Joins("JOIN work_tasks t ON t.id=l.task_id AND t.project_id=l.project_id").Where("l.resource_id IN ? AND t.status NOT IN ('done','closed')", ids).Order("l.created_at,l.task_id").Find(&loans).Error; err != nil {
		return nil, fmt.Errorf("查询资源借用关系: %w", err)
	}
	byID := map[uuid.UUID][]Loan{}
	for _, loan := range loans {
		byID[loan.ResourceID] = append(byID[loan.ResourceID], loan)
	}
	for i := range items {
		if items[i].State == "attached" {
			items[i].Loans = byID[items[i].ID]
		}
	}
	return items, nil
}

func resourceEvent(tx *gorm.DB, r Resource, taskID uuid.UUID, actor *uuid.UUID, action, reason string, now time.Time) error {
	event := TaskEvent{TaskID: taskID, ProjectID: r.ProjectID, ActorID: actor, Kind: "resource", Summary: action + "：" + r.Label, Detail: reason + "\n" + r.Kind + " " + r.Reference, CreatedAt: now}
	if err := tx.Create(&event).Error; err != nil {
		return fmt.Errorf("记录任务 %s 的资源 %s 变更: %w", taskID, r.ID, err)
	}
	return nil
}

func (s *Store) Attach(ctx context.Context, projectID, taskID, actor uuid.UUID, in AttachInput) (Resource, error) {
	ref, err := canonicalResource(in.Kind, in.Reference, in.Temporary)
	if err != nil {
		return Resource{}, err
	}
	reason, err := normalizeText(in.Reason, "资源用途", 1, 500)
	if err != nil {
		return Resource{}, err
	}
	r := Resource{ID: uuid.New(), ProjectID: projectID, ActorID: actor, SourceTaskID: taskID, OwnerTaskID: taskID, Kind: in.Kind, Reference: ref, Reason: reason, Temporary: in.Temporary, State: "attached", Version: 1}
	if err := s.observeResource(ctx, &r); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return Resource{}, ErrNotFound
		}
		return Resource{}, fmt.Errorf("核对资源 %s: %w", ref, err)
	}
	if r.State != "attached" || r.Temporary && r.Observed != "running" && r.Observed != "ready" {
		return Resource{}, conflict("只能登记可用的项目资源")
	}
	err = s.writeTransaction(ctx, func(tx *gorm.DB) error {
		task, err := s.loadTask(tx, projectID, taskID, true)
		if err != nil {
			return err
		}
		if task.Status == TaskStatusClosed || task.Status == TaskStatusDone {
			if r.Kind != "file" {
				return transitionError("已结束的任务只能保留验收过的文件")
			}
			var checked int64
			if err := tx.Model(&Check{}).Where("project_id=? AND task_id=? AND version_id=?", projectID, taskID, ref).Count(&checked).Error; err != nil {
				return fmt.Errorf("核实任务的验收版本: %w", err)
			}
			if checked == 0 {
				return conflict("该文件不在任务的验收记录中")
			}
		}
		if r.Kind == "file" {
			// Serialize pinning with preparation of the static site retention job.
			var version database.StaticSiteVersion
			err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("id=? AND NOT cleanup_pending", r.Reference).Take(&version).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			if err != nil {
				return err
			}
		}
		r.OwnerSince, err = databaseTime(tx)
		if err != nil {
			return err
		}
		r.CreatedAt, r.UpdatedAt = r.OwnerSince, r.OwnerSince
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&r)
		if result.Error != nil {
			return fmt.Errorf("登记任务 %s 资源: %w", taskID, result.Error)
		}
		if result.RowsAffected == 0 {
			return conflict("资源已有所属任务，请使用借用或移交操作")
		}
		return resourceEvent(tx, r, taskID, &actor, "登记资源", reason, r.CreatedAt)
	})
	if err != nil {
		return Resource{}, err
	}
	return r, nil
}

func (s *Store) ManageResource(ctx context.Context, projectID, id, actor uuid.UUID, in ResourceChange) (Resource, error) {
	reason, err := normalizeText(in.Reason, "变更原因", 1, 500)
	if err != nil {
		return Resource{}, err
	}
	if in.ExpectedVersion < 1 {
		return Resource{}, invalid("需要当前资源版本")
	}
	target := in.Action == "borrow" || in.Action == "return" || in.Action == "transfer"
	if target != (in.TaskID != nil) {
		return Resource{}, invalid("借用、归还和移交需要指定任务")
	}
	var r Resource
	err = s.writeTransaction(ctx, func(tx *gorm.DB) error {
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&r, "id=? AND project_id=?", id, projectID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if r.Version != in.ExpectedVersion || r.State != "attached" {
			return conflict("请检查资源状态和最新版本")
		}
		now, err := databaseTime(tx)
		if err != nil {
			return err
		}
		original := r.OwnerTaskID
		if target {
			if *in.TaskID == r.OwnerTaskID {
				return invalid("资源已归该任务所有")
			}
			task, err := s.loadTask(tx, projectID, *in.TaskID, true)
			if err != nil {
				return err
			}
			if in.Action != "return" && (task.Status == TaskStatusDone || task.Status == TaskStatusClosed) {
				return transitionError("不能把资源交给已结束的任务")
			}
		}
		var summary string
		switch in.Action {
		case "borrow":
			loan := Loan{ProjectID: projectID, TaskID: *in.TaskID, ResourceID: id, Reason: reason, CreatedAt: now}
			created := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&loan)
			if created.Error != nil {
				return created.Error
			}
			if created.RowsAffected == 0 {
				return conflict("任务已经借用该资源")
			}
			summary = "借用资源"
		case "return", "transfer":
			deleted := tx.Where("resource_id=? AND task_id=?", id, *in.TaskID).Delete(&Loan{})
			if deleted.Error != nil {
				return deleted.Error
			}
			if in.Action == "return" {
				if deleted.RowsAffected == 0 {
					return conflict("没有对应的借用记录")
				}
				summary = "归还资源"
			} else {
				r.OwnerTaskID = *in.TaskID
				r.OwnerSince = now
				summary = "移交资源"
			}
		case "retain":
			r.Temporary = false
			summary = "保留资源"
		case "release":
			if r.Kind == "file" {
				var used bool
				if err := tx.Raw("SELECT EXISTS(SELECT 1 FROM work_evaluations WHERE resource_id=? UNION ALL SELECT 1 FROM work_trials WHERE output_resource_id=?)", r.ID, r.ID).Scan(&used).Error; err != nil {
					return err
				}
				if used {
					return conflict("该文件是对照评测的依据，需要保留")
				}
			}
			borrowed, err := hasBorrowers(tx, id)
			if err != nil {
				return err
			}
			if borrowed {
				return conflict("仍有任务正在借用该资源")
			}
			if r.Temporary {
				return conflict("临时资源由任务结束后的回收流程释放，手动解除关联前请先保留")
			}
			r.State = "released"
			summary = "解除资源关联"
		case "inspect":
			observation := s.withDB(tx).observeResource(ctx, &r)
			if errors.Is(observation, gorm.ErrRecordNotFound) {
				r.State, r.Observed = "missing", "absent"
			} else if observation != nil {
				return observation
			}
			summary = "核对资源"
			reason += "\n" + r.Observed + " / " + r.State
		default:
			return invalid("不支持的资源操作")
		}
		r.Version++
		r.UpdatedAt = now
		if err := tx.Model(&r).Select("owner_task_id", "owner_since", "temporary", "state", "observed", "version", "updated_at").Updates(&r).Error; err != nil {
			return fmt.Errorf("变更资源 %s: %w", id, err)
		}
		if target {
			if err := resourceEvent(tx, r, *in.TaskID, &actor, summary, reason, now); err != nil {
				return err
			}
		}
		return resourceEvent(tx, r, original, &actor, summary, reason, now)
	})
	if err != nil {
		return Resource{}, err
	}
	var loans []Loan
	if r.State == "attached" {
		if err := s.db.WithContext(ctx).Where("resource_id = ? AND task_id IN (SELECT id FROM work_tasks WHERE status NOT IN ('done','closed'))", id).Find(&loans).Error; err != nil {
			return Resource{}, err
		}
	}
	r.Loans = loans
	return r, nil
}
