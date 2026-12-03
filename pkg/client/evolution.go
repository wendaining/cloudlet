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
	transport.Timeout = 120 * time.Second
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
		return nil, fmt.Errorf("list evolution runs in project %s: %w", projectUUID, err)
	}
	if resp.JSON200 != nil {
		return *resp.JSON200, nil
	}
	return nil, responseError("list evolution runs", resp.StatusCode(), resp.JSON404, resp.JSONDefault)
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
		return apigen.EvolutionRunSummary{}, fmt.Errorf("create evolution run in project %s: %w", projectUUID, err)
	}
	if resp.JSON201 != nil {
		return *resp.JSON201, nil
	}
	return apigen.EvolutionRunSummary{}, responseError("create evolution run", resp.StatusCode(), resp.JSON400, resp.JSON403, resp.JSON404, resp.JSON503, resp.JSONDefault)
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
		return apigen.EvolutionRunDetail{}, fmt.Errorf("get evolution run %s in project %s: %w", runID, projectUUID, err)
	}
	if resp.JSON200 != nil {
		return *resp.JSON200, nil
	}
	return apigen.EvolutionRunDetail{}, responseError("get evolution run", resp.StatusCode(), resp.JSON404, resp.JSONDefault)
}

func (c *Client) SearchEvolutionHistory(ctx context.Context, projectID string, runID uuid.UUID, body apigen.QueryEvolutionHistoryRequest) ([]apigen.EvolutionHistoryEntry, error) {
	projectUUID, err := parseNonzeroUUID("project ID", projectID)
	if err != nil {
		return nil, err
	}
	if runID == uuid.Nil {
		return nil, fmt.Errorf("run ID must be a nonzero UUID")
	}
	api, err := c.evolutionAPI()
	if err != nil {
		return nil, fmt.Errorf("create evolution API client: %w", err)
	}
	resp, err := api.SearchEvolutionHistoryWithResponse(ctx, projectUUID.String(), runID.String(), body)
	if err != nil {
		return nil, fmt.Errorf("search evolution history for run %s: %w", runID, err)
	}
	if resp.JSON200 != nil {
		return *resp.JSON200, nil
	}
	return nil, responseError("search evolution history", resp.StatusCode(), resp.JSON400, resp.JSON404, resp.JSONDefault)
}

func (c *Client) CheckoutEvolutionCommit(ctx context.Context, projectID string, runID uuid.UUID, commitRef string) (apigen.EvolutionCheckout, error) {
	projectUUID, err := parseNonzeroUUID("project ID", projectID)
	if err != nil {
		return apigen.EvolutionCheckout{}, err
	}
	if runID == uuid.Nil {
		return apigen.EvolutionCheckout{}, fmt.Errorf("run ID must be a nonzero UUID")
	}
	api, err := c.evolutionAPI()
	if err != nil {
		return apigen.EvolutionCheckout{}, fmt.Errorf("create evolution API client: %w", err)
	}
	resp, err := api.CheckoutEvolutionCommitWithResponse(ctx, projectUUID.String(), runID.String(), apigen.CheckoutEvolutionCommitRequest{
		CommitRef: commitRef,
	})
	if err != nil {
		return apigen.EvolutionCheckout{}, fmt.Errorf("checkout evolution commit in run %s: %w", runID, err)
	}
	if resp.JSON200 != nil {
		return *resp.JSON200, nil
	}
	return apigen.EvolutionCheckout{}, responseError("checkout evolution commit", resp.StatusCode(), resp.JSON400, resp.JSON403, resp.JSON404, resp.JSONDefault)
}

func (c *Client) InspectEvolutionCommit(ctx context.Context, projectID string, runID uuid.UUID, body apigen.InspectEvolutionCommitRequest) (apigen.EvolutionInspectResult, error) {
	projectUUID, err := parseNonzeroUUID("project ID", projectID)
	if err != nil {
		return apigen.EvolutionInspectResult{}, err
	}
	if runID == uuid.Nil {
		return apigen.EvolutionInspectResult{}, fmt.Errorf("run ID must be a nonzero UUID")
	}
	api, err := c.evolutionAPI()
	if err != nil {
		return apigen.EvolutionInspectResult{}, fmt.Errorf("create evolution API client: %w", err)
	}
	resp, err := api.InspectEvolutionCommitWithResponse(ctx, projectUUID.String(), runID.String(), body)
	if err != nil {
		return apigen.EvolutionInspectResult{}, fmt.Errorf("inspect evolution commit in run %s: %w", runID, err)
	}
	if resp.JSON200 != nil {
		return *resp.JSON200, nil
	}
	return apigen.EvolutionInspectResult{}, responseError("inspect evolution commit", resp.StatusCode(), resp.JSON400, resp.JSON403, resp.JSON404, resp.JSONDefault)
}

func (c *Client) VerifyEvolutionCommit(ctx context.Context, projectID string, runID uuid.UUID, body apigen.VerifyEvolutionCommitRequest) (apigen.EvolutionVerification, error) {
	projectUUID, err := parseNonzeroUUID("project ID", projectID)
	if err != nil {
		return apigen.EvolutionVerification{}, err
	}
	if runID == uuid.Nil {
		return apigen.EvolutionVerification{}, fmt.Errorf("run ID must be a nonzero UUID")
	}
	api, err := c.evolutionAPI()
	if err != nil {
		return apigen.EvolutionVerification{}, fmt.Errorf("create evolution API client: %w", err)
	}
	resp, err := api.VerifyEvolutionCommitWithResponse(ctx, projectUUID.String(), runID.String(), body)
	if err != nil {
		return apigen.EvolutionVerification{}, fmt.Errorf("verify evolution commit in run %s: %w", runID, err)
	}
	if resp.JSON200 != nil {
		return *resp.JSON200, nil
	}
	return apigen.EvolutionVerification{}, responseError("verify evolution commit", resp.StatusCode(), resp.JSON400, resp.JSON403, resp.JSON404, resp.JSONDefault)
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
		return apigen.EvolutionRunDetail{}, fmt.Errorf("save evolution graph in run %s: %w", runID, err)
	}
	if resp.JSON200 != nil {
		return *resp.JSON200, nil
	}
	return apigen.EvolutionRunDetail{}, responseError("save evolution graph", resp.StatusCode(), resp.JSON400, resp.JSON403, resp.JSON404, resp.JSONDefault)
}

func (c *Client) CleanupEvolutionCheckouts(ctx context.Context, projectID string, runID uuid.UUID) (apigen.EvolutionCleanupResult, error) {
	projectUUID, err := parseNonzeroUUID("project ID", projectID)
	if err != nil {
		return apigen.EvolutionCleanupResult{}, err
	}
	if runID == uuid.Nil {
		return apigen.EvolutionCleanupResult{}, fmt.Errorf("run ID must be a nonzero UUID")
	}
	api, err := c.evolutionAPI()
	if err != nil {
		return apigen.EvolutionCleanupResult{}, fmt.Errorf("create evolution API client: %w", err)
	}
	resp, err := api.CleanupEvolutionCheckoutsWithResponse(ctx, projectUUID.String(), runID.String())
	if err != nil {
		return apigen.EvolutionCleanupResult{}, fmt.Errorf("cleanup evolution checkouts in run %s: %w", runID, err)
	}
	if resp.JSON200 != nil {
		return *resp.JSON200, nil
	}
	return apigen.EvolutionCleanupResult{}, responseError("cleanup evolution checkouts", resp.StatusCode(), resp.JSON403, resp.JSON404, resp.JSONDefault)
}
