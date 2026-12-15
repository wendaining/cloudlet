package workerpublish

import (
	"errors"
	"io/fs"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/durableobjects"
)

func TestDurableObjectNamespaceIdentity(t *testing.T) {
	project := uuid.New()
	request := Request{DurableObjects: []DurableObjectBinding{{ClassName: "Store", Bindings: []string{"ONE", "TWO"}}}}
	namespaces, err := request.namespaces(project, "worker")
	if err != nil || len(namespaces) != 1 || namespaces[0].ID == uuid.Nil || len(namespaces[0].Bindings) != 2 {
		t.Fatalf("namespace declaration: %+v, %v", namespaces, err)
	}

	for _, test := range []struct {
		project uuid.UUID
		worker  string
		class   string
		same    bool
	}{
		{project: project, worker: "worker", class: "Store", same: true},
		{project: uuid.New(), worker: "worker", class: "Store"},
		{project: project, worker: "other", class: "Store"},
		{project: project, worker: "worker", class: "Other"},
	} {
		request.DurableObjects[0] = DurableObjectBinding{ClassName: test.class, Bindings: []string{"RENAMED"}}
		result, err := request.namespaces(test.project, test.worker)
		if err != nil || len(result) != 1 || (result[0].ID == namespaces[0].ID) != test.same {
			t.Fatalf("namespace identity for %s/%s/%s: %+v, %v", test.project, test.worker, test.class, result, err)
		}
	}
}

func TestDurableObjectDeclarationLimits(t *testing.T) {
	for _, declarations := range [][]DurableObjectBinding{
		make([]DurableObjectBinding, 17),
		{{ClassName: strings.Repeat("a", 129), Bindings: []string{"STORE"}}},
		{{ClassName: "Store", Bindings: make([]string, 17)}},
		{{ClassName: "Store", Bindings: []string{strings.Repeat("a", 129)}}},
	} {
		_, err := (Request{DurableObjects: declarations}).namespaces(uuid.New(), "worker")
		if !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("oversized declarations returned %v", err)
		}
	}
}

func TestValidateDurableObjectMigration(t *testing.T) {
	project := uuid.New()
	worker := uuid.New()
	storeID := uuid.NewSHA1(project, []byte("cloudlet/durable-object/worker/Store"))
	counterID := uuid.NewSHA1(project, []byte("cloudlet/durable-object/worker/Counter"))
	existing := []database.WorkerDurableNamespace{
		{ID: storeID, ProjectID: project, WorkerID: worker, ClassName: "Store"},
	}

	for _, test := range []struct {
		name     string
		existing []database.WorkerDurableNamespace
		declared []durableobjects.Namespace
		wantErr  string
	}{
		{
			name:     "first declaration has no existing namespace",
			declared: []durableobjects.Namespace{{ID: storeID, ClassName: "Store", Bindings: []string{"STORE"}}},
		},
		{
			name:     "same class keeps its identity",
			existing: existing,
			declared: []durableobjects.Namespace{{ID: storeID, ClassName: "Store", Bindings: []string{"STORE"}}},
		},
		{
			name:     "adding a class is compatible",
			existing: existing,
			declared: []durableobjects.Namespace{
				{ID: storeID, ClassName: "Store", Bindings: []string{"STORE"}},
				{ID: counterID, ClassName: "Counter", Bindings: []string{"COUNTER"}},
			},
		},
		{
			name:     "dropping an existing class is rejected",
			existing: existing,
			declared: []durableobjects.Namespace{{ID: counterID, ClassName: "Counter", Bindings: []string{"COUNTER"}}},
			wantErr:  `class "Store" from existing namespace ` + storeID.String() + ` is missing`,
		},
		{
			name:     "empty declaration after durable objects existed is rejected",
			existing: existing,
			wantErr:  `class "Store" from existing namespace ` + storeID.String() + ` is missing`,
		},
		{
			name:     "renaming the class behind a namespace is rejected",
			existing: existing,
			declared: []durableobjects.Namespace{{ID: storeID, ClassName: "Renamed", Bindings: []string{"STORE"}}},
			wantErr:  `namespace ` + storeID.String() + ` changes class "Store" to "Renamed"`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := validateDurableObjectMigration(test.existing, test.declared)
			if test.wantErr == "" {
				if err != nil {
					t.Fatalf("compatible declaration rejected: %v", err)
				}
				return
			}
			if !errors.Is(err, ErrDurableObjectDeclarationIncompatible) {
				t.Fatalf("incompatible declaration returned %v", err)
			}
			if !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("error %q does not explain %q", err, test.wantErr)
			}
		})
	}
}
