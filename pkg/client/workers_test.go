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
