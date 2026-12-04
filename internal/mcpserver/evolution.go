package mcpserver

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/pkg/client"
)

type evolutionRunInput struct {
	ProjectID string `json:"project_id" jsonschema:"ID of the project"`
	RunID     string `json:"run_id" jsonschema:"ID of the evolution run"`
}

type createEvolutionRunInput struct {
	ProjectID            string   `json:"project_id" jsonschema:"ID of the project where the caller is an owner or developer"`
	Title                string   `json:"title" jsonschema:"Short title for the feature evolution analysis"`
	RepoURL              string   `json:"repo_url" jsonschema:"HTTPS or loopback HTTP Git repository URL"`
	FeatureQuery         string   `json:"feature_query,omitempty" jsonschema:"Target feature or topic to trace"`
	DefaultVerifyCommand []string `json:"default_verify_command,omitempty" jsonschema:"Optional default verification command argv"`
}

type searchEvolutionHistoryInput struct {
	ProjectID  string `json:"project_id" jsonschema:"ID of the project"`
	RunID      string `json:"run_id" jsonschema:"ID of the evolution run"`
	Query      string `json:"query,omitempty" jsonschema:"Case-insensitive substring to match commit messages"`
	PathFilter string `json:"path_filter,omitempty" jsonschema:"Optional relative repository path filter"`
	MaxCount   int    `json:"max_count,omitempty" jsonschema:"Maximum number of commits to return (1..100)"`
}

type checkoutEvolutionCommitInput struct {
	ProjectID string `json:"project_id" jsonschema:"ID of the project"`
	RunID     string `json:"run_id" jsonschema:"ID of the evolution run"`
	CommitRef string `json:"commit_ref" jsonschema:"Commit SHA or ref to checkout in an isolated worktree"`
}

type inspectEvolutionCommitInput struct {
	ProjectID string `json:"project_id" jsonschema:"ID of the project"`
	RunID     string `json:"run_id" jsonschema:"ID of the evolution run"`
	CommitRef string `json:"commit_ref" jsonschema:"Commit SHA or ref to inspect"`
	Path      string `json:"path,omitempty" jsonschema:"Optional relative file path; omit to list files"`
	BaseRef   string `json:"base_ref,omitempty" jsonschema:"Optional base commit ref to compute git diff"`
}

type verifyEvolutionCommitInput struct {
	ProjectID      string   `json:"project_id" jsonschema:"ID of the project"`
	RunID          string   `json:"run_id" jsonschema:"ID of the evolution run"`
	CommitRef      string   `json:"commit_ref" jsonschema:"Commit SHA or ref to verify"`
	Command        []string `json:"command,omitempty" jsonschema:"Command argv; defaults to run default_verify_command"`
	TimeoutSeconds int      `json:"timeout_seconds,omitempty" jsonschema:"Timeout in seconds (5..120)"`
}

type evolutionStageArg struct {
	StageKey string `json:"stage_key" jsonschema:"Unique key for this abstract stage"`
	Title    string `json:"title" jsonschema:"Short stage title"`
	Summary  string `json:"summary,omitempty" jsonschema:"What work was done in this stage"`
	Goal     string `json:"goal,omitempty" jsonschema:"Goal or constraint addressed by this stage"`
}

type evolutionCommitArg struct {
	CommitRef     string `json:"commit_ref" jsonschema:"Commit SHA or ref"`
	StageKey      string `json:"stage_key" jsonschema:"Abstract stage_key this commit belongs to"`
	Role          string `json:"role" jsonschema:"One of minimal_intro, evolution, current"`
	ChangeSummary string `json:"change_summary,omitempty" jsonschema:"Explanation of how this commit evolves the feature"`
}

type saveEvolutionGraphInput struct {
	ProjectID string               `json:"project_id" jsonschema:"ID of the project"`
	RunID     string               `json:"run_id" jsonschema:"ID of the evolution run"`
	Summary   string               `json:"summary,omitempty" jsonschema:"Overall summary of the feature evolution"`
	Status    string               `json:"status,omitempty" jsonschema:"Run status: in_progress, ready, or failed"`
	Stages    []evolutionStageArg  `json:"stages" jsonschema:"Ordered list of abstract stages"`
	Commits   []evolutionCommitArg `json:"commits" jsonschema:"Ordered list of commits mapped to stages"`
}

type evolutionRunSummaryOutput struct {
	ID                   string   `json:"id"`
	ProjectID            string   `json:"project_id"`
	Title                string   `json:"title"`
	RepoURL              string   `json:"repo_url"`
	FeatureQuery         string   `json:"feature_query"`
	DefaultVerifyCommand []string `json:"default_verify_command"`
	Source               string   `json:"source"`
	Status               string   `json:"status"`
	Summary              string   `json:"summary"`
	MirrorReady          bool     `json:"mirror_ready"`
	StageCount           int      `json:"stage_count"`
	CommitCount          int      `json:"commit_count"`
	ActiveCheckoutCount  int      `json:"active_checkout_count"`
	CreatedBy            string   `json:"created_by"`
	CreatedAt            string   `json:"created_at"`
	UpdatedAt            string   `json:"updated_at"`
}

type evolutionHistoryEntryOutput struct {
	CommitSHA    string `json:"commit_sha"`
	ShortSHA     string `json:"short_sha"`
	Subject      string `json:"subject"`
	Author       string `json:"author"`
	CommittedAt  string `json:"committed_at"`
	FilesChanged int    `json:"files_changed"`
	Insertions   int    `json:"insertions"`
	Deletions    int    `json:"deletions"`
}

type evolutionCheckoutOutput struct {
	ID        string  `json:"id"`
	ProjectID string  `json:"project_id"`
	RunID     string  `json:"run_id"`
	CommitSHA string  `json:"commit_sha"`
	ShortSHA  string  `json:"short_sha"`
	State     string  `json:"state"`
	CreatedAt string  `json:"created_at"`
	CleanedAt *string `json:"cleaned_at,omitempty"`
}

type evolutionInspectOutput struct {
	CommitSHA string   `json:"commit_sha"`
	Mode      string   `json:"mode"`
	Path      string   `json:"path,omitempty"`
	BaseSHA   string   `json:"base_sha,omitempty"`
	Files     []string `json:"files,omitempty"`
	Content   string   `json:"content,omitempty"`
	Truncated bool     `json:"truncated"`
}

type evolutionVerificationOutput struct {
	ID         string   `json:"id"`
	ProjectID  string   `json:"project_id"`
	RunID      string   `json:"run_id"`
	CommitSHA  string   `json:"commit_sha"`
	Command    []string `json:"command"`
	Status     string   `json:"status"`
	ExitCode   int      `json:"exit_code"`
	DurationMS int64    `json:"duration_ms"`
	Output     string   `json:"output"`
	Truncated  bool     `json:"truncated"`
	CreatedAt  string   `json:"created_at"`
}

type evolutionStageOutput struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	RunID     string `json:"run_id"`
	StageKey  string `json:"stage_key"`
	Ordinal   int    `json:"ordinal"`
	Title     string `json:"title"`
	Summary   string `json:"summary"`
	Goal      string `json:"goal"`
}

type evolutionDiffFileOutput struct {
	Path       string `json:"path"`
	Insertions int    `json:"insertions"`
	Deletions  int    `json:"deletions"`
}

type evolutionCommitOutput struct {
	ID                 string                       `json:"id"`
	ProjectID          string                       `json:"project_id"`
	RunID              string                       `json:"run_id"`
	Ordinal            int                          `json:"ordinal"`
	CommitSHA          string                       `json:"commit_sha"`
	ShortSHA           string                       `json:"short_sha"`
	StageKey           string                       `json:"stage_key"`
	Role               string                       `json:"role"`
	Subject            string                       `json:"subject"`
	Author             string                       `json:"author"`
	CommittedAt        *string                      `json:"committed_at,omitempty"`
	ChangeSummary      string                       `json:"change_summary"`
	FilesChanged       int                          `json:"files_changed"`
	Insertions         int                          `json:"insertions"`
	Deletions          int                          `json:"deletions"`
	DiffFiles          []evolutionDiffFileOutput    `json:"diff_files"`
	LatestVerification *evolutionVerificationOutput `json:"latest_verification,omitempty"`
}

type evolutionRunDetailOutput struct {
	Run           evolutionRunSummaryOutput     `json:"run"`
	Stages        []evolutionStageOutput        `json:"stages"`
	Commits       []evolutionCommitOutput       `json:"commits"`
	Checkouts     []evolutionCheckoutOutput     `json:"checkouts"`
	Verifications []evolutionVerificationOutput `json:"verifications"`
}

func mapEvolutionRunSummary(r apigen.EvolutionRunSummary) evolutionRunSummaryOutput {
	return evolutionRunSummaryOutput{
		ID: r.Id.String(), ProjectID: r.ProjectId.String(), Title: r.Title, RepoURL: r.RepoUrl,
		FeatureQuery: r.FeatureQuery, DefaultVerifyCommand: r.DefaultVerifyCommand,
		Source: r.Source, Status: r.Status, Summary: r.Summary, MirrorReady: r.MirrorReady,
		StageCount: r.StageCount, CommitCount: r.CommitCount, ActiveCheckoutCount: r.ActiveCheckoutCount,
		CreatedBy: r.CreatedBy.String(), CreatedAt: r.CreatedAt.UTC().Format(time.RFC3339), UpdatedAt: r.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func mapEvolutionCheckout(k apigen.EvolutionCheckout) evolutionCheckoutOutput {
	var cleanedAt *string
	if k.CleanedAt != nil {
		s := k.CleanedAt.UTC().Format(time.RFC3339)
		cleanedAt = &s
	}
	return evolutionCheckoutOutput{
		ID: k.Id.String(), ProjectID: k.ProjectId.String(), RunID: k.RunId.String(),
		CommitSHA: k.CommitSha, ShortSHA: k.ShortSha, State: k.State,
		CreatedAt: k.CreatedAt.UTC().Format(time.RFC3339), CleanedAt: cleanedAt,
	}
}

func mapEvolutionVerification(v apigen.EvolutionVerification) evolutionVerificationOutput {
	return evolutionVerificationOutput{
		ID: v.Id.String(), ProjectID: v.ProjectId.String(), RunID: v.RunId.String(),
		CommitSHA: v.CommitSha, Command: v.Command, Status: v.Status, ExitCode: v.ExitCode,
		DurationMS: v.DurationMs, Output: v.Output, Truncated: v.Truncated, CreatedAt: v.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func mapEvolutionRunDetail(d apigen.EvolutionRunDetail) evolutionRunDetailOutput {
	stages := make([]evolutionStageOutput, 0, len(d.Stages))
	for _, s := range d.Stages {
		stages = append(stages, evolutionStageOutput{
			ID: s.Id.String(), ProjectID: s.ProjectId.String(), RunID: s.RunId.String(),
			StageKey: s.StageKey, Ordinal: s.Ordinal, Title: s.Title, Summary: s.Summary, Goal: s.Goal,
		})
	}
	commits := make([]evolutionCommitOutput, 0, len(d.Commits))
	for _, cm := range d.Commits {
		diffs := make([]evolutionDiffFileOutput, 0, len(cm.DiffFiles))
		for _, df := range cm.DiffFiles {
			diffs = append(diffs, evolutionDiffFileOutput{Path: df.Path, Insertions: df.Insertions, Deletions: df.Deletions})
		}
		var committedAt *string
		if cm.CommittedAt != nil {
			s := cm.CommittedAt.UTC().Format(time.RFC3339)
			committedAt = &s
		}
		var lv *evolutionVerificationOutput
		if cm.LatestVerification != nil {
			mapped := mapEvolutionVerification(*cm.LatestVerification)
			lv = &mapped
		}
		commits = append(commits, evolutionCommitOutput{
			ID: cm.Id.String(), ProjectID: cm.ProjectId.String(), RunID: cm.RunId.String(),
			Ordinal: cm.Ordinal, CommitSHA: cm.CommitSha, ShortSHA: cm.ShortSha, StageKey: cm.StageKey,
			Role: cm.Role, Subject: cm.Subject, Author: cm.Author, CommittedAt: committedAt,
			ChangeSummary: cm.ChangeSummary, FilesChanged: cm.FilesChanged, Insertions: cm.Insertions, Deletions: cm.Deletions,
			DiffFiles: diffs, LatestVerification: lv,
		})
	}
	checkouts := make([]evolutionCheckoutOutput, 0, len(d.Checkouts))
	for _, k := range d.Checkouts {
		checkouts = append(checkouts, mapEvolutionCheckout(k))
	}
	verifications := make([]evolutionVerificationOutput, 0, len(d.Verifications))
	for _, v := range d.Verifications {
		verifications = append(verifications, mapEvolutionVerification(v))
	}
	return evolutionRunDetailOutput{
		Run: mapEvolutionRunSummary(d.Run), Stages: stages, Commits: commits, Checkouts: checkouts, Verifications: verifications,
	}
}

func parseEvolutionIDs(endpoint string, request *mcp.CallToolRequest, projectID, runID string) (*client.Client, uuid.UUID, uuid.UUID, error) {
	api, err := requestClient(endpoint, request)
	if err != nil {
		return nil, uuid.Nil, uuid.Nil, err
	}
	projectUUID, err := uuid.Parse(projectID)
	if err != nil || projectUUID == uuid.Nil {
		return nil, uuid.Nil, uuid.Nil, errors.New("project_id must be a nonzero UUID")
	}
	runUUID, err := uuid.Parse(runID)
	if err != nil || runUUID == uuid.Nil {
		return nil, uuid.Nil, uuid.Nil, errors.New("run_id must be a nonzero UUID")
	}
	return api, projectUUID, runUUID, nil
}

func optStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func registerEvolutionTools(server *mcp.Server, endpoint string) {
	mcp.AddTool(server, &mcp.Tool{
		Name: "list_evolution_runs", Description: "List feature evolution runs in a project visible to the caller.",
	}, func(ctx context.Context, request *mcp.CallToolRequest, input projectInput) (*mcp.CallToolResult, struct {
		Runs []evolutionRunSummaryOutput `json:"runs"`
	}, error) {
		var empty struct {
			Runs []evolutionRunSummaryOutput `json:"runs"`
		}
		api, err := requestClient(endpoint, request)
		if err != nil {
			return nil, empty, err
		}
		runs, err := api.ListEvolutionRuns(ctx, input.ProjectID)
		if err != nil {
			return nil, empty, err
		}
		out := make([]evolutionRunSummaryOutput, 0, len(runs))
		for _, r := range runs {
			out = append(out, mapEvolutionRunSummary(r))
		}
		empty.Runs = out
		return nil, empty, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name: "create_evolution_run", Description: "Create a feature evolution run directly from MCP and clone a managed Git mirror.",
	}, func(ctx context.Context, request *mcp.CallToolRequest, input createEvolutionRunInput) (*mcp.CallToolResult, evolutionRunSummaryOutput, error) {
		api, err := requestClient(endpoint, request)
		if err != nil {
			return nil, evolutionRunSummaryOutput{}, err
		}
		src := "mcp"
		body := apigen.CreateEvolutionRunRequest{Title: input.Title, RepoUrl: input.RepoURL, FeatureQuery: optStr(input.FeatureQuery), Source: &src}
		if len(input.DefaultVerifyCommand) > 0 {
			cmd := input.DefaultVerifyCommand
			body.DefaultVerifyCommand = &cmd
		}
		run, err := api.CreateEvolutionRun(ctx, input.ProjectID, body)
		if err != nil {
			return nil, evolutionRunSummaryOutput{}, err
		}
		return nil, mapEvolutionRunSummary(run), nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name: "get_evolution_run", Description: "Get full details of an evolution run including stages, commits, checkouts, and verification evidence.",
	}, func(ctx context.Context, request *mcp.CallToolRequest, input evolutionRunInput) (*mcp.CallToolResult, evolutionRunDetailOutput, error) {
		api, projectUUID, runUUID, err := parseEvolutionIDs(endpoint, request, input.ProjectID, input.RunID)
		if err != nil {
			return nil, evolutionRunDetailOutput{}, err
		}
		detail, err := api.GetEvolutionRun(ctx, projectUUID.String(), runUUID)
		if err != nil {
			return nil, evolutionRunDetailOutput{}, err
		}
		return nil, mapEvolutionRunDetail(detail), nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name: "search_evolution_history", Description: "Search Git commit history in the managed mirror to locate minimal introduction and evolution commits.",
	}, func(ctx context.Context, request *mcp.CallToolRequest, input searchEvolutionHistoryInput) (*mcp.CallToolResult, struct {
		Entries []evolutionHistoryEntryOutput `json:"entries"`
	}, error) {
		var empty struct {
			Entries []evolutionHistoryEntryOutput `json:"entries"`
		}
		api, projectUUID, runUUID, err := parseEvolutionIDs(endpoint, request, input.ProjectID, input.RunID)
		if err != nil {
			return nil, empty, err
		}
		req := apigen.EvolutionActionRequest{Action: "history", Query: optStr(input.Query), PathFilter: optStr(input.PathFilter)}
		if input.MaxCount > 0 {
			req.MaxCount = &input.MaxCount
		}
		res, err := api.RunEvolutionAction(ctx, projectUUID.String(), runUUID, req)
		if err != nil || res.History == nil {
			return nil, empty, err
		}
		out := make([]evolutionHistoryEntryOutput, 0, len(*res.History))
		for _, e := range *res.History {
			out = append(out, evolutionHistoryEntryOutput{
				CommitSHA: e.CommitSha, ShortSHA: e.ShortSha, Subject: e.Subject, Author: e.Author,
				CommittedAt: e.CommittedAt.UTC().Format(time.RFC3339), FilesChanged: e.FilesChanged, Insertions: e.Insertions, Deletions: e.Deletions,
			})
		}
		empty.Entries = out
		return nil, empty, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name: "checkout_evolution_commit", Description: "Checkout a historical commit into an isolated git worktree without affecting other commits.",
	}, func(ctx context.Context, request *mcp.CallToolRequest, input checkoutEvolutionCommitInput) (*mcp.CallToolResult, evolutionCheckoutOutput, error) {
		api, projectUUID, runUUID, err := parseEvolutionIDs(endpoint, request, input.ProjectID, input.RunID)
		if err != nil {
			return nil, evolutionCheckoutOutput{}, err
		}
		res, err := api.RunEvolutionAction(ctx, projectUUID.String(), runUUID, apigen.EvolutionActionRequest{Action: "checkout", CommitRef: &input.CommitRef})
		if err != nil || res.Checkout == nil {
			return nil, evolutionCheckoutOutput{}, err
		}
		return nil, mapEvolutionCheckout(*res.Checkout), nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name: "inspect_evolution_commit", Description: "Inspect files or diff of an isolated historical commit worktree.",
	}, func(ctx context.Context, request *mcp.CallToolRequest, input inspectEvolutionCommitInput) (*mcp.CallToolResult, evolutionInspectOutput, error) {
		api, projectUUID, runUUID, err := parseEvolutionIDs(endpoint, request, input.ProjectID, input.RunID)
		if err != nil {
			return nil, evolutionInspectOutput{}, err
		}
		res, err := api.RunEvolutionAction(ctx, projectUUID.String(), runUUID, apigen.EvolutionActionRequest{
			Action: "inspect", CommitRef: &input.CommitRef, Path: optStr(input.Path), BaseRef: optStr(input.BaseRef),
		})
		if err != nil || res.Inspect == nil {
			return nil, evolutionInspectOutput{}, err
		}
		ir := res.Inspect
		out := evolutionInspectOutput{CommitSHA: ir.CommitSha, Mode: ir.Mode, Truncated: ir.Truncated}
		if ir.Path != nil {
			out.Path = *ir.Path
		}
		if ir.BaseSha != nil {
			out.BaseSHA = *ir.BaseSha
		}
		if ir.Files != nil {
			out.Files = *ir.Files
		}
		if ir.Content != nil {
			out.Content = *ir.Content
		}
		return nil, out, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name: "verify_evolution_commit", Description: "Run a verification command inside an isolated historical commit worktree and record real exit code and output.",
	}, func(ctx context.Context, request *mcp.CallToolRequest, input verifyEvolutionCommitInput) (*mcp.CallToolResult, evolutionVerificationOutput, error) {
		api, projectUUID, runUUID, err := parseEvolutionIDs(endpoint, request, input.ProjectID, input.RunID)
		if err != nil {
			return nil, evolutionVerificationOutput{}, err
		}
		req := apigen.EvolutionActionRequest{Action: "verify", CommitRef: &input.CommitRef}
		if len(input.Command) > 0 {
			cmd := input.Command
			req.Command = &cmd
		}
		if input.TimeoutSeconds > 0 {
			req.TimeoutSeconds = &input.TimeoutSeconds
		}
		res, err := api.RunEvolutionAction(ctx, projectUUID.String(), runUUID, req)
		if err != nil || res.Verification == nil {
			return nil, evolutionVerificationOutput{}, err
		}
		return nil, mapEvolutionVerification(*res.Verification), nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name: "save_evolution_graph", Description: "Persist the dual-track evolution graph (abstract stages track + git commits track with 1-to-N mapping).",
	}, func(ctx context.Context, request *mcp.CallToolRequest, input saveEvolutionGraphInput) (*mcp.CallToolResult, evolutionRunDetailOutput, error) {
		api, projectUUID, runUUID, err := parseEvolutionIDs(endpoint, request, input.ProjectID, input.RunID)
		if err != nil {
			return nil, evolutionRunDetailOutput{}, err
		}
		stages := make([]apigen.EvolutionStageInput, 0, len(input.Stages))
		for _, st := range input.Stages {
			stages = append(stages, apigen.EvolutionStageInput{StageKey: st.StageKey, Title: st.Title, Summary: optStr(st.Summary), Goal: optStr(st.Goal)})
		}
		commits := make([]apigen.EvolutionCommitInput, 0, len(input.Commits))
		for _, cm := range input.Commits {
			commits = append(commits, apigen.EvolutionCommitInput{CommitRef: cm.CommitRef, StageKey: cm.StageKey, Role: cm.Role, ChangeSummary: optStr(cm.ChangeSummary)})
		}
		detail, err := api.SaveEvolutionGraph(ctx, projectUUID.String(), runUUID, apigen.SaveEvolutionGraphRequest{
			Summary: optStr(input.Summary), Status: optStr(input.Status), Stages: stages, Commits: commits,
		})
		if err != nil {
			return nil, evolutionRunDetailOutput{}, err
		}
		return nil, mapEvolutionRunDetail(detail), nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name: "cleanup_evolution_checkouts", Description: "Clean up all active isolated git worktrees for an evolution run.",
	}, func(ctx context.Context, request *mcp.CallToolRequest, input evolutionRunInput) (*mcp.CallToolResult, struct {
		RunID        string `json:"run_id"`
		CleanedCount int    `json:"cleaned_count"`
	}, error) {
		var empty struct {
			RunID        string `json:"run_id"`
			CleanedCount int    `json:"cleaned_count"`
		}
		api, projectUUID, runUUID, err := parseEvolutionIDs(endpoint, request, input.ProjectID, input.RunID)
		if err != nil {
			return nil, empty, err
		}
		res, err := api.RunEvolutionAction(ctx, projectUUID.String(), runUUID, apigen.EvolutionActionRequest{Action: "cleanup"})
		if err != nil || res.CleanedCount == nil {
			return nil, empty, err
		}
		empty.RunID = runUUID.String()
		empty.CleanedCount = *res.CleanedCount
		return nil, empty, nil
	})
}
