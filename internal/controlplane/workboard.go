package controlplane

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/workboard"
)

const workRequestLimit = 256 << 10

func (h *handler) workboardAvailable(c *gin.Context) bool {
	if !h.databaseAvailable(c) {
		return false
	}
	if h.workboard == nil {
		c.JSON(http.StatusServiceUnavailable, apigen.Error{Message: "任务板未配置"})
		return false
	}
	return true
}

func (h *handler) workProjectAccess(c *gin.Context, projectID uuid.UUID) (database.User, string, database.ProjectMember, bool) {
	return h.projectAccess(c, projectID.String())
}

func requireWorkWriter(c *gin.Context, member database.ProjectMember) bool {
	if member.Role == "owner" || member.Role == "developer" {
		return true
	}
	c.JSON(http.StatusForbidden, apigen.Error{Message: "只有项目所有者或开发者可以修改任务板"})
	return false
}

func decodeWorkBody(c *gin.Context, target any) bool {
	return decodeWorkLimit(c, target, workRequestLimit)
}
func decodeWorkLimit(c *gin.Context, target any, limit int64) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		c.JSON(http.StatusBadRequest, apigen.Error{Message: "任务板请求格式无效"})
		return false
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		c.JSON(http.StatusBadRequest, apigen.Error{Message: "任务板请求格式无效"})
		return false
	}
	return true
}

func (h *handler) workError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, workboard.ErrInvalidInput):
		c.JSON(http.StatusBadRequest, apigen.Error{Message: err.Error()})
	case errors.Is(err, workboard.ErrForbidden):
		c.JSON(http.StatusForbidden, apigen.Error{Message: err.Error()})
	case errors.Is(err, workboard.ErrNotFound):
		c.JSON(http.StatusNotFound, apigen.Error{Message: "任务板记录不存在或没有访问权限"})
	case errors.Is(err, workboard.ErrConflict):
		c.JSON(http.StatusConflict, apigen.Error{Message: err.Error()})
	case errors.Is(err, workboard.ErrInvalidTransition):
		c.JSON(http.StatusConflict, apigen.Error{Message: err.Error()})
	case errors.Is(err, workboard.ErrDependencyCycle):
		c.JSON(http.StatusConflict, apigen.Error{Message: err.Error()})
	default:
		h.failure(c, err)
	}
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func boolValue(value *bool) bool {
	return value != nil && *value
}

func (h *handler) GetWorkInbox(c *gin.Context) {
	user, ok := h.currentUser(c)
	if !ok || !h.workboardAvailable(c) {
		return
	}
	inbox, err := h.workboard.Inbox(c.Request.Context(), uuid.MustParse(user.ID))
	if err != nil {
		h.workError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, workInboxResponse(inbox))
}

func (h *handler) ListWorkTasks(c *gin.Context, projectID uuid.UUID, params apigen.ListWorkTasksParams) {
	user, _, member, ok := h.workProjectAccess(c, projectID)
	if !ok || !h.workboardAvailable(c) || boolValue(params.PlanCandidate) && !requireWorkWriter(c, member) {
		return
	}
	filter := workboard.ListTasksFilter{
		PlanCandidate: boolValue(params.PlanCandidate),
		OwnerID:       params.OwnerId, Mine: boolValue(params.Mine), Unassigned: boolValue(params.Unassigned),
		Tag: stringValue(params.Tag), Query: stringValue(params.Q), Trial: params.Trial,
	}
	if params.Status != nil {
		filter.Status = string(*params.Status)
	}
	if params.Priority != nil {
		filter.Priority = string(*params.Priority)
	}
	if params.Before != nil {
		filter.Before = *params.Before
	}
	if params.Limit != nil {
		filter.Limit = *params.Limit
	}
	tasks, next, err := h.workboard.ListTasks(c.Request.Context(), projectID, uuid.MustParse(user.ID), filter)
	if err != nil {
		h.workError(c, err)
		return
	}
	response := make([]apigen.WorkTask, 0, len(tasks))
	for _, task := range tasks {
		response = append(response, workTaskResponse(task))
	}
	c.JSON(http.StatusOK, apigen.WorkTaskPage{Tasks: response, NextBefore: next})
}

func (h *handler) CreateWorkTask(c *gin.Context, projectID uuid.UUID) {
	user, _, member, ok := h.workProjectAccess(c, projectID)
	if !ok || !requireWorkWriter(c, member) || !h.workboardAvailable(c) {
		return
	}
	var body apigen.CreateWorkTaskRequest
	if !decodeWorkBody(c, &body) {
		return
	}
	input := workboard.CreateTaskInput{
		Title: body.Title, OwnerID: body.OwnerId, ReviewerID: body.ReviewerId,
		DueAt: body.DueAt, EtaAt: body.EtaAt,
	}
	if body.Description != nil {
		input.Description = *body.Description
	}
	if body.NextStep != nil {
		input.NextStep = *body.NextStep
	}
	if body.Priority != nil {
		input.Priority = string(*body.Priority)
	}
	if body.Tags != nil {
		input.Tags = *body.Tags
	}
	task, err := h.workboard.CreateTask(c.Request.Context(), projectID, uuid.MustParse(user.ID), input)
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusCreated, workTaskResponse(task))
}

func (h *handler) GetWorkTask(c *gin.Context, projectID, taskID uuid.UUID) {
	_, _, member, ok := h.workProjectAccess(c, projectID)
	if !ok || !h.workboardAvailable(c) {
		return
	}
	detail, err := h.workboard.GetTask(c.Request.Context(), projectID, taskID)
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusOK, workTaskDetailResponse(detail, member.Role))
}

func (h *handler) UpdateWorkTask(c *gin.Context, projectID, taskID uuid.UUID) {
	user, _, member, ok := h.workProjectAccess(c, projectID)
	if !ok || !requireWorkWriter(c, member) || !h.workboardAvailable(c) {
		return
	}
	var body apigen.UpdateWorkTaskRequest
	if !decodeWorkBody(c, &body) {
		return
	}
	input := workboard.UpdateTaskInput{
		ExpectedVersion: body.ExpectedVersion, Title: body.Title, Description: body.Description,
		NextStep: body.NextStep, OwnerID: body.OwnerId, ClearOwner: boolValue(body.ClearOwner),
		ReviewerID: body.ReviewerId, ClearReviewer: boolValue(body.ClearReviewer), DueAt: body.DueAt,
		ClearDueAt: boolValue(body.ClearDueAt), EtaAt: body.EtaAt, ClearEtaAt: boolValue(body.ClearEtaAt),
		Tags: body.Tags,
	}
	if body.Priority != nil {
		priority := string(*body.Priority)
		input.Priority = &priority
	}
	task, err := h.workboard.UpdateTask(c.Request.Context(), projectID, taskID, uuid.MustParse(user.ID), input)
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusOK, workTaskResponse(task))
}

func (h *handler) TransitionWorkTask(c *gin.Context, projectID, taskID uuid.UUID) {
	user, _, member, ok := h.workProjectAccess(c, projectID)
	if !ok || !requireWorkWriter(c, member) || !h.workboardAvailable(c) {
		return
	}
	var body apigen.TransitionWorkTaskRequest
	if !decodeWorkBody(c, &body) {
		return
	}
	input := workboard.TransitionInput{
		Action: string(body.Action), ExpectedVersion: body.ExpectedVersion, Note: stringValue(body.Note),
		NextStep: stringValue(body.NextStep), WaitingReason: stringValue(body.WaitingReason),
		Outcome: stringValue(body.Outcome), ClosedReason: stringValue(body.ClosedReason),
		ParkedUntil: body.ParkedUntil, ReviewerID: body.ReviewerId,
	}
	task, err := h.workboard.TransitionTask(c.Request.Context(), projectID, taskID, uuid.MustParse(user.ID), input)
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusOK, workTaskResponse(task))
}

func (h *handler) ListWorkTaskActivity(c *gin.Context, projectID, taskID uuid.UUID, params apigen.ListWorkTaskActivityParams) {
	_, _, _, ok := h.workProjectAccess(c, projectID)
	if !ok || !h.workboardAvailable(c) {
		return
	}
	var before int64
	var limit int
	if params.Before != nil {
		before = *params.Before
	}
	if params.Limit != nil {
		limit = *params.Limit
	}
	page, err := h.workboard.ListTaskActivity(c.Request.Context(), projectID, taskID, before, limit)
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusOK, workTaskActivityPageResponse(page))
}

func (h *handler) AddWorkTaskActivity(c *gin.Context, projectID, taskID uuid.UUID) {
	user, _, member, ok := h.workProjectAccess(c, projectID)
	if !ok || !requireWorkWriter(c, member) || !h.workboardAvailable(c) {
		return
	}
	var body apigen.AddWorkTaskActivityRequest
	if !decodeWorkBody(c, &body) {
		return
	}
	event, err := h.workboard.AddTaskActivity(c.Request.Context(), projectID, taskID, uuid.MustParse(user.ID), body.Summary, stringValue(body.Detail))
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusCreated, workTaskEventResponse(event))
}

func (h *handler) AddWorkChecklistItem(c *gin.Context, projectID, taskID uuid.UUID) {
	user, _, member, ok := h.workProjectAccess(c, projectID)
	if !ok || !requireWorkWriter(c, member) || !h.workboardAvailable(c) {
		return
	}
	var body apigen.AddWorkChecklistItemRequest
	if !decodeWorkBody(c, &body) {
		return
	}
	item, err := h.workboard.AddChecklistItem(c.Request.Context(), projectID, taskID, uuid.MustParse(user.ID), body.Title)
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusCreated, workChecklistItemResponse(item))
}

func (h *handler) UpdateWorkChecklistItem(c *gin.Context, projectID, taskID, itemID uuid.UUID) {
	user, _, member, ok := h.workProjectAccess(c, projectID)
	if !ok || !requireWorkWriter(c, member) || !h.workboardAvailable(c) {
		return
	}
	var body apigen.UpdateWorkChecklistItemRequest
	if !decodeWorkBody(c, &body) {
		return
	}
	item, err := h.workboard.UpdateChecklistItem(c.Request.Context(), projectID, taskID, itemID, uuid.MustParse(user.ID), body.Title, body.Completed)
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusOK, workChecklistItemResponse(item))
}

func (h *handler) DeleteWorkChecklistItem(c *gin.Context, projectID, taskID, itemID uuid.UUID) {
	user, _, member, ok := h.workProjectAccess(c, projectID)
	if !ok || !requireWorkWriter(c, member) || !h.workboardAvailable(c) {
		return
	}
	if err := h.workboard.DeleteChecklistItem(c.Request.Context(), projectID, taskID, itemID, uuid.MustParse(user.ID)); err != nil {
		h.workError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handler) AddWorkTaskDependency(c *gin.Context, projectID, taskID uuid.UUID) {
	user, _, member, ok := h.workProjectAccess(c, projectID)
	if !ok || !requireWorkWriter(c, member) || !h.workboardAvailable(c) {
		return
	}
	var body apigen.AddWorkDependencyRequest
	if !decodeWorkBody(c, &body) {
		return
	}
	dependency, err := h.workboard.AddTaskDependency(c.Request.Context(), projectID, taskID, body.BlockerId, uuid.MustParse(user.ID))
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusCreated, workDependencyResponse(dependency))
}

func (h *handler) RemoveWorkTaskDependency(c *gin.Context, projectID, taskID, blockerID uuid.UUID) {
	user, _, member, ok := h.workProjectAccess(c, projectID)
	if !ok || !requireWorkWriter(c, member) || !h.workboardAvailable(c) {
		return
	}
	if err := h.workboard.RemoveTaskDependency(c.Request.Context(), projectID, taskID, blockerID, uuid.MustParse(user.ID)); err != nil {
		h.workError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handler) CreateWorkTaskRequest(c *gin.Context, projectID, taskID uuid.UUID) {
	user, _, member, ok := h.workProjectAccess(c, projectID)
	if !ok || !requireWorkWriter(c, member) || !h.workboardAvailable(c) {
		return
	}
	var body apigen.CreateWorkRequestRequest
	if !decodeWorkBody(c, &body) {
		return
	}
	options := []string{}
	if body.Options != nil {
		options = *body.Options
	}
	input := workboard.CreateRequestInput{
		Kind: string(body.Kind), Title: body.Title, Body: body.Body, Options: options,
		RecipientID: body.RecipientId, Blocking: boolValue(body.Blocking),
	}
	request, err := h.workboard.CreateTaskRequest(c.Request.Context(), projectID, taskID, uuid.MustParse(user.ID), input)
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusCreated, workRequestResponse(request))
}

func (h *handler) AnswerWorkRequest(c *gin.Context, projectID, requestID uuid.UUID) {
	user, _, _, ok := h.workProjectAccess(c, projectID)
	if !ok || !h.workboardAvailable(c) {
		return
	}
	var body apigen.AnswerWorkRequestRequest
	if !decodeWorkBody(c, &body) {
		return
	}
	var verdict string
	if body.Verdict != nil {
		verdict = string(*body.Verdict)
	}
	request, err := h.workboard.AnswerRequest(c.Request.Context(), projectID, requestID, uuid.MustParse(user.ID), body.Answer, verdict)
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusOK, workRequestResponse(request))
}

func (h *handler) WithdrawWorkRequest(c *gin.Context, projectID, requestID uuid.UUID) {
	user, _, member, ok := h.workProjectAccess(c, projectID)
	if !ok || !h.workboardAvailable(c) {
		return
	}
	var body apigen.WithdrawWorkRequestRequest
	if !decodeWorkBody(c, &body) {
		return
	}
	request, err := h.workboard.WithdrawRequest(c.Request.Context(), projectID, requestID, uuid.MustParse(user.ID), member.Role, body.Reason)
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusOK, workRequestResponse(request))
}

func (h *handler) ListWorkGoals(c *gin.Context, projectID uuid.UUID, params apigen.ListWorkGoalsParams) {
	_, _, _, ok := h.workProjectAccess(c, projectID)
	if !ok || !h.workboardAvailable(c) {
		return
	}
	filter := workboard.ListGoalsFilter{Query: stringValue(params.Q)}
	if params.Status != nil {
		filter.Status = string(*params.Status)
	}
	goals, err := h.workboard.ListGoals(c.Request.Context(), projectID, filter)
	if err != nil {
		h.workError(c, err)
		return
	}
	response := make([]apigen.WorkGoal, 0, len(goals))
	for _, goal := range goals {
		response = append(response, workGoalResponse(goal))
	}
	c.JSON(http.StatusOK, response)
}

func (h *handler) CreateWorkGoal(c *gin.Context, projectID uuid.UUID) {
	user, _, member, ok := h.workProjectAccess(c, projectID)
	if !ok || !requireWorkWriter(c, member) || !h.workboardAvailable(c) {
		return
	}
	var body apigen.CreateWorkGoalRequest
	if !decodeWorkBody(c, &body) {
		return
	}
	input := workboard.CreateGoalInput{
		Title: body.Title, OwnerID: body.OwnerId, DueAt: body.DueAt,
	}
	if body.Description != nil {
		input.Description = *body.Description
	}
	if body.Outcome != nil {
		input.Outcome = *body.Outcome
	}
	if body.Tags != nil {
		input.Tags = *body.Tags
	}
	goal, err := h.workboard.CreateGoal(c.Request.Context(), projectID, uuid.MustParse(user.ID), input)
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusCreated, workGoalResponse(goal))
}

func (h *handler) GetWorkGoal(c *gin.Context, projectID, goalID uuid.UUID) {
	_, _, _, ok := h.workProjectAccess(c, projectID)
	if !ok || !h.workboardAvailable(c) {
		return
	}
	detail, err := h.workboard.GetGoal(c.Request.Context(), projectID, goalID)
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusOK, workGoalDetailResponse(detail))
}

func (h *handler) UpdateWorkGoal(c *gin.Context, projectID, goalID uuid.UUID) {
	user, _, member, ok := h.workProjectAccess(c, projectID)
	if !ok || !requireWorkWriter(c, member) || !h.workboardAvailable(c) {
		return
	}
	var body apigen.UpdateWorkGoalRequest
	if !decodeWorkBody(c, &body) {
		return
	}
	input := workboard.UpdateGoalInput{
		ExpectedVersion: body.ExpectedVersion, Title: body.Title, Description: body.Description,
		Outcome: body.Outcome, OwnerID: body.OwnerId, DueAt: body.DueAt,
		ClearDueAt: boolValue(body.ClearDueAt), Tags: body.Tags,
		StopReviews: boolValue(body.StopReviews),
	}
	if plan := body.ReviewPlan; plan != nil {
		input.ReviewPlan = &workboard.ReviewPlan{Agent: plan.Agent, Minutes: plan.Minutes, NextAt: plan.NextAt}
	}
	if body.Status != nil {
		status := string(*body.Status)
		input.Status = &status
	}
	goal, err := h.workboard.UpdateGoal(c.Request.Context(), projectID, goalID, uuid.MustParse(user.ID), input)
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusOK, workGoalResponse(goal))
}

func (h *handler) LinkWorkGoalTask(c *gin.Context, projectID, goalID uuid.UUID) {
	user, _, member, ok := h.workProjectAccess(c, projectID)
	if !ok || !requireWorkWriter(c, member) || !h.workboardAvailable(c) {
		return
	}
	var body apigen.LinkWorkGoalTaskRequest
	if !decodeWorkBody(c, &body) {
		return
	}
	if err := h.workboard.LinkGoalTask(c.Request.Context(), projectID, goalID, body.TaskId, uuid.MustParse(user.ID)); err != nil {
		h.workError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handler) UnlinkWorkGoalTask(c *gin.Context, projectID, goalID, taskID uuid.UUID) {
	_, _, member, ok := h.workProjectAccess(c, projectID)
	if !ok || !requireWorkWriter(c, member) || !h.workboardAvailable(c) {
		return
	}
	if err := h.workboard.UnlinkGoalTask(c.Request.Context(), projectID, goalID, taskID); err != nil {
		h.workError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handler) CreateWorkGoalReview(c *gin.Context, projectID, goalID uuid.UUID) {
	user, _, member, ok := h.workProjectAccess(c, projectID)
	if !ok || !requireWorkWriter(c, member) || !h.workboardAvailable(c) {
		return
	}
	var body apigen.CreateWorkGoalReviewRequest
	if !decodeWorkBody(c, &body) {
		return
	}
	review, err := h.workboard.CreateGoalReview(c.Request.Context(), projectID, goalID, uuid.MustParse(user.ID), workboard.CreateGoalReviewInput{
		Assessment: string(body.Assessment), Summary: body.Summary, NextAction: stringValue(body.NextAction),
	})
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusCreated, workGoalReviewResponse(review))
}

func (h *handler) ListWorkKnowledge(c *gin.Context, projectID uuid.UUID, params apigen.ListWorkKnowledgeParams) {
	_, _, _, ok := h.workProjectAccess(c, projectID)
	if !ok || !h.workboardAvailable(c) {
		return
	}
	filter := workboard.ListKnowledgeFilter{
		Query: stringValue(params.Q), Tag: stringValue(params.Tag), IncludeArchived: boolValue(params.IncludeArchived),
		Cursor: params.Cursor,
	}
	if params.Limit != nil {
		filter.Limit = *params.Limit
	}
	page, err := h.workboard.ListKnowledge(c.Request.Context(), projectID, filter)
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusOK, workKnowledgePageResponse(page))
}

func (h *handler) CreateWorkKnowledge(c *gin.Context, projectID uuid.UUID) {
	user, _, member, ok := h.workProjectAccess(c, projectID)
	if !ok || !requireWorkWriter(c, member) || !h.workboardAvailable(c) {
		return
	}
	var body apigen.CreateWorkKnowledgeRequest
	if !decodeWorkBody(c, &body) {
		return
	}
	input := workboard.CreateKnowledgeInput{
		Title: body.Title, Body: body.Body, OwnerID: body.OwnerId, SourceTaskID: body.SourceTaskId,
	}
	if body.Tags != nil {
		input.Tags = *body.Tags
	}
	entry, err := h.workboard.CreateKnowledge(c.Request.Context(), projectID, uuid.MustParse(user.ID), input)
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusCreated, workKnowledgeEntryResponse(entry))
}

func (h *handler) GetWorkKnowledge(c *gin.Context, projectID, entryID uuid.UUID) {
	_, _, _, ok := h.workProjectAccess(c, projectID)
	if !ok || !h.workboardAvailable(c) {
		return
	}
	entry, err := h.workboard.GetKnowledge(c.Request.Context(), projectID, entryID)
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusOK, workKnowledgeEntryResponse(entry))
}

func (h *handler) UpdateWorkKnowledge(c *gin.Context, projectID, entryID uuid.UUID) {
	user, _, member, ok := h.workProjectAccess(c, projectID)
	if !ok || !requireWorkWriter(c, member) || !h.workboardAvailable(c) {
		return
	}
	var body apigen.UpdateWorkKnowledgeRequest
	if !decodeWorkBody(c, &body) {
		return
	}
	entry, err := h.workboard.UpdateKnowledge(c.Request.Context(), projectID, entryID, uuid.MustParse(user.ID), workboard.UpdateKnowledgeInput{
		ExpectedVersion: body.ExpectedVersion, Title: body.Title, Body: body.Body, Tags: body.Tags,
		OwnerID: body.OwnerId, Archived: body.Archived,
	})
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusOK, workKnowledgeEntryResponse(entry))
}

func workTaskResponse(task workboard.Task) apigen.WorkTask {
	return apigen.WorkTask{
		Id: task.ID, ProjectId: task.ProjectID, Number: task.Number, Title: task.Title, GitCommit: task.GitCommit,
		Description: task.Description, Status: apigen.WorkTaskStatus(task.Status),
		Priority: apigen.WorkTaskPriority(task.Priority), NextStep: task.NextStep, Outcome: task.Outcome,
		WaitingReason: task.WaitingReason, ClosedReason: task.ClosedReason, ParkedUntil: task.ParkedUntil,
		OwnerId: task.OwnerID, ReviewerId: task.ReviewerID, CreatedBy: task.CreatedBy, DueAt: task.DueAt,
		EtaAt: task.EtaAt, Tags: append([]string{}, task.Tags...), StartedAt: task.StartedAt,
		CompletedAt: task.CompletedAt, Version: task.Version, CreatedAt: task.CreatedAt, UpdatedAt: task.UpdatedAt,
	}
}

func workTaskEventResponse(event workboard.TaskEvent) apigen.WorkTaskEvent {
	return apigen.WorkTaskEvent{
		Id: event.ID, ProjectId: event.ProjectID, TaskId: event.TaskID, ActorId: event.ActorID, RunId: event.RunID,
		ActorEmail: event.ActorEmail, Kind: event.Kind, Summary: event.Summary, Detail: event.Detail,
		FromStatus: workStatusPointer(event.FromStatus), ToStatus: workStatusPointer(event.ToStatus),
		CreatedAt: event.CreatedAt,
	}
}

func workStatusPointer(status *string) *apigen.WorkTaskStatus {
	if status == nil {
		return nil
	}
	value := apigen.WorkTaskStatus(*status)
	return &value
}

func workChecklistItemResponse(item workboard.ChecklistItem) apigen.WorkChecklistItem {
	return apigen.WorkChecklistItem{
		Id: item.ID, ProjectId: item.ProjectID, TaskId: item.TaskID, Position: item.Position,
		Title: item.Title, CompletedAt: item.CompletedAt, CompletedBy: item.CompletedBy,
		CreatedBy: item.CreatedBy, CreatedAt: item.CreatedAt, UpdatedAt: item.UpdatedAt,
	}
}

func workDependencyResponse(dependency workboard.Dependency) apigen.WorkDependency {
	return apigen.WorkDependency{
		TaskId: dependency.TaskID, BlockerId: dependency.BlockerID, BlockerNumber: dependency.BlockerNumber,
		BlockerTitle: dependency.BlockerTitle, BlockerStatus: apigen.WorkTaskStatus(dependency.BlockerStatus),
		BlockerOwner: dependency.BlockerOwner, BlockerOutcome: dependency.BlockerOutcome, BlockerCommit: dependency.BlockerCommit,
	}
}

func workRequestResponse(request workboard.TaskRequest) apigen.WorkRequest {
	var verdict *apigen.WorkReviewVerdict
	if request.Verdict != "" {
		verdict = new(apigen.WorkReviewVerdict(request.Verdict))
	}
	return apigen.WorkRequest{
		ReviewRunId: request.ReviewRunID, Verdict: verdict,
		Id: request.ID, ProjectId: request.ProjectID, TaskId: request.TaskID,
		Kind: apigen.WorkRequestKind(request.Kind), Title: request.Title, Body: request.Body,
		Options: append([]string{}, request.Options...), RequesterId: request.RequesterID,
		RecipientId: request.RecipientID, Blocking: request.Blocking,
		Status: apigen.WorkRequestStatus(request.Status), Answer: request.Answer,
		ResolvedBy: request.ResolvedBy, ResolvedAt: request.ResolvedAt,
		CreatedAt: request.CreatedAt, UpdatedAt: request.UpdatedAt,
	}
}

func workTaskDetailResponse(detail workboard.TaskDetail, role string) apigen.WorkTaskDetail {
	refs := make([]apigen.WorkKnowledgeReference, 0, len(detail.Knowledge))
	for _, ref := range detail.Knowledge {
		refs = append(refs, workKnowledgeReferenceResponse(ref))
	}
	checklist := make([]apigen.WorkChecklistItem, 0, len(detail.Checklist))
	for _, item := range detail.Checklist {
		checklist = append(checklist, workChecklistItemResponse(item))
	}
	dependencies := make([]apigen.WorkDependency, 0, len(detail.Dependencies))
	for _, dependency := range detail.Dependencies {
		dependencies = append(dependencies, workDependencyResponse(dependency))
	}
	requests := make([]apigen.WorkRequest, 0, len(detail.Requests))
	for _, request := range detail.Requests {
		requests = append(requests, workRequestResponse(request))
	}
	activity := make([]apigen.WorkTaskEvent, 0, len(detail.Activity))
	for _, event := range detail.Activity {
		activity = append(activity, workTaskEventResponse(event))
	}
	actions := workboard.AvailableActions(detail, role)
	available := make([]apigen.WorkTaskAction, 0, len(actions))
	for _, action := range actions {
		available = append(available, apigen.WorkTaskAction(action))
	}
	var last *apigen.WorkTaskEvent
	if detail.LastCheckpoint != nil {
		last = new(workTaskEventResponse(*detail.LastCheckpoint))
	}
	var plan *apigen.WorkTaskPlan
	if p := detail.Plan; p != nil {
		plan = &apigen.WorkTaskPlan{AssigneeId: p.AssigneeID, AcceptedAt: p.AcceptedAt, Id: p.ID, Title: p.Title, Instructions: p.Instructions, Key: p.TaskKey, Agents: p.Agents, CreatedBy: p.CreatedBy, Review: p.Review}
	}
	return apigen.WorkTaskDetail{
		Plan:               plan,
		Knowledge:          refs,
		LastCheckpoint:     last,
		EvaluationSourceId: detail.EvaluationSourceID,
		Task:               workTaskResponse(detail.Task), Checklist: checklist, Dependencies: dependencies,
		Requests: requests, Activity: activity, AvailableActions: available, Runs: runResponses(detail.Runs), Check: checkResponse(detail.Check),
	}
}

func workTaskActivityPageResponse(page workboard.TaskActivityPage) apigen.WorkTaskActivityPage {
	events := make([]apigen.WorkTaskEvent, 0, len(page.Events))
	for _, event := range page.Events {
		events = append(events, workTaskEventResponse(event))
	}
	return apigen.WorkTaskActivityPage{Events: events, NextBefore: page.NextBefore}
}

func workGoalResponse(goal workboard.Goal) apigen.WorkGoal {
	var review *apigen.ReviewPlan
	if goal.ReviewNextAt != nil {
		review = &apigen.ReviewPlan{Agent: goal.ReviewAgent, Minutes: goal.ReviewMinutes, NextAt: goal.ReviewNextAt}
	}
	return apigen.WorkGoal{
		ReviewPlan: review, ReviewCount: goal.ReviewCount, ReviewLastTaskId: goal.ReviewLastTaskID,
		Id: goal.ID, ProjectId: goal.ProjectID, Title: goal.Title, Description: goal.Description,
		Outcome: goal.Outcome, Status: apigen.WorkGoalStatus(goal.Status), OwnerId: goal.OwnerID,
		DueAt: goal.DueAt, Tags: append([]string{}, goal.Tags...), Version: goal.Version,
		CreatedBy: goal.CreatedBy, CreatedAt: goal.CreatedAt, UpdatedAt: goal.UpdatedAt,
		TaskCount: goal.TaskCount, CompletedTaskCount: goal.CompletedTaskCount,
	}
}

func workGoalReviewResponse(review workboard.GoalReview) apigen.WorkGoalReview {
	return apigen.WorkGoalReview{
		Id: review.ID, ProjectId: review.ProjectID, GoalId: review.GoalID, ReviewerId: review.ReviewerID,
		Assessment: apigen.WorkGoalAssessment(review.Assessment), Summary: review.Summary,
		NextAction: review.NextAction, CreatedAt: review.CreatedAt,
	}
}

func workGoalDetailResponse(detail workboard.GoalDetail) apigen.WorkGoalDetail {
	tasks := make([]apigen.WorkTask, 0, len(detail.Tasks))
	for _, task := range detail.Tasks {
		tasks = append(tasks, workTaskResponse(task))
	}
	reviews := make([]apigen.WorkGoalReview, 0, len(detail.Reviews))
	for _, review := range detail.Reviews {
		reviews = append(reviews, workGoalReviewResponse(review))
	}
	return apigen.WorkGoalDetail{Goal: workGoalResponse(detail.Goal), Tasks: tasks, Reviews: reviews, ReviewTaskIds: detail.ReviewTaskIDs}
}

func workKnowledgeEntryResponse(entry workboard.KnowledgeEntry) apigen.WorkKnowledgeEntry {
	return apigen.WorkKnowledgeEntry{
		Id: entry.ID, ProjectId: entry.ProjectID, Title: entry.Title, Body: entry.Body,
		Tags: append([]string{}, entry.Tags...), OwnerId: entry.OwnerID, SourceTaskId: entry.SourceTaskID,
		Version: entry.Version, ArchivedAt: entry.ArchivedAt, CreatedBy: entry.CreatedBy,
		UpdatedBy: entry.UpdatedBy, CreatedAt: entry.CreatedAt, UpdatedAt: entry.UpdatedAt,
	}
}

func workKnowledgePageResponse(page workboard.KnowledgePage) apigen.WorkKnowledgePage {
	entries := make([]apigen.WorkKnowledgeEntry, 0, len(page.Entries))
	for _, entry := range page.Entries {
		entries = append(entries, workKnowledgeEntryResponse(entry))
	}
	return apigen.WorkKnowledgePage{Entries: entries, NextCursor: page.NextCursor}
}

func workInboxResponse(inbox workboard.Inbox) apigen.WorkInbox {
	tasks := make([]apigen.WorkTask, 0, len(inbox.Tasks))
	for _, task := range inbox.Tasks {
		tasks = append(tasks, workTaskResponse(task))
	}
	goals := make([]apigen.WorkGoal, 0, len(inbox.Goals))
	for _, goal := range inbox.Goals {
		goals = append(goals, workGoalResponse(goal))
	}
	return apigen.WorkInbox{Tasks: tasks, Requests: inboxRequestResponses(inbox.Requests), Goals: goals, UnreadUpdates: inbox.UnreadUpdates}
}

func inboxRequestResponses(items []workboard.InboxRequest) []apigen.WorkInboxRequest {
	requests := make([]apigen.WorkInboxRequest, 0, len(items))
	for _, item := range items {
		requests = append(requests, apigen.WorkInboxRequest{
			Request: workRequestResponse(item.TaskRequest), ProjectName: item.ProjectName,
			TaskNumber: item.TaskNumber, TaskTitle: item.TaskTitle,
			TaskStatus: apigen.WorkTaskStatus(item.TaskStatus), RequesterEmail: item.RequesterEmail,
		})
	}
	return requests
}
