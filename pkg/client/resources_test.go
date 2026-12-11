package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
)

func TestGetProjectResources(t *testing.T) {
	projectID := uuid.New()
	workerID := uuid.New()
	activeDepID := uuid.New()
	opID := uuid.New()
	now := time.Now().UTC().Truncate(time.Second)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/projects/"+projectID.String()+"/resources" && r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(apigen.ProjectResources{
				ProjectId: projectID,
				Workers: []apigen.WorkerResourceStatus{{
					Id: workerID, ProjectId: projectID, Name: "api", Hostname: "api.localhost",
					ActiveDeploymentId: &activeDepID, LatestDeploymentId: activeDepID,
					DesiredState: "active", ExecutionState: "running", ActualState: "running",
					OperationId: opID, OperationAction: "worker.deploy:api",
					OperationPhase: "finalizing", OperationOutcome: "succeeded", CreatedAt: now,
				}},
				Containers: []apigen.ContainerResourceStatus{},
			})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(apigen.Error{Message: "项目不存在或没有访问权限"})
	}))
	defer server.Close()

	api, err := New(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	resources, err := api.GetProjectResources(context.Background(), projectID.String())
	if err != nil {
		t.Fatal(err)
	}
	if resources.ProjectId != projectID || len(resources.Workers) != 1 || resources.Workers[0].ActualState != "running" {
		t.Fatalf("unexpected resources: %+v", resources)
	}
	if _, err := api.GetProjectResources(context.Background(), uuid.NewString()); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("unauthorized project error = %v, want HTTP 404", err)
	}
}
