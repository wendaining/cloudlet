package workboard

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

const (
	TaskStatusReady       = "ready"
	TaskStatusInProgress  = "in_progress"
	TaskStatusWaiting     = "waiting"
	TaskStatusHumanReview = "human_review"
	TaskStatusParked      = "parked"
	TaskStatusDone        = "done"
	TaskStatusClosed      = "closed"
)

const (
	PriorityHigh   = "high"
	PriorityNormal = "normal"
	PriorityLow    = "low"
)

const (
	RequestKindDecision = "decision"
	RequestKindQuestion = "question"
	RequestKindReview   = "review"
	RequestKindFYI      = "fyi"
)

const (
	RequestStatusOpen      = "open"
	RequestStatusAnswered  = "answered"
	RequestStatusWithdrawn = "withdrawn"
)

const (
	GoalStatusActive   = "active"
	GoalStatusPaused   = "paused"
	GoalStatusAchieved = "achieved"
	GoalStatusClosed   = "closed"
)

const (
	AssessmentOnTrack  = "on_track"
	AssessmentAtRisk   = "at_risk"
	AssessmentOffTrack = "off_track"
)

var (
	ErrNotFound          = errors.New("未找到工作项")
	ErrInvalidInput      = errors.New("工作项输入无效")
	ErrConflict          = errors.New("工作项已被修改")
	ErrForbidden         = errors.New("没有执行该操作的权限")
	ErrInvalidTransition = errors.New("任务状态不允许当前操作")
	ErrDependencyCycle   = errors.New("任务依赖形成循环")
)

type domainError struct {
	kind    error
	message string
}

func (e *domainError) Error() string { return e.message }
func (e *domainError) Unwrap() error { return e.kind }

func invalid(format string, args ...any) error {
	return &domainError{kind: ErrInvalidInput, message: fmt.Sprintf(format, args...)}
}

func conflict(format string, args ...any) error {
	return &domainError{kind: ErrConflict, message: fmt.Sprintf(format, args...)}
}

func forbidden(format string, args ...any) error {
	return &domainError{kind: ErrForbidden, message: fmt.Sprintf(format, args...)}
}

func transitionError(format string, args ...any) error {
	return &domainError{kind: ErrInvalidTransition, message: fmt.Sprintf(format, args...)}
}

type Task struct {
	GitCommit     *string
	ID            uuid.UUID  `gorm:"column:id;primaryKey"`
	ProjectID     uuid.UUID  `gorm:"column:project_id"`
	Number        int64      `gorm:"column:number"`
	Title         string     `gorm:"column:title"`
	Description   string     `gorm:"column:description"`
	Status        string     `gorm:"column:status"`
	Priority      string     `gorm:"column:priority"`
	NextStep      string     `gorm:"column:next_step"`
	Outcome       string     `gorm:"column:outcome"`
	WaitingReason string     `gorm:"column:waiting_reason"`
	ClosedReason  string     `gorm:"column:closed_reason"`
	ParkedUntil   *time.Time `gorm:"column:parked_until"`
	OwnerID       *uuid.UUID `gorm:"column:owner_id"`
	ReviewerID    *uuid.UUID `gorm:"column:reviewer_id"`
	CreatedBy     uuid.UUID  `gorm:"column:created_by"`
	DueAt         *time.Time `gorm:"column:due_at"`
	EtaAt         *time.Time `gorm:"column:eta_at"`
	Tags          []string   `gorm:"column:tags;type:jsonb;serializer:json"`
	StartedAt     *time.Time `gorm:"column:started_at"`
	CompletedAt   *time.Time `gorm:"column:completed_at"`
	Version       int        `gorm:"column:version"`
	CreatedAt     time.Time  `gorm:"column:created_at"`
	UpdatedAt     time.Time  `gorm:"column:updated_at"`
}

func (Task) TableName() string { return "work_tasks" }

type TaskEvent struct {
	RunID      *uuid.UUID
	ReplayKey  *uuid.UUID `json:"-"`
	ReplayHash []byte     `json:"-"`
	ID         int64      `gorm:"column:id;primaryKey"`
	ProjectID  uuid.UUID  `gorm:"column:project_id"`
	TaskID     uuid.UUID  `gorm:"column:task_id"`
	ActorID    *uuid.UUID `gorm:"column:actor_id"`
	ActorEmail *string    `gorm:"column:actor_email;->"`
	Kind       string     `gorm:"column:kind"`
	Summary    string     `gorm:"column:summary"`
	Detail     string     `gorm:"column:detail"`
	FromStatus *string    `gorm:"column:from_status"`
	ToStatus   *string    `gorm:"column:to_status"`
	CreatedAt  time.Time  `gorm:"column:created_at"`
}

func (TaskEvent) TableName() string { return "work_task_events" }

type ChecklistItem struct {
	ID          uuid.UUID  `gorm:"column:id;primaryKey"`
	ProjectID   uuid.UUID  `gorm:"column:project_id"`
	TaskID      uuid.UUID  `gorm:"column:task_id"`
	Position    int        `gorm:"column:position"`
	Title       string     `gorm:"column:title"`
	CompletedAt *time.Time `gorm:"column:completed_at"`
	CompletedBy *uuid.UUID `gorm:"column:completed_by"`
	CreatedBy   uuid.UUID  `gorm:"column:created_by"`
	CreatedAt   time.Time  `gorm:"column:created_at"`
	UpdatedAt   time.Time  `gorm:"column:updated_at"`
}

func (ChecklistItem) TableName() string { return "work_checklist_items" }

type Dependency struct {
	BlockerCommit  *string
	TaskID         uuid.UUID  `gorm:"column:task_id"`
	BlockerID      uuid.UUID  `gorm:"column:blocker_id"`
	BlockerNumber  int64      `gorm:"column:blocker_number"`
	BlockerTitle   string     `gorm:"column:blocker_title"`
	BlockerStatus  string     `gorm:"column:blocker_status"`
	BlockerOutcome string     `gorm:"column:blocker_outcome"`
	BlockerOwner   *uuid.UUID `gorm:"column:blocker_owner"`
}

type TaskRequest struct {
	ReviewRunID   *uuid.UUID
	ReviewVersion *int
	Verdict       string
	ID            uuid.UUID  `gorm:"column:id;primaryKey"`
	ProjectID     uuid.UUID  `gorm:"column:project_id"`
	TaskID        uuid.UUID  `gorm:"column:task_id"`
	Kind          string     `gorm:"column:kind"`
	Title         string     `gorm:"column:title"`
	Body          string     `gorm:"column:body"`
	Options       []string   `gorm:"column:options;type:jsonb;serializer:json"`
	RequesterID   uuid.UUID  `gorm:"column:requester_id"`
	RecipientID   uuid.UUID  `gorm:"column:recipient_id"`
	Blocking      bool       `gorm:"column:blocking"`
	Status        string     `gorm:"column:status"`
	Answer        string     `gorm:"column:answer"`
	ResolvedBy    *uuid.UUID `gorm:"column:resolved_by"`
	ResolvedAt    *time.Time `gorm:"column:resolved_at"`
	CreatedAt     time.Time  `gorm:"column:created_at"`
	UpdatedAt     time.Time  `gorm:"column:updated_at"`
}

func (TaskRequest) TableName() string { return "work_requests" }

type TaskDetail struct {
	Plan               *TaskPlan            `json:"plan,omitempty"`
	Knowledge          []KnowledgeReference `json:"knowledge"`
	LastCheckpoint     *TaskEvent           `json:"last_checkpoint,omitempty"`
	EvaluationSourceID *uuid.UUID           `json:"evaluation_source_id,omitempty"`
	Check              *Check               `json:"check,omitempty"`
	Runs               []Run                `json:"runs"`
	Task               Task                 `json:"task"`
	Checklist          []ChecklistItem      `json:"checklist"`
	Dependencies       []Dependency         `json:"dependencies"`
	Requests           []TaskRequest        `json:"requests"`
	Activity           []TaskEvent          `json:"activity"`
}

type TaskActivityPage struct {
	Events     []TaskEvent `json:"events"`
	NextBefore *int64      `json:"next_before"`
}

type Goal struct {
	ReviewAgent        string
	ReviewMinutes      int
	ReviewNextAt       *time.Time
	ReviewCount        int
	ReviewLastTaskID   *uuid.UUID
	ID                 uuid.UUID  `gorm:"column:id;primaryKey"`
	ProjectID          uuid.UUID  `gorm:"column:project_id"`
	Title              string     `gorm:"column:title"`
	Description        string     `gorm:"column:description"`
	Outcome            string     `gorm:"column:outcome"`
	Status             string     `gorm:"column:status"`
	OwnerID            *uuid.UUID `gorm:"column:owner_id"`
	DueAt              *time.Time `gorm:"column:due_at"`
	Tags               []string   `gorm:"column:tags;type:jsonb;serializer:json"`
	Version            int        `gorm:"column:version"`
	CreatedBy          uuid.UUID  `gorm:"column:created_by"`
	CreatedAt          time.Time  `gorm:"column:created_at"`
	UpdatedAt          time.Time  `gorm:"column:updated_at"`
	TaskCount          int        `gorm:"column:task_count;->"`
	CompletedTaskCount int        `gorm:"column:completed_task_count;->"`
}

func (Goal) TableName() string { return "work_goals" }

type GoalReview struct {
	ID         uuid.UUID `gorm:"column:id;primaryKey"`
	ProjectID  uuid.UUID `gorm:"column:project_id"`
	GoalID     uuid.UUID `gorm:"column:goal_id"`
	ReviewerID uuid.UUID `gorm:"column:reviewer_id"`
	Assessment string    `gorm:"column:assessment"`
	Summary    string    `gorm:"column:summary"`
	NextAction string    `gorm:"column:next_action"`
	CreatedAt  time.Time `gorm:"column:created_at"`
}

func (GoalReview) TableName() string { return "work_goal_reviews" }

type GoalDetail struct {
	ReviewTaskIDs []uuid.UUID  `json:"review_task_ids"`
	Goal          Goal         `json:"goal"`
	Tasks         []Task       `json:"tasks"`
	Reviews       []GoalReview `json:"reviews"`
}

type KnowledgeEntry struct {
	ID           uuid.UUID  `gorm:"column:id;primaryKey"`
	ProjectID    uuid.UUID  `gorm:"column:project_id"`
	Title        string     `gorm:"column:title"`
	Body         string     `gorm:"column:body"`
	Tags         []string   `gorm:"column:tags;type:jsonb;serializer:json"`
	OwnerID      *uuid.UUID `gorm:"column:owner_id"`
	SourceTaskID *uuid.UUID `gorm:"column:source_task_id"`
	Version      int        `gorm:"column:version"`
	ArchivedAt   *time.Time `gorm:"column:archived_at"`
	CreatedBy    uuid.UUID  `gorm:"column:created_by"`
	UpdatedBy    uuid.UUID  `gorm:"column:updated_by"`
	CreatedAt    time.Time  `gorm:"column:created_at"`
	UpdatedAt    time.Time  `gorm:"column:updated_at"`
}

func (KnowledgeEntry) TableName() string { return "work_knowledge_entries" }

type KnowledgePage struct {
	Entries    []KnowledgeEntry `json:"entries"`
	NextCursor *uuid.UUID       `json:"next_cursor"`
}

type InboxRequest struct {
	TaskRequest
	ProjectName    string `gorm:"column:project_name"`
	TaskNumber     int64  `gorm:"column:task_number"`
	TaskTitle      string `gorm:"column:task_title"`
	TaskStatus     string `gorm:"column:task_status"`
	RequesterEmail string `gorm:"column:requester_email"`
}

type Inbox struct {
	UnreadUpdates int64          `json:"unread_updates"`
	Tasks         []Task         `json:"tasks"`
	Requests      []InboxRequest `json:"requests"`
	Goals         []Goal         `json:"goals"`
}
