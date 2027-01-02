package controlplane

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/workboard"
)

func checkResponse(item *workboard.Check) *apigen.WorkCheck {
	if item == nil {
		return nil
	}
	return &apigen.WorkCheck{
		RunId: item.RunID, Id: item.ID, ProjectId: item.ProjectID, TaskId: item.TaskID, ActorId: item.ActorID, CheckedAt: item.CheckedAt,
		Host: item.Host, Instance: item.Instance, SchemaVersion: item.SchemaVersion, Verifier: item.Verifier,
		SiteId: item.SiteID, SiteName: item.SiteName, VersionId: item.VersionID, Revision: item.Revision, ArtifactDigest: item.ArtifactDigest,
		RequirementDigest: item.RequirementDigest, ExpectedText: item.ExpectedText, StatusCode: item.StatusCode, ResponseDigest: item.ResponseDigest, Passed: item.Passed, Changes: item.Changes,
	}
}

func (h *handler) ListWorkChecks(c *gin.Context, projectID uuid.UUID, params apigen.ListWorkChecksParams) {
	if _, _, _, ok := h.workProjectAccess(c, projectID); !ok || !h.workboardAvailable(c) {
		return
	}
	limit := 50
	if params.Limit != nil {
		limit = *params.Limit
		if limit <= 0 {
			c.JSON(http.StatusBadRequest, apigen.Error{Message: "每页至少读取一项验收记录"})
			return
		}
	}
	checks, next, err := h.workboard.ListChecks(c.Request.Context(), projectID, params.TaskId, params.Before, limit)
	if err != nil {
		h.workError(c, err)
		return
	}
	ids := make([]uuid.UUID, len(checks))
	for i := range checks {
		ids[i] = checks[i].TaskID
	}
	sources, ok := h.taskSources(c, projectID, ids)
	if !ok {
		return
	}
	result := apigen.WorkChecks{Checks: make([]apigen.WorkCheck, len(checks)), NextBefore: next, Sources: sources}
	for i := range checks {
		result.Checks[i] = *checkResponse(&checks[i])
	}
	c.JSON(http.StatusOK, result)
}

func (h *handler) GetWorkCheckPage(c *gin.Context, projectID, checkID uuid.UUID) {
	if _, _, _, ok := h.workProjectAccess(c, projectID); !ok || !h.workboardAvailable(c) {
		return
	}
	page, err := h.workboard.CheckPage(c.Request.Context(), projectID, checkID)
	if err != nil {
		h.workError(c, err)
		return
	}
	// Serve immutable bytes under an opaque origin, with no script execution,
	// embedding, forms or requests for other resources on the management host.
	c.Header("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	c.Header("Cross-Origin-Opener-Policy", "same-origin")
	c.Header("Cross-Origin-Resource-Policy", "same-origin")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Cache-Control", "private, no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Data(http.StatusOK, "text/html; charset=utf-8", page)
}

func (h *handler) CheckWorkSite(c *gin.Context, projectID, taskID uuid.UUID) {
	var body apigen.CheckWorkSiteRequest
	actor, _, ok := h.runWriter(c, projectID, &body)
	if !ok || !h.staticSiteActivationAvailable(c) {
		return
	}
	check, err := h.workboard.CheckSite(c.Request.Context(), h.siteRoutes, h.config.GatewayAddress, projectID, taskID, actor, workboard.CheckInput{
		ExpectedVersion: body.ExpectedVersion, SiteName: body.SiteName, ExpectedText: body.ExpectedText,
		RunID: body.RunId, LeaseToken: stringValue(body.LeaseToken),
	})
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusCreated, checkResponse(&check))
}
