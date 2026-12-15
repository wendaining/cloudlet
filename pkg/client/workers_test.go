package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
)

func TestListWorkerDurableObjectNamespaces(t *testing.T) {
	projectID, workerID, namespaceID, executionID, deploymentID := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	generation := int64(3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/projects/"+projectID.String()+"/workers/counter/durable-object-namespaces" && r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(apigen.WorkerDurableObjectNamespaceList{Namespaces: []apigen.WorkerDurableObjectNamespace{{
				Id: namespaceID, ProjectId: projectID, WorkerId: workerID, ClassName: "Counter",
				OwnerExecutionId: &executionID, OwnerDeploymentId: &deploymentID, OwnerGeneration: &generation,
				MigrationStatus: apigen.WorkerDurableObjectNamespaceMigrationStatus("active"),
			}}})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(apigen.Error{Message: "Worker 不存在"})
	}))
	defer server.Close()

	api, err := New(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	namespaces, err := api.ListWorkerDurableObjectNamespaces(context.Background(), projectID.String(), "counter")
	if err != nil {
		t.Fatal(err)
	}
	if len(namespaces.Namespaces) != 1 {
		t.Fatalf("namespaces = %+v", namespaces.Namespaces)
	}
	namespace := namespaces.Namespaces[0]
	if namespace.Id != namespaceID || namespace.ClassName != "Counter" || namespace.MigrationStatus != "active" {
		t.Fatalf("namespace = %+v", namespace)
	}
	if namespace.OwnerExecutionId == nil || *namespace.OwnerExecutionId != executionID {
		t.Fatalf("owner execution = %v, want %s", namespace.OwnerExecutionId, executionID)
	}
	if _, err := api.ListWorkerDurableObjectNamespaces(context.Background(), uuid.NewString(), "counter"); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("unknown project error = %v, want HTTP 404", err)
	}
}

func TestScaleWorkerClient(t *testing.T) {
	projectID := uuid.New()
	workerID := uuid.New()
	deploymentID := uuid.New()
	operationID := uuid.New()
	executionID := uuid.New()
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/projects/"+projectID.String()+"/workers/api/scale" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Idempotency-Key"); got != "scale-two" && got != "scale-four" {
			t.Fatalf("Idempotency-Key = %q", got)
		}
		var request apigen.ScaleWorkerRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatalf("scale request = %+v error=%v", request, err)
		}
		w.Header().Set("Content-Type", "application/json")
		if request.Replicas == 2 {
			_ = json.NewEncoder(w).Encode(apigen.WorkerReplicaSet{
				WorkerId: workerID, DeploymentId: deploymentID, DesiredReplicas: 2, ReadyReplicas: 2,
				Replicas: []apigen.WorkerReplica{{
					ExecutionId: executionID, Generation: 2, ContainerId: "container-2", State: "running",
				}},
				OperationId: operationID, OperationPhase: "finalizing", OperationOutcome: "succeeded",
			})
			return
		}
		w.WriteHeader(http.StatusTooManyRequests)
		_ = json.NewEncoder(w).Encode(apigen.WorkerReplicaSet{
			WorkerId: workerID, DeploymentId: deploymentID, DesiredReplicas: request.Replicas, ReadyReplicas: 2,
			OperationId: operationID, OperationPhase: "preparing", OperationOutcome: "failed", Failure: "容量不足",
		})
	}))
	defer server.Close()

	api, err := New(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	result, err := api.ScaleWorker(context.Background(), projectID.String(), "api", "scale-two", 2)
	if err != nil || result.WorkerId != workerID || result.ReadyReplicas != 2 || result.OperationId != operationID {
		t.Fatalf("scale result = %+v error=%v", result, err)
	}
	failed, err := api.ScaleWorker(context.Background(), projectID.String(), "api", "scale-four", 4)
	if err == nil || !strings.Contains(err.Error(), "429") || failed.Failure != "容量不足" {
		t.Fatalf("capacity failure = %+v error=%v", failed, err)
	}
	if calls != 2 {
		t.Fatalf("scale calls = %d, want 2", calls)
	}
}
