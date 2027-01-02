package client

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
)

func (c *Client) GetTaskWorkspace(ctx context.Context, project, task uuid.UUID) (apigen.TaskWorkspace, error) {
	result, err := c.api.GetTaskWorkspaceWithResponse(ctx, project, task)
	if err != nil {
		return apigen.TaskWorkspace{}, fmt.Errorf("读取任务 %s 工作空间: %w", task, err)
	}
	if result.JSON200 == nil {
		return apigen.TaskWorkspace{}, workResponseError("读取任务工作空间", result)
	}
	return *result.JSON200, nil
}
func (c *Client) RecordWorkspaceItem(ctx context.Context, project, task uuid.UUID, in apigen.WorkspaceSubmission) (apigen.WorkspaceRecord, error) {
	result, err := c.api.RecordWorkspaceItemWithResponse(ctx, project, task, in)
	if err != nil {
		return apigen.WorkspaceRecord{}, fmt.Errorf("保存任务 %s 工作记录: %w", task, err)
	}
	if result.JSON200 == nil {
		return apigen.WorkspaceRecord{}, workResponseError("保存工作记录", result)
	}
	return *result.JSON200, nil
}
