package workerpublish

import (
	"context"
	"errors"
	"fmt"
	"maps"

	"github.com/google/uuid"
	"github.com/moby/moby/client"
	"github.com/wendaining/cloudlet/internal/containers"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/durableobjects"
)

// ErrDurableObjectDeclarationIncompatible rejects a candidate that would drop
// or rename an existing Durable Object namespace before ownership changes.
var ErrDurableObjectDeclarationIncompatible = errors.New("Durable Object declaration is incompatible with existing namespaces")

func (s *Service) validateDurableObjectMigration(ctx context.Context, projectID, workerID uuid.UUID, declared []durableobjects.Namespace) error {
	existing, err := s.store.WorkerDurableNamespaces(ctx, projectID, workerID)
	if err != nil {
		return err
	}
	return validateDurableObjectMigration(existing, declared)
}

// validateDurableObjectMigration requires every namespace registered for the
// Worker to remain declared with the same stable identity. Adding classes is
// allowed; removing or renaming one is rejected because its stored objects
// would become unreachable.
func validateDurableObjectMigration(existing []database.WorkerDurableNamespace, declared []durableobjects.Namespace) error {
	if len(existing) == 0 {
		return nil
	}
	declaredClasses := make(map[uuid.UUID]string, len(declared))
	for _, namespace := range declared {
		declaredClasses[namespace.ID] = namespace.ClassName
	}
	for _, namespace := range existing {
		className, ok := declaredClasses[namespace.ID]
		if !ok {
			return fmt.Errorf("%w: class %q from existing namespace %s is missing from the new declaration; removing it would lose its data", ErrDurableObjectDeclarationIncompatible, namespace.ClassName, namespace.ID)
		}
		if className != namespace.ClassName {
			return fmt.Errorf("%w: namespace %s changes class %q to %q", ErrDurableObjectDeclarationIncompatible, namespace.ID, namespace.ClassName, className)
		}
	}
	return nil
}

func (s *Service) claimDurableVolume(ctx context.Context, execution database.WorkerExecution, namespaces []durableobjects.Namespace) (*containers.DataVolume, error) {
	storage, err := s.store.ClaimWorkerDurableStorage(ctx, execution, namespaces)
	if err != nil {
		return nil, err
	}
	labels := map[string]string{
		containers.LabelManaged: "true", containers.LabelEnvironment: s.instance, containers.LabelComponent: "durable-objects",
		containers.LabelProject: execution.ProjectID.String(), containers.LabelResource: execution.WorkerID.String(),
	}
	result, err := s.docker.VolumeCreate(ctx, client.VolumeCreateOptions{Name: storage.VolumeName, Driver: "local", Labels: labels})
	if err != nil {
		return nil, fmt.Errorf("prepare Worker Durable Object volume %s: %w", storage.VolumeName, err)
	}
	if result.Volume.Name != storage.VolumeName || result.Volume.Driver != "local" || len(result.Volume.Options) != 0 || !maps.Equal(result.Volume.Labels, labels) {
		return nil, fmt.Errorf("Worker Durable Object volume %s does not match its recorded ownership", storage.VolumeName)
	}
	return &containers.DataVolume{Name: storage.VolumeName, MountPath: durableobjects.StoragePath, Directory: durableobjects.StorageDirectory}, nil
}
