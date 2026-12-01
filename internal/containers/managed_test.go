package containers

import (
	"errors"
	"io/fs"
	"testing"
)

func TestManagedContainerFiltersSelectOneEnvironment(t *testing.T) {
	filters := managedContainerFilters("development")
	labels := filters["label"]
	if !labels[LabelManaged+"=true"] {
		t.Fatalf("managed label filter = %v", labels)
	}
	if !labels[LabelEnvironment+"=development"] {
		t.Fatalf("environment label filter = %v", labels)
	}
	if len(labels) != 2 {
		t.Fatalf("label filters = %v, want exactly the managed and environment labels", labels)
	}
}

func TestListManagedRejectsInvalidEnvironment(t *testing.T) {
	_, err := (&Adapter{}).ListManaged(t.Context(), "")
	if !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("ListManaged error = %v, want fs.ErrInvalid", err)
	}
}

func TestObserveManagedRejectsInvalidInput(t *testing.T) {
	adapter := &Adapter{}
	if _, err := adapter.ObserveManaged(t.Context(), "", "0123456789ab"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("ObserveManaged environment error = %v, want fs.ErrInvalid", err)
	}
	if _, err := adapter.ObserveManaged(t.Context(), "development", "not-a-container-id"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("ObserveManaged container error = %v, want fs.ErrInvalid", err)
	}
}

func TestContainerNameUsesFirstDockerName(t *testing.T) {
	if got := containerName(nil); got != "" {
		t.Fatalf("containerName(nil) = %q", got)
	}
	if got := containerName([]string{"/first", "/second"}); got != "/first" {
		t.Fatalf("containerName = %q", got)
	}
}
