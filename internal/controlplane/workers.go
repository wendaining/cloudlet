package controlplane

import (
	"context"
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
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/operations"
	"github.com/wendaining/cloudlet/internal/workerpublish"
	"github.com/wendaining/cloudlet/internal/workers"
	"gorm.io/gorm"
)

func (h *handler) DeployWorker(c *gin.Context, projectID, name string, params apigen.DeployWorkerParams) {
	_, normalizedID, membership, ok := h.projectAccess(c, projectID)
	if !ok {
		return
	}
	if membership.Role != "owner" && membership.Role != "developer" {
		c.JSON(http.StatusForbidden, apigen.Error{Message: "只有项目所有者和开发者可以发布 Worker"})
		return
	}
	if h.workers == nil {
		c.JSON(http.StatusServiceUnavailable, apigen.Error{Message: "Worker 执行环境未配置"})
		return
	}
	contentType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || contentType != "application/json" {
		c.JSON(http.StatusBadRequest, apigen.Error{Message: "Worker 发布请求需要 application/json"})
		return
	}
	var request workerpublish.Request
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 6*(workerpublish.MaxModuleBytes+workers.MaxEnvironmentBytes)+(64<<10)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		c.JSON(http.StatusBadRequest, apigen.Error{Message: "Worker 发布请求格式无效"})
		return
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		c.JSON(http.StatusBadRequest, apigen.Error{Message: "Worker 发布请求需要单个 JSON 对象"})
		return
	}
	result, created, err := h.workers.Deploy(c.Request.Context(), uuid.MustParse(normalizedID), name, params.IdempotencyKey, request)
	if result.Deployment.ID != uuid.Nil {
		c.Header("Location", deploymentLocation(normalizedID, result.Deployment.ID))
	}
	if err != nil {
		switch {
		case errors.Is(err, fs.ErrInvalid):
			c.JSON(http.StatusBadRequest, apigen.Error{Message: err.Error()})
		case errors.Is(err, workerpublish.ErrSecretVersionNotFound):
			c.JSON(http.StatusNotFound, apigen.Error{Message: err.Error()})
		case errors.Is(err, workerpublish.ErrServiceTargetNotFound):
			c.JSON(http.StatusNotFound, apigen.Error{Message: err.Error()})
		case errors.Is(err, workerpublish.ErrSecretKeyUnavailable):
			c.JSON(http.StatusServiceUnavailable, apigen.Error{Message: err.Error()})
		case errors.Is(err, database.ErrWorkerAlreadyActive), errors.Is(err, database.ErrWorkerPublicationPending), errors.Is(err, database.ErrWorkerHostnameChanged), errors.Is(err, database.ErrWorkerDeploymentNotReady), errors.Is(err, database.ErrRouteConflict), errors.Is(err, operations.ErrIdempotencyConflict), errors.Is(err, workerpublish.ErrPublicationIncomplete):
			c.JSON(http.StatusConflict, apigen.Error{Message: err.Error()})
		case errors.Is(err, workerpublish.ErrServiceTargetUnavailable):
			c.JSON(http.StatusConflict, apigen.Error{Message: err.Error()})
		default:
			h.logger.Error("Worker publication failed", "project", normalizedID, "operation", result.Operation.ID, "error", err)
			status := http.StatusInternalServerError
			var preflight *workers.PreflightError
			if errors.As(err, &preflight) || errors.Is(err, workerpublish.ErrRuntimeNotReady) || errors.Is(err, workerpublish.ErrDurableObjectDeclarationIncompatible) {
				status = http.StatusUnprocessableEntity
			}
			if errors.Is(err, capacity.ErrInsufficientCapacity) {
				status = http.StatusTooManyRequests
			}
			if result.Deployment.ID == uuid.Nil || status == http.StatusInternalServerError {
				h.failure(c, err)
				return
			}
			c.JSON(status, workerDeploymentResponse(result))
		}
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	c.JSON(status, workerDeploymentResponse(result))
}

func (h *handler) ScaleWorker(c *gin.Context, projectID, name string, params apigen.ScaleWorkerParams) {
	_, normalizedID, membership, ok := h.projectAccess(c, projectID)
	if !ok {
		return
	}
	if membership.Role != "owner" && membership.Role != "developer" {
		c.JSON(http.StatusForbidden, apigen.Error{Message: "只有项目所有者和开发者可以扩缩容 Worker"})
		return
	}
	if h.workers == nil {
		c.JSON(http.StatusServiceUnavailable, apigen.Error{Message: "Worker 执行环境未配置"})
		return
	}
	contentType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || contentType != "application/json" {
		c.JSON(http.StatusBadRequest, apigen.Error{Message: "Worker 扩缩容请求需要 application/json"})
		return
	}
	var request apigen.ScaleWorkerRequest
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 4<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		c.JSON(http.StatusBadRequest, apigen.Error{Message: "Worker 扩缩容请求格式无效"})
		return
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		c.JSON(http.StatusBadRequest, apigen.Error{Message: "Worker 扩缩容请求需要单个 JSON 对象"})
		return
	}
	result, err := h.workers.Scale(c.Request.Context(), uuid.MustParse(normalizedID), name, params.IdempotencyKey, workerpublish.ScaleRequest{Replicas: request.Replicas})
	if err != nil {
		var scaleFailure *workerpublish.ScaleFailureError
		switch {
		case errors.Is(err, fs.ErrInvalid):
			c.JSON(http.StatusBadRequest, apigen.Error{Message: err.Error()})
		case errors.Is(err, gorm.ErrRecordNotFound):
			c.JSON(http.StatusNotFound, apigen.Error{Message: "Worker 不存在"})
		case errors.Is(err, database.ErrWorkerDeploymentNotReady),
			errors.Is(err, database.ErrWorkerReplicasUnsupported),
			errors.Is(err, database.ErrRouteConflict),
			errors.Is(err, operations.ErrIdempotencyConflict),
			errors.Is(err, operations.ErrStateConflict):
			c.JSON(http.StatusConflict, apigen.Error{Message: err.Error()})
		case errors.As(err, &scaleFailure) && scaleFailure.Kind == "capacity":
			c.JSON(http.StatusTooManyRequests, workerReplicaSetResponse(result))
		case errors.As(err, &scaleFailure) && scaleFailure.Kind == "runtime":
			c.JSON(http.StatusUnprocessableEntity, workerReplicaSetResponse(result))
		case errors.As(err, &scaleFailure) && scaleFailure.Kind == "conflict":
			c.JSON(http.StatusConflict, apigen.Error{Message: scaleFailure.Message})
		default:
			h.logger.Error("Worker scale failed", "project", normalizedID, "worker", name, "operation", result.Operation.ID, "error", err)
			h.failure(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, workerReplicaSetResponse(result))
}

func (h *handler) GetWorkerDeployment(c *gin.Context, projectID, deploymentID string) {
	_, normalizedID, _, ok := h.projectAccess(c, projectID)
	if !ok {
		return
	}
	if h.workers == nil {
		c.JSON(http.StatusServiceUnavailable, apigen.Error{Message: "Worker 执行环境未配置"})
		return
	}
	id, err := uuid.Parse(deploymentID)
	if err != nil {
		c.JSON(http.StatusNotFound, apigen.Error{Message: "Worker 版本不存在"})
		return
	}
	result, err := h.workers.Get(c.Request.Context(), uuid.MustParse(normalizedID), id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusNotFound, apigen.Error{Message: "Worker 版本不存在"})
		return
	}
	if err != nil {
		h.failure(c, err)
		return
	}
	c.JSON(http.StatusOK, workerDeploymentResponse(result))
}

func (h *handler) ActivateWorkerDeployment(c *gin.Context, projectID, deploymentID string) {
	h.changeWorkerDeployment(c, projectID, deploymentID, "激活", (*workerpublish.Service).Activate)
}

func (h *handler) StopWorkerDeployment(c *gin.Context, projectID, deploymentID string) {
	h.changeWorkerDeployment(c, projectID, deploymentID, "停止", (*workerpublish.Service).Stop)
}

func (h *handler) changeWorkerDeployment(c *gin.Context, projectID, deploymentID, action string,
	change func(*workerpublish.Service, context.Context, uuid.UUID, uuid.UUID) (operations.Operation, error)) {
	_, normalizedID, membership, ok := h.projectAccess(c, projectID)
	if !ok {
		return
	}
	if membership.Role != "owner" && membership.Role != "developer" {
		c.JSON(http.StatusForbidden, apigen.Error{Message: "只有项目所有者和开发者可以" + action + " Worker 版本"})
		return
	}
	if h.workers == nil {
		c.JSON(http.StatusServiceUnavailable, apigen.Error{Message: "Worker 执行环境未配置"})
		return
	}
	id, err := uuid.Parse(deploymentID)
	if err != nil || id == uuid.Nil {
		c.JSON(http.StatusNotFound, apigen.Error{Message: "Worker 版本不存在"})
		return
	}
	op, err := change(h.workers, c.Request.Context(), uuid.MustParse(normalizedID), id)
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		c.JSON(http.StatusNotFound, apigen.Error{Message: "Worker 版本不存在"})
	case errors.Is(err, database.ErrWorkerDeploymentNotReady), errors.Is(err, database.ErrRouteConflict),
		errors.Is(err, database.ErrWorkerStopConflict), errors.Is(err, database.ErrWorkerInUse):
		c.JSON(http.StatusConflict, apigen.Error{Message: err.Error()})
	case errors.Is(err, workerpublish.ErrRuntimeNotReady):
		c.JSON(http.StatusUnprocessableEntity, apigen.Error{Message: err.Error()})
	case err != nil:
		h.failure(c, err)
	default:
		c.JSON(http.StatusOK, operationResponse(op))
	}
}

func (h *handler) RestoreWorkerDeployment(c *gin.Context, projectID, deploymentID string, params apigen.RestoreWorkerDeploymentParams) {
	_, normalizedID, membership, ok := h.projectAccess(c, projectID)
	if !ok {
		return
	}
	if membership.Role != "owner" && membership.Role != "developer" {
		c.JSON(http.StatusForbidden, apigen.Error{Message: "只有项目所有者和开发者可以恢复 Worker 版本"})
		return
	}
	if h.workers == nil {
		c.JSON(http.StatusServiceUnavailable, apigen.Error{Message: "Worker 执行环境未配置"})
		return
	}
	id, err := uuid.Parse(deploymentID)
	if err != nil || id == uuid.Nil {
		c.JSON(http.StatusNotFound, apigen.Error{Message: "Worker 版本不存在"})
		return
	}
	result, created, err := h.workers.Restore(c.Request.Context(), uuid.MustParse(normalizedID), id, params.IdempotencyKey)
	if result.Deployment.ID != uuid.Nil {
		c.Header("Location", deploymentLocation(normalizedID, result.Deployment.ID))
	}
	if err != nil {
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			c.JSON(http.StatusNotFound, apigen.Error{Message: "Worker 版本不存在"})
		case errors.Is(err, workerpublish.ErrSecretKeyUnavailable):
			c.JSON(http.StatusServiceUnavailable, apigen.Error{Message: err.Error()})
		case errors.Is(err, workerpublish.ErrWorkerDeploymentBindingsInvalid),
			errors.Is(err, workerpublish.ErrWorkerDeploymentNotStateless):
			c.JSON(http.StatusUnprocessableEntity, apigen.Error{Message: err.Error()})
		case errors.Is(err, workerpublish.ErrWorkerDeploymentNotRetired),
			errors.Is(err, database.ErrWorkerPublicationPending),
			errors.Is(err, database.ErrWorkerHostnameChanged),
			errors.Is(err, database.ErrWorkerDeploymentNotReady),
			errors.Is(err, database.ErrRouteConflict),
			errors.Is(err, operations.ErrIdempotencyConflict),
			errors.Is(err, workerpublish.ErrPublicationIncomplete):
			c.JSON(http.StatusConflict, apigen.Error{Message: err.Error()})
		case errors.Is(err, fs.ErrInvalid):
			c.JSON(http.StatusBadRequest, apigen.Error{Message: err.Error()})
		case errors.Is(err, capacity.ErrInsufficientCapacity):
			if result.Deployment.ID != uuid.Nil {
				c.JSON(http.StatusTooManyRequests, workerDeploymentResponse(result))
				return
			}
			h.failure(c, err)
		default:
			var preflight *workers.PreflightError
			if errors.As(err, &preflight) || errors.Is(err, workerpublish.ErrRuntimeNotReady) {
				c.JSON(http.StatusUnprocessableEntity, apigen.Error{Message: err.Error()})
				return
			}
			h.logger.Error("Worker restore failed", "project", normalizedID, "deployment", id, "operation", result.Operation.ID, "error", err)
			h.failure(c, err)
		}
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	c.JSON(status, workerDeploymentResponse(result))
}

func operationResponse(op operations.Operation) apigen.Operation {
	return apigen.Operation{Id: op.ID, Action: op.Action, Phase: string(op.Phase), Outcome: string(op.Outcome), CreatedAt: op.CreatedAt, UpdatedAt: op.UpdatedAt}
}

func deploymentLocation(projectID string, id uuid.UUID) string {
	return fmt.Sprintf("/api/v1/projects/%s/worker-deployments/%s", projectID, id)
}

func workerDeploymentResponse(result workerpublish.Result) apigen.WorkerDeployment {
	d, e, o := result.Deployment, result.Execution, result.Operation
	response := apigen.WorkerDeployment{
		Id: d.ID, ProjectId: d.ProjectID, WorkerId: d.WorkerID, ExecutionId: e.ID, OperationId: d.OperationID,
		ArtifactDigest: d.ArtifactDigest, ConfigDigest: d.ConfigDigest, Entry: d.Entry,
		CompatibilityDate: d.CompatibilityDate, RuntimeVersion: d.RuntimeVersion, RuntimeImage: d.RuntimeImage,
		CompatibilityFlags: d.CompatibilityFlags, Hostname: d.Hostname, CpuMillis: d.CPUMillis, MemoryBytes: d.MemoryBytes, State: d.State, Failure: d.Failure,
		ContainerId: e.ContainerID, ExecutionState: e.State, Generation: int64(e.Generation),
		OperationPhase: string(o.Phase), OperationOutcome: string(o.Outcome), CreatedAt: d.CreatedAt,
		LastExit:        workerExecutionExitResponse(e.LastExit),
		Secrets:         workerSecretBindingsResponse(d.Secrets),
		ServiceBindings: workerServiceBindingsResponse(d.ServiceBindings),
		DesiredReplicas: d.DesiredReplicas,
		Replicas:        workerReplicaBindingsResponse(result.Executions, e),
	}
	return response
}

func workerReplicaSetResponse(result workerpublish.ScaleResult) apigen.WorkerReplicaSet {
	ready := int64(0)
	for _, execution := range result.Executions {
		if execution.State == "running" && execution.Target != "" {
			ready++
		}
	}
	return apigen.WorkerReplicaSet{
		WorkerId: result.Scale.WorkerID, DeploymentId: result.Scale.DeploymentID,
		DesiredReplicas: result.Scale.DesiredReplicas, ReadyReplicas: ready,
		Replicas:    workerReplicaBindingsResponse(result.Executions, database.WorkerExecution{}),
		OperationId: result.Operation.ID, OperationPhase: string(result.Operation.Phase),
		OperationOutcome: string(result.Operation.Outcome), Failure: result.Scale.Failure,
	}
}

func workerReplicaBindingsResponse(executions []database.WorkerExecution, fallback database.WorkerExecution) []apigen.WorkerReplica {
	if len(executions) == 0 && fallback.ID != uuid.Nil {
		executions = []database.WorkerExecution{fallback}
	}
	response := make([]apigen.WorkerReplica, 0, len(executions))
	for _, execution := range executions {
		response = append(response, apigen.WorkerReplica{
			ExecutionId: execution.ID, Generation: int64(execution.Generation),
			ContainerId: execution.ContainerID, State: execution.State,
		})
	}
	return response
}

func workerSecretBindingsResponse(bindings []database.WorkerDeploymentSecret) []apigen.WorkerSecretBinding {
	response := make([]apigen.WorkerSecretBinding, 0, len(bindings))
	for _, binding := range bindings {
		response = append(response, apigen.WorkerSecretBinding{Name: binding.Name, SecretVersionId: binding.SecretVersionID})
	}
	return response
}

func workerServiceBindingsResponse(bindings []database.WorkerDeploymentServiceBinding) []apigen.WorkerDeploymentServiceBinding {
	response := make([]apigen.WorkerDeploymentServiceBinding, 0, len(bindings))
	for _, binding := range bindings {
		response = append(response, apigen.WorkerDeploymentServiceBinding{
			Name:             binding.Name,
			TargetWorkerId:   binding.TargetWorkerID,
			TargetWorkerName: binding.TargetWorkerName,
		})
	}
	return response
}

func workerExecutionExitResponse(lastExit database.WorkerExit) *apigen.WorkerExecutionExit {
	if lastExit.ObservedAt == nil {
		return nil
	}
	exit := &apigen.WorkerExecutionExit{
		Reason:     lastExit.Reason,
		ExitCode:   lastExit.Code,
		ObservedAt: *lastExit.ObservedAt,
		FinishedAt: lastExit.FinishedAt,
	}
	if lastExit.Detail != "" {
		detail := lastExit.Detail
		exit.Detail = &detail
	}
	return exit
}
