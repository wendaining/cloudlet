package containerpublish

import (
	"bytes"
	"errors"
	"io/fs"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/containers"
)

func TestOrphanFromManagedContainerCopiesOwnershipLabels(t *testing.T) {
	projectID := uuid.NewString()
	resourceID := uuid.NewString()
	orphan := orphanFrom(containers.ManagedContainer{
		ID:    "0123456789ab",
		Name:  "cloudlet-test",
		Image: "example.com/app@sha256:" + strings.Repeat("a", 64),
		State: "running",
		Labels: map[string]string{
			containers.LabelProject:  projectID,
			containers.LabelResource: resourceID,
		},
	})
	if orphan.ProjectID != projectID || orphan.ResourceID != resourceID {
		t.Fatalf("orphan ownership = %+v", orphan)
	}
	if orphan.DockerContainerID != "0123456789ab" || orphan.Name != "cloudlet-test" ||
		orphan.State != "running" || orphan.Image == "" {
		t.Fatalf("orphan = %+v", orphan)
	}
}

func TestOrphanRouteRequiresUUIDLabels(t *testing.T) {
	projectID := uuid.NewString()
	resourceID := uuid.NewString()
	tests := []struct {
		name   string
		orphan Orphan
		wantOK bool
	}{
		{"valid", Orphan{ProjectID: projectID, ResourceID: resourceID}, true},
		{"empty project", Orphan{ResourceID: resourceID}, false},
		{"empty resource", Orphan{ProjectID: projectID}, false},
		{"invalid project", Orphan{ProjectID: "not-a-uuid", ResourceID: resourceID}, false},
		{"invalid resource", Orphan{ProjectID: projectID, ResourceID: "not-a-uuid"}, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			project, resource, ok := orphanRoute(test.orphan)
			if ok != test.wantOK {
				t.Fatalf("orphanRoute ok = %t, want %t", ok, test.wantOK)
			}
			if ok && (project != test.orphan.ProjectID || resource != test.orphan.ResourceID) {
				t.Fatalf("orphanRoute = %q %q", project, resource)
			}
		})
	}
}

func TestReportOrphansRequiresDependencies(t *testing.T) {
	_, err := (&Service{}).ReportOrphans(t.Context())
	if !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("ReportOrphans error = %v, want fs.ErrInvalid", err)
	}
}

func TestLogOrphansGroupsByProject(t *testing.T) {
	var output bytes.Buffer
	service := &Service{
		instance: "development",
		logger:   slog.New(slog.NewTextHandler(&output, nil)),
	}
	firstProject := uuid.NewString()
	secondProject := uuid.NewString()
	service.logOrphans([]Orphan{
		{ProjectID: firstProject, ResourceID: uuid.NewString(), DockerContainerID: "first", State: "running"},
		{ProjectID: firstProject, ResourceID: uuid.NewString(), DockerContainerID: "second", State: "exited"},
		{ProjectID: secondProject, ResourceID: uuid.NewString(), DockerContainerID: "third", State: "running"},
	})
	logs := output.String()
	if !strings.Contains(logs, "managed container orphan report") || !strings.Contains(logs, "orphans=3") {
		t.Fatalf("report summary missing from logs:\n%s", logs)
	}
	for _, containerID := range []string{"first", "second", "third"} {
		if !strings.Contains(logs, "docker_container="+containerID) {
			t.Fatalf("container %s missing from logs:\n%s", containerID, logs)
		}
	}
	for _, projectID := range []string{firstProject, secondProject} {
		if !strings.Contains(logs, "project has managed containers without resource records") ||
			!strings.Contains(logs, "project="+projectID) {
			t.Fatalf("project %s summary missing from logs:\n%s", projectID, logs)
		}
	}
}
