package containerpublish

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/wendaining/cloudlet/internal/containers"
	"github.com/wendaining/cloudlet/internal/database"
	"gorm.io/gorm"
)

const (
	eventRetryInitial = time.Second
	eventRetryMax     = 30 * time.Second
)

// eventSource provides the Docker event stream of one platform instance. The
// service uses the container adapter in production.
type eventSource interface {
	WatchEvents(ctx context.Context, environment string) (containers.EventStream, error)
}

// eventLoop keeps one Docker event subscription open and reconciles all active
// executions after every successful subscription. The split from Service lets
// the reconnect and reconcile sequence be tested without a database.
type eventLoop struct {
	source       eventSource
	environment  string
	reconcile    func(context.Context) error
	handle       func(context.Context, containers.Event) error
	logger       *slog.Logger
	retryInitial time.Duration
}

// watchEvents runs the event loop for the lifetime of the controller. A failed
// or ended stream is retried with exponential backoff; it does not stop the
// controller because lifecycle requests keep observing Docker directly.
func (s *Service) watchEvents() {
	defer close(s.eventsDone)
	loop := eventLoop{
		source:       s.events,
		environment:  s.instance,
		reconcile:    s.ReconcileObservations,
		handle:       s.handleEvent,
		logger:       s.logger,
		retryInitial: eventRetryInitial,
	}
	loop.run(s.controlContext)
}

func (l eventLoop) run(ctx context.Context) {
	delay := l.retryInitial
	if delay <= 0 {
		delay = eventRetryInitial
	}
	for {
		if ctx.Err() != nil {
			return
		}
		stream, err := l.source.WatchEvents(ctx, l.environment)
		if err != nil {
			l.logger.Error("subscribe container events", "error", err)
			if !waitRetry(ctx, delay) {
				return
			}
			delay = min(delay*2, eventRetryMax)
			continue
		}
		delay = l.retryInitial
		if err := l.reconcile(ctx); err != nil {
			l.logger.Error("reconcile container observations after event subscription", "error", err)
		}
		err = l.consume(ctx, stream)
		if stream.Close != nil {
			stream.Close()
		}
		if ctx.Err() != nil {
			return
		}
		l.logger.Warn("container event stream ended", "error", err)
		if !waitRetry(ctx, delay) {
			return
		}
		delay = min(delay*2, eventRetryMax)
	}
}

func waitRetry(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// consume applies events until the stream ends. A closed Errors channel only
// disables that case; a closed Events channel ends the subscription.
func (l eventLoop) consume(ctx context.Context, stream containers.EventStream) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case event, ok := <-stream.Events:
			if !ok {
				return nil
			}
			if err := l.handle(ctx, event); err != nil {
				l.logger.Error("handle container event",
					"container", event.ContainerID, "action", event.Action, "error", err)
			}
		case err, ok := <-stream.Errors:
			if !ok {
				stream.Errors = nil
				continue
			}
			if err != nil {
				return err
			}
		}
	}
}

// handleEvent records the Docker state of the execution that owns the event's
// container. Events for unmanaged containers and for executions that already
// reached a terminal lifecycle state are ignored; a missing execution belongs
// to the orphan report of a later task, not to this one. An event that confirms
// an abnormal exit of the active execution starts a budgeted recovery.
func (s *Service) handleEvent(ctx context.Context, event containers.Event) error {
	if event.ContainerID == "" {
		return nil
	}
	container, execution, err := s.store.ContainerExecutionByDockerID(ctx, event.ContainerID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("find execution for Docker container %s: %w", event.ContainerID, err)
	}
	if execution.State == "stopped" || execution.State == "failed" {
		return nil
	}
	observation, state, err := s.observeExecution(ctx, container, execution)
	if err != nil {
		return err
	}
	if state != ActualStateExited && state != ActualStateDead {
		return nil
	}
	if !abnormalContainerExit(observation) {
		return nil
	}
	return s.recoverExitedContainer(ctx, container, execution, observation)
}

// ReconcileObservations observes every active container execution of this
// controller, records its Docker state and applies the recovery budget to an
// abnormal exit. It is called after the event stream is established, so a
// disconnect cannot leave a missed exit unobserved. A failure for one execution
// is returned together with the others instead of stopping the reconciliation.
func (s *Service) ReconcileObservations(ctx context.Context) error {
	takeovers, err := s.store.ActiveContainerExecutions(ctx, s.configuration.HostID, s.instance)
	if err != nil {
		return fmt.Errorf("list active container executions: %w", err)
	}
	var errs []error
	for _, takeover := range takeovers {
		if err := s.observeAndRecover(ctx, takeover.Container, takeover.Execution); err != nil {
			errs = append(errs, fmt.Errorf("container %s execution %s: %w",
				takeover.Container.ID, takeover.Execution.ID, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Service) observeAndRecover(ctx context.Context, container database.Container, execution database.ContainerExecution) error {
	observation, state, err := s.observeExecution(ctx, container, execution)
	if err != nil {
		return err
	}
	if state != ActualStateExited && state != ActualStateDead {
		return nil
	}
	if !abnormalContainerExit(observation) {
		return nil
	}
	return s.recoverExitedContainer(ctx, container, execution, observation)
}

// observeExecution inspects the Docker container of one execution and records
// the observed state. The full observation is returned so the caller can
// distinguish an abnormal exit from a normal completion.
func (s *Service) observeExecution(ctx context.Context, container database.Container, execution database.ContainerExecution) (containers.Observation, string, error) {
	if execution.DockerContainerID == "" {
		return containers.Observation{}, ActualStateAbsent, nil
	}
	ctx, cancel := context.WithTimeout(ctx, observeTimeout)
	defer cancel()
	observation, err := s.containers.Observe(ctx, s.executionOwnership(container, execution), execution.DockerContainerID)
	state, stateErr := observationState(observation, err)
	if stateErr != nil {
		return observation, "", stateErr
	}
	_, recordErr := s.store.RecordContainerObservation(ctx, execution, state, time.Now().UTC())
	if errors.Is(recordErr, gorm.ErrRecordNotFound) {
		// The container was deleted while its event was being observed.
		return observation, state, nil
	}
	return observation, state, recordErr
}

func (s *Service) executionOwnership(container database.Container, execution database.ContainerExecution) containers.Ownership {
	return containers.Ownership{
		Environment: s.instance,
		Project:     container.ProjectID.String(),
		Resource:    container.ID.String(),
		Generation:  execution.Generation,
	}
}
