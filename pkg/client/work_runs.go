package client

import (
	"context"
	"fmt"
	"github.com/wendaining/cloudlet/internal/apigen"
)

func (c *Client) ListWorkExecutors(ctx context.Context, projectID string) (apigen.WorkExecutors, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkExecutors{}, err
	}
	response, err := c.api.ListWorkExecutorsWithResponse(ctx, project)
	if err != nil {
		return apigen.WorkExecutors{}, fmt.Errorf("list executor contacts: %w", err)
	}
	if response.JSON200 == nil {
		return apigen.WorkExecutors{}, workResponseError("list executor contacts", response)
	}
	return *response.JSON200, nil
}

func (c *Client) ListWorkRuns(ctx context.Context, projectID string, input *apigen.ListWorkRunsParams) (apigen.WorkRuns, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkRuns{}, err
	}

	response, err := c.api.ListWorkRunsWithResponse(ctx, project, input)
	if err != nil {
		return apigen.WorkRuns{}, fmt.Errorf("list agent runs: %w", err)
	}
	if response.JSON200 == nil {
		return apigen.WorkRuns{}, workResponseError("list agent runs", response)
	}
	return *response.JSON200, nil
}

func (c *Client) QueueWorkRun(ctx context.Context, projectID, taskID string, input apigen.QueueWorkRunRequest) (apigen.WorkRun, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkRun{}, err
	}
	task, err := workUUID(taskID, "task ID")
	if err != nil {
		return apigen.WorkRun{}, err
	}
	response, err := c.api.QueueWorkRunWithResponse(ctx, project, task, input)
	if err != nil {
		return apigen.WorkRun{}, fmt.Errorf("queue a task: %w", err)
	}
	if response.JSON201 == nil {
		return apigen.WorkRun{}, workResponseError("queue a task", response)
	}
	return *response.JSON201, nil
}

func (c *Client) ClaimWorkRun(ctx context.Context, projectID string, input apigen.ClaimWorkRunRequest) (apigen.WorkClaim, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkClaim{}, err
	}

	response, err := c.api.ClaimWorkRunWithResponse(ctx, project, input)
	if err != nil {
		return apigen.WorkClaim{}, fmt.Errorf("claim a task: %w", err)
	}
	if response.JSON200 == nil {
		return apigen.WorkClaim{}, workResponseError("claim a task", response)
	}
	return *response.JSON200, nil
}

func (c *Client) RenewWorkRun(ctx context.Context, projectID, runID string, input apigen.RenewWorkRunRequest) (apigen.WorkRun, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkRun{}, err
	}
	run, err := workUUID(runID, "run ID")
	if err != nil {
		return apigen.WorkRun{}, err
	}
	response, err := c.api.RenewWorkRunWithResponse(ctx, project, run, input)
	if err != nil {
		return apigen.WorkRun{}, fmt.Errorf("renew an agent lease: %w", err)
	}
	if response.JSON200 == nil {
		return apigen.WorkRun{}, workResponseError("renew an agent lease", response)
	}
	return *response.JSON200, nil
}

func (c *Client) ReportWorkRun(ctx context.Context, projectID, runID string, input apigen.ReportWorkRunRequest) (apigen.WorkTaskEvent, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkTaskEvent{}, err
	}
	run, err := workUUID(runID, "run ID")
	if err != nil {
		return apigen.WorkTaskEvent{}, err
	}
	response, err := c.api.ReportWorkRunWithResponse(ctx, project, run, input)
	if err != nil {
		return apigen.WorkTaskEvent{}, fmt.Errorf("record an agent event: %w", err)
	}
	if response.JSON200 == nil {
		return apigen.WorkTaskEvent{}, workResponseError("record an agent event", response)
	}
	return *response.JSON200, nil
}

func (c *Client) CancelWorkRun(ctx context.Context, projectID, runID string, input apigen.CancelWorkRunRequest) (apigen.WorkRun, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkRun{}, err
	}
	run, err := workUUID(runID, "run ID")
	if err != nil {
		return apigen.WorkRun{}, err
	}
	response, err := c.api.CancelWorkRunWithResponse(ctx, project, run, input)
	if err != nil {
		return apigen.WorkRun{}, fmt.Errorf("cancel an agent run: %w", err)
	}
	if response.JSON200 == nil {
		return apigen.WorkRun{}, workResponseError("cancel an agent run", response)
	}
	return *response.JSON200, nil
}
