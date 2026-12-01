package containers

import (
	"context"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/client"
)

// ManagedContainer is one Docker container that carries the managed and
// environment labels of a platform instance. State is the Docker Engine state
// reported by the list call; Labels contains the complete container labels.
type ManagedContainer struct {
	ID     string
	Name   string
	Image  string
	State  string
	Labels map[string]string
}

// ListManaged returns every managed container of one environment, including
// containers that are not running. The Docker query filters on the managed and
// environment labels, and the adapter verifies both labels on every returned
// container so a broken Docker filter can never leak another environment's
// container into the result.
func (a *Adapter) ListManaged(ctx context.Context, environment string) ([]ManagedContainer, error) {
	if err := validateIdentifier("container list", "environment", environment); err != nil {
		return nil, err
	}
	result, err := a.docker.ContainerList(ctx, client.ContainerListOptions{
		All:     true,
		Filters: managedContainerFilters(environment),
	})
	if err != nil {
		return nil, fmt.Errorf("list managed containers for environment %q: %w", environment, err)
	}
	managed := make([]ManagedContainer, 0, len(result.Items))
	for _, item := range result.Items {
		if item.Labels[LabelManaged] != "true" || item.Labels[LabelEnvironment] != environment {
			return nil, fmt.Errorf("list managed containers: Docker returned container %s with unexpected ownership labels: %w", item.ID, fs.ErrInvalid)
		}
		managed = append(managed, ManagedContainer{
			ID:     item.ID,
			Name:   strings.TrimPrefix(containerName(item.Names), "/"),
			Image:  item.Image,
			State:  string(item.State),
			Labels: item.Labels,
		})
	}
	slices.SortFunc(managed, func(left, right ManagedContainer) int {
		if order := strings.Compare(left.Name, right.Name); order != 0 {
			return order
		}
		return strings.Compare(left.ID, right.ID)
	})
	return managed, nil
}

// ObserveManaged observes one managed container of the requested environment.
// Unlike Observe it verifies only the managed and environment labels, so a
// container whose project or resource metadata is missing can still be
// reported. A missing container returns ErrNotFound; a container that belongs
// to another environment or is not managed returns ErrNotOwned.
func (a *Adapter) ObserveManaged(ctx context.Context, environment, id string) (Observation, error) {
	if err := validateIdentifier("container observation", "environment", environment); err != nil {
		return Observation{}, err
	}
	if err := validateContainerID(id); err != nil {
		return Observation{}, err
	}
	result, err := a.docker.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		if cerrdefs.IsNotFound(err) {
			return Observation{}, fmt.Errorf("observe managed container %s: %w: %w", id, ErrNotFound, err)
		}
		return Observation{}, fmt.Errorf("observe managed container %s: %w", id, err)
	}
	info := result.Container
	if info.Config == nil || info.Config.Labels[LabelManaged] != "true" || info.Config.Labels[LabelEnvironment] != environment {
		return Observation{}, fmt.Errorf("%w: container %s is not managed by environment %q", ErrNotOwned, id, environment)
	}
	return observe(info)
}

func managedContainerFilters(environment string) client.Filters {
	return make(client.Filters).
		Add("label", LabelManaged+"=true").
		Add("label", LabelEnvironment+"="+environment)
}

func containerName(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return names[0]
}
