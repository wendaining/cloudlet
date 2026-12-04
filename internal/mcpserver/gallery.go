package mcpserver

import (
	"context"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/pkg/client"
)

type publishSiteInput struct {
	ProjectID string `json:"project_id"`
	SiteName  string `json:"site_name"`
	VersionID string `json:"version_id"`
	Hostname  string `json:"hostname"`
}

type sitePublicationOutput struct {
	SiteID    string `json:"site_id"`
	VersionID string `json:"version_id"`
	Hostname  string `json:"hostname"`
	URL       string `json:"url"`
}

type screenshotOutput struct {
	ID             string `json:"id"`
	ArtifactDigest string `json:"artifact_digest"`
}

type containerInput struct {
	ProjectID      string                        `json:"project_id"`
	IdempotencyKey string                        `json:"idempotency_key"`
	Container      apigen.CreateContainerRequest `json:"container"`
}

type containerOutput struct {
	ID         string `json:"id"`
	Hostname   string `json:"hostname"`
	PathPrefix string `json:"path_prefix"`
}

type browserTarget struct {
	ProjectID string `json:"project_id"`
	SessionID string `json:"session_id"`
}

func (input browserTarget) target() browserTarget { return input }

type browserAttachmentInput struct {
	browserTarget
	ArtifactID      string `json:"artifact_id"`
	ArtifactKind    string `json:"artifact_kind"`
	SourceSessionID string `json:"source_session_id"`
	Selector        string `json:"selector"`
}

type browserClickInput struct {
	browserTarget
	Selector string `json:"selector"`
}

type browserWaitInput struct {
	browserTarget
	Wait apigen.WaitForBrowserPageRequest `json:"wait"`
}

type browserActionOutput struct {
	Completed bool `json:"completed"`
}

func registerGalleryTools(server *mcp.Server, endpoint string) {
	mcp.AddTool(server, &mcp.Tool{Name: "publish_static_site_version", Description: "Publish a previously uploaded static site version in a project you own."},
		func(ctx context.Context, req *mcp.CallToolRequest, input publishSiteInput) (*mcp.CallToolResult, sitePublicationOutput, error) {
			api, err := requestClient(endpoint, req)
			if err != nil {
				return nil, sitePublicationOutput{}, err
			}
			versionID, err := parseNonzeroUUID("version_id", input.VersionID)
			if err != nil {
				return nil, sitePublicationOutput{}, err
			}
			result, err := api.PublishStaticSiteVersion(ctx, input.ProjectID, input.SiteName, versionID, input.Hostname)
			return nil, sitePublicationOutput{SiteID: result.SiteId.String(), VersionID: result.VersionId.String(), Hostname: result.Hostname, URL: result.Url}, err
		})
	mcp.AddTool(server, &mcp.Tool{Name: "create_container", Description: "Deploy an HTTP container in an authorized project with an immutable image and optional public path prefix."},
		func(ctx context.Context, req *mcp.CallToolRequest, input containerInput) (*mcp.CallToolResult, containerOutput, error) {
			api, err := requestClient(endpoint, req)
			if err != nil {
				return nil, containerOutput{}, err
			}
			result, err := api.CreateContainer(ctx, input.ProjectID, input.IdempotencyKey, input.Container)
			return nil, containerOutput{ID: result.Id.String(), Hostname: result.Hostname, PathPrefix: result.PathPrefix}, err
		})
	addBrowserAction(server, endpoint, "capture_browser_screenshot", "Save a screenshot as an artifact of the authorized Browser Run session.",
		func(ctx context.Context, api *client.Client, session uuid.UUID, input browserTarget) (screenshotOutput, error) {
			result, err := api.CaptureBrowserScreenshot(ctx, input.ProjectID, session)
			return screenshotOutput{ID: result.Id.String(), ArtifactDigest: result.ArtifactDigest}, err
		})
	addBrowserAction(server, endpoint, "attach_browser_artifact", "Attach a screenshot or download from the same project to a file input.",
		func(ctx context.Context, api *client.Client, session uuid.UUID, input browserAttachmentInput) (browserActionOutput, error) {
			artifact, err := parseNonzeroUUID("artifact_id", input.ArtifactID)
			if err != nil {
				return browserActionOutput{}, err
			}
			source, err := parseNonzeroUUID("source_session_id", input.SourceSessionID)
			if err != nil {
				return browserActionOutput{}, err
			}
			err = api.AttachBrowserArtifact(ctx, input.ProjectID, session, apigen.AttachBrowserArtifactRequest{
				ArtifactKind: apigen.AttachBrowserArtifactRequestArtifactKind(input.ArtifactKind),
				ArtifactId:   artifact, SourceSessionId: source, Selector: input.Selector,
			})
			return browserActionOutput{Completed: err == nil}, err
		})
	addBrowserAction(server, endpoint, "click_browser_page", "Click the uniquely matched element in the default page.",
		func(ctx context.Context, api *client.Client, session uuid.UUID, input browserClickInput) (browserActionOutput, error) {
			err := api.ClickBrowserPage(ctx, input.ProjectID, session, apigen.ClickBrowserPageRequest{Selector: input.Selector})
			return browserActionOutput{Completed: err == nil}, err
		})
	addBrowserAction(server, endpoint, "wait_for_browser_page", "Wait for the default page to be ready or contain the expected text.",
		func(ctx context.Context, api *client.Client, session uuid.UUID, input browserWaitInput) (browserActionOutput, error) {
			err := api.WaitForBrowserPage(ctx, input.ProjectID, session, input.Wait)
			return browserActionOutput{Completed: err == nil}, err
		})
	addBrowserAction(server, endpoint, "close_browser_session", "Release an authorized Browser Run session.",
		func(ctx context.Context, api *client.Client, session uuid.UUID, input browserTarget) (browserActionOutput, error) {
			_, err := api.CloseBrowserSession(ctx, input.ProjectID, session)
			return browserActionOutput{Completed: err == nil}, err
		})
}

func addBrowserAction[I interface{ target() browserTarget }, O any](server *mcp.Server, endpoint, name, description string, action func(context.Context, *client.Client, uuid.UUID, I) (O, error)) {
	mcp.AddTool(server, &mcp.Tool{Name: name, Description: description},
		func(ctx context.Context, req *mcp.CallToolRequest, input I) (*mcp.CallToolResult, O, error) {
			var empty O
			session, err := parseNonzeroUUID("session_id", input.target().SessionID)
			if err != nil {
				return nil, empty, err
			}
			api, err := requestClient(endpoint, req)
			if err != nil {
				return nil, empty, err
			}
			result, err := action(ctx, api, session, input)
			return nil, result, err
		})
}
