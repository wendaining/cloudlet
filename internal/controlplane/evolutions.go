package controlplane

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/evolution"
)

func (h *handler) evolutionAvailable(c *gin.Context) bool {
	if !h.databaseAvailable(c) {
		return false
	}
	if h.evolutions == nil {
		c.JSON(http.StatusServiceUnavailable, apigen.Error{Message: "功能演化服务未配置"})
		return false
	}
	return true
}

func (h *handler) evolutionError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, evolution.ErrInvalidInput), errors.Is(err, evolution.ErrCommitNotFound):
		c.JSON(http.StatusBadRequest, apigen.Error{Message: err.Error()})
	case errors.Is(err, evolution.ErrNotFound):
		c.JSON(http.StatusNotFound, apigen.Error{Message: err.Error()})
	case errors.Is(err, evolution.ErrGitUnavailable):
		c.JSON(http.StatusServiceUnavailable, apigen.Error{Message: "Git 运行时不可用"})
	case errors.Is(err, evolution.ErrGitOperation):
		c.JSON(http.StatusBadRequest, apigen.Error{Message: err.Error()})
	default:
		h.failure(c, err)
	}
}

func decodeEvolutionJSON(c *gin.Context, dst any, maxBytes int64) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		c.JSON(http.StatusBadRequest, apigen.Error{Message: "请求格式无效"})
		return false
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		c.JSON(http.StatusBadRequest, apigen.Error{Message: "请求包含多余内容"})
		return false
	}
	return true
}

func canWriteEvolution(role string) bool {
	return role == "owner" || role == "developer"
}

func (h *handler) ListEvolutionRuns(c *gin.Context, projectID string) {
	if !h.evolutionAvailable(c) {
		return
	}
	_, normalizedID, _, ok := h.projectAccess(c, projectID)
	if !ok {
		return
	}
	runs, err := h.evolutions.ListRuns(c.Request.Context(), normalizedID)
	if err != nil {
		h.evolutionError(c, err)
		return
	}
	resp := make([]apigen.EvolutionRunSummary, 0, len(runs))
	for _, r := range runs {
		resp = append(resp, evolutionRunSummaryResponse(r))
	}
	c.JSON(http.StatusOK, resp)
}

func (h *handler) CreateEvolutionRun(c *gin.Context, projectID string) {
	if !h.evolutionAvailable(c) {
		return
	}
	user, normalizedID, member, ok := h.projectAccess(c, projectID)
	if !ok {
		return
	}
	if !canWriteEvolution(member.Role) {
		c.JSON(http.StatusForbidden, apigen.Error{Message: "只读成员不能创建功能演化任务"})
		return
	}
	var body apigen.CreateEvolutionRunRequest
	if !decodeEvolutionJSON(c, &body, 16<<10) {
		return
	}
	var featureQuery string
	if body.FeatureQuery != nil {
		featureQuery = *body.FeatureQuery
	}
	var verifyCmd []string
	if body.DefaultVerifyCommand != nil {
		verifyCmd = *body.DefaultVerifyCommand
	}
	source := evolution.SourceAPI
	if body.Source != nil {
		source = string(*body.Source)
	}
	run, err := h.evolutions.CreateRun(c.Request.Context(), normalizedID, evolution.CreateRunInput{
		Title:                body.Title,
		RepoURL:              body.RepoUrl,
		FeatureQuery:         featureQuery,
		DefaultVerifyCommand: verifyCmd,
		Source:               source,
		CreatedBy:            user.ID,
	})
	if err != nil {
		h.evolutionError(c, err)
		return
	}
	c.JSON(http.StatusCreated, evolutionRunSummaryResponse(run))
}

func (h *handler) GetEvolutionRun(c *gin.Context, projectID, runID string) {
	if !h.evolutionAvailable(c) {
		return
	}
	_, normalizedID, _, ok := h.projectAccess(c, projectID)
	if !ok {
		return
	}
	detail, err := h.evolutions.GetRun(c.Request.Context(), normalizedID, runID)
	if err != nil {
		h.evolutionError(c, err)
		return
	}
	c.JSON(http.StatusOK, evolutionRunDetailResponse(detail))
}

func (h *handler) DeleteEvolutionRun(c *gin.Context, projectID, runID string) {
	if !h.evolutionAvailable(c) {
		return
	}
	_, normalizedID, member, ok := h.projectAccess(c, projectID)
	if !ok {
		return
	}
	if !canWriteEvolution(member.Role) {
		c.JSON(http.StatusForbidden, apigen.Error{Message: "只读成员不能删除功能演化任务"})
		return
	}
	if err := h.evolutions.DeleteRun(c.Request.Context(), normalizedID, runID); err != nil {
		h.evolutionError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handler) SearchEvolutionHistory(c *gin.Context, projectID, runID string) {
	if !h.evolutionAvailable(c) {
		return
	}
	_, normalizedID, _, ok := h.projectAccess(c, projectID)
	if !ok {
		return
	}
	var body apigen.QueryEvolutionHistoryRequest
	if !decodeEvolutionJSON(c, &body, 8<<10) {
		return
	}
	var query, pathFilter string
	var maxCount int
	if body.Query != nil {
		query = *body.Query
	}
	if body.PathFilter != nil {
		pathFilter = *body.PathFilter
	}
	if body.MaxCount != nil {
		maxCount = *body.MaxCount
	}
	entries, err := h.evolutions.SearchHistory(c.Request.Context(), normalizedID, runID, evolution.SearchHistoryInput{
		Query:      query,
		PathFilter: pathFilter,
		MaxCount:   maxCount,
	})
	if err != nil {
		h.evolutionError(c, err)
		return
	}
	resp := make([]apigen.EvolutionHistoryEntry, 0, len(entries))
	for _, e := range entries {
		resp = append(resp, apigen.EvolutionHistoryEntry{
			CommitSha:    e.CommitSHA,
			ShortSha:     e.ShortSHA,
			Subject:      e.Subject,
			Author:       e.Author,
			CommittedAt:  e.CommittedAt,
			FilesChanged: e.FilesChanged,
			Insertions:   e.Insertions,
			Deletions:    e.Deletions,
		})
	}
	c.JSON(http.StatusOK, resp)
}

func (h *handler) CheckoutEvolutionCommit(c *gin.Context, projectID, runID string) {
	if !h.evolutionAvailable(c) {
		return
	}
	_, normalizedID, member, ok := h.projectAccess(c, projectID)
	if !ok {
		return
	}
	if !canWriteEvolution(member.Role) {
		c.JSON(http.StatusForbidden, apigen.Error{Message: "只读成员不能检出历史提交"})
		return
	}
	var body apigen.CheckoutEvolutionCommitRequest
	if !decodeEvolutionJSON(c, &body, 4<<10) {
		return
	}
	checkout, err := h.evolutions.CheckoutCommit(c.Request.Context(), normalizedID, runID, body.CommitRef)
	if err != nil {
		h.evolutionError(c, err)
		return
	}
	c.JSON(http.StatusOK, evolutionCheckoutResponse(checkout))
}

func (h *handler) InspectEvolutionCommit(c *gin.Context, projectID, runID string) {
	if !h.evolutionAvailable(c) {
		return
	}
	_, normalizedID, member, ok := h.projectAccess(c, projectID)
	if !ok {
		return
	}
	if !canWriteEvolution(member.Role) {
		c.JSON(http.StatusForbidden, apigen.Error{Message: "只读成员不能检出或查看工作区"})
		return
	}
	var body apigen.InspectEvolutionCommitRequest
	if !decodeEvolutionJSON(c, &body, 8<<10) {
		return
	}
	var relPath, baseRef string
	if body.Path != nil {
		relPath = *body.Path
	}
	if body.BaseRef != nil {
		baseRef = *body.BaseRef
	}
	res, err := h.evolutions.InspectCommit(c.Request.Context(), normalizedID, runID, evolution.InspectInput{
		CommitRef: body.CommitRef,
		Path:      relPath,
		BaseRef:   baseRef,
	})
	if err != nil {
		h.evolutionError(c, err)
		return
	}
	resp := apigen.EvolutionInspectResult{
		CommitSha: res.CommitSHA,
		Mode:      apigen.EvolutionInspectResultMode(res.Mode),
		Truncated: res.Truncated,
	}
	if res.Path != "" {
		resp.Path = &res.Path
	}
	if res.BaseSHA != "" {
		resp.BaseSha = &res.BaseSHA
	}
	if len(res.Files) > 0 {
		files := res.Files
		resp.Files = &files
	}
	if res.Content != "" {
		content := res.Content
		resp.Content = &content
	}
	c.JSON(http.StatusOK, resp)
}

func (h *handler) VerifyEvolutionCommit(c *gin.Context, projectID, runID string) {
	if !h.evolutionAvailable(c) {
		return
	}
	_, normalizedID, member, ok := h.projectAccess(c, projectID)
	if !ok {
		return
	}
	if !canWriteEvolution(member.Role) {
		c.JSON(http.StatusForbidden, apigen.Error{Message: "只读成员不能执行验证命令"})
		return
	}
	var body apigen.VerifyEvolutionCommitRequest
	if !decodeEvolutionJSON(c, &body, 16<<10) {
		return
	}
	var cmd []string
	if body.Command != nil {
		cmd = *body.Command
	}
	var timeoutSeconds int
	if body.TimeoutSeconds != nil {
		timeoutSeconds = *body.TimeoutSeconds
	}
	verification, err := h.evolutions.VerifyCommit(c.Request.Context(), normalizedID, runID, evolution.VerifyInput{
		CommitRef:      body.CommitRef,
		Command:        cmd,
		TimeoutSeconds: timeoutSeconds,
	})
	if err != nil {
		h.evolutionError(c, err)
		return
	}
	c.JSON(http.StatusOK, evolutionVerificationResponse(verification))
}

func (h *handler) SaveEvolutionGraph(c *gin.Context, projectID, runID string) {
	if !h.evolutionAvailable(c) {
		return
	}
	_, normalizedID, member, ok := h.projectAccess(c, projectID)
	if !ok {
		return
	}
	if !canWriteEvolution(member.Role) {
		c.JSON(http.StatusForbidden, apigen.Error{Message: "只读成员不能保存演化图"})
		return
	}
	var body apigen.SaveEvolutionGraphRequest
	if !decodeEvolutionJSON(c, &body, 256<<10) {
		return
	}
	stages := make([]evolution.StageInput, 0, len(body.Stages))
	for _, st := range body.Stages {
		var summary, goal string
		if st.Summary != nil {
			summary = *st.Summary
		}
		if st.Goal != nil {
			goal = *st.Goal
		}
		stages = append(stages, evolution.StageInput{
			StageKey: st.StageKey,
			Title:    st.Title,
			Summary:  summary,
			Goal:     goal,
		})
	}
	commits := make([]evolution.CommitInput, 0, len(body.Commits))
	for _, cm := range body.Commits {
		var changeSummary string
		if cm.ChangeSummary != nil {
			changeSummary = *cm.ChangeSummary
		}
		commits = append(commits, evolution.CommitInput{
			CommitRef:     cm.CommitRef,
			StageKey:      cm.StageKey,
			Role:          string(cm.Role),
			ChangeSummary: changeSummary,
		})
	}
	var summaryText, status string
	if body.Summary != nil {
		summaryText = *body.Summary
	}
	if body.Status != nil {
		status = *body.Status
	}
	detail, err := h.evolutions.SaveGraph(c.Request.Context(), normalizedID, runID, evolution.SaveGraphInput{
		Summary: summaryText,
		Status:  status,
		Stages:  stages,
		Commits: commits,
	})
	if err != nil {
		h.evolutionError(c, err)
		return
	}
	c.JSON(http.StatusOK, evolutionRunDetailResponse(detail))
}

func (h *handler) CleanupEvolutionCheckouts(c *gin.Context, projectID, runID string) {
	if !h.evolutionAvailable(c) {
		return
	}
	_, normalizedID, member, ok := h.projectAccess(c, projectID)
	if !ok {
		return
	}
	if !canWriteEvolution(member.Role) {
		c.JSON(http.StatusForbidden, apigen.Error{Message: "只读成员不能清理检出工作区"})
		return
	}
	res, err := h.evolutions.CleanupCheckouts(c.Request.Context(), normalizedID, runID)
	if err != nil {
		h.evolutionError(c, err)
		return
	}
	c.JSON(http.StatusOK, apigen.EvolutionCleanupResult{
		RunId:        uuid.MustParse(res.RunID),
		CleanedCount: res.CleanedCount,
	})
}

func evolutionRunSummaryResponse(r evolution.RunSummary) apigen.EvolutionRunSummary {
	return apigen.EvolutionRunSummary{
		Id:                   uuid.MustParse(r.ID),
		ProjectId:            uuid.MustParse(r.ProjectID),
		Title:                r.Title,
		RepoUrl:              r.RepoURL,
		FeatureQuery:         r.FeatureQuery,
		DefaultVerifyCommand: r.DefaultVerifyCommand,
		Source:               apigen.EvolutionRunSummarySource(r.Source),
		Status:               r.Status,
		Summary:              r.Summary,
		MirrorReady:          r.MirrorReady,
		StageCount:           r.StageCount,
		CommitCount:          r.CommitCount,
		ActiveCheckoutCount:  r.ActiveCheckoutCount,
		CreatedBy:            uuid.MustParse(r.CreatedBy),
		CreatedAt:            r.CreatedAt,
		UpdatedAt:            r.UpdatedAt,
	}
}

func evolutionVerificationResponse(v evolution.Verification) apigen.EvolutionVerification {
	return apigen.EvolutionVerification{
		Id:         uuid.MustParse(v.ID),
		ProjectId:  uuid.MustParse(v.ProjectID),
		RunId:      uuid.MustParse(v.RunID),
		CommitSha:  v.CommitSHA,
		Command:    v.Command,
		Status:     apigen.EvolutionVerificationStatus(v.Status),
		ExitCode:   v.ExitCode,
		DurationMs: v.DurationMS,
		Output:     v.Output,
		Truncated:  v.Truncated,
		CreatedAt:  v.CreatedAt,
	}
}

func evolutionCheckoutResponse(k evolution.Checkout) apigen.EvolutionCheckout {
	return apigen.EvolutionCheckout{
		Id:        uuid.MustParse(k.ID),
		ProjectId: uuid.MustParse(k.ProjectID),
		RunId:     uuid.MustParse(k.RunID),
		CommitSha: k.CommitSHA,
		ShortSha:  k.ShortSHA,
		State:     apigen.EvolutionCheckoutState(k.State),
		CreatedAt: k.CreatedAt,
		CleanedAt: k.CleanedAt,
	}
}

func evolutionRunDetailResponse(d evolution.RunDetail) apigen.EvolutionRunDetail {
	stages := make([]apigen.EvolutionStage, 0, len(d.Stages))
	for _, s := range d.Stages {
		stages = append(stages, apigen.EvolutionStage{
			Id:        uuid.MustParse(s.ID),
			ProjectId: uuid.MustParse(s.ProjectID),
			RunId:     uuid.MustParse(s.RunID),
			StageKey:  s.StageKey,
			Ordinal:   s.Ordinal,
			Title:     s.Title,
			Summary:   s.Summary,
			Goal:      s.Goal,
		})
	}
	commits := make([]apigen.EvolutionCommit, 0, len(d.Commits))
	for _, cm := range d.Commits {
		diffs := make([]apigen.EvolutionDiffFile, 0, len(cm.DiffFiles))
		for _, df := range cm.DiffFiles {
			diffs = append(diffs, apigen.EvolutionDiffFile{
				Path:       df.Path,
				Insertions: df.Insertions,
				Deletions:  df.Deletions,
			})
		}
		item := apigen.EvolutionCommit{
			Id:            uuid.MustParse(cm.ID),
			ProjectId:     uuid.MustParse(cm.ProjectID),
			RunId:         uuid.MustParse(cm.RunID),
			Ordinal:       cm.Ordinal,
			CommitSha:     cm.CommitSHA,
			ShortSha:      cm.ShortSHA,
			StageKey:      cm.StageKey,
			Role:          apigen.EvolutionCommitRole(cm.Role),
			Subject:       cm.Subject,
			Author:        cm.Author,
			CommittedAt:   cm.CommittedAt,
			ChangeSummary: cm.ChangeSummary,
			FilesChanged:  cm.FilesChanged,
			Insertions:    cm.Insertions,
			Deletions:     cm.Deletions,
			DiffFiles:     diffs,
		}
		if cm.LatestVerification != nil {
			lv := evolutionVerificationResponse(*cm.LatestVerification)
			item.LatestVerification = &lv
		}
		commits = append(commits, item)
	}
	checkouts := make([]apigen.EvolutionCheckout, 0, len(d.Checkouts))
	for _, k := range d.Checkouts {
		checkouts = append(checkouts, evolutionCheckoutResponse(k))
	}
	verifications := make([]apigen.EvolutionVerification, 0, len(d.Verifications))
	for _, v := range d.Verifications {
		verifications = append(verifications, evolutionVerificationResponse(v))
	}
	return apigen.EvolutionRunDetail{
		Run:           evolutionRunSummaryResponse(d.Run),
		Stages:        stages,
		Commits:       commits,
		Checkouts:     checkouts,
		Verifications: verifications,
	}
}
