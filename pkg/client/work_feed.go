package client

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
)

func feedReply[T any](operation string, response interface {
	workAPIResponse
	GetJSON200() *T
}, err error) (T, error) {
	var zero T
	if err != nil {
		return zero, fmt.Errorf("%s: %w", operation, err)
	}
	if value := response.GetJSON200(); value != nil {
		return *value, nil
	}
	return zero, workResponseError(operation, response)
}

func watchIDs(projectID, taskID string) (uuid.UUID, uuid.UUID, error) {
	project, err := workUUID(projectID, "project ID")
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	task, err := workUUID(taskID, "task ID")
	return project, task, err
}

func (c *Client) GetWorkWatch(ctx context.Context, projectID, taskID string) (apigen.WorkTaskWatch, error) {
	p, t, err := watchIDs(projectID, taskID)
	if err != nil {
		return apigen.WorkTaskWatch{}, err
	}
	v, err := c.api.GetWorkWatchWithResponse(ctx, p, t)
	return feedReply[apigen.WorkTaskWatch]("read task watch", v, err)
}

func (c *Client) ChangeWorkWatch(ctx context.Context, projectID, taskID string, body apigen.ChangeWorkWatchRequest) (apigen.WorkTaskWatch, error) {
	p, t, err := watchIDs(projectID, taskID)
	if err != nil {
		return apigen.WorkTaskWatch{}, err
	}
	v, err := c.api.ChangeWorkWatchWithResponse(ctx, p, t, body)
	return feedReply[apigen.WorkTaskWatch]("change task watch", v, err)
}

func (c *Client) ListWorkWatches(ctx context.Context, params *apigen.ListWorkWatchesParams) (apigen.WorkWatchPage, error) {
	v, err := c.api.ListWorkWatchesWithResponse(ctx, params)
	return feedReply[apigen.WorkWatchPage]("list watched tasks", v, err)
}

func (c *Client) ListWorkInboxHistory(ctx context.Context, params *apigen.ListWorkInboxHistoryParams) (apigen.WorkRequestHistory, error) {
	v, err := c.api.ListWorkInboxHistoryWithResponse(ctx, params)
	return feedReply[apigen.WorkRequestHistory]("list inbox history", v, err)
}

func (c *Client) ListWorkProjectActivity(ctx context.Context, projectID string, params *apigen.ListWorkProjectActivityParams) (apigen.WorkActivityFeed, error) {
	p, err := workUUID(projectID, "project ID")
	if err != nil {
		return apigen.WorkActivityFeed{}, err
	}
	v, err := c.api.ListWorkProjectActivityWithResponse(ctx, p, params)
	return feedReply[apigen.WorkActivityFeed]("list project activity", v, err)
}

func (c *Client) ListWorkUpdates(ctx context.Context, params *apigen.ListWorkUpdatesParams) (apigen.WorkActivityFeed, error) {
	v, err := c.api.ListWorkUpdatesWithResponse(ctx, params)
	return feedReply[apigen.WorkActivityFeed]("list watched updates", v, err)
}
