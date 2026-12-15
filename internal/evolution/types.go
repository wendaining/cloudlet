package evolution

import (
	"errors"
	"time"
)

var (
	ErrInvalidInput        = errors.New("invalid evolution input")
	ErrNotFound            = errors.New("evolution resource not found")
	ErrGitUnavailable      = errors.New("git executable is not available")
	ErrGitOperation        = errors.New("git operation failed")
	ErrCommitNotFound      = errors.New("commit not found in repository")
	ErrVerifierUnavailable = errors.New("隔离验证环境不可用")
)

const (
	SourceWeb = "web"
	SourceMCP = "mcp"
	SourceAPI = "api"

	StatusPending    = "pending"
	StatusInProgress = "in_progress"
	StatusReady      = "ready"
	StatusFailed     = "failed"

	RoleMinimalIntro = "minimal_intro"
	RoleEvolution    = "evolution"
	RoleCurrent      = "current"

	CheckoutActive  = "active"
	CheckoutCleaned = "cleaned"

	VerificationPassed   = "passed"
	VerificationFailed   = "failed"
	VerificationTimedOut = "timed_out"
)

type DiffFileStat struct {
	Path       string `json:"path"`
	Insertions int    `json:"insertions"`
	Deletions  int    `json:"deletions"`
}

type RunSummary struct {
	ID                   string    `json:"id"`
	ProjectID            string    `json:"project_id"`
	Title                string    `json:"title"`
	RepoURL              string    `json:"repo_url"`
	FeatureQuery         string    `json:"feature_query"`
	DefaultVerifyCommand []string  `json:"default_verify_command"`
	Source               string    `json:"source"`
	Status               string    `json:"status"`
	Summary              string    `json:"summary"`
	MirrorReady          bool      `json:"mirror_ready"`
	StageCount           int       `json:"stage_count"`
	CommitCount          int       `json:"commit_count"`
	ActiveCheckoutCount  int       `json:"active_checkout_count"`
	CreatedBy            string    `json:"created_by"`
	CreatedAt            time.Time `json:"created_at"`
	UpdatedAt            time.Time `json:"updated_at"`
}

type Stage struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	RunID     string `json:"run_id"`
	StageKey  string `json:"stage_key"`
	Ordinal   int    `json:"ordinal"`
	Title     string `json:"title"`
	Summary   string `json:"summary"`
	Goal      string `json:"goal"`
}

type CommitNode struct {
	ID                 string         `json:"id"`
	ProjectID          string         `json:"project_id"`
	RunID              string         `json:"run_id"`
	Ordinal            int            `json:"ordinal"`
	CommitSHA          string         `json:"commit_sha"`
	ShortSHA           string         `json:"short_sha"`
	StageKey           string         `json:"stage_key"`
	Role               string         `json:"role"`
	Subject            string         `json:"subject"`
	Author             string         `json:"author"`
	CommittedAt        *time.Time     `json:"committed_at,omitempty"`
	ChangeSummary      string         `json:"change_summary"`
	FilesChanged       int            `json:"files_changed"`
	Insertions         int            `json:"insertions"`
	Deletions          int            `json:"deletions"`
	DiffFiles          []DiffFileStat `json:"diff_files"`
	LatestVerification *Verification  `json:"latest_verification,omitempty"`
}

type Checkout struct {
	ID          string     `json:"id"`
	ProjectID   string     `json:"project_id"`
	RunID       string     `json:"run_id"`
	CommitSHA   string     `json:"commit_sha"`
	ShortSHA    string     `json:"short_sha"`
	State       string     `json:"state"`
	CreatedAt   time.Time  `json:"created_at"`
	CleanedAt   *time.Time `json:"cleaned_at,omitempty"`
	worktreeRel string
}

type Verification struct {
	ID         string    `json:"id"`
	ProjectID  string    `json:"project_id"`
	RunID      string    `json:"run_id"`
	CommitSHA  string    `json:"commit_sha"`
	Command    []string  `json:"command"`
	Status     string    `json:"status"`
	ExitCode   int       `json:"exit_code"`
	DurationMS int64     `json:"duration_ms"`
	Output     string    `json:"output"`
	Truncated  bool      `json:"truncated"`
	CreatedAt  time.Time `json:"created_at"`
}

type RunDetail struct {
	Run           RunSummary     `json:"run"`
	Stages        []Stage        `json:"stages"`
	Commits       []CommitNode   `json:"commits"`
	Checkouts     []Checkout     `json:"checkouts"`
	Verifications []Verification `json:"verifications"`
}

type HistoryEntry struct {
	CommitSHA    string    `json:"commit_sha"`
	ShortSHA     string    `json:"short_sha"`
	Subject      string    `json:"subject"`
	Author       string    `json:"author"`
	CommittedAt  time.Time `json:"committed_at"`
	FilesChanged int       `json:"files_changed"`
	Insertions   int       `json:"insertions"`
	Deletions    int       `json:"deletions"`
}

type InspectResult struct {
	CommitSHA string   `json:"commit_sha"`
	Mode      string   `json:"mode"`
	Path      string   `json:"path,omitempty"`
	BaseSHA   string   `json:"base_sha,omitempty"`
	Files     []string `json:"files,omitempty"`
	Content   string   `json:"content,omitempty"`
	Truncated bool     `json:"truncated"`
}

type CleanupResult struct {
	RunID        string `json:"run_id"`
	CleanedCount int    `json:"cleaned_count"`
}

type CreateRunInput struct {
	Title                string
	RepoURL              string
	FeatureQuery         string
	DefaultVerifyCommand []string
	Source               string
	CreatedBy            string
}

type SearchHistoryInput struct {
	Query      string
	PathFilter string
	MaxCount   int
}

type InspectInput struct {
	CommitRef string
	Path      string
	BaseRef   string
}

type VerifyInput struct {
	CommitRef      string
	Command        []string
	TimeoutSeconds int
}

type StageInput struct {
	StageKey string
	Title    string
	Summary  string
	Goal     string
}

type CommitInput struct {
	CommitRef     string
	StageKey      string
	Role          string
	ChangeSummary string
}

type SaveGraphInput struct {
	Summary string
	Status  string
	Stages  []StageInput
	Commits []CommitInput
}
