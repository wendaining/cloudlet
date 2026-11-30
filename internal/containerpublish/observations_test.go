package containerpublish

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wendaining/cloudlet/internal/containers"
)

type fakeEventSource struct {
	mu      sync.Mutex
	streams []containers.EventStream
	calls   int
}

func (f *fakeEventSource) WatchEvents(context.Context, string) (containers.EventStream, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if len(f.streams) == 0 {
		return containers.EventStream{Events: make(chan containers.Event), Errors: make(chan error)}, nil
	}
	stream := f.streams[0]
	f.streams = f.streams[1:]
	return stream, nil
}

func (f *fakeEventSource) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func TestEventLoopReconnectsAndReconciles(t *testing.T) {
	firstEvents := make(chan containers.Event, 1)
	firstEvents <- containers.Event{Action: "die", ContainerID: "container-1"}
	close(firstEvents)
	firstErrors := make(chan error)
	close(firstErrors)
	secondEvents := make(chan containers.Event)
	secondErrors := make(chan error)
	source := &fakeEventSource{streams: []containers.EventStream{
		{Events: firstEvents, Errors: firstErrors},
		{Events: secondEvents, Errors: secondErrors},
	}}
	var reconciles, handled atomic.Int32
	loop := eventLoop{
		source:      source,
		environment: "test",
		reconcile: func(context.Context) error {
			reconciles.Add(1)
			return nil
		},
		handle: func(_ context.Context, event containers.Event) error {
			if event.Action != "die" || event.ContainerID != "container-1" {
				t.Errorf("handled event = %+v", event)
			}
			handled.Add(1)
			return nil
		},
		logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		retryInitial: 10 * time.Millisecond,
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		loop.run(ctx)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if handled.Load() == 1 && reconciles.Load() >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("handled=%d reconciles=%d calls=%d", handled.Load(), reconciles.Load(), source.callCount())
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("event loop did not stop after cancellation")
	}
	if calls := source.callCount(); calls < 2 {
		t.Fatalf("event subscriptions = %d, want at least 2", calls)
	}
}
