//go:build integration

package containers_test

import (
	"context"
	"errors"
	"testing"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/google/uuid"
	"github.com/moby/moby/client"
	"github.com/wendaining/cloudlet/internal/containers"
)

func TestAdapterListsAndObservesManagedContainers(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	docker, err := client.New(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := docker.Close(); err != nil {
			t.Error(err)
		}
	})
	image := httpImage(t)
	ensureImage(ctx, t, docker, image)
	adapter, err := containers.New(ctx, docker)
	if err != nil {
		t.Fatal(err)
	}
	instance := "managed-list-" + uuid.NewString()[:8]
	otherInstance := instance + "-other"
	created := make([]string, 0, 3)
	t.Cleanup(func() {
		cleanupCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		for _, id := range created {
			if _, err := docker.ContainerRemove(cleanupCtx, id, client.ContainerRemoveOptions{Force: true}); err != nil && !cerrdefs.IsNotFound(err) {
				t.Error(err)
			}
		}
	})

	create := func(environment, resource string) (containers.Container, containers.Ownership) {
		t.Helper()
		ownership := containers.Ownership{Environment: environment, Project: uuid.NewString(), Resource: resource, Generation: 1}
		spec := containers.Spec{
			Ownership: ownership,
			Image:     image, User: "1000:1000", Port: 8080, Access: containers.AccessPublished,
			Limits: containers.Limits{CPUMillis: 100, MemoryBytes: 64 << 20, PIDs: 64, OpenFiles: 128},
		}
		container, err := adapter.Create(ctx, spec)
		if err != nil {
			t.Fatal(err)
		}
		created = append(created, container.ID)
		if _, err := adapter.Start(ctx, ownership, container.ID); err != nil {
			t.Fatal(err)
		}
		return container, ownership
	}

	running, _ := create(instance, uuid.NewString())
	stopped, stoppedOwnership := create(instance, uuid.NewString())
	other, _ := create(otherInstance, uuid.NewString())
	if err := adapter.Stop(ctx, stoppedOwnership, stopped.ID); err != nil {
		t.Fatal(err)
	}

	managed, err := adapter.ListManaged(ctx, instance)
	if err != nil {
		t.Fatal(err)
	}
	if len(managed) != 2 {
		t.Fatalf("managed containers = %+v, want the running and stopped containers only", managed)
	}
	states := make(map[string]string, len(managed))
	for _, item := range managed {
		states[item.ID] = item.State
		if item.Labels[containers.LabelEnvironment] != instance || item.Labels[containers.LabelManaged] != "true" {
			t.Fatalf("managed container labels = %v", item.Labels)
		}
	}
	if states[running.ID] != "running" || states[stopped.ID] != "exited" {
		t.Fatalf("managed states = %v, want running and exited", states)
	}
	if _, found := states[other.ID]; found {
		t.Fatal("another environment's container was listed")
	}

	observation, err := adapter.ObserveManaged(ctx, instance, running.ID)
	if err != nil || !observation.Running || observation.Status != "running" {
		t.Fatalf("observe running container = %+v, %v", observation, err)
	}
	observation, err = adapter.ObserveManaged(ctx, instance, stopped.ID)
	if err != nil || observation.Running || observation.Status != "exited" {
		t.Fatalf("observe stopped container = %+v, %v", observation, err)
	}
	if _, err := adapter.ObserveManaged(ctx, instance, other.ID); !errors.Is(err, containers.ErrNotOwned) {
		t.Fatalf("observe another environment's container error = %v, want ErrNotOwned", err)
	}
	if _, err := adapter.ObserveManaged(ctx, instance, "0123456789ab"); !errors.Is(err, containers.ErrNotFound) {
		t.Fatalf("observe missing container error = %v, want ErrNotFound", err)
	}
	if _, err := adapter.ListManaged(ctx, ""); err == nil {
		t.Fatal("listing an empty environment unexpectedly succeeded")
	}
}
