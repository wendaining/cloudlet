//go:build integration

package database_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/operations"
)

// TestStaleContainerLifecycleOperations verifies that a leftover stop, restart
// or delete operation is listed, finalized with a failure cause and that the
// compare-and-swap never overwrites a completed operation.
func TestStaleContainerLifecycleOperations(t *testing.T) {
	ctx := t.Context()
	store, _, _ := openIntegrationDatabase(t, ctx)
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	const email = "container-stale-operation-owner@cloudlet.local"
	const password = "container-stale-operation-password"
	if err := store.SeedUser(ctx, email, password); err != nil {
		t.Fatal(err)
	}
	owner, err := store.Authenticate(ctx, email, password)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, owner.ID, "Stale container operations")
	if err != nil {
		t.Fatal(err)
	}
	projectID := uuid.MustParse(project.ID)
	operationStore, err := operations.NewStore(store.DB)
	if err != nil {
		t.Fatal(err)
	}
	containerID := uuid.New()
	register := func(action, key string) operations.Operation {
		t.Helper()
		op, _, err := operationStore.Register(ctx, operations.Registration{
			ProjectID: projectID, Action: action + ":" + containerID.String(),
			IdempotencyKey: key, RequestFingerprint: containerID.String(),
		})
		if err != nil {
			t.Fatal(err)
		}
		return op
	}
	stop := register("container.stop", "stop")
	restart := register("container.restart", "restart")
	completed := register("container.delete", "completed-delete")
	if _, err := operationStore.Advance(ctx, projectID, completed.ID, operations.Received, operations.Progress{
		Phase: operations.Received, Outcome: operations.Succeeded,
	}); err != nil {
		t.Fatal(err)
	}

	stale, err := store.InProgressContainerLifecycle(ctx, projectID, containerID)
	if err != nil {
		t.Fatal(err)
	}
	if len(stale) != 2 || stale[0].ID != stop.ID || stale[1].ID != restart.ID {
		t.Fatalf("stale operations = %+v, want stop and restart", stale)
	}
	if stale[0].Phase != operations.Received || stale[0].Action != "container.stop:"+containerID.String() {
		t.Fatalf("stale stop operation = %+v", stale[0])
	}
	if other, err := store.InProgressContainerLifecycle(ctx, projectID, uuid.New()); err != nil || len(other) != 0 {
		t.Fatalf("other container operations = %+v (%v)", other, err)
	}

	cause := errors.New("自动恢复前清理陈旧的容器生命周期操作")
	changed, err := store.FailStaleContainerLifecycleOperation(ctx, projectID, stop.ID, stop.Phase, cause)
	if err != nil || !changed {
		t.Fatalf("finalize stale stop = %t (%v)", changed, err)
	}
	failure, found, err := store.ContainerOperationFailure(ctx, projectID, stop.ID)
	if err != nil || !found || failure != cause.Error() {
		t.Fatalf("stale stop failure = %q found=%t (%v)", failure, found, err)
	}
	if changed, err := store.FailStaleContainerLifecycleOperation(ctx, projectID, stop.ID, stop.Phase, errors.New("再次清理")); err != nil || changed {
		t.Fatalf("repeated finalize changed=%t (%v), want no change", changed, err)
	}
	if failure, _, err := store.ContainerOperationFailure(ctx, projectID, stop.ID); err != nil || failure != cause.Error() {
		t.Fatalf("repeated finalize changed the first failure to %q (%v)", failure, err)
	}

	// A mismatched phase must not finalize a concurrent writer's operation.
	if changed, err := store.FailStaleContainerLifecycleOperation(ctx, projectID, restart.ID, operations.Finalizing, cause); err != nil || changed {
		t.Fatalf("phase mismatch changed=%t (%v)", changed, err)
	}
	if stale, err := store.InProgressContainerLifecycle(ctx, projectID, containerID); err != nil || len(stale) != 1 || stale[0].ID != restart.ID {
		t.Fatalf("operations after phase mismatch = %+v (%v)", stale, err)
	}
	if changed, err := store.FailStaleContainerLifecycleOperation(ctx, projectID, restart.ID, restart.Phase, cause); err != nil || !changed {
		t.Fatalf("finalize stale restart = %t (%v)", changed, err)
	}
	if stale, err := store.InProgressContainerLifecycle(ctx, projectID, containerID); err != nil || len(stale) != 0 {
		t.Fatalf("operations after finalize = %+v (%v)", stale, err)
	}
	var outcome string
	if err := store.DB.Raw("SELECT outcome FROM operations WHERE project_id = ? AND id = ?", projectID, completed.ID).Row().Scan(&outcome); err != nil {
		t.Fatal(err)
	}
	if outcome != string(operations.Succeeded) {
		t.Fatalf("completed operation outcome = %q, want succeeded", outcome)
	}
}
