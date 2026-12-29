package client

import (
	"context"
	"fmt"

	"github.com/wendaining/cloudlet/internal/apigen"
)

func (c *Client) ListWorkPlans(ctx context.Context, projectID string, params *apigen.ListWorkPlansParams) (apigen.WorkPlanPage, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkPlanPage{}, err
	}
	response, err := c.api.ListWorkPlansWithResponse(ctx, project, params)
	if err != nil {
		return apigen.WorkPlanPage{}, fmt.Errorf("list work plans: %w", err)
	}
	if response.JSON200 == nil {
		return apigen.WorkPlanPage{}, workResponseError("list work plans", response)
	}
	return *response.JSON200, nil
}

func (c *Client) CreateWorkPlan(ctx context.Context, projectID string, body apigen.CreateWorkPlanRequest) (apigen.WorkPlanDetail, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkPlanDetail{}, err
	}
	response, err := c.api.CreateWorkPlanWithResponse(ctx, project, body)
	if err != nil {
		return apigen.WorkPlanDetail{}, fmt.Errorf("create work plan: %w", err)
	}
	if response.JSON201 == nil {
		return apigen.WorkPlanDetail{}, workResponseError("create work plan", response)
	}
	return *response.JSON201, nil
}

func (c *Client) GetWorkPlan(ctx context.Context, projectID, planID string) (apigen.WorkPlanDetail, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkPlanDetail{}, err
	}
	plan, err := workUUID(planID, "plan ID")
	if err != nil {
		return apigen.WorkPlanDetail{}, err
	}
	response, err := c.api.GetWorkPlanWithResponse(ctx, project, plan)
	if err != nil {
		return apigen.WorkPlanDetail{}, fmt.Errorf("get work plan: %w", err)
	}
	if response.JSON200 == nil {
		return apigen.WorkPlanDetail{}, workResponseError("get work plan", response)
	}
	return *response.JSON200, nil
}

func (c *Client) UpdateWorkPlan(ctx context.Context, projectID, planID string, body apigen.UpdateWorkPlanRequest) (apigen.WorkPlanDetail, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkPlanDetail{}, err
	}
	plan, err := workUUID(planID, "plan ID")
	if err != nil {
		return apigen.WorkPlanDetail{}, err
	}
	response, err := c.api.UpdateWorkPlanWithResponse(ctx, project, plan, body)
	if err != nil {
		return apigen.WorkPlanDetail{}, fmt.Errorf("update work plan: %w", err)
	}
	if response.JSON200 == nil {
		return apigen.WorkPlanDetail{}, workResponseError("update work plan", response)
	}
	return *response.JSON200, nil
}
