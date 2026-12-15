package controlplane

import (
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/workboard"
	"net/http"
)

func workResourceResponse(r workboard.Resource) apigen.WorkResource {
	loans := make([]apigen.WorkResourceLoan, 0, len(r.Loans))
	for _, l := range r.Loans {
		loans = append(loans, apigen.WorkResourceLoan{TaskId: l.TaskID, Reason: l.Reason, CreatedAt: l.CreatedAt})
	}
	return apigen.WorkResource{Id: r.ID, ProjectId: r.ProjectID, SourceTaskId: r.SourceTaskID, OwnerTaskId: r.OwnerTaskID, ActorId: r.ActorID, Kind: apigen.WorkResourceKind(r.Kind), Reference: r.Reference, Identity: r.Identity, Label: r.Label, Reason: r.Reason, Temporary: r.Temporary, State: r.State, Observed: r.Observed, Version: r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Loans: loans}
}

func (h *handler) ListWorkResources(c *gin.Context, projectID uuid.UUID, params apigen.ListWorkResourcesParams) {
	if _, _, _, ok := h.workProjectAccess(c, projectID); !ok || !h.workboardAvailable(c) {
		return
	}
	resources, err := h.workboard.ListResources(c.Request.Context(), projectID, params.TaskId)
	if err != nil {
		h.workError(c, err)
		return
	}
	result := apigen.WorkResources{Resources: make([]apigen.WorkResource, len(resources))}
	for i, r := range resources {
		result.Resources[i] = workResourceResponse(r)
	}
	c.JSON(http.StatusOK, result)
}

func (h *handler) resourceOwner(c *gin.Context, projectID uuid.UUID, body any) (uuid.UUID, bool) {
	user, _, member, ok := h.workProjectAccess(c, projectID)
	if !ok || !h.workboardAvailable(c) {
		return uuid.Nil, false
	}
	if member.Role != "owner" {
		c.JSON(http.StatusForbidden, apigen.Error{Message: "只有项目所有者可以变更资源归属"})
		return uuid.Nil, false
	}
	if !decodeWorkBody(c, body) {
		return uuid.Nil, false
	}
	return uuid.MustParse(user.ID), true
}

func (h *handler) AttachWorkResource(c *gin.Context, projectID, taskID uuid.UUID) {
	var body apigen.AttachWorkResourceRequest
	user, ok := h.resourceOwner(c, projectID, &body)
	if !ok {
		return
	}
	r, err := h.workboard.Attach(c.Request.Context(), projectID, taskID, user, workboard.AttachInput{Kind: string(body.Kind), Reference: body.Reference, Reason: body.Reason, Temporary: boolValue(body.Temporary)})
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusCreated, workResourceResponse(r))
}

func (h *handler) ManageWorkResource(c *gin.Context, projectID, resourceID uuid.UUID) {
	var body apigen.ManageWorkResourceRequest
	user, ok := h.resourceOwner(c, projectID, &body)
	if !ok {
		return
	}
	r, err := h.workboard.ManageResource(c.Request.Context(), projectID, resourceID, user, workboard.ResourceChange{Action: string(body.Action), ExpectedVersion: body.ExpectedVersion, TaskID: body.TaskId, Reason: body.Reason})
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusOK, workResourceResponse(r))
}
