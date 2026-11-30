//go:build integration

package database_test

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/operations"
	"gorm.io/gorm"
)

func TestContainerRunningVolumeIsUnique(t *testing.T) {
	ctx := t.Context()
	store, _, _ := openIntegrationDatabase(t, ctx)
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	const email = "container-volume-owner@cloudlet.local"
	const password = "container-volume-integration-password"
	if err := store.SeedUser(ctx, email, password); err != nil {
		t.Fatal(err)
	}
	owner, err := store.Authenticate(ctx, email, password)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, owner.ID, "Container volume integration")
	if err != nil {
		t.Fatal(err)
	}
	projectID := uuid.MustParse(project.ID)
	operationStore, err := operations.NewStore(store.DB)
	if err != nil {
		t.Fatal(err)
	}
	register := func(name string) operations.Operation {
		t.Helper()
		op, _, err := operationStore.Register(ctx, operations.Registration{
			ProjectID: projectID, Action: "container.create:" + name,
			IdempotencyKey: name, RequestFingerprint: name,
		})
		if err != nil {
			t.Fatal(err)
		}
		return op
	}
	volumeName := "cloudlet-vol-unique-test"
	execution := func(name, hostname string, op operations.Operation, readOnly bool) (database.Container, database.ContainerExecution) {
		t.Helper()
		source := ""
		if readOnly {
			source = "first"
		}
		container, execution, err := store.CreateContainerExecution(ctx, name, database.ContainerExecution{
			ID: uuid.New(), ProjectID: projectID, OperationID: op.ID,
			Image: "example.com/app@sha256:" + strings.Repeat("a", 64), ImageDigest: "sha256:" + strings.Repeat("a", 64),
			Port: 8080, Hostname: hostname, PathPrefix: "/", CPUMillis: 100, MemoryBytes: 64 << 20,
			PIDs: 64, OpenFiles: 128, UserName: "1000:1000", Command: []string{}, Env: []string{},
			HealthPath: "/", HealthTimeoutMS: 1000,
			VolumeName: volumeName, VolumeMountPath: "/data", VolumeDirectory: "state",
			VolumeReadOnly: readOnly, VolumeSourceContainer: source,
		})
		if err != nil {
			t.Fatal(err)
		}
		return container, execution
	}
	first, firstExecution := execution("first", "first.localhost", register("first"), false)
	if _, err := store.ActivateContainer(ctx, first, firstExecution, "http://127.0.0.1:1"); err != nil {
		t.Fatal(err)
	}
	reader, readerExecution := execution("reader", "reader.localhost", register("reader"), true)
	if _, err := store.ActivateContainer(ctx, reader, readerExecution, "http://127.0.0.1:3"); err != nil {
		t.Fatalf("read-only execution could not share the running volume: %v", err)
	}
	second, secondExecution := execution("second", "second.localhost", register("second"), false)
	if _, err := store.ActivateContainer(ctx, second, secondExecution, "http://127.0.0.1:2"); err == nil {
		t.Fatal("a second running execution acquired the same data volume")
	}
	containerResult, executionResult, err := store.ContainerResult(ctx, projectID, second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if containerResult.State != "pending" || executionResult.State != "pending" {
		t.Fatalf("second execution state = %s/%s, want pending/pending", containerResult.State, executionResult.State)
	}
	if _, _, err := store.CreateContainerExecution(ctx, "bad-reader", database.ContainerExecution{
		ID: uuid.New(), ProjectID: projectID, OperationID: register("bad-reader").ID,
		Image: "example.com/app@sha256:" + strings.Repeat("a", 64), ImageDigest: "sha256:" + strings.Repeat("a", 64),
		Port: 8080, Hostname: "bad-reader.localhost", PathPrefix: "/", CPUMillis: 100, MemoryBytes: 64 << 20,
		PIDs: 64, OpenFiles: 128, UserName: "1000:1000", Command: []string{}, Env: []string{},
		HealthPath: "/", HealthTimeoutMS: 1000,
		VolumeName: volumeName, VolumeMountPath: "/data", VolumeDirectory: "state", VolumeReadOnly: true,
	}); err == nil {
		t.Fatal("read-only execution without a source container was recorded")
	}
}

func TestLatestContainerOperationReportsNewestContainerOperation(t *testing.T) {
	ctx := t.Context()
	store, _, _ := openIntegrationDatabase(t, ctx)
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	const email = "container-operation-owner@cloudlet.local"
	const password = "container-operation-integration-password"
	if err := store.SeedUser(ctx, email, password); err != nil {
		t.Fatal(err)
	}
	owner, err := store.Authenticate(ctx, email, password)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, owner.ID, "Container operation integration")
	if err != nil {
		t.Fatal(err)
	}
	projectID := uuid.MustParse(project.ID)
	otherProject, err := store.CreateProject(ctx, owner.ID, "Container operation other project")
	if err != nil {
		t.Fatal(err)
	}
	operationStore, err := operations.NewStore(store.DB)
	if err != nil {
		t.Fatal(err)
	}
	register := func(projectID uuid.UUID, action string) operations.Operation {
		t.Helper()
		op, _, err := operationStore.Register(ctx, operations.Registration{
			ProjectID: projectID, Action: action, IdempotencyKey: uuid.NewString(), RequestFingerprint: action,
		})
		if err != nil {
			t.Fatal(err)
		}
		return op
	}
	create := register(projectID, "container.create:web")
	container, _, err := store.CreateContainerExecution(ctx, "web", database.ContainerExecution{
		ID: uuid.New(), ProjectID: projectID, OperationID: create.ID,
		Image: "example.com/app@sha256:" + strings.Repeat("a", 64), ImageDigest: "sha256:" + strings.Repeat("a", 64),
		Port: 8080, Hostname: "web.localhost", PathPrefix: "/", CPUMillis: 100, MemoryBytes: 64 << 20,
		PIDs: 64, OpenFiles: 128, UserName: "1000:1000", Command: []string{}, Env: []string{},
		HealthPath: "/", HealthTimeoutMS: 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	latest, err := store.LatestContainerOperation(ctx, container)
	if err != nil {
		t.Fatal(err)
	}
	if latest.ID != create.ID {
		t.Fatalf("latest operation = %s, want the creation operation %s", latest.ID, create.ID)
	}

	register(projectID, "container.create:other")
	register(uuid.MustParse(otherProject.ID), "container.create:web")
	stop := register(projectID, "container.stop:"+container.ID.String())
	latest, err = store.LatestContainerOperation(ctx, container)
	if err != nil {
		t.Fatal(err)
	}
	if latest.ID != stop.ID || latest.Action != "container.stop:"+container.ID.String() {
		t.Fatalf("latest operation = %s/%s, want the stop operation %s", latest.ID, latest.Action, stop.ID)
	}
}

func TestContainerObservationCompareAndSwap(t *testing.T) {
	ctx := t.Context()
	store, _, _ := openIntegrationDatabase(t, ctx)
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	const email = "container-observation-owner@cloudlet.local"
	const password = "container-observation-integration-password"
	if err := store.SeedUser(ctx, email, password); err != nil {
		t.Fatal(err)
	}
	owner, err := store.Authenticate(ctx, email, password)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, owner.ID, "Container observation integration")
	if err != nil {
		t.Fatal(err)
	}
	projectID := uuid.MustParse(project.ID)
	operationStore, err := operations.NewStore(store.DB)
	if err != nil {
		t.Fatal(err)
	}
	op, _, err := operationStore.Register(ctx, operations.Registration{
		ProjectID: projectID, Action: "container.create:web",
		IdempotencyKey: "observation", RequestFingerprint: "observation",
	})
	if err != nil {
		t.Fatal(err)
	}
	dockerID := strings.Repeat("a", 64)
	container, execution, err := store.CreateContainerExecution(ctx, "web", database.ContainerExecution{
		ID: uuid.New(), ProjectID: projectID, OperationID: op.ID,
		Image: "example.com/app@sha256:" + strings.Repeat("a", 64), ImageDigest: "sha256:" + strings.Repeat("a", 64),
		Port: 8080, Hostname: "web.localhost", PathPrefix: "/", CPUMillis: 100, MemoryBytes: 64 << 20,
		PIDs: 64, OpenFiles: 128, UserName: "1000:1000", Command: []string{}, Env: []string{},
		HealthPath: "/", HealthTimeoutMS: 1000, DockerContainerID: dockerID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ActivateContainer(ctx, container, execution, "http://127.0.0.1:1"); err != nil {
		t.Fatal(err)
	}
	_, current, err := store.ContainerResult(ctx, projectID, container.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.ObservedState != database.ContainerObservedRunning || current.ObservedAt == nil || current.ObservationVersion != 1 {
		t.Fatalf("activation observation = %q/%v/%d, want running/non-nil/1",
			current.ObservedState, current.ObservedAt, current.ObservationVersion)
	}
	foundContainer, foundExecution, err := store.ContainerExecutionByDockerID(ctx, dockerID)
	if err != nil {
		t.Fatal(err)
	}
	if foundContainer.ID != container.ID || foundExecution.ID != execution.ID {
		t.Fatalf("Docker ID lookup = %s/%s, want %s/%s",
			foundContainer.ID, foundExecution.ID, container.ID, execution.ID)
	}
	updated, err := store.RecordContainerObservation(ctx, foundExecution, database.ContainerObservedExited, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if updated.ObservedState != database.ContainerObservedExited ||
		updated.ObservationVersion != foundExecution.ObservationVersion+1 {
		t.Fatalf("recorded observation = %q/%d, want exited/%d",
			updated.ObservedState, updated.ObservationVersion, foundExecution.ObservationVersion+1)
	}
	// A stale event must not overwrite the newer observation.
	reloaded, err := store.RecordContainerObservation(ctx, foundExecution, database.ContainerObservedDead, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.ObservedState != database.ContainerObservedExited {
		t.Fatalf("stale observation overwrote state: %q", reloaded.ObservedState)
	}
	if _, err := store.RecordContainerObservation(ctx, updated, "bogus", time.Now()); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("invalid observation state = %v", err)
	}
	if _, _, err := store.ContainerExecutionByDockerID(ctx, strings.Repeat("b", 64)); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("missing Docker ID lookup = %v", err)
	}
}
