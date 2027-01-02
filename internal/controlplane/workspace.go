package controlplane

import (
	"encoding/json"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/workboard"
	"net/http"
)

func recordResponse(r workboard.Record) apigen.WorkspaceRecord {
	out := apigen.WorkspaceRecord{Id: r.ID, RunId: r.RunID, Agent: r.Agent, CreatedAt: r.CreatedAt, Commit: r.CommitSHA, VerifiedAt: r.VerifiedAt, Event: apigen.WorkspaceEvent{Kind: r.Event.Kind, Thread: r.Event.Thread, Parent: r.Event.Parent, Target: r.Event.Target, Summary: r.Event.Summary, Detail: r.Event.Detail}}
	if r.Parents != nil {
		out.Parents = &r.Parents
	}
	if r.Screenshot != "" {
		out.Screenshot = &r.Screenshot
	}
	return out
}

func (h *handler) GetTaskWorkspace(c *gin.Context, project, task uuid.UUID) {
	user, _, _, ok := h.workProjectAccess(c, project)
	if !ok || !h.workboardAvailable(c) {
		return
	}
	records, err := h.workboard.Records(c.Request.Context(), project, task, uuid.MustParse(user.ID))
	if err != nil {
		h.workError(c, err)
		return
	}
	view := apigen.TaskWorkspace{Records: make([]apigen.WorkspaceRecord, 0, len(records))}
	for _, r := range records {
		view.Records = append(view.Records, recordResponse(r))
	}
	c.Header("Cache-Control", "private, no-store")
	c.JSON(http.StatusOK, view)
}

func (h *handler) RecordWorkspaceItem(c *gin.Context, project, task uuid.UUID) {
	user, _, member, ok := h.workProjectAccess(c, project)
	var body apigen.WorkspaceSubmission
	if !ok || !h.workboardAvailable(c) || !requireWorkWriter(c, member) || !decodeWorkLimit(c, &body, 2*workboard.MaxArchive+workRequestLimit) {
		return
	}
	in := workboard.Submission{ID: body.Id, RunID: body.RunId, Token: stringValue(body.LeaseToken), Readers: body.Readers, Event: workboard.RecordEvent{Kind: body.Event.Kind, Thread: body.Event.Thread, Parent: body.Event.Parent, Target: body.Event.Target, Summary: body.Event.Summary, Detail: body.Event.Detail}, Commit: body.Commit, ExpectedHead: body.ExpectedHead}
	if body.Parents != nil {
		in.Parents = *body.Parents
	}
	if body.Archive != nil {
		in.Archive = &workboard.Archive{Files: body.Archive.Files, Diff: body.Archive.Diff}
	}
	record, err := h.workboard.SaveRecord(c.Request.Context(), project, task, uuid.MustParse(user.ID), in)
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusOK, recordResponse(record))
}

func (h *handler) readWorkspaceRecord(c *gin.Context, project, task, id uuid.UUID) (workboard.Record, bool) {
	user, _, _, ok := h.workProjectAccess(c, project)
	if !ok || !h.workboardAvailable(c) {
		return workboard.Record{}, false
	}
	r, err := h.workboard.ReadRecord(c.Request.Context(), project, task, id, uuid.MustParse(user.ID))
	if err != nil {
		h.workError(c, err)
		return workboard.Record{}, false
	}
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	return r, true
}
func (h *handler) GetWorkspaceFiles(c *gin.Context, project, task, id uuid.UUID) {
	r, ok := h.readWorkspaceRecord(c, project, task, id)
	if !ok {
		return
	}
	data, err := h.workboard.ReadArtifact(r.Digest)
	if err != nil {
		h.workError(c, err)
		return
	}
	c.Data(http.StatusOK, "application/json", data)
}
func (h *handler) GetWorkspaceScreenshot(c *gin.Context, project, task, id uuid.UUID) {
	r, ok := h.readWorkspaceRecord(c, project, task, id)
	if !ok {
		return
	}
	data, err := h.workboard.ReadArtifact(r.Screenshot)
	if err != nil {
		h.workError(c, err)
		return
	}
	c.Data(http.StatusOK, "image/png", data)
}
func (h *handler) VerifyWorkspacePage(c *gin.Context, project, task, id uuid.UUID) {
	var input apigen.WorkspacePageCheck
	actor, _, ok := h.runWriter(c, project, &input)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	record, err := h.workboard.ReadRecord(ctx, project, task, id, actor)
	if err != nil {
		h.workError(c, err)
		return
	}
	if err := h.workboard.CheckRecordHead(ctx, record); err != nil {
		h.workError(c, err)
		return
	}
	data, err := h.workboard.ReadArtifact(record.Digest)
	if err != nil {
		h.workError(c, err)
		return
	}
	var archive apigen.WorkspaceFiles
	if err := json.Unmarshal(data, &archive); err != nil {
		h.failure(c, err)
		return
	}
	html := archive.Files["index.html"]
	if html == "" {
		c.JSON(http.StatusConflict, apigen.Error{Message: "该版本没有可预览的 index.html"})
		return
	}
	shot, err := h.captureWorkspacePage(ctx, record, html, input.Vote)
	if err != nil {
		h.workError(c, err)
		return
	}
	updated, err := h.workboard.AttachCapture(ctx, record, actor, shot, input.Vote)
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusOK, recordResponse(updated))
}
