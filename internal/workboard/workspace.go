package workboard

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/artifacts"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const MaxArchive = 4 << 20

type RecordEvent struct {
	Kind    string `json:"kind"`
	Thread  string `json:"thread"`
	Parent  string `json:"parent"`
	Target  string `json:"target"`
	Summary string `json:"summary"`
	Detail  string `json:"detail"`
}

type Archive struct {
	Files map[string]string `json:"files"`
	Diff  string            `json:"diff"`
}

type Record struct {
	ID                                uuid.UUID `gorm:"primaryKey"`
	ProjectID, TaskID, RunID, ActorID uuid.UUID
	Agent                             string
	Event                             RecordEvent `gorm:"serializer:json;type:jsonb"`
	CommitSHA                         *string
	Parents                           []string `gorm:"serializer:json;type:jsonb"`
	Digest                            string
	Screenshot                        string
	VerifiedAt                        *time.Time
	CreatedAt                         time.Time
}

func (Record) TableName() string { return "work_records" }

type Submission struct {
	ID, RunID            uuid.UUID
	Token                string
	Readers              []uuid.UUID
	Event                RecordEvent
	Commit, ExpectedHead *string
	Parents              []string
	Archive              *Archive
}

func ValidCommit(sha string) bool {
	if len(sha) != 40 && len(sha) != 64 || sha != strings.ToLower(sha) {
		return false
	}
	_, err := hex.DecodeString(sha)
	return err == nil
}

func (a Archive) Validate() error {
	if len(a.Files) > 512 {
		return invalid("一次交付最多保存 512 个文件")
	}
	size := len(a.Diff)
	for name, content := range a.Files {
		if !fs.ValidPath(name) || name == "." || len(name) > 512 || strings.Contains(name, "\\") || strings.ContainsRune(content, 0) || !utf8.ValidString(content) {
			return invalid("文件路径或源文件内容无效")
		}
		for part := range strings.SplitSeq(name, "/") {
			low := strings.ToLower(part)
			if strings.HasPrefix(part, ".") || strings.HasSuffix(low, ".pem") || strings.HasSuffix(low, ".key") || strings.HasSuffix(low, ".p12") || strings.HasSuffix(low, ".pfx") || strings.HasPrefix(low, "id_rsa") || strings.HasPrefix(low, "id_ed25519") {
				return invalid("归档不允许隐藏文件和密钥")
			}
		}
		size += len(name) + len(content)
	}
	if size > MaxArchive {
		return invalid("交付物超过 4 MiB")
	}
	return nil
}

func (in Submission) validate() error {
	e := in.Event
	if in.ID == uuid.Nil || in.RunID == uuid.Nil || in.Token == "" || len(in.Readers) > 32 || len(e.Thread) > 160 || len(e.Parent) > 160 || len(e.Target) > 2000 || strings.TrimSpace(e.Summary) == "" || utf8.RuneCountInString(e.Summary) > 500 || len(e.Detail) > 32768 {
		return invalid("执行记录字段无效")
	}
	if in.Archive == nil {
		if in.Commit != nil || in.ExpectedHead != nil || len(in.Parents) > 0 || e.Thread == "" || !slices.Contains([]string{"started", "message", "tool", "changes", "review", "completed", "failed", "verification", "waiting", "merge", "reply"}, e.Kind) {
			return invalid("无效的子任务活动")
		}
		return nil
	}
	if in.Commit == nil || !ValidCommit(*in.Commit) || len(in.Parents) > 16 {
		return invalid("交付需要完整提交编号")
	}
	for _, parent := range in.Parents {
		if !ValidCommit(parent) {
			return invalid("无效的父提交")
		}
	}
	if in.ExpectedHead == nil {
		if e.Kind != "base" {
			return invalid("请先提交工作空间的起始版本")
		}
	} else if !ValidCommit(*in.ExpectedHead) || e.Kind != "version" || !slices.Contains(in.Parents, *in.ExpectedHead) {
		return invalid("版本没有基于指定的 HEAD")
	}
	return in.Archive.Validate()
}

func (s *Store) artifactDir() (*artifacts.Store, error) {
	if s.runtime.ArchiveDir == "" {
		return nil, conflict("当前实例没有配置工作空间存储")
	}
	dir := filepath.Join(s.runtime.ArchiveDir, "workspaces")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("创建工作空间存储: %w", err)
	}
	return artifacts.New(dir, MaxArchive*2)
}

func (s *Store) putArtifact(data []byte) (hash string, err error) {
	store, err := s.artifactDir()
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, store.Close()) }()
	return store.Put(bytes.NewReader(data))
}

func (s *Store) ReadArtifact(hash string) (data []byte, err error) {
	if hash == "" {
		return nil, ErrNotFound
	}
	store, err := s.artifactDir()
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, store.Close()) }()
	f, err := store.Open(hash)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	data, err = io.ReadAll(io.LimitReader(f, 2*MaxArchive+1))
	if err != nil {
		return nil, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != hash {
		return nil, conflict("工作空间归档摘要不匹配")
	}
	return data, nil
}

func (s *Store) SaveRecord(ctx context.Context, project, task, actor uuid.UUID, in Submission) (Record, error) {
	if err := in.validate(); err != nil {
		return Record{}, err
	}
	record := Record{ID: in.ID, ProjectID: project, TaskID: task, RunID: in.RunID, ActorID: actor, Event: in.Event, CommitSHA: in.Commit, Parents: in.Parents}
	err := s.writeTransaction(ctx, func(tx *gorm.DB) error {
		if err := lockExecutorMember(tx, project, actor); err != nil {
			return err
		}
		run, err := lockRun(tx, project, in.RunID)
		if err != nil {
			return err
		}
		if run.TaskID != task {
			return ErrNotFound
		}
		if err := run.authenticate(actor, in.Token); err != nil {
			return err
		}
		now, err := databaseTime(tx)
		if err != nil {
			return err
		}
		if err := run.active(now); err != nil {
			return err
		}
		record.Agent = run.Agent
		record.CreatedAt = now
		var data []byte
		if in.Archive != nil {
			data, err = json.Marshal(in.Archive)
			if err != nil {
				return err
			}
			if len(data) > 2*MaxArchive {
				return invalid("归档编码超过大小限制")
			}
			record.Digest = fmt.Sprintf("%x", sha256.Sum256(data))
		}
		var existing Record
		found := tx.Where("id=?", in.ID).Take(&existing)
		if found.Error == nil {
			if existing.RunID != run.ID || existing.Event != in.Event || existing.Digest != record.Digest || !slices.Equal(existing.Parents, record.Parents) || !sameRevision(existing.CommitSHA, record.CommitSHA) {
				return conflict("重复的记录编号与原内容不符")
			}
			record = existing
			return nil
		}
		if !errors.Is(found.Error, gorm.ErrRecordNotFound) {
			return found.Error
		}
		if in.Archive != nil {
			if _, err := s.loadTask(tx, project, task, true); err != nil {
				return err
			}
			var previous Record
			q := tx.Where("task_id=? AND commit_sha IS NOT NULL", task).Order("seq DESC").Take(&previous)
			if q.Error != nil && !errors.Is(q.Error, gorm.ErrRecordNotFound) {
				return q.Error
			}
			if !sameRevision(in.ExpectedHead, previous.CommitSHA) {
				return conflict("工作空间 HEAD 已经变化，请重新核对分支")
			}
			if in.ExpectedHead == nil {
				plan, err := taskPlan(tx, task)
				if err != nil {
					return err
				}
				if plan == nil {
					return invalid("版本归档需要任务组")
				}
				updated := tx.Exec("UPDATE work_plans SET base_commit=? WHERE id=? AND (base_commit IS NULL OR base_commit=?)", *in.Commit, plan.ID, *in.Commit)
				if updated.Error != nil {
					return updated.Error
				}
				if updated.RowsAffected != 1 {
					return conflict("同组执行端的起始提交不一致")
				}
			}
			if _, err := s.putArtifact(data); err != nil {
				return fmt.Errorf("保存任务 %s 的源码: %w", task, err)
			}
		}
		if err := tx.Exec("DELETE FROM work_readers WHERE project_id=? AND task_id=? AND actor_id=?", project, task, actor).Error; err != nil {
			return err
		}
		for _, reader := range in.Readers {
			if err := ensureProjectMember(tx, project, reader); err != nil {
				return err
			}
			if err := tx.Exec("INSERT INTO work_readers(project_id,task_id,actor_id,user_id) VALUES (?,?,?,?) ON CONFLICT DO NOTHING", project, task, actor, reader).Error; err != nil {
				return err
			}
		}
		return tx.Create(&record).Error
	})
	return record, err
}

func sameRevision(a, b *string) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }

// Restricted evidence stays outside the shared activity feed.
func recordsFor(db *gorm.DB, project, task, user uuid.UUID) *gorm.DB {
	return db.Model(&Record{}).Where("work_records.project_id=? AND work_records.task_id=?", project, task).
		Where(`actor_id=? OR EXISTS (SELECT 1 FROM work_readers a WHERE a.project_id=work_records.project_id AND a.task_id=work_records.task_id AND a.actor_id=work_records.actor_id AND a.user_id=?)`, user, user)
}
func (s *Store) Records(ctx context.Context, project, task, user uuid.UUID) ([]Record, error) {
	var items []Record
	err := recordsFor(s.db.WithContext(ctx), project, task, user).Order("seq DESC").Find(&items).Error
	return items, err
}

func (s *Store) ReadRecord(ctx context.Context, project, task, id, user uuid.UUID) (Record, error) {
	var r Record
	err := recordsFor(s.db.WithContext(ctx), project, task, user).Where("work_records.id=? AND commit_sha IS NOT NULL", id).Take(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Record{}, ErrNotFound
	}
	return r, err
}

func recordHead(tx *gorm.DB, record Record) error {
	var latest Record
	err := tx.Where("task_id=? AND project_id=? AND commit_sha IS NOT NULL", record.TaskID, record.ProjectID).Order("seq DESC").Take(&latest).Error
	if err != nil {
		return err
	}
	if latest.ID != record.ID || record.Event.Kind != "version" {
		return conflict("只能对当前交付版本执行验收")
	}
	var run Run
	if err := tx.Where("id=?", record.RunID).Take(&run).Error; err != nil {
		return err
	}
	if !sameRevision(run.GitCommit, record.CommitSHA) || run.State != RunWaiting && run.State != RunSucceeded {
		return conflict("该提交尚未完成独立验证")
	}
	return nil
}
func (s *Store) CheckRecordHead(ctx context.Context, record Record) error {
	return recordHead(s.db.WithContext(ctx), record)
}

func (s *Store) AttachCapture(ctx context.Context, record Record, user uuid.UUID, png []byte, voted bool) (Record, error) {
	err := s.writeTransaction(ctx, func(tx *gorm.DB) error {
		if err := lockExecutorMember(tx, record.ProjectID, user); err != nil {
			return err
		}
		if _, err := s.loadTask(tx, record.ProjectID, record.TaskID, true); err != nil {
			return err
		}
		if err := recordHead(tx, record); err != nil {
			return err
		}
		var latest Record
		if err := recordsFor(tx, record.ProjectID, record.TaskID, user).Where("commit_sha IS NOT NULL").Order("seq DESC").Clauses(clause.Locking{Strength: "UPDATE"}).Take(&latest).Error; err != nil {
			return err
		}
		if latest.ID != record.ID {
			return conflict("截图时提交已变化")
		}
		hash, err := s.putArtifact(png)
		if err != nil {
			return err
		}
		latest.Screenshot = hash
		if voted {
			latest.VerifiedAt = new(time.Now().UTC())
		}
		if err := tx.Model(&latest).Select("screenshot", "verified_at").Updates(&latest).Error; err != nil {
			return err
		}
		record = latest
		return nil
	})
	return record, err
}
