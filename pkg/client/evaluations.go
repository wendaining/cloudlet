package client

import (
	"context"
	"fmt"
	"net/http"

	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/siteartifact"
)

func (c *Client) CreateWorkEvaluation(ctx context.Context, projectID, taskID string, input apigen.CreateWorkEvaluationRequest) (apigen.WorkEvaluation, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkEvaluation{}, err
	}
	task, err := workUUID(taskID, "task ID")
	if err != nil {
		return apigen.WorkEvaluation{}, err
	}
	res, err := c.api.CreateWorkEvaluationWithResponse(ctx, project, task, input)
	if err != nil {
		return apigen.WorkEvaluation{}, fmt.Errorf("create evaluation: %w", err)
	}
	if res.JSON201 == nil {
		return apigen.WorkEvaluation{}, workResponseError("create evaluation", res)
	}
	return *res.JSON201, nil
}

func (c *Client) GetWorkEvaluation(ctx context.Context, projectID, evaluationID string) (apigen.WorkEvaluation, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkEvaluation{}, err
	}
	id, err := workUUID(evaluationID, "evaluation ID")
	if err != nil {
		return apigen.WorkEvaluation{}, err
	}
	res, err := c.api.GetWorkEvaluationWithResponse(ctx, project, id)
	if err != nil {
		return apigen.WorkEvaluation{}, fmt.Errorf("get evaluation: %w", err)
	}
	if res.JSON200 == nil {
		return apigen.WorkEvaluation{}, workResponseError("get evaluation", res)
	}
	return *res.JSON200, nil
}

func (c *Client) EvaluationInput(ctx context.Context, e apigen.WorkEvaluation) ([]byte, error) {
	res, err := c.api.DownloadStaticSiteArtifact(ctx, e.ProjectId.String(), e.SiteName, e.VersionId.String())
	if err != nil {
		return nil, fmt.Errorf("read evaluation input version %s: %w", e.VersionId, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download evaluation input: HTTP %d", res.StatusCode)
	}
	return siteartifact.ReadIndex(res.Body, e.ArchiveDigest)
}
