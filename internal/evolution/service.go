package evolution

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/database"
	"gorm.io/gorm"
)

type Service struct {
	store        *database.Store
	storageDir   string
	repositories repositoryPolicy
	active       sync.Map
}

func NewService(store *database.Store, storageDir string, development bool, extraGitHosts []string) (*Service, error) {
	if store == nil || store.DB == nil {
		return nil, errors.New("evolution service requires a database store")
	}
	if !filepath.IsAbs(storageDir) {
		return nil, errors.New("evolution storage directory must be an absolute path")
	}
	policy, err := newRepositoryPolicy(development, extraGitHosts)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(storageDir, 0o700); err != nil {
		return nil, fmt.Errorf("create evolution storage directory: %w", err)
	}
	return &Service{store: store, storageDir: storageDir, repositories: policy}, nil
}

// A single controller owns the instance's checkout directory. Serialize
// access to one run without holding a database connection while Docker runs.
func (s *Service) lockRun(ctx context.Context, projectID, runID string) (func(), error) {
	if !canonicalUUID(projectID) || !canonicalUUID(runID) {
		return nil, ErrNotFound
	}
	key := projectID + "/" + runID
	for {
		done := make(chan struct{})
		previous, loaded := s.active.LoadOrStore(key, done)
		if !loaded {
			return func() { s.active.Delete(key); close(done) }, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-previous.(chan struct{}):
		}
	}
}

func canonicalUUID(raw string) bool {
	id, err := uuid.Parse(raw)
	return err == nil && id != uuid.Nil && raw == id.String()
}

type runRow struct {
	ID                   string    `gorm:"column:id"`
	ProjectID            string    `gorm:"column:project_id"`
	Title                string    `gorm:"column:title"`
	RepoURL              string    `gorm:"column:repo_url"`
	FeatureQuery         string    `gorm:"column:feature_query"`
	DefaultVerifyCommand []byte    `gorm:"column:default_verify_command"`
	Source               string    `gorm:"column:source"`
	Status               string    `gorm:"column:status"`
	Summary              string    `gorm:"column:summary"`
	MirrorReady          bool      `gorm:"column:mirror_ready"`
	StageCount           int       `gorm:"column:stage_count"`
	CommitCount          int       `gorm:"column:commit_count"`
	ActiveCheckoutCount  int       `gorm:"column:active_checkout_count"`
	CreatedBy            string    `gorm:"column:created_by"`
	CreatedAt            time.Time `gorm:"column:created_at"`
	UpdatedAt            time.Time `gorm:"column:updated_at"`
}

func (s *Service) runRootDir(projectID, runID string) string {
	return filepath.Join(s.storageDir, projectID, runID)
}

func (s *Service) mirrorDir(projectID, runID string) string {
	return filepath.Join(s.runRootDir(projectID, runID), "mirror.git")
}

func (s *Service) checkoutsRootDir(projectID, runID string) string {
	return filepath.Join(s.runRootDir(projectID, runID), "checkouts")
}

func (s *Service) tmpRootDir(projectID, runID string) string {
	return filepath.Join(s.runRootDir(projectID, runID), "tmp")
}

func (s *Service) ListRuns(ctx context.Context, projectID string) ([]RunSummary, error) {
	if !canonicalUUID(projectID) {
		return nil, ErrNotFound
	}
	var rows []runRow
	err := s.store.DB.WithContext(ctx).Raw(`
		SELECT r.id, r.project_id, r.title, r.repo_url, r.feature_query, r.default_verify_command,
		       r.source, r.status, r.summary, r.mirror_ready, r.created_by, r.created_at, r.updated_at,
		       (SELECT COUNT(*) FROM evolution_stages s WHERE s.run_id = r.id) AS stage_count,
		       (SELECT COUNT(*) FROM evolution_commits c WHERE c.run_id = r.id) AS commit_count,
		       (SELECT COUNT(*) FROM evolution_checkouts k WHERE k.run_id = r.id AND k.state = 'active') AS active_checkout_count
		FROM evolution_runs r
		WHERE r.project_id = ?
		ORDER BY r.created_at DESC, r.id DESC
	`, projectID).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]RunSummary, 0, len(rows))
	for _, row := range rows {
		summary, err := mapRunRow(row)
		if err != nil {
			return nil, err
		}
		out = append(out, summary)
	}
	return out, nil
}

func (s *Service) CreateRun(ctx context.Context, projectID string, input CreateRunInput) (RunSummary, error) {
	if !canonicalUUID(projectID) {
		return RunSummary{}, ErrNotFound
	}
	title := strings.TrimSpace(input.Title)
	if title == "" || utf8.RuneCountInString(title) > 120 || strings.ContainsRune(title, '\x00') {
		return RunSummary{}, fmt.Errorf("%w: 任务标题长度必须在 1 到 120 字符之间", ErrInvalidInput)
	}
	repoURL, err := s.repositories.repositoryURL(input.RepoURL)
	if err != nil {
		return RunSummary{}, err
	}
	featureQuery := strings.TrimSpace(input.FeatureQuery)
	if utf8.RuneCountInString(featureQuery) > 200 || strings.ContainsRune(featureQuery, '\x00') {
		return RunSummary{}, fmt.Errorf("%w: 功能主题描述过长或包含非法字符", ErrInvalidInput)
	}
	var verifyCmd []string
	if len(input.DefaultVerifyCommand) > 0 {
		verifyCmd, err = validateCommand(input.DefaultVerifyCommand)
		if err != nil {
			return RunSummary{}, err
		}
	} else {
		verifyCmd = []string{}
	}
	source := input.Source
	if source == "" {
		source = SourceAPI
	}
	switch source {
	case SourceWeb, SourceMCP, SourceAPI:
	default:
		return RunSummary{}, fmt.Errorf("%w: 无效的创建来源", ErrInvalidInput)
	}
	if !canonicalUUID(input.CreatedBy) {
		return RunSummary{}, fmt.Errorf("%w: 创建者标识无效", ErrInvalidInput)
	}

	runID := uuid.NewString()
	mirrorDir := s.mirrorDir(projectID, runID)
	cmdJSON, err := json.Marshal(verifyCmd)
	if err != nil {
		return RunSummary{}, err
	}
	if err := CloneMirror(ctx, repoURL, mirrorDir); err != nil {
		return RunSummary{}, errors.Join(err, os.RemoveAll(s.runRootDir(projectID, runID)))
	}
	now := time.Now().UTC()
	err = s.store.DB.WithContext(ctx).Exec(`
		INSERT INTO evolution_runs
			(id, project_id, title, repo_url, feature_query, default_verify_command, source, status, summary, mirror_ready, created_by, created_at, updated_at)
		VALUES
			(?, ?, ?, ?, ?, ?::jsonb, ?, ?, '', TRUE, ?, ?, ?)
	`, runID, projectID, title, repoURL, featureQuery, string(cmdJSON), source, StatusInProgress, input.CreatedBy, now, now).Error
	if err != nil {
		return RunSummary{}, errors.Join(err, os.RemoveAll(s.runRootDir(projectID, runID)))
	}
	return s.getRunSummary(ctx, projectID, runID)
}

func (s *Service) getRunSummary(ctx context.Context, projectID, runID string) (RunSummary, error) {
	if !canonicalUUID(projectID) || !canonicalUUID(runID) {
		return RunSummary{}, ErrNotFound
	}
	var row runRow
	res := s.store.DB.WithContext(ctx).Raw(`
		SELECT r.id, r.project_id, r.title, r.repo_url, r.feature_query, r.default_verify_command,
		       r.source, r.status, r.summary, r.mirror_ready, r.created_by, r.created_at, r.updated_at,
		       (SELECT COUNT(*) FROM evolution_stages s WHERE s.run_id = r.id) AS stage_count,
		       (SELECT COUNT(*) FROM evolution_commits c WHERE c.run_id = r.id) AS commit_count,
		       (SELECT COUNT(*) FROM evolution_checkouts k WHERE k.run_id = r.id AND k.state = 'active') AS active_checkout_count
		FROM evolution_runs r
		WHERE r.project_id = ? AND r.id = ?
	`, projectID, runID).Scan(&row)
	if res.Error != nil {
		return RunSummary{}, res.Error
	}
	if res.RowsAffected == 0 || row.ID == "" {
		return RunSummary{}, ErrNotFound
	}
	return mapRunRow(row)
}

func (s *Service) GetRun(ctx context.Context, projectID, runID string) (RunDetail, error) {
	var detail RunDetail
	err := s.store.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		view := Service{store: &database.Store{DB: tx}}
		var err error
		detail, err = view.getDetail(ctx, projectID, runID)
		return err
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	return detail, err
}

func (s *Service) getDetail(ctx context.Context, projectID, runID string) (RunDetail, error) {
	summary, err := s.getRunSummary(ctx, projectID, runID)
	if err != nil {
		return RunDetail{}, err
	}
	stages, err := s.listStages(ctx, projectID, runID)
	if err != nil {
		return RunDetail{}, err
	}
	commits, err := s.listCommits(ctx, projectID, runID)
	if err != nil {
		return RunDetail{}, err
	}
	checkouts, err := s.listCheckouts(ctx, projectID, runID)
	if err != nil {
		return RunDetail{}, err
	}
	verifications, err := s.listVerifications(ctx, projectID, runID)
	if err != nil {
		return RunDetail{}, err
	}
	latestByCommit := make(map[string]Verification, len(verifications))
	for _, v := range verifications {
		if _, exists := latestByCommit[v.CommitSHA]; !exists {
			latestByCommit[v.CommitSHA] = v
		}
	}
	for i := range commits {
		if v, ok := latestByCommit[commits[i].CommitSHA]; ok {
			vCopy := v
			commits[i].LatestVerification = &vCopy
		}
	}
	return RunDetail{
		Run:           summary,
		Stages:        stages,
		Commits:       commits,
		Checkouts:     checkouts,
		Verifications: verifications,
	}, nil
}

func (s *Service) DeleteRun(ctx context.Context, projectID, runID string) error {
	release, err := s.lockRun(ctx, projectID, runID)
	if err != nil {
		return err
	}
	defer release()
	if _, err := s.getRunSummary(ctx, projectID, runID); err != nil {
		return err
	}
	if err := s.store.DB.WithContext(ctx).Exec(`DELETE FROM evolution_runs WHERE project_id = ? AND id = ?`, projectID, runID).Error; err != nil {
		return err
	}
	return os.RemoveAll(s.runRootDir(projectID, runID))
}

func (s *Service) SearchHistory(ctx context.Context, projectID, runID string, input SearchHistoryInput) ([]HistoryEntry, error) {
	release, err := s.lockRun(ctx, projectID, runID)
	if err != nil {
		return nil, err
	}
	defer release()
	if _, err := s.getRunSummary(ctx, projectID, runID); err != nil {
		return nil, err
	}
	return SearchHistory(ctx, s.mirrorDir(projectID, runID), input.Query, input.PathFilter, input.MaxCount)
}

func (s *Service) CheckoutCommit(ctx context.Context, projectID, runID, commitRef string) (Checkout, error) {
	release, err := s.lockRun(ctx, projectID, runID)
	if err != nil {
		return Checkout{}, err
	}
	defer release()
	return s.checkout(ctx, projectID, runID, commitRef)
}

func (s *Service) checkout(ctx context.Context, projectID, runID, commitRef string) (Checkout, error) {
	if _, err := s.getRunSummary(ctx, projectID, runID); err != nil {
		return Checkout{}, err
	}
	mirrorDir := s.mirrorDir(projectID, runID)
	fullSHA, err := ResolveCommit(ctx, mirrorDir, commitRef)
	if err != nil {
		return Checkout{}, err
	}
	worktreeRel := filepath.ToSlash(filepath.Join("checkouts", fullSHA))
	worktreeDir := filepath.Join(s.runRootDir(projectID, runID), filepath.FromSlash(worktreeRel))
	if err := CheckoutWorktree(ctx, mirrorDir, worktreeDir, fullSHA); err != nil {
		return Checkout{}, err
	}
	now := time.Now().UTC()
	id := uuid.NewString()
	err = s.store.DB.WithContext(ctx).Exec(`
		INSERT INTO evolution_checkouts (id, project_id, run_id, commit_sha, worktree_rel, state, created_at, cleaned_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, NULL)
		ON CONFLICT (run_id, commit_sha) DO UPDATE
		SET worktree_rel = EXCLUDED.worktree_rel,
		    state = EXCLUDED.state,
		    created_at = CASE WHEN evolution_checkouts.state='cleaned' THEN EXCLUDED.created_at ELSE evolution_checkouts.created_at END,
		    cleaned_at = NULL
	`, id, projectID, runID, fullSHA, worktreeRel, CheckoutActive, now).Error
	if err != nil {
		return Checkout{}, err
	}
	return s.getCheckoutBySHA(ctx, projectID, runID, fullSHA)
}

func (s *Service) InspectCommit(ctx context.Context, projectID, runID string, input InspectInput) (InspectResult, error) {
	release, err := s.lockRun(ctx, projectID, runID)
	if err != nil {
		return InspectResult{}, err
	}
	defer release()
	if _, err := validateRelPath(input.Path); err != nil {
		return InspectResult{}, err
	}
	if input.BaseRef != "" {
		if _, err := s.getRunSummary(ctx, projectID, runID); err != nil {
			return InspectResult{}, err
		}
		if _, err := ResolveCommit(ctx, s.mirrorDir(projectID, runID), input.BaseRef); err != nil {
			return InspectResult{}, err
		}
	}
	checkout, err := s.checkout(ctx, projectID, runID, input.CommitRef)
	if err != nil {
		return InspectResult{}, err
	}
	mirrorDir := s.mirrorDir(projectID, runID)
	worktreeDir := filepath.Join(s.runRootDir(projectID, runID), filepath.FromSlash(checkout.worktreeRel))
	return InspectWorktree(ctx, mirrorDir, worktreeDir, checkout.CommitSHA, input.Path, input.BaseRef)
}

func (s *Service) VerifyCommit(ctx context.Context, projectID, runID string, input VerifyInput) (Verification, error) {
	release, err := s.lockRun(ctx, projectID, runID)
	if err != nil {
		return Verification{}, err
	}
	defer release()
	summary, err := s.getRunSummary(ctx, projectID, runID)
	if err != nil {
		return Verification{}, err
	}
	cmd := input.Command
	if len(cmd) == 0 {
		cmd = summary.DefaultVerifyCommand
	}
	if len(cmd) == 0 {
		return Verification{}, fmt.Errorf("%w: 未提供验证命令且任务未配置默认验证命令", ErrInvalidInput)
	}
	if _, _, err := verificationOptions(cmd, input.TimeoutSeconds); err != nil {
		return Verification{}, err
	}
	checkout, err := s.checkout(ctx, projectID, runID, input.CommitRef)
	if err != nil {
		return Verification{}, err
	}
	worktreeDir := filepath.Join(s.runRootDir(projectID, runID), filepath.FromSlash(checkout.worktreeRel))
	res, err := RunVerification(ctx, worktreeDir, s.tmpRootDir(projectID, runID), cmd, input.TimeoutSeconds)
	if err != nil {
		return Verification{}, err
	}
	cmdJSON, err := json.Marshal(cmd)
	if err != nil {
		return Verification{}, err
	}
	id := uuid.NewString()
	now := time.Now().UTC()
	err = s.store.DB.WithContext(ctx).Exec(`
		INSERT INTO evolution_verifications
			(id, project_id, run_id, commit_sha, command, status, exit_code, duration_ms, output, truncated, created_at)
		VALUES
			(?, ?, ?, ?, ?::jsonb, ?, ?, ?, ?, ?, ?)
	`, id, projectID, runID, checkout.CommitSHA, string(cmdJSON), res.Status, res.ExitCode, res.DurationMS, res.Output, res.Truncated, now).Error
	if err != nil {
		return Verification{}, err
	}
	return Verification{
		ID:         id,
		ProjectID:  projectID,
		RunID:      runID,
		CommitSHA:  checkout.CommitSHA,
		Command:    cmd,
		Status:     res.Status,
		ExitCode:   res.ExitCode,
		DurationMS: res.DurationMS,
		Output:     res.Output,
		Truncated:  res.Truncated,
		CreatedAt:  now,
	}, nil
}

func (s *Service) SaveGraph(ctx context.Context, projectID, runID string, input SaveGraphInput) (RunDetail, error) {
	release, err := s.lockRun(ctx, projectID, runID)
	if err != nil {
		return RunDetail{}, err
	}
	defer release()
	if _, err := s.getRunSummary(ctx, projectID, runID); err != nil {
		return RunDetail{}, err
	}
	if len(input.Stages) == 0 || len(input.Commits) == 0 {
		return RunDetail{}, fmt.Errorf("%w: 至少需要一个抽象阶段和一个提交节点", ErrInvalidInput)
	}
	status := strings.TrimSpace(input.Status)
	if status == "" {
		status = StatusReady
	}
	switch status {
	case StatusInProgress, StatusReady, StatusFailed:
	default:
		return RunDetail{}, fmt.Errorf("%w: 无效的任务状态", ErrInvalidInput)
	}

	stageKeys := make(map[string]struct{}, len(input.Stages))
	stages := make([]Stage, 0, len(input.Stages))
	for idx, st := range input.Stages {
		key := strings.TrimSpace(st.StageKey)
		title := strings.TrimSpace(st.Title)
		if key == "" || len(key) > 64 || title == "" || utf8.RuneCountInString(title) > 120 {
			return RunDetail{}, fmt.Errorf("%w: 阶段标识或标题无效", ErrInvalidInput)
		}
		if _, dup := stageKeys[key]; dup {
			return RunDetail{}, fmt.Errorf("%w: 阶段标识重复: %s", ErrInvalidInput, key)
		}
		stageKeys[key] = struct{}{}
		stages = append(stages, Stage{
			ID:        uuid.NewString(),
			ProjectID: projectID,
			RunID:     runID,
			StageKey:  key,
			Ordinal:   idx,
			Title:     title,
			Summary:   strings.TrimSpace(st.Summary),
			Goal:      strings.TrimSpace(st.Goal),
		})
	}

	mirrorDir := s.mirrorDir(projectID, runID)
	seenSHA := make(map[string]struct{}, len(input.Commits))
	commits := make([]CommitNode, 0, len(input.Commits))
	repo, err := openMirror(mirrorDir)
	if err != nil {
		return RunDetail{}, err
	}
	var previous *object.Commit
	for idx, c := range input.Commits {
		stageKey := strings.TrimSpace(c.StageKey)
		if _, ok := stageKeys[stageKey]; !ok {
			return RunDetail{}, fmt.Errorf("%w: 提交引用的阶段不存在: %s", ErrInvalidInput, stageKey)
		}
		role := strings.TrimSpace(c.Role)
		switch role {
		case RoleMinimalIntro, RoleEvolution, RoleCurrent:
		default:
			return RunDetail{}, fmt.Errorf("%w: 无效的提交角色: %s", ErrInvalidInput, role)
		}
		fullSHA, err := ResolveCommit(ctx, mirrorDir, c.CommitRef)
		if err != nil {
			return RunDetail{}, err
		}
		if _, dup := seenSHA[fullSHA]; dup {
			return RunDetail{}, fmt.Errorf("%w: 提交记录重复: %s", ErrInvalidInput, fullSHA)
		}
		seenSHA[fullSHA] = struct{}{}

		current, meta, err := commitInfo(repo, fullSHA)
		if err != nil {
			return RunDetail{}, err
		}
		stats, err := commitStats(ctx, previous, current)
		if err != nil {
			return RunDetail{}, err
		}
		previous = current
		committedAt := meta.CommittedAt
		commits = append(commits, CommitNode{
			ID:            uuid.NewString(),
			ProjectID:     projectID,
			RunID:         runID,
			Ordinal:       idx,
			CommitSHA:     fullSHA,
			ShortSHA:      meta.ShortSHA,
			StageKey:      stageKey,
			Role:          role,
			Subject:       meta.Subject,
			Author:        meta.Author,
			CommittedAt:   &committedAt,
			ChangeSummary: strings.TrimSpace(c.ChangeSummary),
			FilesChanged:  stats.files,
			Insertions:    stats.additions,
			Deletions:     stats.deletions,
			DiffFiles:     stats.details,
		})
	}

	summaryText := strings.TrimSpace(input.Summary)
	now := time.Now().UTC()
	err = s.store.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`DELETE FROM evolution_commits WHERE project_id = ? AND run_id = ?`, projectID, runID).Error; err != nil {
			return err
		}
		if err := tx.Exec(`DELETE FROM evolution_stages WHERE project_id = ? AND run_id = ?`, projectID, runID).Error; err != nil {
			return err
		}
		for _, st := range stages {
			if err := tx.Exec(`
				INSERT INTO evolution_stages (id, project_id, run_id, stage_key, ordinal, title, summary, goal)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			`, st.ID, st.ProjectID, st.RunID, st.StageKey, st.Ordinal, st.Title, st.Summary, st.Goal).Error; err != nil {
				return err
			}
		}
		for _, c := range commits {
			diffJSON, err := json.Marshal(c.DiffFiles)
			if err != nil {
				return err
			}
			if err := tx.Exec(`
				INSERT INTO evolution_commits
					(id, project_id, run_id, ordinal, commit_sha, short_sha, stage_key, role, subject, author, committed_at, change_summary, files_changed, insertions, deletions, diff_files)
				VALUES
					(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?::jsonb)
			`, c.ID, c.ProjectID, c.RunID, c.Ordinal, c.CommitSHA, c.ShortSHA, c.StageKey, c.Role, c.Subject, c.Author, c.CommittedAt, c.ChangeSummary, c.FilesChanged, c.Insertions, c.Deletions, string(diffJSON)).Error; err != nil {
				return err
			}
		}
		return tx.Exec(`
			UPDATE evolution_runs
			SET summary = ?, status = ?, updated_at = ?
			WHERE project_id = ? AND id = ?
		`, summaryText, status, now, projectID, runID).Error
	})
	if err != nil {
		return RunDetail{}, err
	}
	return s.GetRun(ctx, projectID, runID)
}

func (s *Service) CleanupCheckouts(ctx context.Context, projectID, runID string) (CleanupResult, error) {
	release, err := s.lockRun(ctx, projectID, runID)
	if err != nil {
		return CleanupResult{}, err
	}
	defer release()
	if _, err := s.getRunSummary(ctx, projectID, runID); err != nil {
		return CleanupResult{}, err
	}
	checkouts, err := s.listCheckouts(ctx, projectID, runID)
	if err != nil {
		return CleanupResult{}, err
	}
	mirrorDir := s.mirrorDir(projectID, runID)
	cleanedCount := 0
	now := time.Now().UTC()
	for _, k := range checkouts {
		if k.State != CheckoutActive {
			continue
		}
		worktreeDir := filepath.Join(s.runRootDir(projectID, runID), filepath.FromSlash(k.worktreeRel))
		if err := CleanupWorktree(ctx, mirrorDir, worktreeDir); err != nil {
			return CleanupResult{}, err
		}
		if err := s.store.DB.WithContext(ctx).Exec(`
			UPDATE evolution_checkouts
			SET state = ?, cleaned_at = ?
			WHERE project_id = ? AND run_id = ? AND id = ?
		`, CheckoutCleaned, now, projectID, runID, k.ID).Error; err != nil {
			return CleanupResult{}, err
		}
		cleanedCount++
	}
	if err := os.RemoveAll(s.checkoutsRootDir(projectID, runID)); err != nil {
		return CleanupResult{}, err
	}
	if err := os.RemoveAll(s.tmpRootDir(projectID, runID)); err != nil {
		return CleanupResult{}, err
	}
	return CleanupResult{RunID: runID, CleanedCount: cleanedCount}, nil
}

func mapRunRow(row runRow) (RunSummary, error) {
	cmd := make([]string, 0)
	if len(row.DefaultVerifyCommand) > 0 {
		if err := json.Unmarshal(row.DefaultVerifyCommand, &cmd); err != nil {
			return RunSummary{}, err
		}
	}
	return RunSummary{
		ID:                   row.ID,
		ProjectID:            row.ProjectID,
		Title:                row.Title,
		RepoURL:              row.RepoURL,
		FeatureQuery:         row.FeatureQuery,
		DefaultVerifyCommand: cmd,
		Source:               row.Source,
		Status:               row.Status,
		Summary:              row.Summary,
		MirrorReady:          row.MirrorReady,
		StageCount:           row.StageCount,
		CommitCount:          row.CommitCount,
		ActiveCheckoutCount:  row.ActiveCheckoutCount,
		CreatedBy:            row.CreatedBy,
		CreatedAt:            row.CreatedAt,
		UpdatedAt:            row.UpdatedAt,
	}, nil
}

func (s *Service) listStages(ctx context.Context, projectID, runID string) ([]Stage, error) {
	type stageRow struct {
		ID        string `gorm:"column:id"`
		ProjectID string `gorm:"column:project_id"`
		RunID     string `gorm:"column:run_id"`
		StageKey  string `gorm:"column:stage_key"`
		Ordinal   int    `gorm:"column:ordinal"`
		Title     string `gorm:"column:title"`
		Summary   string `gorm:"column:summary"`
		Goal      string `gorm:"column:goal"`
	}
	var rows []stageRow
	err := s.store.DB.WithContext(ctx).Raw(`
		SELECT id, project_id, run_id, stage_key, ordinal, title, summary, goal
		FROM evolution_stages
		WHERE project_id = ? AND run_id = ?
		ORDER BY ordinal ASC
	`, projectID, runID).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]Stage, 0, len(rows))
	for _, r := range rows {
		out = append(out, Stage(r))
	}
	return out, nil
}

func (s *Service) listCommits(ctx context.Context, projectID, runID string) ([]CommitNode, error) {
	type commitRow struct {
		ID            string     `gorm:"column:id"`
		ProjectID     string     `gorm:"column:project_id"`
		RunID         string     `gorm:"column:run_id"`
		Ordinal       int        `gorm:"column:ordinal"`
		CommitSHA     string     `gorm:"column:commit_sha"`
		ShortSHA      string     `gorm:"column:short_sha"`
		StageKey      string     `gorm:"column:stage_key"`
		Role          string     `gorm:"column:role"`
		Subject       string     `gorm:"column:subject"`
		Author        string     `gorm:"column:author"`
		CommittedAt   *time.Time `gorm:"column:committed_at"`
		ChangeSummary string     `gorm:"column:change_summary"`
		FilesChanged  int        `gorm:"column:files_changed"`
		Insertions    int        `gorm:"column:insertions"`
		Deletions     int        `gorm:"column:deletions"`
		DiffFiles     []byte     `gorm:"column:diff_files"`
	}
	var rows []commitRow
	err := s.store.DB.WithContext(ctx).Raw(`
		SELECT id, project_id, run_id, ordinal, commit_sha, short_sha, stage_key, role,
		       subject, author, committed_at, change_summary, files_changed, insertions, deletions, diff_files
		FROM evolution_commits
		WHERE project_id = ? AND run_id = ?
		ORDER BY ordinal ASC
	`, projectID, runID).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]CommitNode, 0, len(rows))
	for _, r := range rows {
		diffs := make([]DiffFileStat, 0)
		if len(r.DiffFiles) > 0 {
			if err := json.Unmarshal(r.DiffFiles, &diffs); err != nil {
				return nil, err
			}
		}
		out = append(out, CommitNode{
			ID:            r.ID,
			ProjectID:     r.ProjectID,
			RunID:         r.RunID,
			Ordinal:       r.Ordinal,
			CommitSHA:     r.CommitSHA,
			ShortSHA:      r.ShortSHA,
			StageKey:      r.StageKey,
			Role:          r.Role,
			Subject:       r.Subject,
			Author:        r.Author,
			CommittedAt:   r.CommittedAt,
			ChangeSummary: r.ChangeSummary,
			FilesChanged:  r.FilesChanged,
			Insertions:    r.Insertions,
			Deletions:     r.Deletions,
			DiffFiles:     diffs,
		})
	}
	return out, nil
}

type checkoutRow struct {
	ID          string     `gorm:"column:id"`
	ProjectID   string     `gorm:"column:project_id"`
	RunID       string     `gorm:"column:run_id"`
	CommitSHA   string     `gorm:"column:commit_sha"`
	WorktreeRel string     `gorm:"column:worktree_rel"`
	State       string     `gorm:"column:state"`
	CreatedAt   time.Time  `gorm:"column:created_at"`
	CleanedAt   *time.Time `gorm:"column:cleaned_at"`
}

func (s *Service) getCheckoutBySHA(ctx context.Context, projectID, runID, commitSHA string) (Checkout, error) {
	var row checkoutRow
	res := s.store.DB.WithContext(ctx).Raw(`
		SELECT id, project_id, run_id, commit_sha, worktree_rel, state, created_at, cleaned_at
		FROM evolution_checkouts
		WHERE project_id = ? AND run_id = ? AND commit_sha = ?
	`, projectID, runID, commitSHA).Scan(&row)
	if res.Error != nil {
		return Checkout{}, res.Error
	}
	if res.RowsAffected == 0 {
		return Checkout{}, ErrNotFound
	}
	return mapCheckoutRow(row), nil
}

func (s *Service) listCheckouts(ctx context.Context, projectID, runID string) ([]Checkout, error) {
	var rows []checkoutRow
	err := s.store.DB.WithContext(ctx).Raw(`
		SELECT id, project_id, run_id, commit_sha, worktree_rel, state, created_at, cleaned_at
		FROM evolution_checkouts
		WHERE project_id = ? AND run_id = ?
		ORDER BY created_at ASC
	`, projectID, runID).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]Checkout, 0, len(rows))
	for _, r := range rows {
		out = append(out, mapCheckoutRow(r))
	}
	return out, nil
}

func mapCheckoutRow(r checkoutRow) Checkout {
	shortSHA := r.CommitSHA
	if len(shortSHA) > 12 {
		shortSHA = shortSHA[:12]
	}
	return Checkout{
		ID:          r.ID,
		ProjectID:   r.ProjectID,
		RunID:       r.RunID,
		CommitSHA:   r.CommitSHA,
		ShortSHA:    shortSHA,
		State:       r.State,
		CreatedAt:   r.CreatedAt,
		CleanedAt:   r.CleanedAt,
		worktreeRel: r.WorktreeRel,
	}
}

func (s *Service) listVerifications(ctx context.Context, projectID, runID string) ([]Verification, error) {
	type verificationRow struct {
		ID         string    `gorm:"column:id"`
		ProjectID  string    `gorm:"column:project_id"`
		RunID      string    `gorm:"column:run_id"`
		CommitSHA  string    `gorm:"column:commit_sha"`
		Command    []byte    `gorm:"column:command"`
		Status     string    `gorm:"column:status"`
		ExitCode   int       `gorm:"column:exit_code"`
		DurationMS int64     `gorm:"column:duration_ms"`
		Output     string    `gorm:"column:output"`
		Truncated  bool      `gorm:"column:truncated"`
		CreatedAt  time.Time `gorm:"column:created_at"`
	}
	var rows []verificationRow
	err := s.store.DB.WithContext(ctx).Raw(`
		SELECT id, project_id, run_id, commit_sha, command, status, exit_code, duration_ms, output, truncated, created_at
		FROM evolution_verifications
		WHERE project_id = ? AND run_id = ?
		ORDER BY created_at DESC
	`, projectID, runID).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]Verification, 0, len(rows))
	for _, r := range rows {
		cmd := make([]string, 0)
		if len(r.Command) > 0 {
			if err := json.Unmarshal(r.Command, &cmd); err != nil {
				return nil, err
			}
		}
		out = append(out, Verification{
			ID:         r.ID,
			ProjectID:  r.ProjectID,
			RunID:      r.RunID,
			CommitSHA:  r.CommitSHA,
			Command:    cmd,
			Status:     r.Status,
			ExitCode:   r.ExitCode,
			DurationMS: r.DurationMS,
			Output:     r.Output,
			Truncated:  r.Truncated,
			CreatedAt:  r.CreatedAt,
		})
	}
	return out, nil
}
