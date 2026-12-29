package controlplane

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/workboard"
)

func runResponse(run workboard.Run) apigen.WorkRun {
	return apigen.WorkRun{Id: run.ID, ProjectId: run.ProjectID, TaskId: run.TaskID, RequestedBy: run.RequestedBy, GitCommit: run.GitCommit,
		Agent: run.Agent, Attempt: run.Attempt, RetriesLeft: run.RetriesLeft, State: apigen.WorkRunState(run.State),
		Summary: run.Summary, CreatedAt: run.CreatedAt, StartedAt: run.StartedAt, FinishedAt: run.FinishedAt, LeaseUntil: run.LeaseUntil}
}

func runResponses(runs []workboard.Run) []apigen.WorkRun {
	result := make([]apigen.WorkRun, len(runs))
	for i, r := range runs {
		result[i] = runResponse(r)
	}
	return result
}

func (h *handler) ListWorkExecutors(c *gin.Context, projectID uuid.UUID) {
	user, _, member, ok := h.workProjectAccess(c, projectID)
	if !ok || !h.workboardAvailable(c) || !requireWorkWriter(c, member) {
		return
	}
	list, err := h.workboard.Executors(c.Request.Context(), projectID, uuid.MustParse(user.ID))
	if err != nil {
		h.workError(c, err)
		return
	}
	res := apigen.WorkExecutors{Executors: make([]apigen.WorkExecutor, 0, len(list))}
	for _, e := range list {
		res.Executors = append(res.Executors, apigen.WorkExecutor{
			Agent: e.Agent, LastSeenAt: e.LastSeenAt, Recent: e.Recent, Queued: e.Queued, Running: e.Running,
		})
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, res)
}

func (h *handler) runWriter(c *gin.Context, projectID uuid.UUID, body any) (uuid.UUID, string, bool) {
	user, _, member, ok := h.workProjectAccess(c, projectID)
	if !ok || !h.workboardAvailable(c) || !requireWorkWriter(c, member) || !decodeWorkBody(c, body) {
		return uuid.Nil, "", false
	}
	return uuid.MustParse(user.ID), member.Role, true
}

func (h *handler) ListWorkRuns(c *gin.Context, projectID uuid.UUID, params apigen.ListWorkRunsParams) {
	if _, _, _, ok := h.workProjectAccess(c, projectID); !ok || !h.workboardAvailable(c) {
		return
	}
	limit := 50
	if params.Limit != nil {
		limit = *params.Limit
		if limit <= 0 {
			c.JSON(http.StatusBadRequest, apigen.Error{Message: "每页至少读取一项执行记录"})
			return
		}
	}
	runs, before, err := h.workboard.ListRuns(c.Request.Context(), projectID, workboard.RunFilter{
		TaskID: params.TaskId, Before: params.Before, RequestedBy: params.RequestedBy, ActiveOnly: boolValue(params.ActiveOnly), Limit: limit,
	})
	if err != nil {
		h.workError(c, err)
		return
	}
	ids := make([]uuid.UUID, len(runs))
	for i := range runs {
		ids[i] = runs[i].TaskID
	}
	sources, ok := h.taskSources(c, projectID, ids)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, apigen.WorkRuns{Runs: runResponses(runs), NextBefore: before, Sources: sources})
}

func (h *handler) taskSources(c *gin.Context, projectID uuid.UUID, ids []uuid.UUID) (apigen.WorkTaskSources, bool) {
	items, err := h.workboard.TaskSources(c.Request.Context(), projectID, ids)
	if err != nil {
		h.workError(c, err)
		return nil, false
	}
	result := make(apigen.WorkTaskSources, len(items))
	for _, item := range items {
		result[item.ID.String()] = apigen.WorkTaskSource{Title: item.Title, Number: item.Number}
	}
	return result, true
}

func (h *handler) QueueWorkRun(c *gin.Context, projectID, taskID uuid.UUID) {
	var body apigen.QueueWorkRunRequest
	user, _, ok := h.runWriter(c, projectID, &body)
	if !ok {
		return
	}
	retries := 1
	if body.Retries != nil {
		retries = *body.Retries
	}
	run, err := h.workboard.Queue(c.Request.Context(), projectID, taskID, user, workboard.QueueInput{Agent: body.Agent, ExpectedVersion: body.ExpectedVersion, Retries: retries})
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusCreated, runResponse(run))
}

func (h *handler) ClaimWorkRun(c *gin.Context, projectID uuid.UUID) {
	var body apigen.ClaimWorkRunRequest
	user, role, ok := h.runWriter(c, projectID, &body)
	if !ok {
		return
	}
	claim, err := h.workboard.ClaimNext(c.Request.Context(), projectID, user, workboard.ClaimInput{
		Agent: body.Agent, PlanID: body.PlanId, PlansOnly: boolValue(body.PlansOnly),
	})
	if err != nil {
		h.workError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	if claim.Run.ID == uuid.Nil {
		c.JSON(http.StatusOK, apigen.WorkClaim{})
		return
	}
	run := runResponse(claim.Run)
	detail := workTaskDetailResponse(claim.Detail, role)
	c.JSON(http.StatusOK, apigen.WorkClaim{Run: &run, Detail: &detail, LeaseToken: &claim.Token})
}

func (h *handler) RenewWorkRun(c *gin.Context, projectID, runID uuid.UUID) {
	var body apigen.RenewWorkRunRequest
	user, _, ok := h.runWriter(c, projectID, &body)
	if !ok {
		return
	}
	run, err := h.workboard.Renew(c.Request.Context(), projectID, runID, user, stringValue(body.LeaseToken))
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusOK, runResponse(run))
}

func (h *handler) ReportWorkRun(c *gin.Context, projectID, runID uuid.UUID) {
	var body apigen.ReportWorkRunRequest
	user, _, ok := h.runWriter(c, projectID, &body)
	if !ok {
		return
	}
	in := workboard.ReportInput{ReplayKey: body.ReplayKey, Kind: string(body.Kind), Summary: body.Summary, Detail: stringValue(body.Detail), NextStep: stringValue(body.NextStep), RecipientID: body.RecipientId}
	if body.Options != nil {
		in.Options = *body.Options
	}
	if v := body.Verification; v != nil {
		if v.ExitCode == nil {
			c.JSON(http.StatusBadRequest, apigen.Error{Message: "验收记录缺少退出码"})
			return
		}
		in.Verification = &workboard.Verification{Name: v.Name, SHA256: v.Sha256, ExitCode: *v.ExitCode, InitialDigest: stringValue(v.InitialDigest), OutputResourceID: v.OutputResourceId, GitCommit: v.GitCommit}
	}
	event, err := h.workboard.Report(c.Request.Context(), projectID, runID, user, stringValue(body.LeaseToken), in)
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusOK, workTaskEventResponse(event))
}

func (h *handler) CancelWorkRun(c *gin.Context, projectID, runID uuid.UUID) {
	var body apigen.CancelWorkRunRequest
	user, role, ok := h.runWriter(c, projectID, &body)
	if !ok {
		return
	}
	run, err := h.workboard.Cancel(c.Request.Context(), projectID, runID, user, role == "owner", body.Reason)
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusOK, runResponse(run))
}
