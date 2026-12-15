package workerpublish

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/executions"
	"github.com/wendaining/cloudlet/internal/operations"
)

// Stop retires a specific version. An old operation can be replayed after
// another version was published without affecting the new route or storage.
func (s *Service) Stop(ctx context.Context, projectID, deploymentID uuid.UUID) (operations.Operation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	unsubscribe := context.AfterFunc(s.controlContext, cancel)
	defer unsubscribe()
	if err := s.Ready(ctx); err != nil {
		return operations.Operation{}, fmt.Errorf("verify Worker controller ownership: %w", err)
	}
	stop, err := s.store.BeginWorkerStop(ctx, projectID, deploymentID, s.configuration.HostID, s.instance)
	if err != nil {
		return operations.Operation{}, err
	}
	return s.finishStop(ctx, stop)
}

func (s *Service) finishStop(ctx context.Context, stop database.WorkerStop) (operations.Operation, error) {
	op, err := s.operations.Get(ctx, stop.ProjectID, stop.OperationID)
	if err != nil || op.Outcome == operations.Succeeded {
		return op, err
	}
	if _, err := s.publisher.Sync(ctx); err != nil {
		return op, fmt.Errorf("withdraw Worker route for %s: %w", stop.Hostname, err)
	}
	if err := s.drainWorker(ctx, stop.Hostname, stop.Targets); err != nil {
		return op, err
	}
	replicas, err := s.store.WorkerExecutions(ctx, stop.ProjectID, stop.DeploymentID)
	if err != nil {
		return op, err
	}
	for _, r := range replicas {
		// An observed exit may have left a container and a capacity reservation.
		// The execution service verifies both, including on a repeated call.
		if r.State == "stopped" && r.ContainerID == "" {
			continue
		}
		if err := s.executions.Stop(ctx, executions.StopRequest{
			ExecutionID: r.ID, ProjectID: r.ProjectID, Ownership: s.executionOwnership(r), ContainerID: r.ContainerID,
		}); err != nil {
			return op, fmt.Errorf("stop Worker execution %s: %w", r.ID, err)
		}
		if err := s.store.StopRetiredWorkerExecution(ctx, r.ProjectID, r.ID); err != nil {
			return op, err
		}
	}
	return s.store.CompleteWorkerStop(ctx, stop)
}

func (s *Service) recoverWorkerStops(ctx context.Context) error {
	pending, err := s.store.PendingWorkerStops(ctx, s.configuration.HostID, s.instance)
	if err != nil {
		return fmt.Errorf("list interrupted Worker stops: %w", err)
	}
	for _, stop := range pending {
		if _, err := s.finishStop(ctx, stop); err != nil {
			return fmt.Errorf("recover stop of Worker deployment %s: %w", stop.DeploymentID, err)
		}
	}
	return nil
}
