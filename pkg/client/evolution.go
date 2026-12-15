package client

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
)

func (c *Client) evolutionAPI() (*apigen.ClientWithResponses, error) {
	transport := *c.apiHTTP
	// Verification can spend 90 seconds preparing a pinned image before a
	// two-minute run, followed by log collection and container removal.
	transport.Timeout = 5 * time.Minute
	return apigen.NewClientWithResponses(c.endpoint.String(), apigen.WithHTTPClient(&transport), apigen.WithRequestEditorFn(c.addSessionCookie))
}

func (c *Client) ListEvolutionRuns(ctx context.Context, projectID string) ([]apigen.EvolutionRunSummary, error) {
	projectUUID, err := parseNonzeroUUID("project ID", projectID)
	if err != nil {
		return nil, err
	}
	api, err := c.evolutionAPI()
	if err != nil {
		return nil, fmt.Errorf("create evolution API client: %w", err)
	}
	resp, err := api.ListEvolutionRunsWithResponse(ctx, projectUUID.String())
	if err != nil {
		return nil, fmt.Errorf("list evolution runs: %w", err)
	}
	if resp.JSON200 != nil {
		return *resp.JSON200, nil
	}
	return nil, responseError("list evolution runs", resp.StatusCode(), resp.JSONDefault)
}

func (c *Client) CreateEvolutionRun(ctx context.Context, projectID string, body apigen.CreateEvolutionRunRequest) (apigen.EvolutionRunSummary, error) {
	projectUUID, err := parseNonzeroUUID("project ID", projectID)
	if err != nil {
		return apigen.EvolutionRunSummary{}, err
	}
	api, err := c.evolutionAPI()
	if err != nil {
		return apigen.EvolutionRunSummary{}, fmt.Errorf("create evolution API client: %w", err)
	}
	resp, err := api.CreateEvolutionRunWithResponse(ctx, projectUUID.String(), body)
	if err != nil {
		return apigen.EvolutionRunSummary{}, fmt.Errorf("create evolution run: %w", err)
	}
	if resp.JSON201 != nil {
		return *resp.JSON201, nil
	}
	return apigen.EvolutionRunSummary{}, responseError("create evolution run", resp.StatusCode(), resp.JSONDefault)
}

func (c *Client) GetEvolutionRun(ctx context.Context, projectID string, runID uuid.UUID) (apigen.EvolutionRunDetail, error) {
	projectUUID, err := parseNonzeroUUID("project ID", projectID)
	if err != nil {
		return apigen.EvolutionRunDetail{}, err
	}
	if runID == uuid.Nil {
		return apigen.EvolutionRunDetail{}, fmt.Errorf("run ID must be a nonzero UUID")
	}
	api, err := c.evolutionAPI()
	if err != nil {
		return apigen.EvolutionRunDetail{}, fmt.Errorf("create evolution API client: %w", err)
	}
	resp, err := api.GetEvolutionRunWithResponse(ctx, projectUUID.String(), runID.String())
	if err != nil {
		return apigen.EvolutionRunDetail{}, fmt.Errorf("get evolution run %s: %w", runID, err)
	}
	if resp.JSON200 != nil {
		return *resp.JSON200, nil
	}
	return apigen.EvolutionRunDetail{}, responseError("get evolution run", resp.StatusCode(), resp.JSONDefault)
}

func (c *Client) SaveEvolutionGraph(ctx context.Context, projectID string, runID uuid.UUID, body apigen.SaveEvolutionGraphRequest) (apigen.EvolutionRunDetail, error) {
	projectUUID, err := parseNonzeroUUID("project ID", projectID)
	if err != nil {
		return apigen.EvolutionRunDetail{}, err
	}
	if runID == uuid.Nil {
		return apigen.EvolutionRunDetail{}, fmt.Errorf("run ID must be a nonzero UUID")
	}
	api, err := c.evolutionAPI()
	if err != nil {
		return apigen.EvolutionRunDetail{}, fmt.Errorf("create evolution API client: %w", err)
	}
	resp, err := api.SaveEvolutionGraphWithResponse(ctx, projectUUID.String(), runID.String(), body)
	if err != nil {
		return apigen.EvolutionRunDetail{}, fmt.Errorf("save evolution graph %s: %w", runID, err)
	}
	if resp.JSON200 != nil {
		return *resp.JSON200, nil
	}
	return apigen.EvolutionRunDetail{}, responseError("save evolution graph", resp.StatusCode(), resp.JSONDefault)
}

func (c *Client) RunEvolutionAction(ctx context.Context, projectID string, runID uuid.UUID, body apigen.EvolutionActionRequest) (apigen.EvolutionActionResult, error) {
	projectUUID, err := parseNonzeroUUID("project ID", projectID)
	if err != nil {
		return apigen.EvolutionActionResult{}, err
	}
	if runID == uuid.Nil {
		return apigen.EvolutionActionResult{}, fmt.Errorf("run ID must be a nonzero UUID")
	}
	api, err := c.evolutionAPI()
	if err != nil {
		return apigen.EvolutionActionResult{}, fmt.Errorf("create evolution API client: %w", err)
	}
	resp, err := api.RunEvolutionActionWithResponse(ctx, projectUUID.String(), runID.String(), body)
	if err != nil {
		return apigen.EvolutionActionResult{}, fmt.Errorf("run evolution action %s: %w", body.Action, err)
	}
	if resp.JSON200 != nil {
		result := *resp.JSON200
		if result.Action != body.Action ||
			(body.Action == "history" && result.History == nil) ||
			(body.Action == "checkout" && result.Checkout == nil) ||
			(body.Action == "inspect" && result.Inspect == nil) ||
			(body.Action == "verify" && result.Verification == nil) ||
			(body.Action == "cleanup" && result.CleanedCount == nil) {
			return apigen.EvolutionActionResult{}, fmt.Errorf("missing result for evolution action %s", body.Action)
		}
		return result, nil
	}
	return apigen.EvolutionActionResult{}, responseError("run evolution action", resp.StatusCode(), resp.JSONDefault)
}
