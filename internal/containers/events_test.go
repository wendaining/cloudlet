package containers

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/client"
)

func TestEventFiltersSelectManagedInstanceLifecycle(t *testing.T) {
	filters := eventFilters("instance-a")
	if !filters["type"]["container"] {
		t.Fatalf("type filter = %v", filters["type"])
	}
	if !filters["label"][LabelManaged+"=true"] {
		t.Fatalf("managed label filter = %v", filters["label"])
	}
	if !filters["label"][LabelEnvironment+"=instance-a"] {
		t.Fatalf("environment label filter = %v", filters["label"])
	}
	for _, action := range []string{"create", "start", "restart", "die", "stop", "kill", "oom", "pause", "unpause", "destroy"} {
		if !filters["event"][action] {
			t.Errorf("event filter misses %q: %v", action, filters["event"])
		}
	}
	if filters["event"]["exec_die"] {
		t.Errorf("event filter includes exec_die: %v", filters["event"])
	}
}

func TestWatchEventsRejectsInvalidEnvironment(t *testing.T) {
	adapter := &Adapter{}
	if _, err := adapter.WatchEvents(context.Background(), ""); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("empty environment = %v", err)
	}
}

func TestWatchEventsCloseStopsForwardingAfterError(t *testing.T) {
	release := make(chan struct{})
	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/events") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "not-json\n")
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() {
		once.Do(func() { close(release) })
		server.Close()
	})
	docker, err := client.New(client.WithHost("tcp://" + server.Listener.Addr().String()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := docker.Close(); err != nil {
			t.Error(err)
		}
	})
	adapter := &Adapter{docker: docker}
	stream, err := adapter.WatchEvents(context.Background(), "test")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-stream.Errors:
		if err == nil {
			t.Fatal("event stream reported no decoder error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("event stream did not report the decoder error")
	}
	stream.Close()
	select {
	case _, ok := <-stream.Events:
		if ok {
			t.Fatal("event stream forwarded a message after close")
		}
	case <-time.After(time.Second):
		t.Fatal("event forwarding goroutine did not stop after close")
	}
}
