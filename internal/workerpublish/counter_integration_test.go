//go:build integration

package workerpublish_test

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/google/uuid"
	"github.com/moby/moby/client"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/gateway"
	"github.com/wendaining/cloudlet/internal/routes"
	"github.com/wendaining/cloudlet/internal/workerpublish"
	"github.com/wendaining/cloudlet/internal/workers"
)

//go:embed testdata/counter.mjs
var counterModule string

type counterValue struct {
	ID    string `json:"id"`
	Value int    `json:"value"`
}

func TestDurableObjectConcurrentUpdates(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	store, docker := openWorkerIntegrationRuntime(t, ctx)
	front, err := gateway.NewHandler(config.Config{APIAddress: "127.0.0.1:0", GatewayAddress: "127.0.0.1:0"}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	publisher, err := routes.NewPublisher(store, front)
	if err != nil {
		t.Fatal(err)
	}
	runtime := config.WorkerRuntime{
		Directory: t.TempDir(), HostID: "counter-" + uuid.NewString(),
		HostBudget:            config.ResourceBudget{CPUMillis: 4000, MemoryBytes: 2 << 30, Instances: 4},
		ProjectQuota:          config.ResourceBudget{CPUMillis: 2000, MemoryBytes: 1 << 30, Instances: 2},
		ServiceGatewayAddress: freeServiceGatewayAddress(t),
	}
	service, err := workerpublish.NewService(ctx, store, docker, publisher, runtime, "publication", make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if service == nil {
			return
		}
		if err := service.Close(); err != nil {
			t.Error(err)
		}
	})
	server := httptest.NewServer(front)
	defer server.Close()

	const primary = "count-a.localhost"
	const secondary = "count-b.localhost"
	counter := func(host string) workerpublish.Request {
		return workerpublish.Request{
			Module: counterModule, Hostname: host, CompatibilityDate: "2026-10-12",
			DurableObjects: []workerpublish.DurableObjectBinding{{ClassName: "Counter", Bindings: []string{"COUNTERS"}}},
		}
	}
	var original workerpublish.Result
	// Same Worker, class, binding and object name on two separately owned projects.
	for _, host := range []string{primary, secondary} {
		email := "owner@" + host
		password := uuid.NewString()
		if err := store.SeedUser(ctx, email, password); err != nil {
			t.Fatal(err)
		}
		user, err := store.Authenticate(ctx, email, password)
		if err != nil {
			t.Fatal(err)
		}
		project, err := store.CreateProject(ctx, user.ID, host)
		if err != nil {
			t.Fatal(err)
		}
		deployment, created, err := service.Deploy(ctx, uuid.MustParse(project.ID), "counter", "initial", counter(host))
		if err != nil || !created || deployment.Deployment.State != "active" {
			t.Fatalf("deploy %s: state=%s %s %v", host, deployment.Deployment.State, deployment.Deployment.Failure, err)
		}
		if host == primary {
			original = deployment
		}
	}
	call := func(client *http.Client, method, host, key string) (counterValue, error) {
		req, err := http.NewRequestWithContext(ctx, method, server.URL+"/"+key, nil)
		if err != nil {
			return counterValue{}, err
		}
		req.Host = host
		res, err := client.Do(req)
		if err != nil {
			return counterValue{}, err
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return counterValue{}, fmt.Errorf("%s %s/%s: HTTP %d", method, host, key, res.StatusCode)
		}
		var data counterValue
		if err := json.NewDecoder(res.Body).Decode(&data); err != nil {
			return counterValue{}, err
		}
		if data.ID == "" {
			return counterValue{}, fmt.Errorf("missing counter ID for %s/%s", host, key)
		}
		return data, nil
	}
	mustCall := func(method, host, key string) counterValue {
		t.Helper()
		data, err := call(server.Client(), method, host, key)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	first := mustCall("GET", primary, "alpha")
	other := mustCall("POST", primary, "beta")
	foreign := mustCall("POST", secondary, "alpha")
	if first.Value != 0 || other.Value != 1 || foreign.Value != 1 || first.ID == other.ID || first.ID == foreign.ID || other.ID == foreign.ID {
		t.Fatalf("unexpected starting values: %+v %+v %+v", first, other, foreign)
	}

	const clients = 64
	type result struct {
		counterValue
		err error
	}
	answers := make(chan result, clients)
	start := make(chan struct{})
	var ready sync.WaitGroup
	ready.Add(clients)
	for range clients {
		go func() {
			client := &http.Client{Timeout: 15 * time.Second}
			ready.Done()
			<-start
			v, err := call(client, "POST", primary, "alpha")
			answers <- result{v, err}
		}()
	}
	ready.Wait()
	close(start)
	seen := make(map[int]bool, clients)
	success := 0
	for range clients {
		r := <-answers
		if r.err != nil {
			t.Error(r.err)
			continue
		}
		success++
		if r.ID != first.ID || r.Value < 1 || r.Value > clients || seen[r.Value] {
			t.Errorf("non-unique or out-of-range increment: %+v", r.counterValue)
		}
		seen[r.Value] = true
	}
	final := mustCall("GET", primary, "alpha")
	if success != clients || final.ID != first.ID || final.Value != success || len(seen) != success {
		t.Fatalf("HTTP successes=%d distinct values=%d stored=%+v", success, len(seen), final)
	}
	if got := mustCall("GET", primary, "beta"); got != other {
		t.Fatalf("second object changed: %+v, want %+v", got, other)
	}
	if got := mustCall("GET", secondary, "alpha"); got != foreign {
		t.Fatalf("second project changed: %+v, want %+v", got, foreign)
	}
	t.Logf("workerd %s: %d HTTP successes, %d distinct increments, stored %d, other object %d, other project %d", workers.RuntimeVersion, success, len(seen), final.Value, other.Value, foreign.Value)

	// Shut down the real controller between the stop transaction and Docker
	// cleanup. The next controller must take over without dropping the volume.
	projectID := original.Deployment.ProjectID
	namespace := func() database.WorkerDurableNamespaceStatus {
		t.Helper()
		list, err := store.WorkerDurableObjectNamespaces(ctx, projectID, "counter")
		if err != nil || len(list) != 1 {
			t.Fatalf("read namespace: %v %v", list, err)
		}
		return list[0]
	}
	before := namespace()
	if before.OwnerExecutionID == nil || *before.OwnerExecutionID != original.Execution.ID {
		t.Fatal(before)
	}
	stop, err := store.BeginWorkerStop(ctx, projectID, original.Deployment.ID, runtime.HostID, "publication")
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	service = nil
	owned := namespace()
	if owned.ActiveDeploymentID != nil || owned.OwnerExecutionID == nil || *owned.OwnerExecutionID != original.Execution.ID {
		t.Fatalf("storage handoff before cleanup: %+v", owned)
	}
	if _, err := docker.ContainerInspect(ctx, original.Execution.ContainerID, client.ContainerInspectOptions{}); err != nil {
		t.Fatalf("stop transaction removed the running execution: %v", err)
	}
	service, err = workerpublish.NewService(ctx, store, docker, publisher, runtime, "publication", make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	after := namespace()
	if after.ID != before.ID || after.OwnerExecutionID != nil || after.ActiveDeploymentID != nil {
		t.Fatalf("after recovery: %+v", after)
	}
	if _, err := docker.ContainerInspect(ctx, original.Execution.ContainerID, client.ContainerInspectOptions{}); !cerrdefs.IsNotFound(err) {
		t.Fatalf("stop not recovered on startup: %v", err)
	}
	if pending, err := store.PendingWorkerStops(ctx, runtime.HostID, "publication"); err != nil || len(pending) != 0 {
		t.Fatalf("unfinished stops: %v %v", pending, err)
	}
	next, created, err := service.Deploy(ctx, projectID, "counter", "resume", counter(primary))
	if err != nil || !created || next.Execution.ID == original.Execution.ID {
		t.Fatalf("republish: %v %v", created, err)
	}
	if op, err := service.Stop(ctx, projectID, original.Deployment.ID); err != nil || op.ID != stop.OperationID || op.Outcome != "succeeded" {
		t.Fatalf("replay changed the completed stop: %+v %v", op, err)
	}
	current := namespace()
	if current.ID != before.ID || current.OwnerExecutionID == nil || *current.OwnerExecutionID != next.Execution.ID {
		t.Fatalf("new execution did not take over retained storage: %+v", current)
	}
	if got := mustCall("GET", primary, "alpha"); got != final {
		t.Fatalf("lost committed count: %+v, want %+v", got, final)
	}
	if got := mustCall("POST", primary, "alpha"); got.ID != first.ID || got.Value != success+1 {
		t.Fatalf("cannot continue count: %+v", got)
	}
	if got := mustCall("GET", primary, "beta"); got != other {
		t.Fatalf("second object changed: %+v", got)
	}
	if got := mustCall("GET", secondary, "alpha"); got != foreign {
		t.Fatalf("second project changed: %+v", got)
	}
	t.Logf("recovered interrupted stop, retained namespace %s and continued from %d to %d", before.ID, success, success+1)
}
