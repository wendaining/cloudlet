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

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/config"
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
	service, err := workerpublish.NewService(ctx, store, docker, publisher, config.WorkerRuntime{
		Directory: t.TempDir(), HostID: "counter-" + uuid.NewString(),
		HostBudget:            config.ResourceBudget{CPUMillis: 4000, MemoryBytes: 2 << 30, Instances: 4},
		ProjectQuota:          config.ResourceBudget{CPUMillis: 2000, MemoryBytes: 1 << 30, Instances: 2},
		ServiceGatewayAddress: freeServiceGatewayAddress(t),
	}, "publication", make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := service.Close(); err != nil {
			t.Error(err)
		}
	})
	server := httptest.NewServer(front)
	defer server.Close()

	const primary = "count-a.localhost"
	const secondary = "count-b.localhost"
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
		deployment, created, err := service.Deploy(ctx, uuid.MustParse(project.ID), "counter", "initial", workerpublish.Request{
			Module: counterModule, Hostname: host, CompatibilityDate: "2026-10-12",
			DurableObjects: []workerpublish.DurableObjectBinding{{ClassName: "Counter", Bindings: []string{"COUNTERS"}}},
		})
		if err != nil || !created || deployment.Deployment.State != "active" {
			t.Fatalf("deploy %s: state=%s %s %v", host, deployment.Deployment.State, deployment.Deployment.Failure, err)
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
}
