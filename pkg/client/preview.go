package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/wendaining/cloudlet/internal/apigen"
)

// SitePublication distinguishes an unpublished site from an unavailable API.
func (c *Client) SitePublication(ctx context.Context, projectID, site string) (*apigen.StaticSiteActivePublication, error) {
	response, err := c.api.GetStaticSitePublicationWithResponse(ctx, projectID, site)
	if err != nil {
		return nil, fmt.Errorf("inspect site %s: %w", site, err)
	}
	if response.JSON404 != nil {
		return nil, nil
	}
	if response.JSON200 == nil {
		return nil, workResponseError("inspect site", response)
	}
	return response.JSON200, nil
}

func (c *Client) UploadPreview(ctx context.Context, projectID, site string, data []byte) (apigen.StaticSiteVersion, error) {
	headers, err := json.Marshal(map[string]string{
		"Content-Security-Policy": "default-src 'none'; sandbox allow-scripts; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'",
		"Cache-Control":           "no-store", "Referrer-Policy": "no-referrer", "X-Content-Type-Options": "nosniff",
	})
	if err != nil {
		return apigen.StaticSiteVersion{}, err
	}
	params := apigen.UploadStaticSiteVersionParams{XCloudletSiteHeaders: new(string(headers))}
	response, err := c.api.UploadStaticSiteVersionWithBodyWithResponse(ctx, projectID, site, &params, "application/zip", bytes.NewReader(data))
	if err != nil {
		return apigen.StaticSiteVersion{}, fmt.Errorf("upload preview %s: %w", site, err)
	}
	if response.JSON201 == nil {
		return apigen.StaticSiteVersion{}, workResponseError("upload preview", response)
	}
	return *response.JSON201, nil
}

func (c *Client) ActivatePreview(ctx context.Context, projectID, site string, version apigen.StaticSiteVersion, previous *apigen.StaticSiteActivePublication) (string, error) {
	host := site + ".localhost"
	if previous == nil {
		published, err := c.PublishStaticSiteVersion(ctx, projectID, site, version.Id, host)
		if err != nil {
			return "", err
		}
		if published.VersionId != version.Id || published.Hostname != host {
			return "", fmt.Errorf("published site does not match version %s", version.Id)
		}
		return published.Url, nil
	}
	if previous.Hostname != host || previous.SiteId != version.SiteId {
		return "", fmt.Errorf("preview %s is not the selected site", site)
	}
	result, err := c.api.ActivateStaticSiteVersionWithResponse(ctx, projectID, site, version.Id.String(), apigen.StaticSiteActivationRequest{ExpectedRevision: previous.Revision})
	if err != nil {
		return "", fmt.Errorf("activate site %s: %w", site, err)
	}
	if result.JSON200 == nil {
		return "", workResponseError("activate preview", result)
	}
	if result.JSON200.Hostname != host || result.JSON200.VersionId != version.Id {
		return "", fmt.Errorf("active site does not match version %s", version.Id)
	}
	return result.JSON200.Url, nil
}
