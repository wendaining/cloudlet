package controlplane

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/workboard"
)

func evaluationResponse(e workboard.Evaluation) apigen.WorkEvaluation {
	result := apigen.WorkEvaluation{
		Id: e.ID, ProjectId: e.ProjectID, TaskId: e.TaskID,
		CreatedBy: e.CreatedBy, CreatedAt: e.CreatedAt,
		CorrectionEventId: e.CorrectionEventID, Correction: e.Correction,
		ResourceId: e.ResourceID, SiteName: e.SiteName, VersionId: e.VersionID,
		ArchiveDigest: e.ArchiveDigest, InitialDigest: e.InitialDigest,
		Instruction: e.Instruction, ExpectedText: e.ExpectedText,
		Trials: make([]apigen.WorkTrial, 0, len(e.Trials)),
	}
	for _, tr := range e.Trials {
		result.Trials = append(result.Trials, apigen.WorkTrial{
			TaskId: tr.TaskID, Variant: tr.Variant, Agent: tr.Agent, RunId: tr.RunID,
			OutputResourceId: tr.OutputResourceID, OutputVersionId: tr.OutputVersionID,
			OutputSite: tr.OutputSite, OutputDigest: tr.OutputDigest,
			Passed: tr.Passed, EvaluatedAt: tr.EvaluatedAt, State: tr.State,
		})
	}
	return result
}

func (h *handler) CreateWorkEvaluation(c *gin.Context, projectID, taskID uuid.UUID) {
	var body apigen.CreateWorkEvaluationRequest
	user, ok := h.resourceOwner(c, projectID, &body)
	if !ok {
		return
	}
	result, err := h.workboard.CreateEvaluation(c.Request.Context(), projectID, taskID, user, workboard.EvaluationInput{
		CorrectionEventID: body.CorrectionEventId, ResourceID: body.ResourceId,
		Instruction: body.Instruction, ExpectedText: body.ExpectedText,
	})
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusCreated, evaluationResponse(result))
}

func (h *handler) ListWorkEvaluations(c *gin.Context, projectID, taskID uuid.UUID) {
	if _, _, _, ok := h.workProjectAccess(c, projectID); !ok || !h.workboardAvailable(c) {
		return
	}
	rows, err := h.workboard.Evaluations(c.Request.Context(), projectID, &taskID, nil)
	if err != nil {
		h.workError(c, err)
		return
	}
	result := apigen.WorkEvaluations{Evaluations: make([]apigen.WorkEvaluation, len(rows))}
	for i, e := range rows {
		result.Evaluations[i] = evaluationResponse(e)
	}
	c.JSON(http.StatusOK, result)
}

func (h *handler) GetWorkEvaluation(c *gin.Context, projectID, evaluationID uuid.UUID) {
	if _, _, _, ok := h.workProjectAccess(c, projectID); !ok || !h.workboardAvailable(c) {
		return
	}
	rows, err := h.workboard.Evaluations(c.Request.Context(), projectID, nil, &evaluationID)
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusOK, evaluationResponse(rows[0]))
}
