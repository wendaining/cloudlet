package workerpublish

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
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
	if err := s.recoverWorkerActivations(ctx); err != nil {
		return err
	}
	return s.recoverMissingRoutes(ctx)
}

// A controller may have lost an active Worker's route while its replicas
// continued serving. Rebuild only after checking each actual execution.
func (s *Service) recoverMissingRoutes(ctx context.Context) error {
	missing, err := s.store.WorkersMissingRoutes(ctx, s.configuration.HostID, s.instance)
	if err != nil {
		return err
	}
	for _, d := range missing {
		current, err := s.store.CurrentWorkerExecutions(ctx, d.ProjectID, d.ID)
		if err != nil {
			return err
		}
		endpoints := make(map[uuid.UUID]string, len(current))
		for _, execution := range current {
			if execution.State != "running" {
				continue
			}
			target, err := s.verifyRunnableWorkerExecution(ctx, d, execution)
			if err != nil {
				return fmt.Errorf("verify Worker %s before restoring its route: %w", execution.ID, err)
			}
			endpoints[execution.ID] = target
		}
		if err := s.store.RestoreWorkerRoute(ctx, d, endpoints); err != nil {
			return fmt.Errorf("restore Worker route %s: %w", d.Hostname, err)
		}
	}
	return nil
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
