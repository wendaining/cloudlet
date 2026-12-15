package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/pkg/client"
)

func registerFeedTools(server *mcp.Server, endpoint string) {
	boardTool(server, endpoint, "list_project_activity", "Read project task events newest first. Set decisions_only for questions, decisions and responses. Use next_before for older entries.",
		func(ctx context.Context, api *client.Client, in struct {
			projectInput
			apigen.ListWorkProjectActivityParams
		}) (apigen.WorkActivityFeed, error) {
			return api.ListWorkProjectActivity(ctx, in.ProjectID, &in.ListWorkProjectActivityParams)
		})
	boardTool(server, endpoint, "get_task_watch", "Check the signed-in account's watch, latest event ID and unread count for a task.",
		func(ctx context.Context, api *client.Client, in taskRef) (apigen.WorkTaskWatch, error) {
			return api.GetWorkWatch(ctx, in.ProjectID, in.TaskID)
		})
	boardTool(server, endpoint, "change_task_watch", "Change only your own task watch. Use action watch for future updates, unwatch to stop or read with through_event_id to mark this task read through a specific update.",
		func(ctx context.Context, api *client.Client, in struct {
			taskRef
			apigen.ChangeWorkWatchRequest
		}) (apigen.WorkTaskWatch, error) {
			return api.ChangeWorkWatch(ctx, in.ProjectID, in.TaskID, in.ChangeWorkWatchRequest)
		})
	boardTool(server, endpoint, "list_watched_tasks", "List your watched tasks in current projects, including tasks without new updates.",
		func(ctx context.Context, api *client.Client, in apigen.ListWorkWatchesParams) (apigen.WorkWatchPage, error) {
			return api.ListWorkWatches(ctx, &in)
		})
	boardTool(server, endpoint, "list_watched_updates", "List your updates since watching each task, excluding tool logs. Set unread_only for unread updates.",
		func(ctx context.Context, api *client.Client, in apigen.ListWorkUpdatesParams) (apigen.WorkActivityFeed, error) {
			return api.ListWorkUpdates(ctx, &in)
		})
	boardTool(server, endpoint, "list_inbox_history", "List resolved requests addressed to or handled by the signed-in account in current projects.",
		func(ctx context.Context, api *client.Client, in apigen.ListWorkInboxHistoryParams) (apigen.WorkRequestHistory, error) {
			return api.ListWorkInboxHistory(ctx, &in)
		})
}
