package client

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
)

type workAPIResponse interface {
	StatusCode() int
	GetBody() []byte
}

type WorkError struct {
	StatusCode int
	Message    string
}

func (e *WorkError) Error() string { return e.Message }

func workResponseError(operation string, response workAPIResponse) error {
	var payload apigen.Error
	if body := response.GetBody(); len(body) > 0 {
		if err := json.Unmarshal(body, &payload); err != nil {
			return fmt.Errorf("%s: decode HTTP %d error: %w", operation, response.StatusCode(), err)
		}
	}
	message := fmt.Sprintf("%s returned HTTP %d", operation, response.StatusCode())
	if payload.Message != "" {
		message = fmt.Sprintf("%s: %s (HTTP %d)", operation, payload.Message, response.StatusCode())
	}
	return &WorkError{StatusCode: response.StatusCode(), Message: message}
}

func workUUID(value, field string) (uuid.UUID, error) {
	parsed, err := uuid.Parse(value)
	if err != nil {
		return uuid.Nil, fmt.Errorf("invalid %s %q: %w", field, value, err)
	}
	return parsed, nil
}

func (c *Client) ListWorkTasks(ctx context.Context, projectID string, params *apigen.ListWorkTasksParams) (apigen.WorkTaskPage, error) {
	id, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkTaskPage{}, err
	}
	response, err := c.api.ListWorkTasksWithResponse(ctx, id, params)
	if err != nil {
		return apigen.WorkTaskPage{}, fmt.Errorf("list work tasks: %w", err)
	}
	if response.JSON200 != nil {
		return *response.JSON200, nil
	}
	return apigen.WorkTaskPage{}, workResponseError("list work tasks", response)
}

func (c *Client) CreateWorkTask(ctx context.Context, projectID string, body apigen.CreateWorkTaskRequest) (apigen.WorkTask, error) {
	id, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkTask{}, err
	}
	response, err := c.api.CreateWorkTaskWithResponse(ctx, id, body)
	if err != nil {
		return apigen.WorkTask{}, fmt.Errorf("create work task: %w", err)
	}
	if response.JSON201 != nil {
		return *response.JSON201, nil
	}
	return apigen.WorkTask{}, workResponseError("create work task", response)
}

func (c *Client) GetWorkTask(ctx context.Context, projectID, taskID string) (apigen.WorkTaskDetail, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkTaskDetail{}, err
	}
	task, err := workUUID(taskID, "task ID")
	if err != nil {
		return apigen.WorkTaskDetail{}, err
	}
	response, err := c.api.GetWorkTaskWithResponse(ctx, project, task)
	if err != nil {
		return apigen.WorkTaskDetail{}, fmt.Errorf("get work task: %w", err)
	}
	if response.JSON200 != nil {
		return *response.JSON200, nil
	}
	return apigen.WorkTaskDetail{}, workResponseError("get work task", response)
}

func (c *Client) UpdateWorkTask(ctx context.Context, projectID, taskID string, body apigen.UpdateWorkTaskRequest) (apigen.WorkTask, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkTask{}, err
	}
	task, err := workUUID(taskID, "task ID")
	if err != nil {
		return apigen.WorkTask{}, err
	}
	response, err := c.api.UpdateWorkTaskWithResponse(ctx, project, task, body)
	if err != nil {
		return apigen.WorkTask{}, fmt.Errorf("update work task: %w", err)
	}
	if response.JSON200 != nil {
		return *response.JSON200, nil
	}
	return apigen.WorkTask{}, workResponseError("update work task", response)
}

func (c *Client) TransitionWorkTask(ctx context.Context, projectID, taskID string, body apigen.TransitionWorkTaskRequest) (apigen.WorkTask, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkTask{}, err
	}
	task, err := workUUID(taskID, "task ID")
	if err != nil {
		return apigen.WorkTask{}, err
	}
	response, err := c.api.TransitionWorkTaskWithResponse(ctx, project, task, body)
	if err != nil {
		return apigen.WorkTask{}, fmt.Errorf("transition work task: %w", err)
	}
	if response.JSON200 != nil {
		return *response.JSON200, nil
	}
	return apigen.WorkTask{}, workResponseError("transition work task", response)
}

func (c *Client) ListWorkTaskActivity(ctx context.Context, projectID, taskID string, params *apigen.ListWorkTaskActivityParams) (apigen.WorkTaskActivityPage, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkTaskActivityPage{}, err
	}
	task, err := workUUID(taskID, "task ID")
	if err != nil {
		return apigen.WorkTaskActivityPage{}, err
	}
	response, err := c.api.ListWorkTaskActivityWithResponse(ctx, project, task, params)
	if err != nil {
		return apigen.WorkTaskActivityPage{}, fmt.Errorf("list work task activity: %w", err)
	}
	if response.JSON200 != nil {
		return *response.JSON200, nil
	}
	return apigen.WorkTaskActivityPage{}, workResponseError("list work task activity", response)
}

func (c *Client) AddWorkTaskActivity(ctx context.Context, projectID, taskID string, body apigen.AddWorkTaskActivityRequest) (apigen.WorkTaskEvent, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkTaskEvent{}, err
	}
	task, err := workUUID(taskID, "task ID")
	if err != nil {
		return apigen.WorkTaskEvent{}, err
	}
	response, err := c.api.AddWorkTaskActivityWithResponse(ctx, project, task, body)
	if err != nil {
		return apigen.WorkTaskEvent{}, fmt.Errorf("add work task activity: %w", err)
	}
	if response.JSON201 != nil {
		return *response.JSON201, nil
	}
	return apigen.WorkTaskEvent{}, workResponseError("add work task activity", response)
}

func (c *Client) AddWorkChecklistItem(ctx context.Context, projectID, taskID string, body apigen.AddWorkChecklistItemRequest) (apigen.WorkChecklistItem, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkChecklistItem{}, err
	}
	task, err := workUUID(taskID, "task ID")
	if err != nil {
		return apigen.WorkChecklistItem{}, err
	}
	response, err := c.api.AddWorkChecklistItemWithResponse(ctx, project, task, body)
	if err != nil {
		return apigen.WorkChecklistItem{}, fmt.Errorf("add work checklist item: %w", err)
	}
	if response.JSON201 != nil {
		return *response.JSON201, nil
	}
	return apigen.WorkChecklistItem{}, workResponseError("add work checklist item", response)
}

func (c *Client) UpdateWorkChecklistItem(ctx context.Context, projectID, taskID, itemID string, body apigen.UpdateWorkChecklistItemRequest) (apigen.WorkChecklistItem, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkChecklistItem{}, err
	}
	task, err := workUUID(taskID, "task ID")
	if err != nil {
		return apigen.WorkChecklistItem{}, err
	}
	item, err := workUUID(itemID, "checklist item ID")
	if err != nil {
		return apigen.WorkChecklistItem{}, err
	}
	response, err := c.api.UpdateWorkChecklistItemWithResponse(ctx, project, task, item, body)
	if err != nil {
		return apigen.WorkChecklistItem{}, fmt.Errorf("update work checklist item: %w", err)
	}
	if response.JSON200 != nil {
		return *response.JSON200, nil
	}
	return apigen.WorkChecklistItem{}, workResponseError("update work checklist item", response)
}

func (c *Client) DeleteWorkChecklistItem(ctx context.Context, projectID, taskID, itemID string) error {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return err
	}
	task, err := workUUID(taskID, "task ID")
	if err != nil {
		return err
	}
	item, err := workUUID(itemID, "checklist item ID")
	if err != nil {
		return err
	}
	response, err := c.api.DeleteWorkChecklistItemWithResponse(ctx, project, task, item)
	if err != nil {
		return fmt.Errorf("delete work checklist item: %w", err)
	}
	if response.StatusCode() == 204 {
		return nil
	}
	return workResponseError("delete work checklist item", response)
}

func (c *Client) AddWorkTaskDependency(ctx context.Context, projectID, taskID string, body apigen.AddWorkDependencyRequest) (apigen.WorkDependency, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkDependency{}, err
	}
	task, err := workUUID(taskID, "task ID")
	if err != nil {
		return apigen.WorkDependency{}, err
	}
	response, err := c.api.AddWorkTaskDependencyWithResponse(ctx, project, task, body)
	if err != nil {
		return apigen.WorkDependency{}, fmt.Errorf("add work task dependency: %w", err)
	}
	if response.JSON201 != nil {
		return *response.JSON201, nil
	}
	return apigen.WorkDependency{}, workResponseError("add work task dependency", response)
}

func (c *Client) RemoveWorkTaskDependency(ctx context.Context, projectID, taskID, blockerID string) error {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return err
	}
	task, err := workUUID(taskID, "task ID")
	if err != nil {
		return err
	}
	blocker, err := workUUID(blockerID, "blocker task ID")
	if err != nil {
		return err
	}
	response, err := c.api.RemoveWorkTaskDependencyWithResponse(ctx, project, task, blocker)
	if err != nil {
		return fmt.Errorf("remove work task dependency: %w", err)
	}
	if response.StatusCode() == 204 {
		return nil
	}
	return workResponseError("remove work task dependency", response)
}

func (c *Client) CreateWorkTaskRequest(ctx context.Context, projectID, taskID string, body apigen.CreateWorkRequestRequest) (apigen.WorkRequest, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkRequest{}, err
	}
	task, err := workUUID(taskID, "task ID")
	if err != nil {
		return apigen.WorkRequest{}, err
	}
	response, err := c.api.CreateWorkTaskRequestWithResponse(ctx, project, task, body)
	if err != nil {
		return apigen.WorkRequest{}, fmt.Errorf("create work task request: %w", err)
	}
	if response.JSON201 != nil {
		return *response.JSON201, nil
	}
	return apigen.WorkRequest{}, workResponseError("create work task request", response)
}

func (c *Client) AnswerWorkRequest(ctx context.Context, projectID, requestID string, body apigen.AnswerWorkRequestRequest) (apigen.WorkRequest, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkRequest{}, err
	}
	request, err := workUUID(requestID, "request ID")
	if err != nil {
		return apigen.WorkRequest{}, err
	}
	response, err := c.api.AnswerWorkRequestWithResponse(ctx, project, request, body)
	if err != nil {
		return apigen.WorkRequest{}, fmt.Errorf("answer work request: %w", err)
	}
	if response.JSON200 != nil {
		return *response.JSON200, nil
	}
	return apigen.WorkRequest{}, workResponseError("answer work request", response)
}

func (c *Client) WithdrawWorkRequest(ctx context.Context, projectID, requestID string, body apigen.WithdrawWorkRequestRequest) (apigen.WorkRequest, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkRequest{}, err
	}
	request, err := workUUID(requestID, "request ID")
	if err != nil {
		return apigen.WorkRequest{}, err
	}
	response, err := c.api.WithdrawWorkRequestWithResponse(ctx, project, request, body)
	if err != nil {
		return apigen.WorkRequest{}, fmt.Errorf("withdraw work request: %w", err)
	}
	if response.JSON200 != nil {
		return *response.JSON200, nil
	}
	return apigen.WorkRequest{}, workResponseError("withdraw work request", response)
}

func (c *Client) GetWorkInbox(ctx context.Context) (apigen.WorkInbox, error) {
	response, err := c.api.GetWorkInboxWithResponse(ctx)
	if err != nil {
		return apigen.WorkInbox{}, fmt.Errorf("get work inbox: %w", err)
	}
	if response.JSON200 != nil {
		return *response.JSON200, nil
	}
	return apigen.WorkInbox{}, workResponseError("get work inbox", response)
}

func (c *Client) ListWorkGoals(ctx context.Context, projectID string, params *apigen.ListWorkGoalsParams) ([]apigen.WorkGoal, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return nil, err
	}
	response, err := c.api.ListWorkGoalsWithResponse(ctx, project, params)
	if err != nil {
		return nil, fmt.Errorf("list work goals: %w", err)
	}
	if response.JSON200 != nil {
		return *response.JSON200, nil
	}
	return nil, workResponseError("list work goals", response)
}

func (c *Client) CreateWorkGoal(ctx context.Context, projectID string, body apigen.CreateWorkGoalRequest) (apigen.WorkGoal, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkGoal{}, err
	}
	response, err := c.api.CreateWorkGoalWithResponse(ctx, project, body)
	if err != nil {
		return apigen.WorkGoal{}, fmt.Errorf("create work goal: %w", err)
	}
	if response.JSON201 != nil {
		return *response.JSON201, nil
	}
	return apigen.WorkGoal{}, workResponseError("create work goal", response)
}

func (c *Client) GetWorkGoal(ctx context.Context, projectID, goalID string) (apigen.WorkGoalDetail, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkGoalDetail{}, err
	}
	goal, err := workUUID(goalID, "goal ID")
	if err != nil {
		return apigen.WorkGoalDetail{}, err
	}
	response, err := c.api.GetWorkGoalWithResponse(ctx, project, goal)
	if err != nil {
		return apigen.WorkGoalDetail{}, fmt.Errorf("get work goal: %w", err)
	}
	if response.JSON200 != nil {
		return *response.JSON200, nil
	}
	return apigen.WorkGoalDetail{}, workResponseError("get work goal", response)
}

func (c *Client) UpdateWorkGoal(ctx context.Context, projectID, goalID string, body apigen.UpdateWorkGoalRequest) (apigen.WorkGoal, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkGoal{}, err
	}
	goal, err := workUUID(goalID, "goal ID")
	if err != nil {
		return apigen.WorkGoal{}, err
	}
	response, err := c.api.UpdateWorkGoalWithResponse(ctx, project, goal, body)
	if err != nil {
		return apigen.WorkGoal{}, fmt.Errorf("update work goal: %w", err)
	}
	if response.JSON200 != nil {
		return *response.JSON200, nil
	}
	return apigen.WorkGoal{}, workResponseError("update work goal", response)
}

func (c *Client) LinkWorkGoalTask(ctx context.Context, projectID, goalID, taskID string) error {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return err
	}
	goal, err := workUUID(goalID, "goal ID")
	if err != nil {
		return err
	}
	task, err := workUUID(taskID, "task ID")
	if err != nil {
		return err
	}
	response, err := c.api.LinkWorkGoalTaskWithResponse(ctx, project, goal, apigen.LinkWorkGoalTaskRequest{TaskId: task})
	if err != nil {
		return fmt.Errorf("link work goal task: %w", err)
	}
	if response.StatusCode() == 204 {
		return nil
	}
	return workResponseError("link work goal task", response)
}

func (c *Client) UnlinkWorkGoalTask(ctx context.Context, projectID, goalID, taskID string) error {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return err
	}
	goal, err := workUUID(goalID, "goal ID")
	if err != nil {
		return err
	}
	task, err := workUUID(taskID, "task ID")
	if err != nil {
		return err
	}
	response, err := c.api.UnlinkWorkGoalTaskWithResponse(ctx, project, goal, task)
	if err != nil {
		return fmt.Errorf("unlink work goal task: %w", err)
	}
	if response.StatusCode() == 204 {
		return nil
	}
	return workResponseError("unlink work goal task", response)
}

func (c *Client) CreateWorkGoalReview(ctx context.Context, projectID, goalID string, body apigen.CreateWorkGoalReviewRequest) (apigen.WorkGoalReview, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkGoalReview{}, err
	}
	goal, err := workUUID(goalID, "goal ID")
	if err != nil {
		return apigen.WorkGoalReview{}, err
	}
	response, err := c.api.CreateWorkGoalReviewWithResponse(ctx, project, goal, body)
	if err != nil {
		return apigen.WorkGoalReview{}, fmt.Errorf("create work goal review: %w", err)
	}
	if response.JSON201 != nil {
		return *response.JSON201, nil
	}
	return apigen.WorkGoalReview{}, workResponseError("create work goal review", response)
}

func (c *Client) ListWorkKnowledge(ctx context.Context, projectID string, params *apigen.ListWorkKnowledgeParams) (apigen.WorkKnowledgePage, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkKnowledgePage{}, err
	}
	response, err := c.api.ListWorkKnowledgeWithResponse(ctx, project, params)
	if err != nil {
		return apigen.WorkKnowledgePage{}, fmt.Errorf("list work knowledge: %w", err)
	}
	if response.JSON200 != nil {
		return *response.JSON200, nil
	}
	return apigen.WorkKnowledgePage{}, workResponseError("list work knowledge", response)
}

func (c *Client) CreateWorkKnowledge(ctx context.Context, projectID string, body apigen.CreateWorkKnowledgeRequest) (apigen.WorkKnowledgeEntry, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkKnowledgeEntry{}, err
	}
	response, err := c.api.CreateWorkKnowledgeWithResponse(ctx, project, body)
	if err != nil {
		return apigen.WorkKnowledgeEntry{}, fmt.Errorf("create work knowledge: %w", err)
	}
	if response.JSON201 != nil {
		return *response.JSON201, nil
	}
	return apigen.WorkKnowledgeEntry{}, workResponseError("create work knowledge", response)
}

func (c *Client) GetWorkKnowledge(ctx context.Context, projectID, entryID string) (apigen.WorkKnowledgeEntry, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkKnowledgeEntry{}, err
	}
	entry, err := workUUID(entryID, "knowledge entry ID")
	if err != nil {
		return apigen.WorkKnowledgeEntry{}, err
	}
	response, err := c.api.GetWorkKnowledgeWithResponse(ctx, project, entry)
	if err != nil {
		return apigen.WorkKnowledgeEntry{}, fmt.Errorf("get work knowledge: %w", err)
	}
	if response.JSON200 != nil {
		return *response.JSON200, nil
	}
	return apigen.WorkKnowledgeEntry{}, workResponseError("get work knowledge", response)
}

func (c *Client) UpdateWorkKnowledge(ctx context.Context, projectID, entryID string, body apigen.UpdateWorkKnowledgeRequest) (apigen.WorkKnowledgeEntry, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkKnowledgeEntry{}, err
	}
	entry, err := workUUID(entryID, "knowledge entry ID")
	if err != nil {
		return apigen.WorkKnowledgeEntry{}, err
	}
	response, err := c.api.UpdateWorkKnowledgeWithResponse(ctx, project, entry, body)
	if err != nil {
		return apigen.WorkKnowledgeEntry{}, fmt.Errorf("update work knowledge: %w", err)
	}
	if response.JSON200 != nil {
		return *response.JSON200, nil
	}
	return apigen.WorkKnowledgeEntry{}, workResponseError("update work knowledge", response)
}

func (c *Client) CheckWorkSite(ctx context.Context, projectID, taskID string, input apigen.CheckWorkSiteRequest) (apigen.WorkCheck, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkCheck{}, err
	}
	task, err := workUUID(taskID, "task ID")
	if err != nil {
		return apigen.WorkCheck{}, err
	}
	reply, err := c.api.CheckWorkSiteWithResponse(ctx, project, task, input)
	if err != nil {
		return apigen.WorkCheck{}, fmt.Errorf("verify published site: %w", err)
	}
	if reply.JSON201 == nil {
		return apigen.WorkCheck{}, workResponseError("verify published site", reply)
	}
	return *reply.JSON201, nil
}

func (c *Client) ListWorkChecks(ctx context.Context, projectID string, params *apigen.ListWorkChecksParams) (apigen.WorkChecks, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkChecks{}, err
	}
	reply, err := c.api.ListWorkChecksWithResponse(ctx, project, params)
	if err != nil {
		return apigen.WorkChecks{}, fmt.Errorf("read acceptance evidence: %w", err)
	}
	if reply.JSON200 == nil {
		return apigen.WorkChecks{}, workResponseError("read acceptance evidence", reply)
	}
	return *reply.JSON200, nil
}
