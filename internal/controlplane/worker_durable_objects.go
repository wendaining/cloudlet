package controlplane

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/database"
	"gorm.io/gorm"
)

const (
	durableObjectMigrationUnowned   = "unowned"
	durableObjectMigrationMigrating = "migrating"
	durableObjectMigrationActive    = "active"
	durableObjectMigrationStale     = "stale"
)

// ListWorkerDurableObjectNamespaces returns one project Worker's Durable
// Object namespaces with their current execution owner and migration status.
// Every project member can read the state.
func (h *handler) ListWorkerDurableObjectNamespaces(c *gin.Context, projectID, name string) {
	_, normalizedID, _, ok := h.projectAccess(c, projectID)
	if !ok {
		return
	}
	namespaces, err := h.store.WorkerDurableObjectNamespaces(c.Request.Context(), uuid.MustParse(normalizedID), name)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusNotFound, apigen.Error{Message: "Worker 不存在"})
		return
	}
	if err != nil {
		h.failure(c, err)
		return
	}
	items := make([]apigen.WorkerDurableObjectNamespace, 0, len(namespaces))
	for _, namespace := range namespaces {
		items = append(items, workerDurableObjectNamespaceResponse(namespace))
	}
	c.JSON(http.StatusOK, apigen.WorkerDurableObjectNamespaceList{Namespaces: items})
}

func workerDurableObjectNamespaceResponse(namespace database.WorkerDurableNamespaceStatus) apigen.WorkerDurableObjectNamespace {
	response := apigen.WorkerDurableObjectNamespace{
		Id:              namespace.ID,
		ProjectId:       namespace.ProjectID,
		WorkerId:        namespace.WorkerID,
		ClassName:       namespace.ClassName,
		MigrationStatus: durableObjectMigrationStatus(namespace),
	}
	if namespace.OwnerExecutionID != nil {
		owner := *namespace.OwnerExecutionID
		response.OwnerExecutionId = &owner
	}
	if namespace.OwnerDeploymentID != nil {
		deployment := *namespace.OwnerDeploymentID
		response.OwnerDeploymentId = &deployment
	}
	if namespace.OwnerGeneration != nil {
		generation := int64(*namespace.OwnerGeneration)
		response.OwnerGeneration = &generation
	}
	return response
}

// durableObjectMigrationStatus derives the observable handoff state from the
// persisted storage owner. A candidate that already claimed the storage but
// has not become the active version is migrating; an owner whose execution or
// deployment no longer serves is stale.
func durableObjectMigrationStatus(namespace database.WorkerDurableNamespaceStatus) apigen.WorkerDurableObjectNamespaceMigrationStatus {
	if namespace.OwnerExecutionID == nil {
		return apigen.WorkerDurableObjectNamespaceMigrationStatus(durableObjectMigrationUnowned)
	}
	if namespace.OwnerExecutionState == nil || namespace.OwnerDeploymentState == nil {
		return apigen.WorkerDurableObjectNamespaceMigrationStatus(durableObjectMigrationStale)
	}
	if *namespace.OwnerExecutionState == "stopped" {
		return apigen.WorkerDurableObjectNamespaceMigrationStatus(durableObjectMigrationStale)
	}
	switch *namespace.OwnerDeploymentState {
	case "active":
		if namespace.ActiveDeploymentID != nil && namespace.OwnerDeploymentID != nil && *namespace.ActiveDeploymentID == *namespace.OwnerDeploymentID {
			return apigen.WorkerDurableObjectNamespaceMigrationStatus(durableObjectMigrationActive)
		}
		return apigen.WorkerDurableObjectNamespaceMigrationStatus(durableObjectMigrationStale)
	case "pending", "ready":
		return apigen.WorkerDurableObjectNamespaceMigrationStatus(durableObjectMigrationMigrating)
	default:
		return apigen.WorkerDurableObjectNamespaceMigrationStatus(durableObjectMigrationStale)
	}
}
