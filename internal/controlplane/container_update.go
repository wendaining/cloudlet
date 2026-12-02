package controlplane

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/capacity"
	"github.com/wendaining/cloudlet/internal/containerpublish"
	"github.com/wendaining/cloudlet/internal/containers"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/executions"
	"github.com/wendaining/cloudlet/internal/operations"
	"gorm.io/gorm"
)

// UpdateContainer replaces the environment or command of an active container.
// The new execution must pass capacity admission and HTTP readiness before the
// active configuration and route switch; the previous execution is stopped and
// kept as history afterwards.
func (h *handler) UpdateContainer(c *gin.Context, projectID, containerID string, params apigen.UpdateContainerParams) {
	normalizedID, ok := h.containerLifecycleAccess(c, projectID)
	if !ok {
		return
	}
	id, ok := containerIDFromPath(c, containerID)
	if !ok {
		return
	}
	contentType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || contentType != "application/json" {
		c.JSON(http.StatusBadRequest, apigen.Error{Message: "容器更新请求需要 application/json"})
		return
	}
	var request containerpublish.UpdateRequest
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, containerpublish.MaxRequestBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		c.JSON(http.StatusBadRequest, apigen.Error{Message: "容器更新请求格式无效"})
		return
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		c.JSON(http.StatusBadRequest, apigen.Error{Message: "容器更新请求需要单个 JSON 对象"})
		return
	}
	result, err := h.containers.Update(c.Request.Context(), uuid.MustParse(normalizedID), id, params.IdempotencyKey, request)
	if result.Container.ID != uuid.Nil {
		c.Header("Location", containerLocation(normalizedID, result.Container.ID))
	}
	if err != nil {
		h.containerUpdateFailure(c, normalizedID, result, err)
		return
	}
	c.JSON(http.StatusOK, containerResponse(result))
}

// containerUpdateFailure maps configuration update failures to the same status
// codes as the other container lifecycle operations.
func (h *handler) containerUpdateFailure(c *gin.Context, projectID string, result containerpublish.Result, err error) {
	switch {
	case errors.Is(err, containerpublish.ErrPostgresBindingNotFound), errors.Is(err, containerpublish.ErrPostgresBindingUnavailable):
		c.JSON(http.StatusConflict, apigen.Error{Message: "容器的 PostgreSQL 绑定或凭据不可用"})
	case errors.Is(err, containerpublish.ErrS3BindingNotFound), errors.Is(err, containerpublish.ErrS3BindingUnavailable):
		c.JSON(http.StatusConflict, apigen.Error{Message: "容器的 S3 绑定或凭据不可用"})
	case errors.Is(err, containerpublish.ErrBindingSecretKeyUnavailable):
		c.JSON(http.StatusServiceUnavailable, apigen.Error{Message: "容器的项目凭据存储未配置"})
	case errors.Is(err, fs.ErrInvalid):
		c.JSON(http.StatusBadRequest, apigen.Error{Message: err.Error()})
	case errors.Is(err, gorm.ErrRecordNotFound):
		c.JSON(http.StatusNotFound, apigen.Error{Message: "容器不存在"})
	case errors.Is(err, database.ErrContainerAlreadyActive),
		errors.Is(err, database.ErrContainerPublicationPending),
		errors.Is(err, database.ErrContainerUpdateState),
		errors.Is(err, database.ErrRouteConflict),
		errors.Is(err, operations.ErrIdempotencyConflict),
		errors.Is(err, containerpublish.ErrLifecycleState),
		errors.Is(err, containerpublish.ErrLifecycleFailed),
		errors.Is(err, containerpublish.ErrOnlineUpdateUnsupported),
		errors.Is(err, capacity.ErrIdempotencyConflict),
		errors.Is(err, capacity.ErrOwnershipConflict),
		errors.Is(err, capacity.ErrExecutionReleased),
		errors.Is(err, executions.ErrExecutionConflict),
		errors.Is(err, containers.ErrNotOwned):
		c.JSON(http.StatusConflict, apigen.Error{Message: err.Error()})
	case errors.Is(err, capacity.ErrInsufficientCapacity):
		if result.Container.ID == uuid.Nil {
			h.failure(c, err)
			return
		}
		c.JSON(http.StatusTooManyRequests, containerResponse(result))
	case errors.Is(err, containers.ErrImagePull),
		errors.Is(err, containers.ErrImageDigestMismatch),
		errors.Is(err, containers.ErrNotReady),
		errors.Is(err, containerpublish.ErrRuntimeNotReady),
		errors.Is(err, containerpublish.ErrRuntimeStop),
		errors.Is(err, containerpublish.ErrDataVolumeMissing),
		errors.Is(err, containers.ErrDataVolume),
		errors.Is(err, containers.ErrConflict),
		errors.Is(err, containers.ErrNetworkNotFound):
		if result.Container.ID == uuid.Nil {
			h.failure(c, err)
			return
		}
		c.JSON(http.StatusUnprocessableEntity, containerResponse(result))
	default:
		h.logger.Error("container configuration update failed", "project", projectID, "container", result.Container.ID, "operation", result.Operation.ID, "error", err)
		h.failure(c, err)
	}
}
