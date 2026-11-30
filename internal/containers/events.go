package containers

import (
	"context"
	"errors"
	"time"

	"github.com/moby/moby/api/types/events"
	"github.com/moby/moby/client"
)

// Event is one Docker Engine event for a managed container of one platform
// instance. Action is the Docker event action, ContainerID is the full Docker
// container identifier and Time is the engine timestamp.
type Event struct {
	Action      string
	ContainerID string
	Time        time.Time
}

// EventStream is a live Docker event subscription. Events ends when the
// subscription ends; Errors carries the reason the subscription stopped.
// Callers must resubscribe after either channel ends and must call Close when
// they stop consuming the stream.
type EventStream struct {
	Events <-chan Event
	Errors <-chan error
	// Close cancels the subscription and releases its forwarding goroutines.
	// It is safe to call more than once.
	Close func()
}

// WatchEvents subscribes to the container lifecycle events of the managed
// containers that belong to the requested environment. The subscription is
// cancelled when ctx is cancelled. An invalid environment returns an error;
// connection failures are reported on the returned Errors channel.
func (a *Adapter) WatchEvents(ctx context.Context, environment string) (EventStream, error) {
	if err := validateIdentifier("container events", "environment", environment); err != nil {
		return EventStream{}, err
	}
	streamCtx, cancel := context.WithCancel(ctx)
	result := a.docker.Events(streamCtx, client.EventsListOptions{Filters: eventFilters(environment)})
	messages := make(chan Event)
	errs := make(chan error, 1)
	go func() {
		defer close(messages)
		for {
			select {
			case <-streamCtx.Done():
				return
			case message, ok := <-result.Messages:
				if !ok {
					return
				}
				event := Event{
					Action:      string(message.Action),
					ContainerID: message.Actor.ID,
					Time:        eventTime(message),
				}
				select {
				case messages <- event:
				case <-streamCtx.Done():
					return
				}
			}
		}
	}()
	go func() {
		defer close(errs)
		select {
		case err, ok := <-result.Err:
			if ok && err != nil && !errors.Is(err, context.Canceled) {
				errs <- err
			}
		case <-streamCtx.Done():
		}
	}()
	return EventStream{Events: messages, Errors: errs, Close: cancel}, nil
}

// eventFilters selects the lifecycle events of this instance's managed
// containers. Docker evaluates multiple label filters with AND, so another
// instance's containers never reach the stream.
func eventFilters(environment string) client.Filters {
	return make(client.Filters).
		Add("type", string(events.ContainerEventType)).
		Add("label", LabelManaged+"=true").
		Add("label", LabelEnvironment+"="+environment).
		Add("event",
			string(events.ActionCreate),
			string(events.ActionStart),
			string(events.ActionRestart),
			string(events.ActionDie),
			string(events.ActionStop),
			string(events.ActionKill),
			string(events.ActionOOM),
			string(events.ActionPause),
			string(events.ActionUnPause),
			string(events.ActionDestroy),
		)
}

func eventTime(message events.Message) time.Time {
	if message.TimeNano != 0 {
		return time.Unix(0, message.TimeNano).UTC()
	}
	return time.Unix(message.Time, 0).UTC()
}
