package client

import (
	"context"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
)

// CreateContainer uses the same project authorization and idempotency as HTTP callers.
func (c *Client) CreateContainer(ctx context.Context, projectID, key string, request apigen.CreateContainerRequest) (apigen.Container, error) {
	api, err := c.runtimeAPI()
	if err != nil {
		return apigen.Container{}, err
	}
	response, err := api.CreateContainerWithResponse(ctx, projectID, &apigen.CreateContainerParams{IdempotencyKey: key}, request)
	if err != nil {
		return apigen.Container{}, fmt.Errorf("create container %q in project %s: %w", request.Name, projectID, err)
	}
	if response.JSON201 != nil {
		return *response.JSON201, nil
	}
	if response.JSON200 != nil && response.JSON200.OperationOutcome != "failed" {
		return *response.JSON200, nil
	}
	for _, failure := range []*apigen.Container{response.JSON200, response.JSON422, response.JSON429} {
		if failure != nil {
			return *failure, fmt.Errorf("create container %q: %s (HTTP %d, operation %s)", request.Name, failure.Failure, response.StatusCode(), failure.OperationId)
		}
	}
	return apigen.Container{}, responseError("create container", response.StatusCode(), response.JSON400, response.JSON401, response.JSON403, response.JSON404, response.JSON409, response.JSON500, response.JSON503, response.JSONDefault)
}

// PublishStaticSiteVersion activates an uploaded version at a public root hostname.
func (c *Client) PublishStaticSiteVersion(ctx context.Context, projectID, site string, version uuid.UUID, host string) (apigen.StaticSitePublication, error) {
	response, err := c.api.PublishStaticSiteVersionWithResponse(ctx, projectID, site, version.String(), apigen.StaticSitePublicationRequest{Hostname: host})
	if err != nil {
		return apigen.StaticSitePublication{}, fmt.Errorf("publish static site %q version %s: %w", site, version, err)
	}
	if response.JSON200 != nil {
		return *response.JSON200, nil
	}
	return apigen.StaticSitePublication{}, responseError("publish static site", response.StatusCode(), response.JSON400, response.JSON401, response.JSON403, response.JSON404, response.JSON409, response.JSON503, response.JSONDefault)
}

func (c *Client) CaptureBrowserScreenshot(ctx context.Context, projectID string, session uuid.UUID) (apigen.BrowserScreenshot, error) {
	api, err := c.runtimeAPI()
	if err != nil {
		return apigen.BrowserScreenshot{}, err
	}
	response, err := api.CaptureBrowserScreenshotWithResponse(ctx, projectID, session, nil)
	if err != nil {
		return apigen.BrowserScreenshot{}, fmt.Errorf("capture screenshot in session %s: %w", session, err)
	}
	if response.JSON201 != nil {
		return *response.JSON201, nil
	}
	return apigen.BrowserScreenshot{}, responseError("capture browser screenshot", response.StatusCode(), response.JSON422, response.JSONDefault)
}

func (c *Client) AttachBrowserArtifact(ctx context.Context, projectID string, session uuid.UUID, input apigen.AttachBrowserArtifactRequest) error {
	api, err := c.runtimeAPI()
	if err != nil {
		return err
	}
	response, err := api.AttachBrowserArtifactWithResponse(ctx, projectID, session, input)
	if err != nil {
		return fmt.Errorf("attach artifact in browser session %s: %w", session, err)
	}
	if response.StatusCode() == http.StatusNoContent {
		return nil
	}
	return responseError("attach browser artifact", response.StatusCode(), response.JSONDefault)
}

func (c *Client) ClickBrowserPage(ctx context.Context, projectID string, session uuid.UUID, input apigen.ClickBrowserPageRequest) error {
	api, err := c.runtimeAPI()
	if err != nil {
		return err
	}
	response, err := api.ClickBrowserPageWithResponse(ctx, projectID, session, input)
	if err != nil {
		return fmt.Errorf("click in browser session %s: %w", session, err)
	}
	if response.StatusCode() == http.StatusNoContent {
		return nil
	}
	return responseError("click browser page", response.StatusCode(), response.JSONDefault)
}

func (c *Client) WaitForBrowserPage(ctx context.Context, projectID string, session uuid.UUID, input apigen.WaitForBrowserPageRequest) error {
	api, err := c.runtimeAPI()
	if err != nil {
		return err
	}
	response, err := api.WaitForBrowserPageWithResponse(ctx, projectID, session, input)
	if err != nil {
		return fmt.Errorf("wait for browser session %s: %w", session, err)
	}
	if response.StatusCode() == http.StatusNoContent {
		return nil
	}
	return responseError("wait for browser page", response.StatusCode(), response.JSON504, response.JSONDefault)
}
