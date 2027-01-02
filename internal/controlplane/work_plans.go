package controlplane

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/workboard"
)

func (h *handler) ListWorkPlans(c *gin.Context, projectID uuid.UUID, params apigen.ListWorkPlansParams) {
	if _, _, _, ok := h.workProjectAccess(c, projectID); !ok || !h.workboardAvailable(c) {
		return
	}
	limit := 0
	if params.Limit != nil {
		limit = *params.Limit
		if limit < 1 {
			c.JSON(http.StatusBadRequest, apigen.Error{Message: "每页至少显示一个任务组"})
			return
		}
	}
	plans, next, err := h.workboard.ListPlans(c.Request.Context(), projectID, params.Before, limit)
	if err != nil {
		h.workError(c, err)
		return
	}
	page := apigen.WorkPlanPage{NextBefore: next, Plans: make([]apigen.WorkPlan, len(plans))}
	for i, plan := range plans {
		page.Plans[i] = planResponse(plan)
	}
	c.JSON(http.StatusOK, page)
}

func (h *handler) CreateWorkPlan(c *gin.Context, projectID uuid.UUID) {
	var body apigen.CreateWorkPlanRequest
	actor, _, ok := h.runWriter(c, projectID, &body)
	if !ok {
		return
	}
	input := workboard.CreatePlanInput{
		RequestID: body.RequestId, Title: body.Title, Instructions: stringValue(body.Instructions),
		Agents: body.Agents, MaxParallel: body.MaxParallel, Paused: boolValue(body.Paused),
		Tasks: make([]workboard.PlanTaskInput, len(body.Tasks)),
	}
	for i, item := range body.Tasks {
		node := workboard.PlanTaskInput{
			AssigneeID: item.AssigneeId, Key: item.Key, TaskID: item.TaskId, Title: stringValue(item.Title), Description: stringValue(item.Description),
			Agent: stringValue(item.Agent), Review: boolValue(item.Review),
		}
		if item.Priority != nil {
			node.Priority = string(*item.Priority)
		}
		if item.ExpectedVersion != nil {
			node.ExpectedVersion = *item.ExpectedVersion
		}
		if item.DependsOn != nil {
			node.DependsOn = *item.DependsOn
		}
		input.Tasks[i] = node
	}
	plan, err := h.workboard.CreatePlan(c.Request.Context(), projectID, actor, input)
	if err != nil {
		h.workError(c, err)
		return
	}
	h.writePlan(c, projectID, plan.ID, http.StatusCreated)
}

func (h *handler) GetWorkPlan(c *gin.Context, projectID, planID uuid.UUID) {
	if _, _, _, ok := h.workProjectAccess(c, projectID); !ok || !h.workboardAvailable(c) {
		return
	}
	h.writePlan(c, projectID, planID, http.StatusOK)
}

func (h *handler) UpdateWorkPlan(c *gin.Context, projectID, planID uuid.UUID) {
	var body apigen.UpdateWorkPlanRequest
	actor, _, ok := h.runWriter(c, projectID, &body)
	if !ok {
		return
	}
	input := workboard.UpdatePlanInput{ExpectedVersion: body.ExpectedVersion, MaxParallel: body.MaxParallel}
	if body.State != nil {
		input.State = string(*body.State)
	}
	if _, err := h.workboard.UpdatePlan(c.Request.Context(), projectID, planID, actor, input); err != nil {
		h.workError(c, err)
		return
	}
	h.writePlan(c, projectID, planID, http.StatusOK)
}

func planResponse(plan workboard.PlanSummary) apigen.WorkPlan {
	return apigen.WorkPlan{
		Id: plan.ID, ProjectId: plan.ProjectID, Title: plan.Title, Instructions: plan.Instructions,
		CreatedBy: plan.CreatedBy, CreatedAt: plan.CreatedAt, UpdatedAt: plan.UpdatedAt, Version: plan.Version,
		State: apigen.WorkPlanState(plan.State), Agents: plan.Agents, MaxParallel: plan.MaxParallel,
		TaskCount: plan.TaskCount, RunningCount: plan.RunningCount, DoneCount: plan.DoneCount,
	}
}

func (h *handler) writePlan(c *gin.Context, projectID, planID uuid.UUID, status int) {
	detail, err := h.workboard.GetPlan(c.Request.Context(), projectID, planID)
	if err != nil {
		h.workError(c, err)
		return
	}
	reply := apigen.WorkPlanDetail{Plan: planResponse(detail.Plan), Nodes: make([]apigen.WorkPlanNode, len(detail.Nodes))}
	for i, item := range detail.Nodes {
		node := apigen.WorkPlanNode{
			AssigneeId: item.AssigneeID, AcceptedAt: item.AcceptedAt, Key: item.TaskKey, Agent: item.Agent, Review: item.Review, Task: workTaskResponse(item.Task),
			Blockers: make([]apigen.WorkPlanBlocker, len(item.Blockers)),
			Requests: make([]apigen.WorkRequest, len(item.Requests)),
		}
		if item.Run != nil {
			node.Run = new(runResponse(*item.Run))
		}
		for j, d := range item.Blockers {
			node.Blockers[j] = apigen.WorkPlanBlocker{Id: d.ID, Number: d.Number, Title: d.Title, Status: apigen.WorkTaskStatus(d.Status)}
		}
		for j, r := range item.Requests {
			node.Requests[j] = workRequestResponse(r)
		}
		reply.Nodes[i] = node
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(status, reply)
}
