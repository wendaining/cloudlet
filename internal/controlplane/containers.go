package controlplane

import (
	"encoding/json"
	"errors"
	"fmt"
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

func (h *handler) CreateContainer(c *gin.Context, projectID string, params apigen.CreateContainerParams) {
	_, normalizedID, membership, ok := h.projectAccess(c, projectID)
	if !ok {
		return
	}
	if membership.Role != "owner" && membership.Role != "developer" {
		c.JSON(http.StatusForbidden, apigen.Error{Message: "只有项目所有者和开发者可以创建容器"})
		return
	}
	if h.containers == nil {
		c.JSON(http.StatusServiceUnavailable, apigen.Error{Message: "容器执行环境未配置"})
		return
	}
	contentType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || contentType != "application/json" {
		c.JSON(http.StatusBadRequest, apigen.Error{Message: "容器创建请求需要 application/json"})
		return
	}
	var request containerpublish.Request
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, containerpublish.MaxRequestBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		c.JSON(http.StatusBadRequest, apigen.Error{Message: "容器创建请求格式无效"})
		return
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		c.JSON(http.StatusBadRequest, apigen.Error{Message: "容器创建请求需要单个 JSON 对象"})
		return
	}
	if (request.PostgresBinding != nil || request.S3Binding != nil) && membership.Role != "owner" {
		c.JSON(http.StatusForbidden, apigen.Error{Message: "只有项目所有者可以授权容器使用外部服务绑定"})
		return
	}
	result, created, err := h.containers.Create(c.Request.Context(), uuid.MustParse(normalizedID), params.IdempotencyKey, request)
	if result.Container.ID != uuid.Nil {
		c.Header("Location", containerLocation(normalizedID, result.Container.ID))
	}
	if err != nil {
		switch {
		case errors.Is(err, containerpublish.ErrPostgresBindingNotFound):
			c.JSON(http.StatusNotFound, apigen.Error{Message: "项目 PostgreSQL 绑定不存在"})
		case errors.Is(err, containerpublish.ErrPostgresBindingUnavailable):
			c.JSON(http.StatusConflict, apigen.Error{Message: "项目 PostgreSQL 绑定凭据不可用于容器"})
		case errors.Is(err, containerpublish.ErrS3BindingNotFound):
			c.JSON(http.StatusNotFound, apigen.Error{Message: "项目 S3 绑定不存在"})
		case errors.Is(err, containerpublish.ErrS3BindingUnavailable):
			c.JSON(http.StatusConflict, apigen.Error{Message: "项目 S3 绑定凭据不可用于容器"})
		case errors.Is(err, containerpublish.ErrBindingSecretKeyUnavailable):
			c.JSON(http.StatusServiceUnavailable, apigen.Error{Message: "容器的项目凭据存储未配置"})
		case errors.Is(err, fs.ErrInvalid):
			c.JSON(http.StatusBadRequest, apigen.Error{Message: err.Error()})
		case errors.Is(err, database.ErrContainerAlreadyActive),
			errors.Is(err, database.ErrContainerPublicationPending),
			errors.Is(err, database.ErrContainerVolumeConflict),
			errors.Is(err, database.ErrRouteConflict),
			errors.Is(err, operations.ErrIdempotencyConflict),
			errors.Is(err, containerpublish.ErrRecordedFailure),
			errors.Is(err, containerpublish.ErrPublicationIncomplete),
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
		case errors.Is(err, containerpublish.ErrDataVolumeMissing):
			if result.Container.ID == uuid.Nil {
				c.JSON(http.StatusUnprocessableEntity, apigen.Error{Message: err.Error()})
				return
			}
			c.JSON(http.StatusUnprocessableEntity, containerResponse(result))
		case errors.Is(err, containers.ErrImagePull),
			errors.Is(err, containers.ErrImageDigestMismatch),
			errors.Is(err, containers.ErrNotReady),
			errors.Is(err, containerpublish.ErrRuntimeNotReady),
			errors.Is(err, containers.ErrDataVolume),
			errors.Is(err, containers.ErrConflict),
			errors.Is(err, containers.ErrNetworkNotFound):
			if result.Container.ID == uuid.Nil {
				h.failure(c, err)
				return
			}
			c.JSON(http.StatusUnprocessableEntity, containerResponse(result))
		default:
			h.logger.Error("container creation failed", "project", normalizedID, "operation", result.Operation.ID, "error", err)
			h.failure(c, err)
		}
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	c.JSON(status, containerResponse(result))
}

func (h *handler) GetContainer(c *gin.Context, projectID, containerID string) {
	_, normalizedID, _, ok := h.projectAccess(c, projectID)
	if !ok {
		return
	}
	if h.containers == nil {
		c.JSON(http.StatusServiceUnavailable, apigen.Error{Message: "容器执行环境未配置"})
		return
	}
	id, err := uuid.Parse(containerID)
	if err != nil {
		c.JSON(http.StatusNotFound, apigen.Error{Message: "容器不存在"})
		return
	}
	result, err := h.containers.Get(c.Request.Context(), uuid.MustParse(normalizedID), id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusNotFound, apigen.Error{Message: "容器不存在"})
		return
	}
	if err != nil {
		switch {
		case errors.Is(err, containers.ErrNotOwned):
			c.JSON(http.StatusConflict, apigen.Error{Message: "容器归属不一致"})
		case errors.Is(err, containerpublish.ErrObserveUnavailable):
			h.logger.Error("container state observation failed", "project", normalizedID, "container", id, "error", err)
			c.JSON(http.StatusServiceUnavailable, apigen.Error{Message: "容器实际状态不可用"})
		default:
			h.failure(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, containerResponse(result))
}

func (h *handler) GetContainerLogs(c *gin.Context, projectID, containerID string, params apigen.GetContainerLogsParams) {
	_, normalizedID, _, ok := h.projectAccess(c, projectID)
	if !ok {
		return
	}
	if h.containers == nil {
		c.JSON(http.StatusServiceUnavailable, apigen.Error{Message: "容器执行环境未配置"})
		return
	}
	id, ok := containerIDFromPath(c, containerID)
	if !ok {
		return
	}
	result, err := h.containers.Logs(c.Request.Context(), uuid.MustParse(normalizedID), id, containerpublish.LogRequest{
		Since: params.Since,
		Until: params.Until,
		Tail:  params.Tail,
	})
	if err != nil {
		switch {
		case errors.Is(err, containerpublish.ErrLogRead):
			h.logger.Error("container log read failed", "project", normalizedID, "container", id, "error", err)
			h.failure(c, err)
		case errors.Is(err, fs.ErrInvalid):
			c.JSON(http.StatusBadRequest, apigen.Error{Message: err.Error()})
		case errors.Is(err, gorm.ErrRecordNotFound):
			c.JSON(http.StatusNotFound, apigen.Error{Message: "容器不存在"})
		case errors.Is(err, containerpublish.ErrLogsUnavailable):
			c.JSON(http.StatusConflict, apigen.Error{Message: err.Error()})
		case errors.Is(err, containers.ErrNotOwned):
			c.JSON(http.StatusConflict, apigen.Error{Message: "容器归属不一致"})
		default:
			h.logger.Error("container log read failed", "project", normalizedID, "container", id, "error", err)
			h.failure(c, err)
		}
		return
	}
	entries := make([]apigen.ContainerLogEntry, 0, len(result.Entries))
	for _, entry := range result.Entries {
		entries = append(entries, apigen.ContainerLogEntry{
			Stream:  apigen.ContainerLogEntryStream(entry.Stream),
			Message: entry.Message,
		})
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, apigen.ContainerLogs{
		Entries:   entries,
		Truncated: result.Truncated,
		Bytes:     int64(result.Bytes),
		Since:     result.Since,
		Until:     result.Until,
		Tail:      result.Tail,
	})
}

func containerLocation(projectID string, id uuid.UUID) string {
	return fmt.Sprintf("/api/v1/projects/%s/containers/%s", projectID, id)
}

func containerResponse(result containerpublish.Result) apigen.Container {
	container, execution, op := result.Container, result.Execution, result.Operation
	operationID := op.ID
	if operationID == uuid.Nil {
		operationID = execution.OperationID
	}
	response := apigen.Container{
		Id: container.ID, ProjectId: container.ProjectID, ExecutionId: execution.ID, OperationId: operationID,
		Name: container.Name, Image: execution.Image, ImageDigest: execution.ImageDigest, Port: int(execution.Port),
		Hostname: execution.Hostname, PathPrefix: execution.PathPrefix, CpuMillis: execution.CPUMillis,
		MemoryBytes: execution.MemoryBytes, Pids: execution.PIDs, OpenFiles: execution.OpenFiles,
		User: execution.UserName, HealthCheckPath: execution.HealthPath, HealthCheckTimeoutMs: execution.HealthTimeoutMS,
		State: container.State, Failure: container.Failure, ExecutionState: execution.State,
		DockerContainerId: execution.DockerContainerID, Target: execution.Target,
		OperationPhase: string(op.Phase), OperationOutcome: string(op.Outcome),
		Generation: int64(execution.Generation), CreatedAt: container.CreatedAt,
	}
	if result.ActualState != "" {
		actual := result.ActualState
		response.ActualState = &actual
	}
	if execution.PostgresBindingName != nil && execution.PostgresSecretVersionID != nil {
		response.PostgresBinding = &apigen.ContainerPostgresBinding{
			Name: *execution.PostgresBindingName, SecretVersionId: *execution.PostgresSecretVersionID,
		}
	}
	if execution.S3BindingName != nil && execution.S3SecretVersionID != nil {
		response.S3Binding = &apigen.ContainerS3Binding{
			Name: *execution.S3BindingName, SecretVersionId: *execution.S3SecretVersionID,
		}
	}
	if len(execution.Command) > 0 {
		command := append([]string(nil), execution.Command...)
		response.Command = &command
	}
	if len(execution.Env) > 0 {
		env := append([]string(nil), execution.Env...)
		response.Env = &env
	}
	if execution.VolumeName != "" {
		response.DataVolume = &apigen.ContainerDataVolume{
			Name: execution.VolumeName, MountPath: execution.VolumeMountPath,
			Directory: execution.VolumeDirectory, ReadOnly: execution.VolumeReadOnly,
		}
		if execution.VolumeSourceContainer != "" {
			source := execution.VolumeSourceContainer
			response.DataVolume.SourceContainer = &source
		}
	}
	return response
}

func (h *handler) StopContainer(c *gin.Context, projectID, containerID string, params apigen.StopContainerParams) {
	normalizedID, ok := h.containerLifecycleAccess(c, projectID)
	if !ok {
		return
	}
	id, ok := containerIDFromPath(c, containerID)
	if !ok {
		return
	}
	result, err := h.containers.Stop(c.Request.Context(), uuid.MustParse(normalizedID), id, params.IdempotencyKey)
	if result.Container.ID != uuid.Nil {
		c.Header("Location", containerLocation(normalizedID, result.Container.ID))
	}
	if err != nil {
		h.containerLifecycleFailure(c, normalizedID, result, err)
		return
	}
	c.JSON(http.StatusOK, containerResponse(result))
}

func (h *handler) RestartContainer(c *gin.Context, projectID, containerID string, params apigen.RestartContainerParams) {
	normalizedID, ok := h.containerLifecycleAccess(c, projectID)
	if !ok {
		return
	}
	id, ok := containerIDFromPath(c, containerID)
	if !ok {
		return
	}
	result, err := h.containers.Restart(c.Request.Context(), uuid.MustParse(normalizedID), id, params.IdempotencyKey)
	if result.Container.ID != uuid.Nil {
		c.Header("Location", containerLocation(normalizedID, result.Container.ID))
	}
	if err != nil {
		h.containerLifecycleFailure(c, normalizedID, result, err)
		return
	}
	c.JSON(http.StatusOK, containerResponse(result))
}

func (h *handler) DeleteContainer(c *gin.Context, projectID, containerID string, params apigen.DeleteContainerParams) {
	normalizedID, ok := h.containerLifecycleAccess(c, projectID)
	if !ok {
		return
	}
	id, ok := containerIDFromPath(c, containerID)
	if !ok {
		return
	}
	if err := h.containers.Delete(c.Request.Context(), uuid.MustParse(normalizedID), id, params.IdempotencyKey); err != nil {
		h.containerLifecycleFailure(c, normalizedID, containerpublish.Result{}, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handler) containerLifecycleAccess(c *gin.Context, projectID string) (string, bool) {
	_, normalizedID, membership, ok := h.projectAccess(c, projectID)
	if !ok {
		return "", false
	}
	if membership.Role != "owner" && membership.Role != "developer" {
		c.JSON(http.StatusForbidden, apigen.Error{Message: "只有项目所有者和开发者可以操作容器"})
		return "", false
	}
	if h.containers == nil {
		c.JSON(http.StatusServiceUnavailable, apigen.Error{Message: "容器执行环境未配置"})
		return "", false
	}
	return normalizedID, true
}

func containerIDFromPath(c *gin.Context, value string) (uuid.UUID, bool) {
	id, err := uuid.Parse(value)
	if err != nil {
		c.JSON(http.StatusNotFound, apigen.Error{Message: "容器不存在"})
		return uuid.Nil, false
	}
	return id, true
}

func (h *handler) containerLifecycleFailure(c *gin.Context, projectID string, result containerpublish.Result, err error) {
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
		errors.Is(err, database.ErrRouteConflict),
		errors.Is(err, operations.ErrIdempotencyConflict),
		errors.Is(err, containerpublish.ErrLifecycleState),
		errors.Is(err, containerpublish.ErrLifecycleFailed),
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
		h.logger.Error("container lifecycle operation failed", "project", projectID, "container", result.Container.ID, "operation", result.Operation.ID, "error", err)
		h.failure(c, err)
	}
}
