package controlplane

import (
	"context"
	"errors"
	"io/fs"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/containerpublish"
	"github.com/wendaining/cloudlet/internal/operations"
	"gorm.io/gorm"
)

// CancelContainerStart cancels an in-progress container creation. The project
// and operation identify the target; the idempotency key identifies this
// cancellation request. The handler does not hold the container service lock,
// so it can run while the original creation is still waiting for readiness.
func (h *handler) CancelContainerStart(c *gin.Context, projectID, operationID string, params apigen.CancelContainerStartParams) {
	_, normalizedID, membership, ok := h.projectAccess(c, projectID)
	if !ok {
		return
	}
	if membership.Role != "owner" && membership.Role != "developer" {
		c.JSON(http.StatusForbidden, apigen.Error{Message: "只有项目所有者和开发者可以取消容器启动"})
		return
	}
	if h.containers == nil {
		c.JSON(http.StatusServiceUnavailable, apigen.Error{Message: "容器执行环境未配置"})
		return
	}
	id, err := uuid.Parse(operationID)
	if err != nil {
		c.JSON(http.StatusNotFound, apigen.Error{Message: "操作不存在"})
		return
	}
	result, err := h.containers.CancelContainerStart(c.Request.Context(), uuid.MustParse(normalizedID), id, params.IdempotencyKey)
	if err != nil {
		h.containerCancelFailure(c, normalizedID, id, err)
		return
	}
	response := apigen.CancelContainerStartResult{
		Operation: operationResponse(result.Operation),
		Target:    operationResponse(result.Target),
	}
	if result.Container.ID != uuid.Nil {
		container := containerResponse(containerpublish.Result{
			Container: result.Container,
			Execution: result.Execution,
			Operation: result.Target,
		})
		response.Container = &container
	}
	c.JSON(http.StatusOK, response)
}

func (h *handler) containerCancelFailure(c *gin.Context, projectID string, operationID uuid.UUID, err error) {
	switch {
	case errors.Is(err, fs.ErrInvalid):
		c.JSON(http.StatusBadRequest, apigen.Error{Message: err.Error()})
	case errors.Is(err, gorm.ErrRecordNotFound):
		c.JSON(http.StatusNotFound, apigen.Error{Message: "操作不存在"})
	case errors.Is(err, containerpublish.ErrCancelNotStartable),
		errors.Is(err, containerpublish.ErrCancelFailed),
		errors.Is(err, operations.ErrIdempotencyConflict):
		c.JSON(http.StatusConflict, apigen.Error{Message: err.Error()})
	case errors.Is(err, containerpublish.ErrCancelTimeout):
		c.JSON(http.StatusGatewayTimeout, apigen.Error{Message: err.Error()})
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		c.JSON(http.StatusServiceUnavailable, apigen.Error{Message: "容器控制器正在停止，取消尚未完成"})
	default:
		h.logger.Error("cancel container start failed", "project", projectID, "operation", operationID, "error", err)
		h.failure(c, err)
	}
}
