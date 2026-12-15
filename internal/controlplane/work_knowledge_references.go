package controlplane

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/workboard"
)

func workKnowledgeReferenceResponse(ref workboard.KnowledgeReference) apigen.WorkKnowledgeReference {
	return apigen.WorkKnowledgeReference{
		Id: ref.ID, EntryId: ref.EntryID, EntryVersion: ref.EntryVersion, Title: ref.Title, Body: ref.Body,
		SourceTaskId: ref.SourceTaskID, CreatedBy: ref.CreatedBy, CreatedAt: ref.CreatedAt,
	}
}

func (h *handler) PinWorkKnowledge(c *gin.Context, projectID, taskID uuid.UUID) {
	var in apigen.PinWorkKnowledgeRequest
	actor, _, ok := h.runWriter(c, projectID, &in)
	if !ok {
		return
	}
	ref, err := h.workboard.PinKnowledge(c.Request.Context(), projectID, taskID, actor, workboard.PinKnowledgeInput{
		EntryID: in.EntryId, EntryVersion: in.EntryVersion, ExpectedVersion: in.ExpectedVersion,
	})
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusCreated, workKnowledgeReferenceResponse(ref))
}

func (h *handler) UnpinWorkKnowledge(c *gin.Context, projectID, taskID, referenceID uuid.UUID, params apigen.UnpinWorkKnowledgeParams) {
	user, _, member, ok := h.workProjectAccess(c, projectID)
	if !ok || !requireWorkWriter(c, member) || !h.workboardAvailable(c) {
		return
	}
	err := h.workboard.UnpinKnowledge(c.Request.Context(), projectID, taskID, uuid.MustParse(user.ID), referenceID, params.ExpectedVersion)
	if err != nil {
		h.workError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
