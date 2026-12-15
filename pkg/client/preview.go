package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"

	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/sitehttp"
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

// PreviewPublication checks the selected site before the watcher starts work.
// The activation transaction checks the single-host condition again.
func (c *Client) PreviewPublication(ctx context.Context, projectID, site, hostname string) (*apigen.StaticSiteActivePublication, error) {
	host, err := sitehttp.PreviewHostname(hostname)
	if err != nil {
		return nil, err
	}
	active, err := c.SitePublication(ctx, projectID, site)
	if err != nil || active == nil {
		return nil, err
	}
	if active.Hostname != host {
		return nil, fmt.Errorf("preview site %s already serves a different host", site)
	}
	domains, err := c.api.ListStaticSiteDomainsWithResponse(ctx, projectID, site)
	if err != nil {
		return nil, fmt.Errorf("inspect preview domains for %s: %w", site, err)
	}
	if domains.JSON200 == nil {
		return nil, workResponseError("inspect preview domains", domains)
	}
	if items := domains.JSON200.Items; len(items) != 1 || !items[0].Primary || items[0].Hostname != host {
		return nil, fmt.Errorf("preview site %s must serve only %s", site, host)
	}
	return active, nil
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
	return c.ActivatePreviewAt(ctx, projectID, site, site+".localhost", version, previous)
}

// ActivatePreviewAt publishes a preview at a single, explicitly chosen local hostname.
func (c *Client) ActivatePreviewAt(ctx context.Context, projectID, site, hostname string, version apigen.StaticSiteVersion, previous *apigen.StaticSiteActivePublication) (string, error) {
	host, err := sitehttp.PreviewHostname(hostname)
	if err != nil {
		return "", err
	}
	if previous == nil {
		published, err := c.PublishStaticSiteVersion(ctx, projectID, site, version.Id, host)
		if err != nil {
			return "", err
		}
		return previewLink(host, version, published)
	}
	if previous.Hostname != host || previous.SiteId != version.SiteId {
		return "", fmt.Errorf("preview %s is not the selected site", site)
	}
	result, err := c.api.ActivateStaticSiteVersionWithResponse(ctx, projectID, site, version.Id.String(), apigen.StaticSiteActivationRequest{
		ExpectedRevision: previous.Revision, ExpectedSingleHostname: &host,
	})
	if err != nil {
		return "", fmt.Errorf("activate site %s: %w", site, err)
	}
	if result.JSON200 == nil {
		return "", workResponseError("activate preview", result)
	}
	active := result.JSON200
	return previewLink(host, version, apigen.StaticSitePublication{
		SiteId: active.SiteId, Hostname: active.Hostname, VersionId: active.VersionId, Url: active.Url,
	})
}

func previewLink(host string, version apigen.StaticSiteVersion, published apigen.StaticSitePublication) (string, error) {
	if published.Hostname != host || published.SiteId != version.SiteId || published.VersionId != version.Id {
		return "", fmt.Errorf("published site does not match version %s at %s", version.Id, host)
	}
	return previewRootURL(host, published.Url)
}

func previewRootURL(host, rawURL string) (string, error) {
	link, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("read preview URL for %s: %w", host, err)
	}
	if (link.Scheme != "http" && link.Scheme != "https") || link.User != nil || link.Hostname() != host ||
		link.EscapedPath() != "/" || link.RawQuery != "" || link.ForceQuery || link.Fragment != "" {
		return "", fmt.Errorf("preview URL does not serve the root of %s", host)
	}
	return rawURL, nil
}
