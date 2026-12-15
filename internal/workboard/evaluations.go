package workboard

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/siteartifact"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Evaluation struct {
	ID                uuid.UUID
	ProjectID         uuid.UUID
	TaskID            uuid.UUID
	CreatedBy         uuid.UUID
	CorrectionEventID int64
	Correction        string
	ResourceID        uuid.UUID
	SiteName          string
	VersionID         uuid.UUID
	ArchiveDigest     string
	InitialDigest     string
	Instruction       string
	ExpectedText      string
	CreatedAt         time.Time
	Trials            []Trial `gorm:"-"`
}

func (Evaluation) TableName() string { return "work_evaluations" }

type Trial struct {
	ProjectID        uuid.UUID
	EvaluationID     uuid.UUID
	TaskID           uuid.UUID
	Variant          string
	Agent            string
	RunID            *uuid.UUID
	OutputResourceID *uuid.UUID
	OutputVersionID  *uuid.UUID
	OutputSite       *string
	OutputDigest     *string
	Passed           *bool
	EvaluatedAt      *time.Time
	State            string `gorm:"->"`
}

func (Trial) TableName() string { return "work_trials" }

type EvaluationInput struct {
	CorrectionEventID int64
	ResourceID        uuid.UUID
	Instruction       string
	ExpectedText      string
}

func (s *Store) readPage(ctx context.Context, r Resource) ([]byte, error) {
	if s.runtime.Sites == nil {
		return nil, conflict("此环境未配置站点存储")
	}
	id, err := uuid.Parse(r.Reference)
	if err != nil {
		return nil, fmt.Errorf("读取归档标识: %w", err)
	}
	f, hash, err := s.runtime.Sites.OpenArchive(ctx, r.ProjectID.String(), strings.TrimSuffix(r.Label, ".zip"), id)
	if err != nil {
		return nil, fmt.Errorf("读取评测文件 %s: %w", r.ID, err)
	}
	defer f.Close()
	if hash != r.Identity {
		return nil, conflict("评测文件与登记的摘要不一致")
	}
	data, err := siteartifact.ReadIndex(f, hash)
	if err != nil {
		return nil, invalid("无法读取评测页面: %v", err)
	}
	return data, nil
}

func evaluationFile(tx *gorm.DB, projectID, taskID, resourceID uuid.UUID) (Resource, error) {
	var r Resource
	err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("id=? AND project_id=? AND source_task_id=? AND kind='file' AND state='attached'", resourceID, projectID, taskID).Take(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Resource{}, ErrNotFound
	}
	if err != nil {
		return Resource{}, fmt.Errorf("读取评测输入资源: %w", err)
	}
	return r, nil
}

func (s *Store) CreateEvaluation(ctx context.Context, projectID, taskID, actor uuid.UUID, in EvaluationInput) (Evaluation, error) {
	if in.CorrectionEventID <= 0 || in.ResourceID == uuid.Nil {
		return Evaluation{}, invalid("评测需要指定来源纠正记录和文件")
	}
	instruction, err := normalizeText(in.Instruction, "评测要求", 1, 8000)
	if err != nil {
		return Evaluation{}, err
	}
	expected, err := normalizeText(in.ExpectedText, "期望正文", 1, 500)
	if err != nil {
		return Evaluation{}, err
	}
	e := Evaluation{
		ID: uuid.New(), ProjectID: projectID, TaskID: taskID, CreatedBy: actor,
		CorrectionEventID: in.CorrectionEventID, ResourceID: in.ResourceID,
		Instruction: instruction, ExpectedText: expected,
	}
	err = s.writeTransaction(ctx, func(tx *gorm.DB) error {
		task, err := s.loadEditableTask(tx, projectID, taskID)
		if err != nil {
			return err
		}
		var runs int64
		if err := tx.Model(&Run{}).Where("project_id=? AND task_id=? AND started_at IS NOT NULL", projectID, taskID).Count(&runs).Error; err != nil {
			return err
		}
		if runs == 0 {
			return conflict("来源任务需要有实际执行记录")
		}
		var correction TaskEvent
		err = tx.Where("id=? AND project_id=? AND task_id=? AND kind IN ('request_answered','comment') AND actor_id IS NOT NULL", in.CorrectionEventID, projectID, taskID).Take(&correction).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		e.Correction, err = normalizeText(joinDetail(correction.Summary, correction.Detail), "纠正记录", 1, 8000)
		if err != nil {
			return err
		}
		r, err := evaluationFile(tx, projectID, taskID, in.ResourceID)
		if err != nil {
			return err
		}
		page, err := s.readPage(ctx, r)
		if err != nil {
			return err
		}
		e.SiteName = strings.TrimSuffix(r.Label, ".zip")
		e.VersionID = uuid.MustParse(r.Reference)
		e.ArchiveDigest = r.Identity
		e.InitialDigest = digest(page)
		if err := tx.Create(&e).Error; err != nil {
			return fmt.Errorf("登记评测: %w", err)
		}
		for _, variant := range []string{"baseline", "corrected"} {
			title := "原始要求"
			prompt := instruction
			if variant == "corrected" {
				title = "加入纠正"
				prompt = joinDetail(prompt, "补充要求\n"+e.Correction)
			}
			description := joinDetail("请修改当前工作目录中的 public/index.html。保留独立的单个 HTML 文件，无需发布。", prompt)
			trialTask, err := s.withDB(tx).CreateTask(ctx, projectID, actor, CreateTaskInput{
				Title: fmt.Sprintf("评测 #%d：%s", task.Number, title), Description: description,
				OwnerID: &actor, NextStep: "使用指定的原始文件，完成要求并核实结果。", Tags: []string{"对照评测"},
			})
			if err != nil {
				return err
			}
			loan := Loan{ProjectID: projectID, ResourceID: r.ID, TaskID: trialTask.ID, Reason: "使用相同的不可变版本进行对照评测"}
			if err := tx.Create(&loan).Error; err != nil {
				return fmt.Errorf("借用评测文件: %w", err)
			}
			trial := Trial{ProjectID: projectID, EvaluationID: e.ID, TaskID: trialTask.ID, Variant: variant, Agent: "evaluation-" + e.ID.String() + "-" + variant}
			if err := tx.Create(&trial).Error; err != nil {
				return fmt.Errorf("登记评测任务: %w", err)
			}
			if _, err := enqueue(tx, trialTask, actor, trial.Agent, 0, "等待本地对照评测"); err != nil {
				return err
			}
			trial.State = RunQueued
			e.Trials = append(e.Trials, trial)
		}
		if err := tx.Model(&r).Update("version", gorm.Expr("version+1")).Error; err != nil {
			return err
		}
		return recordTaskEvent(tx, &task, actor, "evaluation", "创建对照评测", instruction, nil, nil, e.CreatedAt)
	})
	if err != nil {
		return Evaluation{}, err
	}
	return e, nil
}

func (s *Store) Evaluations(ctx context.Context, projectID uuid.UUID, taskID, evaluationID *uuid.UUID) ([]Evaluation, error) {
	db := s.db.WithContext(ctx)
	q := db.Where("project_id = ?", projectID)
	if taskID != nil {
		if _, err := s.loadTask(db, projectID, *taskID, false); err != nil {
			return nil, err
		}
		q = q.Where("task_id = ?", *taskID)
	}
	if evaluationID != nil {
		q = q.Where("id = ?", *evaluationID)
	}
	var rows []Evaluation
	if err := q.Order("created_at DESC,id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("查询评测: %w", err)
	}
	if len(rows) == 0 {
		if evaluationID != nil {
			return nil, ErrNotFound
		}
		return rows, nil
	}
	ids := make([]uuid.UUID, len(rows))
	positions := map[uuid.UUID]int{}
	for i, e := range rows {
		ids[i] = e.ID
		positions[e.ID] = i
	}
	var trials []Trial
	if err := db.Raw(`SELECT t.*, (SELECT state FROM work_runs r WHERE r.task_id=t.task_id ORDER BY attempt DESC LIMIT 1) AS state
   FROM work_trials t WHERE t.project_id=? AND t.evaluation_id IN ? ORDER BY t.variant`, projectID, ids).Scan(&trials).Error; err != nil {
		return nil, fmt.Errorf("查询评测结果: %w", err)
	}
	for _, trial := range trials {
		row := &rows[positions[trial.EvaluationID]]
		row.Trials = append(row.Trials, trial)
	}
	return rows, nil
}

// Evaluate the stored output, independently of the agent's completion text.
// The result and the attempt's terminal event commit in one transaction.
func (s *Store) scoreTrial(ctx context.Context, run Run, proof Verification, event *TaskEvent) error {
	var trial Trial
	err := s.db.Clauses(clause.Locking{Strength: "UPDATE"}).Where("task_id=? AND project_id=?", run.TaskID, run.ProjectID).Take(&trial).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if proof.OutputResourceID != nil || proof.InitialDigest != "" {
			return invalid("普通任务不能提交评测结果")
		}
		return nil
	}
	if err != nil {
		return err
	}
	if trial.EvaluatedAt != nil {
		return conflict("该次评测已完成")
	}
	if proof.OutputResourceID == nil || trial.Agent != run.Agent {
		return invalid("评测缺少独立的输出文件或执行端不符")
	}
	var e Evaluation
	if err := s.db.Where("id=? AND project_id=?", trial.EvaluationID, run.ProjectID).Take(&e).Error; err != nil {
		return err
	}
	if proof.InitialDigest != e.InitialDigest {
		return conflict("两组评测必须从相同的文件开始")
	}
	output, err := evaluationFile(s.db, run.ProjectID, run.TaskID, *proof.OutputResourceID)
	if err != nil {
		return err
	}
	if output.Reference == e.VersionID.String() {
		return conflict("评测需要独立的输出版本")
	}
	data, err := s.readPage(ctx, output)
	if err != nil {
		return err
	}
	hash := digest(data)
	if proof.SHA256 != hash {
		return conflict("输出摘要与实际文件不符")
	}
	passed := bytes.Contains(data, []byte(e.ExpectedText))
	if err := s.db.Model(&Trial{}).Where("task_id=?", run.TaskID).Updates(map[string]any{
		"run_id": run.ID, "output_resource_id": output.ID,
		"output_version_id": output.Reference, "output_site": strings.TrimSuffix(output.Label, ".zip"),
		"output_digest": hash, "passed": passed, "evaluated_at": event.CreatedAt,
	}).Error; err != nil {
		return fmt.Errorf("保存评测结果: %w", err)
	}
	event.Detail = joinDetail(event.Detail, "预期正文："+e.ExpectedText, "实际文件 SHA-256 "+hash)
	if !passed {
		event.Detail = joinDetail(event.Detail, "执行端报告："+event.Summary)
		event.Summary = "评测未通过，交付文件缺少预期正文"
		event.Kind = "fail"
	}
	return nil
}

func trialSource(tx *gorm.DB, taskID uuid.UUID) (*uuid.UUID, error) {
	var source uuid.UUID
	err := tx.Raw(`SELECT e.task_id FROM work_trials t
 JOIN work_evaluations e ON e.id=t.evaluation_id AND e.project_id=t.project_id
 WHERE t.task_id=?`, taskID).Row().Scan(&source)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取任务 %s 的评测来源: %w", taskID, err)
	}
	return &source, nil
}

func ordinaryTask(tx *gorm.DB, taskID uuid.UUID) error {
	source, err := trialSource(tx, taskID)
	if err != nil {
		return err
	}
	if source != nil {
		return conflict("对照评测使用固定输入，请从来源任务重跑")
	}
	return nil
}

// A trial's only input is the recorded instruction and, in one group, the
// selected correction. Lock the task before checking its provenance.
func (s *Store) loadEditableTask(tx *gorm.DB, projectID, taskID uuid.UUID) (Task, error) {
	task, err := s.loadTask(tx, projectID, taskID, true)
	if err != nil {
		return Task{}, err
	}
	if err := ordinaryTask(tx, taskID); err != nil {
		return Task{}, err
	}
	return task, nil
}
