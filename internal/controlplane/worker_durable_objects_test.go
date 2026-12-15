package controlplane

import (
	"testing"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/database"
)

func TestDurableObjectMigrationStatus(t *testing.T) {
	owner := uuid.New()
	active := uuid.New()
	other := uuid.New()
	executionState := func(state string) *string { return &state }
	deploymentState := func(state string) *string { return &state }
	ownerID := func(id uuid.UUID) *uuid.UUID { return &id }

	tests := map[string]struct {
		namespace database.WorkerDurableNamespaceStatus
		want      apigen.WorkerDurableObjectNamespaceMigrationStatus
	}{
		"no storage owner": {
			namespace: database.WorkerDurableNamespaceStatus{},
			want:      "unowned",
		},
		"owner without execution state": {
			namespace: database.WorkerDurableNamespaceStatus{OwnerExecutionID: ownerID(owner)},
			want:      "stale",
		},
		"stopped execution": {
			namespace: database.WorkerDurableNamespaceStatus{
				OwnerExecutionID: ownerID(owner), OwnerDeploymentID: ownerID(active),
				OwnerExecutionState: executionState("stopped"), OwnerDeploymentState: deploymentState("active"),
				ActiveDeploymentID: ownerID(active),
			},
			want: "stale",
		},
		"active owner": {
			namespace: database.WorkerDurableNamespaceStatus{
				OwnerExecutionID: ownerID(owner), OwnerDeploymentID: ownerID(active),
				OwnerExecutionState: executionState("running"), OwnerDeploymentState: deploymentState("active"),
				ActiveDeploymentID: ownerID(active),
			},
			want: "active",
		},
		"running owner is not the active deployment": {
			namespace: database.WorkerDurableNamespaceStatus{
				OwnerExecutionID: ownerID(owner), OwnerDeploymentID: ownerID(owner),
				OwnerExecutionState: executionState("running"), OwnerDeploymentState: deploymentState("active"),
				ActiveDeploymentID: ownerID(other),
			},
			want: "stale",
		},
		"ready candidate": {
			namespace: database.WorkerDurableNamespaceStatus{
				OwnerExecutionID: ownerID(owner), OwnerDeploymentID: ownerID(active),
				OwnerExecutionState: executionState("running"), OwnerDeploymentState: deploymentState("ready"),
				ActiveDeploymentID: ownerID(other),
			},
			want: "migrating",
		},
		"pending candidate": {
			namespace: database.WorkerDurableNamespaceStatus{
				OwnerExecutionID: ownerID(owner), OwnerDeploymentID: ownerID(active),
				OwnerExecutionState: executionState("pending"), OwnerDeploymentState: deploymentState("pending"),
			},
			want: "migrating",
		},
		"failed candidate": {
			namespace: database.WorkerDurableNamespaceStatus{
				OwnerExecutionID: ownerID(owner), OwnerDeploymentID: ownerID(active),
				OwnerExecutionState: executionState("running"), OwnerDeploymentState: deploymentState("failed"),
			},
			want: "stale",
		},
		"retired owner": {
			namespace: database.WorkerDurableNamespaceStatus{
				OwnerExecutionID: ownerID(owner), OwnerDeploymentID: ownerID(active),
				OwnerExecutionState: executionState("running"), OwnerDeploymentState: deploymentState("retired"),
			},
			want: "stale",
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if got := durableObjectMigrationStatus(test.namespace); got != test.want {
				t.Fatalf("migration status = %q, want %q", got, test.want)
			}
		})
	}
}

func TestWorkerDurableObjectNamespaceResponse(t *testing.T) {
	projectID, workerID, namespaceID := uuid.New(), uuid.New(), uuid.New()
	ownerExecutionID, ownerDeploymentID := uuid.New(), uuid.New()
	generation := uint64(7)
	namespace := database.WorkerDurableNamespaceStatus{
		ID: namespaceID, ProjectID: projectID, WorkerID: workerID, ClassName: "Counter",
		OwnerExecutionID: &ownerExecutionID, OwnerDeploymentID: &ownerDeploymentID,
		OwnerGeneration: &generation, OwnerExecutionState: stringPointer("running"),
		OwnerDeploymentState: stringPointer("active"), ActiveDeploymentID: &ownerDeploymentID,
	}
	response := workerDurableObjectNamespaceResponse(namespace)
	if response.Id != namespaceID || response.ProjectId != projectID || response.WorkerId != workerID || response.ClassName != "Counter" {
		t.Fatalf("namespace identity = %+v", response)
	}
	if response.OwnerExecutionId == nil || *response.OwnerExecutionId != ownerExecutionID {
		t.Fatalf("owner execution = %v, want %s", response.OwnerExecutionId, ownerExecutionID)
	}
	if response.OwnerDeploymentId == nil || *response.OwnerDeploymentId != ownerDeploymentID {
		t.Fatalf("owner deployment = %v, want %s", response.OwnerDeploymentId, ownerDeploymentID)
	}
	if response.OwnerGeneration == nil || *response.OwnerGeneration != 7 {
		t.Fatalf("owner generation = %v, want 7", response.OwnerGeneration)
	}
	if response.MigrationStatus != apigen.WorkerDurableObjectNamespaceMigrationStatus("active") {
		t.Fatalf("migration status = %q, want active", response.MigrationStatus)
	}

	unowned := workerDurableObjectNamespaceResponse(database.WorkerDurableNamespaceStatus{ID: namespaceID})
	if unowned.OwnerExecutionId != nil || unowned.OwnerDeploymentId != nil || unowned.OwnerGeneration != nil {
		t.Fatalf("unowned namespace exposed owner fields: %+v", unowned)
	}
	if unowned.MigrationStatus != apigen.WorkerDurableObjectNamespaceMigrationStatus("unowned") {
		t.Fatalf("unowned migration status = %q", unowned.MigrationStatus)
	}
}

func stringPointer(value string) *string { return &value }
