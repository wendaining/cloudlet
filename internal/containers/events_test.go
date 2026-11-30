package containers

import (
	"context"
	"errors"
	"io/fs"
	"testing"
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
