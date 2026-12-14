package workerpublish_test

import (
	"errors"
	"io/fs"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/containers"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/workerpublish"
)

func TestValidatePublicationRequest(t *testing.T) {
	valid := workerpublish.Request{Module: `export default { fetch() { return new Response("ready") } };`, CompatibilityDate: "2026-10-12", Hostname: "worker.localhost"}
	for _, test := range []struct {
		name   string
		change func(*workerpublish.Request)
		worker string
		key    string
	}{
		{name: "empty module", change: func(r *workerpublish.Request) { r.Module = " " }},
		{name: "invalid UTF-8", change: func(r *workerpublish.Request) { r.Module = "\xff" }},
		{name: "oversized module", change: func(r *workerpublish.Request) { r.Module = strings.Repeat("x", workerpublish.MaxModuleBytes+1) }},
		{name: "future compatibility", change: func(r *workerpublish.Request) { r.CompatibilityDate = "2099-01-01" }},
		{name: "invalid date", change: func(r *workerpublish.Request) { r.CompatibilityDate = "2026-02-30" }},
		{name: "host with port", change: func(r *workerpublish.Request) { r.Hostname = "worker.localhost:8080" }},
		{name: "host with path", change: func(r *workerpublish.Request) { r.Hostname = "worker.localhost/path" }},
		{name: "empty host", change: func(r *workerpublish.Request) { r.Hostname = "" }},
		{name: "invalid name", worker: "../worker"},
		{name: "long name", worker: strings.Repeat("a", 64)},
		{name: "long key", key: strings.Repeat("a", 257)},
		{name: "blank key", key: " "},
		{name: "secret invalid name", change: func(r *workerpublish.Request) {
			r.Secrets = []workerpublish.SecretBinding{{Name: "1INVALID", SecretVersionID: uuid.NewString()}}
		}},
		{name: "secret duplicate name", change: func(r *workerpublish.Request) {
			id := uuid.NewString()
			r.Secrets = []workerpublish.SecretBinding{{Name: "TOKEN", SecretVersionID: id}, {Name: "TOKEN", SecretVersionID: id}}
		}},
		{name: "secret conflicts with environment", change: func(r *workerpublish.Request) {
			r.Environment = map[string]string{"TOKEN": "text"}
			r.Secrets = []workerpublish.SecretBinding{{Name: "TOKEN", SecretVersionID: uuid.NewString()}}
		}},
		{name: "secret missing version", change: func(r *workerpublish.Request) {
			r.Secrets = []workerpublish.SecretBinding{{Name: "TOKEN"}}
		}},
		{name: "secret nil version", change: func(r *workerpublish.Request) {
			r.Secrets = []workerpublish.SecretBinding{{Name: "TOKEN", SecretVersionID: uuid.Nil.String()}}
		}},
		{name: "secret malformed version", change: func(r *workerpublish.Request) {
			r.Secrets = []workerpublish.SecretBinding{{Name: "TOKEN", SecretVersionID: "not-a-uuid"}}
		}},
		{name: "too many secrets", change: func(r *workerpublish.Request) {
			for i := 0; i < 65; i++ {
				r.Secrets = append(r.Secrets, workerpublish.SecretBinding{Name: "TOKEN_" + strings.Repeat("A", i), SecretVersionID: uuid.NewString()})
			}
		}},
		{name: "environment plus secrets exceed limit", change: func(r *workerpublish.Request) {
			r.Environment = make(map[string]string, 64)
			for i := 0; i < 64; i++ {
				r.Environment["ENV_"+strings.Repeat("A", i)] = "value"
			}
			r.Secrets = []workerpublish.SecretBinding{{Name: "TOKEN", SecretVersionID: uuid.NewString()}}
		}},
		{name: "service binding invalid name", change: func(r *workerpublish.Request) {
			r.ServiceBindings = []workerpublish.ServiceBinding{{Name: "1INVALID", TargetWorkerID: uuid.NewString()}}
		}},
		{name: "service binding duplicate name", change: func(r *workerpublish.Request) {
			id := uuid.NewString()
			r.ServiceBindings = []workerpublish.ServiceBinding{{Name: "BACKEND", TargetWorkerID: id}, {Name: "BACKEND", TargetWorkerID: id}}
		}},
		{name: "service binding conflicts with environment", change: func(r *workerpublish.Request) {
			r.Environment = map[string]string{"BACKEND": "text"}
			r.ServiceBindings = []workerpublish.ServiceBinding{{Name: "BACKEND", TargetWorkerID: uuid.NewString()}}
		}},
		{name: "service binding conflicts with secret", change: func(r *workerpublish.Request) {
			r.Secrets = []workerpublish.SecretBinding{{Name: "BACKEND", SecretVersionID: uuid.NewString()}}
			r.ServiceBindings = []workerpublish.ServiceBinding{{Name: "BACKEND", TargetWorkerID: uuid.NewString()}}
		}},
		{name: "service binding conflicts with durable object", change: func(r *workerpublish.Request) {
			r.DurableObjects = []workerpublish.DurableObjectBinding{{ClassName: "Store", Bindings: []string{"BACKEND"}}}
			r.ServiceBindings = []workerpublish.ServiceBinding{{Name: "BACKEND", TargetWorkerID: uuid.NewString()}}
		}},
		{name: "service binding missing target", change: func(r *workerpublish.Request) {
			r.ServiceBindings = []workerpublish.ServiceBinding{{Name: "BACKEND"}}
		}},
		{name: "service binding nil target", change: func(r *workerpublish.Request) {
			r.ServiceBindings = []workerpublish.ServiceBinding{{Name: "BACKEND", TargetWorkerID: uuid.Nil.String()}}
		}},
		{name: "service binding malformed target", change: func(r *workerpublish.Request) {
			r.ServiceBindings = []workerpublish.ServiceBinding{{Name: "BACKEND", TargetWorkerID: "not-a-worker"}}
		}},
		{name: "too many service bindings", change: func(r *workerpublish.Request) {
			for i := 0; i < 65; i++ {
				r.ServiceBindings = append(r.ServiceBindings, workerpublish.ServiceBinding{Name: "SERVICE_" + strings.Repeat("A", i), TargetWorkerID: uuid.NewString()})
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			request, name, key := valid, "worker", "publication-1"
			if test.change != nil {
				test.change(&request)
			}
			if test.worker != "" {
				name = test.worker
			}
			if test.key != "" {
				key = test.key
			}
			if _, err := workerpublish.ValidateRequest(name, key, request); !errors.Is(err, fs.ErrInvalid) {
				t.Fatalf("validation returned %v", err)
			}
		})
	}
	valid.Module = strings.Repeat("x", workerpublish.MaxModuleBytes)
	valid.Environment = map[string]string{"MODE": "test"}
	valid.Secrets = []workerpublish.SecretBinding{{Name: "TOKEN", SecretVersionID: uuid.NewString()}}
	valid.ServiceBindings = []workerpublish.ServiceBinding{{Name: "BACKEND", TargetWorkerID: uuid.NewString()}}
	prepared, err := workerpublish.ValidateRequest("worker", "publication", valid)
	if err != nil || len(prepared.Module) != workerpublish.MaxModuleBytes {
		t.Fatalf("module byte limit with secret binding: %v", err)
	}
}

func TestListRejectsMissingProject(t *testing.T) {
	service := &workerpublish.Service{}
	if _, err := service.List(t.Context(), uuid.Nil); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("missing project = %v, want fs.ErrInvalid", err)
	}
}

func TestObserveActualStateWithoutContainerReportsAbsent(t *testing.T) {
	state, err := containers.ObservationState(containers.Observation{}, containers.ErrNotFound, workerpublish.ErrObserveUnavailable)
	if err != nil || state != containers.ActualStateAbsent {
		t.Fatalf("missing container state = %q (%v), want %q", state, err, containers.ActualStateAbsent)
	}
	if _, err := containers.ObservationState(containers.Observation{}, errors.New("docker down"), workerpublish.ErrObserveUnavailable); !errors.Is(err, workerpublish.ErrObserveUnavailable) {
		t.Fatalf("engine error = %v, want ErrObserveUnavailable", err)
	}
	_ = database.WorkerExecution{}
}

func TestValidateScaleRequest(t *testing.T) {
	for _, replicas := range []int64{1, 2, workerpublish.MaxReplicas} {
		if err := workerpublish.ValidateScaleRequest("worker", "scale-key", workerpublish.ScaleRequest{Replicas: replicas}); err != nil {
			t.Fatalf("valid replicas %d rejected: %v", replicas, err)
		}
	}
	for _, test := range []struct {
		name     string
		worker   string
		key      string
		replicas int64
	}{
		{name: "zero", worker: "worker", key: "scale-key", replicas: 0},
		{name: "negative", worker: "worker", key: "scale-key", replicas: -1},
		{name: "above max", worker: "worker", key: "scale-key", replicas: workerpublish.MaxReplicas + 1},
		{name: "invalid worker", worker: "../worker", key: "scale-key", replicas: 1},
		{name: "blank key", worker: "worker", key: " ", replicas: 1},
		{name: "long key", worker: "worker", key: strings.Repeat("a", 257), replicas: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := workerpublish.ValidateScaleRequest(test.worker, test.key, workerpublish.ScaleRequest{Replicas: test.replicas})
			if !errors.Is(err, fs.ErrInvalid) {
				t.Fatalf("validation returned %v, want fs.ErrInvalid", err)
			}
		})
	}
}
