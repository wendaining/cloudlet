package client

import (
	"context"
	"fmt"
	"net/http"

	"github.com/wendaining/cloudlet/internal/apigen"
)

func (c *Client) PinWorkKnowledge(ctx context.Context, projectID, taskID string, input apigen.PinWorkKnowledgeRequest) (apigen.WorkKnowledgeReference, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkKnowledgeReference{}, err
	}
	task, err := workUUID(taskID, "task ID")
	if err != nil {
		return apigen.WorkKnowledgeReference{}, err
	}
	response, err := c.api.PinWorkKnowledgeWithResponse(ctx, project, task, input)
	if err != nil {
		return apigen.WorkKnowledgeReference{}, fmt.Errorf("pin knowledge to task %s: %w", taskID, err)
	}
	if response.JSON201 == nil {
		return apigen.WorkKnowledgeReference{}, workResponseError("pin task knowledge", response)
	}
	return *response.JSON201, nil
}

func (c *Client) UnpinWorkKnowledge(ctx context.Context, projectID, taskID, referenceID string, expectedVersion int) error {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return err
	}
	task, err := workUUID(taskID, "task ID")
	if err != nil {
		return err
	}
	ref, err := workUUID(referenceID, "reference ID")
	if err != nil {
		return err
	}
	response, err := c.api.UnpinWorkKnowledgeWithResponse(ctx, project, task, ref, &apigen.UnpinWorkKnowledgeParams{ExpectedVersion: expectedVersion})
	if err != nil {
		return fmt.Errorf("unpin task knowledge %s: %w", referenceID, err)
	}
	if response.StatusCode() != http.StatusNoContent {
		return workResponseError("unpin task knowledge", response)
	}
	return nil
}
