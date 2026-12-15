package controlplane

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/containerpublish"
	"github.com/wendaining/cloudlet/internal/containers"
	"github.com/wendaining/cloudlet/internal/workerpublish"
)

// GetProjectResources returns the read-only status of all Workers and
// containers belonging to the authorized project, including active version,
// desired state, live Docker actual state and latest operation.
func (h *handler) GetProjectResources(c *gin.Context, projectID string) {
	_, normalizedID, _, ok := h.projectAccess(c, projectID)
	if !ok {
		return
	}
	pid := uuid.MustParse(normalizedID)

	workers, err := h.projectWorkerResources(c.Request.Context(), pid)
	if err != nil {
		h.resourceStatusFailure(c, normalizedID, err)
		return
	}
	containersList, err := h.projectContainerResources(c.Request.Context(), pid)
	if err != nil {
		h.resourceStatusFailure(c, normalizedID, err)
		return
	}

	if address := h.config.GatewayAddress; address != "" {
		_, port, err := net.SplitHostPort(address)
		if err != nil {
			h.failure(c, err)
			return
		}
		if port != "" && port != "0" {
			for i, item := range workers {
				if item.ActiveDeploymentId != nil {
					workers[i].GatewayUrl = new(resourceGatewayURL(item.Hostname, port, "/"))
				}
			}
			for i, item := range containersList {
				if item.ActiveExecutionId != nil {
					containersList[i].GatewayUrl = new(resourceGatewayURL(item.Hostname, port, item.PathPrefix))
				}
			}
		}
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, apigen.ProjectResources{
		ObservedAt: time.Now().UTC(),
		ProjectId:  pid,
		Workers:    workers,
		Containers: containersList,
	})
}

func resourceGatewayURL(hostname, port, path string) string {
	if port != "80" {
		hostname = net.JoinHostPort(hostname, port)
	}
	return (&url.URL{Scheme: "http", Host: hostname, Path: path}).String()
}

func (h *handler) projectWorkerResources(ctx context.Context, projectID uuid.UUID) ([]apigen.WorkerResourceStatus, error) {
	if h.workers != nil {
		statuses, err := h.workers.List(ctx, projectID)
		if err != nil {
			return nil, err
		}
		items := make([]apigen.WorkerResourceStatus, 0, len(statuses))
		for _, item := range statuses {
			items = append(items, workerResourceResponse(item))
		}
		return items, nil
	}
	records, err := h.store.ProjectWorkerResources(ctx, projectID)
	if err != nil {
		return nil, err
	}
	items := make([]apigen.WorkerResourceStatus, 0, len(records))
	for _, record := range records {
		if record.Execution.ContainerID != "" {
			return nil, workerpublish.ErrObserveUnavailable
		}
		items = append(items, workerResourceResponse(workerpublish.ResourceStatus{
			Worker:             record.Worker,
			Deployment:         record.Deployment,
			Execution:          record.Execution,
			LatestDeploymentID: record.LatestDeploymentID,
			Operation:          record.Operation,
			ActualState:        containers.ActualStateAbsent,
		}))
	}
	return items, nil
}

func (h *handler) projectContainerResources(ctx context.Context, projectID uuid.UUID) ([]apigen.ContainerResourceStatus, error) {
	if h.containers != nil {
		statuses, err := h.containers.List(ctx, projectID)
		if err != nil {
			return nil, err
		}
		items := make([]apigen.ContainerResourceStatus, 0, len(statuses))
		for _, item := range statuses {
			items = append(items, containerResourceResponse(item))
		}
		return items, nil
	}
	records, err := h.store.ProjectContainerResources(ctx, projectID)
	if err != nil {
		return nil, err
	}
	items := make([]apigen.ContainerResourceStatus, 0, len(records))
	for _, record := range records {
		if record.Execution.DockerContainerID != "" {
			return nil, containerpublish.ErrObserveUnavailable
		}
		items = append(items, containerResourceResponse(containerpublish.Result{
			Container:   record.Container,
			Execution:   record.Execution,
			Operation:   record.Operation,
			ActualState: containerpublish.ActualStateAbsent,
		}))
	}
	return items, nil
}

func (h *handler) resourceStatusFailure(c *gin.Context, projectID string, err error) {
	switch {
	case errors.Is(err, containers.ErrNotOwned):
		c.JSON(http.StatusConflict, apigen.Error{Message: "容器归属不一致"})
	case errors.Is(err, workerpublish.ErrObserveUnavailable):
		h.logger.Error("worker state observation failed", "project", projectID, "error", err)
		c.JSON(http.StatusServiceUnavailable, apigen.Error{Message: "Worker 实际状态不可用"})
	case errors.Is(err, containerpublish.ErrObserveUnavailable):
		h.logger.Error("container state observation failed", "project", projectID, "error", err)
		c.JSON(http.StatusServiceUnavailable, apigen.Error{Message: "容器实际状态不可用"})
	default:
		h.failure(c, err)
	}
}

func workerResourceResponse(status workerpublish.ResourceStatus) apigen.WorkerResourceStatus {
	w, d, e, op := status.Worker, status.Deployment, status.Execution, status.Operation
	item := apigen.WorkerResourceStatus{
		RunningReplicas:    status.RunningReplicas,
		Replicas:           make([]apigen.WorkerReplicaStatus, 0, len(status.Replicas)),
		Id:                 w.ID,
		ProjectId:          w.ProjectID,
		Name:               w.Name,
		Hostname:           d.Hostname,
		LatestDeploymentId: status.LatestDeploymentID,
		DesiredState:       d.State,
		ExecutionState:     e.State,
		ActualState:        status.ActualState,
		Failure:            d.Failure,
		OperationId:        op.ID,
		OperationAction:    op.Action,
		OperationPhase:     string(op.Phase),
		OperationOutcome:   string(op.Outcome),
		LastExit:           workerExecutionExitResponse(e.LastExit),
		CreatedAt:          w.CreatedAt,
	}
	if w.ActiveDeploymentID != nil {
		item.DesiredReplicas = d.DesiredReplicas
		active := *w.ActiveDeploymentID
		item.ActiveDeploymentId = &active
	}
	for _, r := range status.Replicas {
		item.Replicas = append(item.Replicas, apigen.WorkerReplicaStatus{
			ExecutionId: r.ExecutionID, Generation: int64(r.Generation), ExecutionState: r.ExecutionState, ActualState: r.ActualState,
		})
	}
	return item
}

func containerResourceResponse(result containerpublish.Result) apigen.ContainerResourceStatus {
	c, e, op := result.Container, result.Execution, result.Operation
	opID := op.ID
	if opID == uuid.Nil {
		opID = e.OperationID
	}
	item := apigen.ContainerResourceStatus{
		Id:               c.ID,
		ProjectId:        c.ProjectID,
		Name:             c.Name,
		Image:            e.Image,
		ImageDigest:      e.ImageDigest,
		Hostname:         e.Hostname,
		PathPrefix:       e.PathPrefix,
		ExecutionId:      e.ID,
		Generation:       int64(e.Generation),
		DesiredState:     c.State,
		ExecutionState:   e.State,
		ActualState:      result.ActualState,
		Failure:          c.Failure,
		OperationId:      opID,
		OperationAction:  op.Action,
		OperationPhase:   string(op.Phase),
		OperationOutcome: string(op.Outcome),
		CreatedAt:        c.CreatedAt,
	}
	if c.ActiveExecutionID != nil {
		active := *c.ActiveExecutionID
		item.ActiveExecutionId = &active
	}
	return item
}
