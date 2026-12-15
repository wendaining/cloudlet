package workerpublish

import (
	"context"
	"errors"
	"fmt"

	"github.com/wendaining/cloudlet/internal/containers"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/executions"
)

// recoverWorkerController runs under the host controller lock before the
// Gateway snapshot is applied. It verifies project networks, reconciles
// interrupted deployments and completes committed activations.
func (s *Service) recoverWorkerController(ctx context.Context) error {
	if err := s.recoverWorkerStops(ctx); err != nil {
		return err
	}
	recorded, err := s.store.WorkerExecutionsForTakeover(ctx, s.configuration.HostID, s.instance)
	if err != nil {
		return err
	}
	for _, execution := range recorded {
		if err := s.restoreProjectNetwork(ctx, execution); err != nil {
			return err
		}
	}
	for _, execution := range recorded {
		if err := s.recoverWorkerDeployment(ctx, execution.ProjectID, execution.DeploymentID); err != nil {
			return err
		}
	}
	return s.recoverWorkerActivations(ctx)
}

// restoreProjectNetwork verifies the project bridge before any Worker route is
// restored. A legacy container cannot move its configured bridge in place.
// Removing its execution permits a new isolated publication while retaining
// its durable storage.
func (s *Service) restoreProjectNetwork(ctx context.Context, execution database.WorkerExecution) error {
	ownership := s.executionOwnership(execution)
	reservation, err := s.reservations.GetReservation(ctx, execution.ProjectID, execution.ID)
	if err != nil {
		return fmt.Errorf("read Worker execution %s reservation: %w", execution.ID, err)
	}
	containerID := reservation.ContainerID
	if containerID == "" {
		containerID = execution.ContainerID
	} else if execution.ContainerID != "" && execution.ContainerID != containerID {
		return fmt.Errorf("Worker execution %s container %s differs from reserved container %s", execution.ID, execution.ContainerID, containerID)
	}

	networkErr := containers.ErrNotFound
	if containerID != "" {
		networkErr = s.containers.VerifyProjectNetwork(ctx, ownership, containerID)
	}
	switch {
	case networkErr == nil:
		return nil
	case !errors.Is(networkErr, containers.ErrNotFound) &&
		!errors.Is(networkErr, containers.ErrNetworkNotFound) &&
		!errors.Is(networkErr, containers.ErrNetworkNotOwned):
		return fmt.Errorf("verify Worker execution %s before restoring routes: %w", execution.ID, networkErr)
	}

	if err := s.executions.Stop(ctx, executions.StopRequest{
		ExecutionID: execution.ID, ProjectID: execution.ProjectID,
		Ownership: ownership, ContainerID: containerID,
	}); err != nil {
		return fmt.Errorf("stop Worker execution %s before restoring routes: %w", execution.ID, errors.Join(networkErr, err))
	}
	cause := fmt.Errorf("Worker 执行无法确认属于项目网桥。请重新发布 Worker 以恢复公开路由: %w", networkErr)
	if err := s.store.FailWorkerTakeover(ctx, execution, cause); err != nil {
		return fmt.Errorf("record failed Worker takeover %s: %w", execution.ID, errors.Join(cause, err))
	}
	return nil
}
