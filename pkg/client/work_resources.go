package client

import (
	"context"
	"fmt"
	"github.com/wendaining/cloudlet/internal/apigen"
)

func (c *Client) AttachWorkResource(ctx context.Context, projectID, taskID string, input apigen.AttachWorkResourceRequest) (apigen.WorkResource, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkResource{}, err
	}
	task, err := workUUID(taskID, "task ID")
	if err != nil {
		return apigen.WorkResource{}, err
	}
	response, err := c.api.AttachWorkResourceWithResponse(ctx, project, task, input)
	if err != nil {
		return apigen.WorkResource{}, fmt.Errorf("AttachWorkResource: %w", err)
	}
	if response.JSON201 == nil {
		return apigen.WorkResource{}, workResponseError("AttachWorkResource", response)
	}
	return *response.JSON201, nil
}

func (c *Client) ManageWorkResource(ctx context.Context, projectID, resourceID string, input apigen.ManageWorkResourceRequest) (apigen.WorkResource, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkResource{}, err
	}
	resource, err := workUUID(resourceID, "resource ID")
	if err != nil {
		return apigen.WorkResource{}, err
	}
	response, err := c.api.ManageWorkResourceWithResponse(ctx, project, resource, input)
	if err != nil {
		return apigen.WorkResource{}, fmt.Errorf("ManageWorkResource: %w", err)
	}
	if response.JSON200 == nil {
		return apigen.WorkResource{}, workResponseError("ManageWorkResource", response)
	}
	return *response.JSON200, nil
}

func (c *Client) ListWorkResources(ctx context.Context, projectID string, input *apigen.ListWorkResourcesParams) (apigen.WorkResources, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkResources{}, err
	}

	response, err := c.api.ListWorkResourcesWithResponse(ctx, project, input)
	if err != nil {
		return apigen.WorkResources{}, fmt.Errorf("ListWorkResources: %w", err)
	}
	if response.JSON200 == nil {
		return apigen.WorkResources{}, workResponseError("ListWorkResources", response)
	}
	return *response.JSON200, nil
}
