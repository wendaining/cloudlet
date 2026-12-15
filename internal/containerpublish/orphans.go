package containerpublish

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/containers"
)

// Orphan describes one managed Docker container of this instance whose project
// resource record is missing. ProjectID and ResourceID are copied from the
// ownership labels and may be empty or invalid; such a container is reported
// but cannot have its route isolated. Error records why observation or label
// validation failed without hiding the container from the report.
type Orphan struct {
	ProjectID         string
	ResourceID        string
	DockerContainerID string
	Name              string
	Image             string
	State             string
	Error             string
}

// ReportOrphans lists every managed container of this environment, reports the
// runtime instances with no project resource and removes the project routes
// owned by each reported resource. It observes each orphan through Docker and
// groups the report by project. The containers are never stopped or removed:
// cleanup is a separate explicit operation. Another instance's containers are
// not considered.
func (s *Service) ReportOrphans(ctx context.Context) ([]Orphan, error) {
	if s.containers == nil || s.store == nil || s.publisher == nil {
		return nil, fmt.Errorf("report orphan containers requires Docker, database and route publisher: %w", fs.ErrInvalid)
	}
	managed, err := s.containers.ListManaged(ctx, s.instance)
	if err != nil {
		return nil, fmt.Errorf("list managed containers: %w", err)
	}
	orphans := make([]Orphan, 0)
	for _, container := range managed {
		if component := container.Labels[containers.LabelComponent]; component != "" && component != containers.ComponentRuntime {
			continue
		}
		orphan := orphanFrom(container)
		projectID, projectErr := uuid.Parse(orphan.ProjectID)
		resourceID, resourceErr := uuid.Parse(orphan.ResourceID)
		if projectErr != nil || resourceErr != nil {
			orphan.Error = "project or resource label is not a UUID"
			orphans = append(orphans, orphan)
			continue
		}
		exists, err := s.store.RuntimeResourceExists(ctx, projectID, resourceID)
		if err != nil {
			return nil, fmt.Errorf("check container record for Docker container %s: %w", container.ID, err)
		}
		if exists {
			continue
		}
		observation, err := s.containers.ObserveManaged(ctx, s.instance, container.ID)
		switch {
		case errors.Is(err, containers.ErrNotFound):
			// The container was removed between the list and the observation.
			continue
		case err != nil:
			orphan.Error = err.Error()
		default:
			orphan.State = observation.Status
			orphan.Image = observation.Image
		}
		orphans = append(orphans, orphan)
	}
	slices.SortFunc(orphans, func(left, right Orphan) int {
		if order := strings.Compare(left.ProjectID, right.ProjectID); order != 0 {
			return order
		}
		if order := strings.Compare(left.ResourceID, right.ResourceID); order != 0 {
			return order
		}
		return strings.Compare(left.DockerContainerID, right.DockerContainerID)
	})
	s.logOrphans(orphans)
	var errs []error
	for _, orphan := range orphans {
		if _, _, ok := orphanRoute(orphan); !ok {
			continue
		}
		if _, err := s.publisher.RemoveResource(ctx, orphan.ProjectID, orphan.ResourceID); err != nil {
			errs = append(errs, fmt.Errorf("isolate orphan container %s route: %w", orphan.DockerContainerID, err))
		}
	}
	return orphans, errors.Join(errs...)
}

func orphanFrom(container containers.ManagedContainer) Orphan {
	return Orphan{
		ProjectID:         container.Labels[containers.LabelProject],
		ResourceID:        container.Labels[containers.LabelResource],
		DockerContainerID: container.ID,
		Name:              container.Name,
		Image:             container.Image,
		State:             container.State,
	}
}

func orphanRoute(orphan Orphan) (string, string, bool) {
	if _, err := uuid.Parse(orphan.ProjectID); err != nil {
		return "", "", false
	}
	if _, err := uuid.Parse(orphan.ResourceID); err != nil {
		return "", "", false
	}
	return orphan.ProjectID, orphan.ResourceID, true
}

func (s *Service) logOrphans(orphans []Orphan) {
	logger := s.logger
	if logger == nil {
		logger = slog.Default()
	}
	logger.Info("managed container orphan report", "environment", s.instance, "orphans", len(orphans))
	counts := make(map[string]int, len(orphans))
	for _, orphan := range orphans {
		counts[orphan.ProjectID]++
		logger.Warn("managed container has no resource record",
			"environment", s.instance,
			"project", orphan.ProjectID,
			"resource", orphan.ResourceID,
			"docker_container", orphan.DockerContainerID,
			"name", orphan.Name,
			"image", orphan.Image,
			"state", orphan.State,
			"error", orphan.Error)
	}
	projects := make([]string, 0, len(counts))
	for project := range counts {
		projects = append(projects, project)
	}
	slices.Sort(projects)
	for _, project := range projects {
		logger.Warn("project has managed containers without resource records",
			"environment", s.instance, "project", project, "count", counts[project])
	}
}
