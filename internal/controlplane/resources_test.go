package controlplane

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/containerpublish"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/operations"
	"github.com/wendaining/cloudlet/internal/workerpublish"
)

func TestGetProjectResourcesRequiresDatabase(t *testing.T) {
	handler, cleanup := NewHandler(nil, config.Config{}, slog.Default())
	defer cleanup()
	server := httptest.NewServer(handler)
	defer server.Close()
	response, err := http.Get(server.URL + "/api/v1/projects/" + uuid.NewString() + "/resources")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("未配置数据库查询资源状态返回 %d，要求 %d", response.StatusCode, http.StatusServiceUnavailable)
	}
}

func TestWorkerResourceResponseMapping(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	finished := now.Add(-time.Minute)
	code := 137
	projectID := uuid.New()
	workerID := uuid.New()
	activeID := uuid.New()
	latestID := uuid.New()
	opID := uuid.New()

	withActive := workerResourceResponse(workerpublish.ResourceStatus{
		Worker: database.Worker{
			ID: workerID, ProjectID: projectID, Name: "api", ActiveDeploymentID: &activeID, CreatedAt: now,
		},
		Deployment: database.WorkerDeployment{
			ID: activeID, ProjectID: projectID, WorkerID: workerID, Hostname: "api.localhost", State: "active",
		},
		Execution: database.WorkerExecution{
			ID: uuid.New(), ProjectID: projectID, WorkerID: workerID, DeploymentID: activeID, State: "stopped",
			LastExit: database.WorkerExit{Reason: "oom_killed", Code: &code, FinishedAt: &finished, ObservedAt: &now, Detail: "OOM"},
		},
		LatestDeploymentID: latestID,
		Operation: operations.Operation{
			ID: opID, ProjectID: projectID, Action: "worker.activate", Phase: operations.Finalizing, Outcome: operations.Succeeded,
		},
		ActualState: "exited",
	})
	if withActive.ActiveDeploymentId == nil || *withActive.ActiveDeploymentId != activeID {
		t.Fatalf("active_deployment_id = %v, want %s", withActive.ActiveDeploymentId, activeID)
	}
	if withActive.LatestDeploymentId != latestID || withActive.DesiredState != "active" ||
		withActive.ExecutionState != "stopped" || withActive.ActualState != "exited" {
		t.Fatalf("worker state mapping mismatch: %+v", withActive)
	}
	if withActive.OperationId != opID || withActive.OperationAction != "worker.activate" ||
		withActive.OperationPhase != "finalizing" || withActive.OperationOutcome != "succeeded" {
		t.Fatalf("worker operation mapping mismatch: %+v", withActive)
	}
	if withActive.LastExit == nil || withActive.LastExit.Reason != "oom_killed" ||
		withActive.LastExit.ExitCode == nil || *withActive.LastExit.ExitCode != 137 {
		t.Fatalf("worker last_exit mapping mismatch: %+v", withActive.LastExit)
	}

	withoutActive := workerResourceResponse(workerpublish.ResourceStatus{
		Worker:             database.Worker{ID: workerID, ProjectID: projectID, Name: "api", CreatedAt: now},
		Deployment:         database.WorkerDeployment{ID: latestID, ProjectID: projectID, WorkerID: workerID, Hostname: "api.localhost", State: "failed", Failure: "preflight failed"},
		Execution:          database.WorkerExecution{ID: uuid.New(), ProjectID: projectID, WorkerID: workerID, DeploymentID: latestID, State: "stopped"},
		LatestDeploymentID: latestID,
		Operation:          operations.Operation{ID: opID, Action: "worker.deploy:api", Phase: operations.Preflight, Outcome: operations.Failed},
		ActualState:        "absent",
	})
	if withoutActive.ActiveDeploymentId != nil || withoutActive.DesiredState != "failed" ||
		withoutActive.ActualState != "absent" || withoutActive.Failure != "preflight failed" {
		t.Fatalf("failed worker mapping mismatch: %+v", withoutActive)
	}
}

func TestContainerResourceResponseMapping(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	projectID := uuid.New()
	containerID := uuid.New()
	execID := uuid.New()
	fallbackOpID := uuid.New()

	mapped := containerResourceResponse(containerpublish.Result{
		Container: database.Container{
			ID: containerID, ProjectID: projectID, Name: "web", ActiveExecutionID: &execID, State: "active", CreatedAt: now,
		},
		Execution: database.ContainerExecution{
			ID: execID, ProjectID: projectID, ContainerID: containerID, OperationID: fallbackOpID, Generation: 2,
			Image: "nginx@sha256:abc", ImageDigest: "sha256:abc", Hostname: "web.localhost", PathPrefix: "/app", State: "running",
		},
		ActualState: "exited",
	})
	if mapped.ActiveExecutionId == nil || *mapped.ActiveExecutionId != execID {
		t.Fatalf("active_execution_id = %v, want %s", mapped.ActiveExecutionId, execID)
	}
	if mapped.OperationId != fallbackOpID || mapped.DesiredState != "active" ||
		mapped.ExecutionState != "running" || mapped.ActualState != "exited" || mapped.Generation != 2 {
		t.Fatalf("container resource mapping mismatch: %+v", mapped)
	}
}

func TestResourceGatewayURL(t *testing.T) {
	for _, tc := range []struct{ host, port, path, expected string }{
		{"time.localhost", "8081", "/", "http://time.localhost:8081/"},
		{"gallery.localhost", "80", "/images", "http://gallery.localhost/images"},
		{"archive.localhost", "9090", "/docs/旧版本", "http://archive.localhost:9090/docs/%E6%97%A7%E7%89%88%E6%9C%AC"},
	} {
		if got := resourceGatewayURL(tc.host, tc.port, tc.path); got != tc.expected {
			t.Errorf("Gateway URL %s, want %s", got, tc.expected)
		}
	}
}
