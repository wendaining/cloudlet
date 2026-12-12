package client

import (
	"context"
	"fmt"

	"github.com/wendaining/cloudlet/internal/apigen"
)

// GetProjectResources returns the read-only status of all Workers and
// containers belonging to the authorized project.
func (c *Client) GetProjectResources(ctx context.Context, projectID string) (apigen.ProjectResources, error) {
	response, err := c.api.GetProjectResourcesWithResponse(ctx, projectID)
	if err != nil {
		return apigen.ProjectResources{}, fmt.Errorf("get project %q resources: %w", projectID, err)
	}
	if response.JSON200 != nil {
		return *response.JSON200, nil
	}
	return apigen.ProjectResources{}, responseError(
		fmt.Sprintf("get project %q resources", projectID),
		response.StatusCode(),
		response.JSON401,
		response.JSON404,
		response.JSON409,
		response.JSON503,
		response.JSONDefault,
	)
}
