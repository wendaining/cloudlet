package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/operations"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrContainerAlreadyActive      = errors.New("容器已有活动执行")
	ErrContainerPublicationPending = errors.New("容器已有未完成创建")
	ErrContainerVolumeConflict     = errors.New("容器数据卷声明与已有配置不一致")
)

// Container execution observation states mirror the Docker Engine container
// status. An empty value means the execution has not been observed yet.
const (
	ContainerObservedCreated    = "created"
	ContainerObservedRunning    = "running"
	ContainerObservedPaused     = "paused"
	ContainerObservedRestarting = "restarting"
	ContainerObservedRemoving   = "removing"
	ContainerObservedExited     = "exited"
	ContainerObservedDead       = "dead"
	ContainerObservedAbsent     = "absent"
)

func validContainerObservedState(state string) bool {
	switch state {
	case "", ContainerObservedCreated, ContainerObservedRunning, ContainerObservedPaused,
		ContainerObservedRestarting, ContainerObservedRemoving, ContainerObservedExited,
		ContainerObservedDead, ContainerObservedAbsent:
		return true
	default:
		return false
	}
}

// Container is the stable identity of one project container. Its active
// execution owns the current configuration, Docker container and public route.
type Container struct {
	ID                uuid.UUID  `gorm:"column:id"`
	ProjectID         uuid.UUID  `gorm:"column:project_id"`
	Name              string     `gorm:"column:name"`
	ActiveExecutionID *uuid.UUID `gorm:"column:active_execution_id"`
	State             string     `gorm:"column:state"`
	Failure           string     `gorm:"column:failure"`
	CreatedAt         time.Time  `gorm:"column:created_at"`
}

func (Container) TableName() string { return "containers" }

// ContainerExecution is one immutable container configuration and its actual
// Docker execution. Command and Env are stored as JSON text. ObservedState,
// ObservedAt and ObservationVersion record the last Docker state seen by the
// event listener or a reconciliation; they do not replace the lifecycle state.
type ContainerExecution struct {
	ID                    uuid.UUID  `gorm:"column:id"`
	ProjectID             uuid.UUID  `gorm:"column:project_id"`
	ContainerID           uuid.UUID  `gorm:"column:container_id"`
	OperationID           uuid.UUID  `gorm:"column:operation_id"`
	Generation            uint64     `gorm:"column:generation"`
	Image                 string     `gorm:"column:image"`
	ImageDigest           string     `gorm:"column:image_digest"`
	Port                  uint16     `gorm:"column:port"`
	Hostname              string     `gorm:"column:hostname"`
	PathPrefix            string     `gorm:"column:path_prefix"`
	CPUMillis             int64      `gorm:"column:cpu_millis"`
	MemoryBytes           int64      `gorm:"column:memory_bytes"`
	PIDs                  int64      `gorm:"column:pids"`
	OpenFiles             int64      `gorm:"column:open_files"`
	UserName              string     `gorm:"column:user_name"`
	Command               []string   `gorm:"column:command;type:text;serializer:json"`
	Env                   []string   `gorm:"column:env;type:text;serializer:json"`
	HealthPath            string     `gorm:"column:health_path"`
	HealthTimeoutMS       int64      `gorm:"column:health_timeout_ms"`
	VolumeName            string     `gorm:"column:volume_name"`
	VolumeMountPath       string     `gorm:"column:volume_mount_path"`
	VolumeDirectory       string     `gorm:"column:volume_directory"`
	VolumeReadOnly        bool       `gorm:"column:volume_read_only"`
	VolumeSourceContainer string     `gorm:"column:volume_source_container"`
	DockerContainerID     string     `gorm:"column:docker_container_id"`
	Target                string     `gorm:"column:target"`
	State                 string     `gorm:"column:state"`
	Failure               string     `gorm:"column:failure"`
	ObservedState         string     `gorm:"column:observed_state"`
	ObservedAt            *time.Time `gorm:"column:observed_at"`
	ObservationVersion    int64      `gorm:"column:observation_version"`
	CreatedAt             time.Time  `gorm:"column:created_at"`

	PostgresBindingName     *string    `gorm:"column:postgres_binding_name"`
	PostgresSecretVersionID *uuid.UUID `gorm:"column:postgres_secret_version_id"`
	S3BindingName           *string    `gorm:"column:s3_binding_name"`
	S3SecretVersionID       *uuid.UUID `gorm:"column:s3_secret_version_id"`
}

func (ContainerExecution) TableName() string { return "container_executions" }

// CheckContainerPublication validates existing state before pulling an image.
// CreateContainerExecution repeats the checks while holding the container row
// lock. A failed execution does not block a new attempt with the same name.
func (s *Store) CheckContainerPublication(ctx context.Context, projectID uuid.UUID, name string) error {
	var container Container
	err := s.DB.WithContext(ctx).Where("project_id = ? AND name = ?", projectID, name).Take(&container).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect container %s/%s: %w", projectID, name, err)
	}
	if container.ActiveExecutionID != nil || container.State == "active" {
		return ErrContainerAlreadyActive
	}
	var pending bool
	if err := s.DB.WithContext(ctx).Raw("SELECT EXISTS (SELECT 1 FROM container_executions WHERE container_id = ? AND state = 'pending')", container.ID).Row().Scan(&pending); err != nil {
		return fmt.Errorf("inspect pending container execution %s: %w", container.ID, err)
	}
	if pending {
		return ErrContainerPublicationPending
	}
	return nil
}

// CreateContainerExecution records the immutable configuration before any
// Docker operation. It returns the stable container identity and the new
// execution with the next generation.
func (s *Store) CreateContainerExecution(ctx context.Context, name string, execution ContainerExecution) (Container, ContainerExecution, error) {
	if execution.Command == nil {
		execution.Command = []string{}
	}
	if execution.Env == nil {
		execution.Env = []string{}
	}
	candidate := Container{ID: uuid.New(), ProjectID: execution.ProjectID, Name: name, State: "pending"}
	var container Container
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "project_id"}, {Name: "name"}},
			DoNothing: true,
		}).Create(&candidate).Error; err != nil {
			return fmt.Errorf("create container %s/%s: %w", execution.ProjectID, name, err)
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("project_id = ? AND name = ?", execution.ProjectID, name).Take(&container).Error; err != nil {
			return fmt.Errorf("lock container %s/%s: %w", execution.ProjectID, name, err)
		}
		if container.ActiveExecutionID != nil || container.State == "active" {
			return ErrContainerAlreadyActive
		}
		var pending bool
		if err := tx.Raw("SELECT EXISTS (SELECT 1 FROM container_executions WHERE container_id = ? AND state = 'pending')", container.ID).Row().Scan(&pending); err != nil {
			return fmt.Errorf("inspect pending container execution %s: %w", container.ID, err)
		}
		if pending {
			return ErrContainerPublicationPending
		}
		if err := tx.Raw("SELECT COALESCE(MAX(generation), 0) + 1 FROM container_executions WHERE container_id = ?", container.ID).Row().Scan(&execution.Generation); err != nil {
			return fmt.Errorf("allocate container execution generation: %w", err)
		}
		execution.ContainerID = container.ID
		execution.State = "pending"
		execution.Failure = ""
		if err := tx.Create(&execution).Error; err != nil {
			return fmt.Errorf("record container execution %s: %w", execution.ID, err)
		}
		if err := tx.Model(&Container{}).Where("id = ?", container.ID).
			Updates(map[string]any{"state": "pending", "failure": ""}).Error; err != nil {
			return fmt.Errorf("mark container %s pending: %w", container.ID, err)
		}
		container.State = "pending"
		container.Failure = ""
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	return container, execution, err
}

func (s *Store) ContainerByOperation(ctx context.Context, projectID, operationID uuid.UUID) (Container, ContainerExecution, error) {
	var execution ContainerExecution
	if err := s.DB.WithContext(ctx).Where("project_id = ? AND operation_id = ?", projectID, operationID).Take(&execution).Error; err != nil {
		return Container{}, ContainerExecution{}, err
	}
	var container Container
	if err := s.DB.WithContext(ctx).Where("project_id = ? AND id = ?", projectID, execution.ContainerID).Take(&container).Error; err != nil {
		return Container{}, ContainerExecution{}, err
	}
	return container, execution, nil
}

// RuntimeResourceExists covers every resource owner using the shared Docker
// adapter. Only a missing resource permits removal of its Gateway routes.
func (s *Store) RuntimeResourceExists(ctx context.Context, projectID, resourceID uuid.UUID) (bool, error) {
	if projectID == uuid.Nil || resourceID == uuid.Nil {
		return false, fmt.Errorf("check runtime: project and resource IDs are required: %w", fs.ErrInvalid)
	}
	var exists bool
	if err := s.DB.WithContext(ctx).
		Raw(`SELECT EXISTS(
			SELECT 1 FROM containers WHERE project_id=? AND id=?
			UNION ALL SELECT 1 FROM workers WHERE project_id=? AND id=?
			UNION ALL SELECT 1 FROM browser_sessions WHERE project_id=? AND id=?
		)`, projectID, resourceID, projectID, resourceID, projectID, resourceID).
		Row().Scan(&exists); err != nil {
		return false, fmt.Errorf("check runtime resource %s in project %s: %w", resourceID, projectID, err)
	}
	return exists, nil
}

// ContainerResult reads one container with its active execution, or the latest
// execution when no execution is active after a failure.
// ContainerResourceRecord pairs a project container with its active or latest
// execution and most recent operation.
type ContainerResourceRecord struct {
	Container Container
	Execution ContainerExecution
	Operation operations.Operation
}

// ProjectContainerResources returns every container in one project ordered by
// creation time along with its active or latest execution and most recent
// operation.
func (s *Store) ProjectContainerResources(ctx context.Context, projectID uuid.UUID) ([]ContainerResourceRecord, error) {
	if projectID == uuid.Nil {
		return nil, fmt.Errorf("查询项目容器列表需要项目标识: %w", fs.ErrInvalid)
	}
	var list []Container
	if err := s.DB.WithContext(ctx).Where("project_id = ?", projectID).Order("created_at, id").Find(&list).Error; err != nil {
		return nil, fmt.Errorf("查询项目 %s 的容器列表: %w", projectID, err)
	}
	records := make([]ContainerResourceRecord, 0, len(list))
	for _, item := range list {
		container, execution, err := s.containerExecution(ctx, item)
		if err != nil {
			return nil, fmt.Errorf("读取容器 %s 执行记录: %w", item.ID, err)
		}
		op, err := s.LatestContainerOperation(ctx, container)
		if err != nil {
			return nil, err
		}
		records = append(records, ContainerResourceRecord{
			Container: container,
			Execution: execution,
			Operation: op,
		})
	}
	return records, nil
}

func (s *Store) ContainerResult(ctx context.Context, projectID, containerID uuid.UUID) (Container, ContainerExecution, error) {
	var container Container
	if err := s.DB.WithContext(ctx).Where("project_id = ? AND id = ?", projectID, containerID).Take(&container).Error; err != nil {
		return Container{}, ContainerExecution{}, err
	}
	return s.containerExecution(ctx, container)
}

// LatestContainerOperation reads the most recent operation of one container.
// Creation operations are keyed by the container name while stop, restart and
// delete operations are keyed by the container identifier, so both forms are
// matched. Operations of other containers and other projects are ignored.
func (s *Store) LatestContainerOperation(ctx context.Context, container Container) (operations.Operation, error) {
	if container.ProjectID == uuid.Nil || container.ID == uuid.Nil || container.Name == "" {
		return operations.Operation{}, fmt.Errorf("读取容器最近操作需要项目、容器标识和名称: %w", fs.ErrInvalid)
	}
	var op operations.Operation
	err := s.DB.WithContext(ctx).
		Where("project_id = ? AND (action = ? OR split_part(action, ':', 2) = ?)",
			container.ProjectID, "container.create:"+container.Name, container.ID.String()).
		Order("created_at DESC, id DESC").
		Take(&op).Error
	if err != nil {
		return operations.Operation{}, fmt.Errorf("读取容器 %s 的最近操作: %w", container.ID, err)
	}
	return op, nil
}

// ContainerByName reads one container and its active or latest execution by
// project and stable name. It is used to compare a repeated creation request
// with the existing volume declaration before writing a new execution.
func (s *Store) ContainerByName(ctx context.Context, projectID uuid.UUID, name string) (Container, ContainerExecution, error) {
	var container Container
	if err := s.DB.WithContext(ctx).Where("project_id = ? AND name = ?", projectID, name).Take(&container).Error; err != nil {
		return Container{}, ContainerExecution{}, err
	}
	return s.containerExecution(ctx, container)
}

func (s *Store) containerExecution(ctx context.Context, container Container) (Container, ContainerExecution, error) {
	var execution ContainerExecution
	query := s.DB.WithContext(ctx).Where("project_id = ? AND container_id = ?", container.ProjectID, container.ID)
	if container.ActiveExecutionID != nil {
		query = query.Where("id = ?", *container.ActiveExecutionID)
	} else {
		query = query.Order("generation DESC")
	}
	if err := query.Take(&execution).Error; err != nil {
		return Container{}, ContainerExecution{}, err
	}
	return container, execution, nil
}

// ContainerExecutionByDockerID finds the execution that owns one Docker
// container. Docker container identifiers are unique, so the lookup is not
// scoped to a project. A missing execution returns gorm.ErrRecordNotFound; the
// caller must still verify the Docker ownership labels before using it.
func (s *Store) ContainerExecutionByDockerID(ctx context.Context, dockerContainerID string) (Container, ContainerExecution, error) {
	if dockerContainerID == "" {
		return Container{}, ContainerExecution{}, fmt.Errorf("find container execution: Docker container ID is required: %w", fs.ErrInvalid)
	}
	var execution ContainerExecution
	if err := s.DB.WithContext(ctx).
		Where("docker_container_id = ?", dockerContainerID).
		Order("created_at DESC, id DESC").
		Take(&execution).Error; err != nil {
		return Container{}, ContainerExecution{}, err
	}
	var container Container
	if err := s.DB.WithContext(ctx).
		Where("project_id = ? AND id = ?", execution.ProjectID, execution.ContainerID).
		Take(&container).Error; err != nil {
		return Container{}, ContainerExecution{}, err
	}
	return container, execution, nil
}

// RecordContainerObservation stores the last Docker state observed for one
// execution. The compare-and-swap on the execution state and observation
// version prevents an event observation from overwriting a concurrent
// lifecycle transition. A stale observation is ignored and the current record
// is returned.
func (s *Store) RecordContainerObservation(ctx context.Context, current ContainerExecution, state string, observedAt time.Time) (ContainerExecution, error) {
	if current.ProjectID == uuid.Nil || current.ID == uuid.Nil {
		return ContainerExecution{}, fmt.Errorf("record container observation: project and execution IDs are required: %w", fs.ErrInvalid)
	}
	if !validContainerObservedState(state) {
		return ContainerExecution{}, fmt.Errorf("record container observation: invalid state %q: %w", state, fs.ErrInvalid)
	}
	if observedAt.IsZero() {
		return ContainerExecution{}, fmt.Errorf("record container observation: observation time is required: %w", fs.ErrInvalid)
	}
	observedAt = observedAt.UTC().Truncate(time.Microsecond)
	result := s.DB.WithContext(ctx).Model(&ContainerExecution{}).
		Where("project_id = ? AND id = ? AND state = ? AND observation_version = ?",
			current.ProjectID, current.ID, current.State, current.ObservationVersion).
		Updates(map[string]any{
			"observed_state":      state,
			"observed_at":         observedAt,
			"observation_version": gorm.Expr("observation_version + 1"),
		})
	if result.Error != nil {
		return ContainerExecution{}, fmt.Errorf("record container execution %s observation: %w", current.ID, result.Error)
	}
	if result.RowsAffected == 0 {
		if err := s.DB.WithContext(ctx).Where("project_id = ? AND id = ?", current.ProjectID, current.ID).Take(&current).Error; err != nil {
			return ContainerExecution{}, fmt.Errorf("reload container execution %s observation: %w", current.ID, err)
		}
		return current, nil
	}
	current.ObservedState = state
	current.ObservedAt = &observedAt
	current.ObservationVersion++
	return current, nil
}

func (s *Store) SetContainerExecutionDockerID(ctx context.Context, projectID, executionID uuid.UUID, dockerContainerID string) error {
	result := s.DB.WithContext(ctx).Model(&ContainerExecution{}).
		Where("project_id = ? AND id = ? AND state = 'pending'", projectID, executionID).
		Update("docker_container_id", dockerContainerID)
	if result.Error != nil {
		return fmt.Errorf("record container execution %s Docker container: %w", executionID, result.Error)
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("container execution %s is not pending", executionID)
	}
	return nil
}

// ActivateContainer atomically marks the execution running, makes it the active
// execution and registers its root route. Existing project routes remain intact.
// All route writers lock the snapshot first.
func (s *Store) ActivateContainer(ctx context.Context, container Container, execution ContainerExecution, target string) (int64, error) {
	var version int64
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Raw("SELECT version FROM route_snapshot WHERE id = 1 FOR UPDATE").Row().Scan(&version); err != nil {
			return fmt.Errorf("lock route snapshot version: %w", err)
		}
		var current Container
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("project_id = ? AND id = ?", container.ProjectID, container.ID).Take(&current).Error; err != nil {
			return fmt.Errorf("lock container %s: %w", container.ID, err)
		}
		if current.ActiveExecutionID != nil {
			if *current.ActiveExecutionID == execution.ID {
				return nil
			}
			return ErrContainerAlreadyActive
		}
		if err := checkContainerRoute(tx, execution.ProjectID, execution.Hostname, execution.PathPrefix); err != nil {
			return err
		}
		result := tx.Model(&ContainerExecution{}).
			Where("project_id = ? AND id = ? AND state = 'pending'", execution.ProjectID, execution.ID).
			Updates(map[string]any{
				"docker_container_id": execution.DockerContainerID,
				"target":              target,
				"state":               "running",
				"failure":             "",
				"observed_state":      ContainerObservedRunning,
				"observed_at":         gorm.Expr("CURRENT_TIMESTAMP"),
				"observation_version": gorm.Expr("observation_version + 1"),
			})
		if result.Error != nil {
			return fmt.Errorf("activate container execution %s: %w", execution.ID, result.Error)
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("container execution %s is not pending", execution.ID)
		}
		if err := tx.Model(&Container{}).Where("project_id = ? AND id = ?", container.ProjectID, container.ID).
			Updates(map[string]any{"active_execution_id": execution.ID, "state": "active", "failure": ""}).Error; err != nil {
			return fmt.Errorf("activate container %s: %w", container.ID, err)
		}
		route := ProjectRoute{
			ID:         uuid.NewString(),
			ProjectID:  execution.ProjectID.String(),
			Resource:   container.ID.String(),
			Host:       execution.Hostname,
			PathPrefix: execution.PathPrefix,
			Target:     target,
		}
		if err := tx.Create(&route).Error; err != nil {
			return routeWriteError("activate container route", err)
		}
		return tx.Raw("UPDATE route_snapshot SET version = version + 1 WHERE id = 1 RETURNING version").Row().Scan(&version)
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	return version, err
}

// FailContainerExecution records a definite failure after container cleanup.
func (s *Store) FailContainerExecution(ctx context.Context, projectID, containerID, executionID uuid.UUID, cause error) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&ContainerExecution{}).
			Where("project_id = ? AND id = ?", projectID, executionID).
			Updates(map[string]any{
				"state":               "failed",
				"failure":             cause.Error(),
				"target":              "",
				"observed_state":      ContainerObservedAbsent,
				"observed_at":         gorm.Expr("CURRENT_TIMESTAMP"),
				"observation_version": gorm.Expr("observation_version + 1"),
			}).Error; err != nil {
			return fmt.Errorf("fail container execution %s: %w", executionID, err)
		}
		if err := tx.Model(&Container{}).
			Where("project_id = ? AND id = ?", projectID, containerID).
			Updates(map[string]any{"state": "failed", "failure": cause.Error()}).Error; err != nil {
			return fmt.Errorf("fail container %s: %w", containerID, err)
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}

// RecordContainerOperationFailure preserves a failure that happened before any
// container execution row was written. The first recorded cause is kept so an
// idempotent retry returns the original result.
func (s *Store) RecordContainerOperationFailure(ctx context.Context, projectID, operationID uuid.UUID, cause error) error {
	if projectID == uuid.Nil || operationID == uuid.Nil {
		return fmt.Errorf("record container operation failure: project and operation IDs are required: %w", fs.ErrInvalid)
	}
	if cause == nil {
		return fmt.Errorf("record container operation failure: cause is required: %w", fs.ErrInvalid)
	}
	message := cause.Error()
	if message == "" {
		message = "container creation failed"
	}
	if err := s.DB.WithContext(ctx).Exec(
		"INSERT INTO container_operation_failures (operation_id, project_id, failure) VALUES (?, ?, ?) ON CONFLICT (operation_id) DO NOTHING",
		operationID, projectID, message,
	).Error; err != nil {
		return fmt.Errorf("record container operation %s failure: %w", operationID, err)
	}
	return nil
}

// ContainerOperationFailure returns a failure recorded before an execution row
// existed. found is false when the operation has no such record.
func (s *Store) ContainerOperationFailure(ctx context.Context, projectID, operationID uuid.UUID) (string, bool, error) {
	var failure string
	err := s.DB.WithContext(ctx).Raw(
		"SELECT failure FROM container_operation_failures WHERE project_id = ? AND operation_id = ?",
		projectID, operationID,
	).Row().Scan(&failure)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read container operation %s failure: %w", operationID, err)
	}
	return failure, true, nil
}

// MarkContainerStopped records a confirmed stop after the Docker container is
// removed and its capacity is released. The execution and container keep their
// terminal records for queries. A user stop resets the automatic recovery
// budget of the container; a later manual restart starts a fresh window.
func (s *Store) MarkContainerStopped(ctx context.Context, projectID, containerID, executionID uuid.UUID) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&ContainerExecution{}).
			Where("project_id = ? AND container_id = ? AND id = ?", projectID, containerID, executionID).
			Updates(map[string]any{
				"state":               "stopped",
				"failure":             "",
				"target":              "",
				"observed_state":      ContainerObservedAbsent,
				"observed_at":         gorm.Expr("CURRENT_TIMESTAMP"),
				"observation_version": gorm.Expr("observation_version + 1"),
			}).Error; err != nil {
			return fmt.Errorf("stop container execution %s: %w", executionID, err)
		}
		if err := tx.Model(&Container{}).
			Where("project_id = ? AND id = ?", projectID, containerID).
			Updates(map[string]any{"active_execution_id": nil, "state": "stopped", "failure": ""}).Error; err != nil {
			return fmt.Errorf("stop container %s: %w", containerID, err)
		}
		return resetContainerRecoveryBudget(tx, projectID, containerID, "用户停止容器，自动恢复预算已重置")
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}

// MarkContainerRestartFailed records a failed restart after cleanup. The
// container returns to stopped so a later restart can be attempted again.
func (s *Store) MarkContainerRestartFailed(ctx context.Context, projectID, containerID, executionID uuid.UUID, cause error) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&ContainerExecution{}).
			Where("project_id = ? AND container_id = ? AND id = ?", projectID, containerID, executionID).
			Updates(map[string]any{
				"state":               "failed",
				"failure":             cause.Error(),
				"target":              "",
				"observed_state":      ContainerObservedAbsent,
				"observed_at":         gorm.Expr("CURRENT_TIMESTAMP"),
				"observation_version": gorm.Expr("observation_version + 1"),
			}).Error; err != nil {
			return fmt.Errorf("fail container execution %s: %w", executionID, err)
		}
		if err := tx.Model(&Container{}).
			Where("project_id = ? AND id = ?", projectID, containerID).
			Updates(map[string]any{"active_execution_id": nil, "state": "stopped", "failure": cause.Error()}).Error; err != nil {
			return fmt.Errorf("fail container %s restart: %w", containerID, err)
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}

// ContainerTakeover pairs an active container with the execution that a
// controller must reconcile with Docker at startup.
type ContainerTakeover struct {
	Container   Container
	Execution   ContainerExecution
	RouteTarget string
}

// ActiveContainerExecutions lists the running container executions whose
// capacity this host reserved for the given environment. The reservation
// binding scopes takeover to one controller, so another instance's containers
// are never adopted or failed.
func (s *Store) ActiveContainerExecutions(ctx context.Context, hostID, environment string) ([]ContainerTakeover, error) {
	if hostID == "" || environment == "" {
		return nil, fmt.Errorf("list active container executions: host and environment are required: %w", fs.ErrInvalid)
	}
	type activeExecution struct {
		ProjectID   uuid.UUID `gorm:"column:project_id"`
		ContainerID uuid.UUID `gorm:"column:container_id"`
		RouteTarget string    `gorm:"column:route_target"`
	}
	var rows []activeExecution
	err := s.DB.WithContext(ctx).Raw(`
		SELECT e.project_id, e.container_id,
		       COALESCE((SELECT pr.target FROM project_routes pr
		                 WHERE pr.project_id = e.project_id AND pr.resource = c.id::text
		                 ORDER BY pr.path_prefix LIMIT 1), '') AS route_target
		FROM capacity_reservations r
		JOIN container_executions e ON e.id = r.execution_id AND e.project_id = r.project_id
		JOIN containers c ON c.id = e.container_id AND c.project_id = e.project_id
		WHERE r.state = 'active' AND r.host_id = ? AND r.container_environment = ?
		  AND c.state = 'active' AND c.active_execution_id = e.id AND e.state = 'running'
		ORDER BY e.created_at, e.id`, hostID, environment).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list active container executions: %w", err)
	}
	takeovers := make([]ContainerTakeover, 0, len(rows))
	for _, row := range rows {
		container, execution, err := s.ContainerResult(ctx, row.ProjectID, row.ContainerID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// The container changed state after the listing query. Another
			// writer is not expected while this controller holds the session
			// lock, so skip the stale row instead of adopting it.
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read container %s for takeover: %w", row.ContainerID, err)
		}
		takeovers = append(takeovers, ContainerTakeover{Container: container, Execution: execution, RouteTarget: row.RouteTarget})
	}
	return takeovers, nil
}

// UpdateContainerExecutionRuntime records the Docker container and actual
// endpoint observed for an active execution, updates the target of its project
// route, and increments the route snapshot version in one transaction. A
// missing route is recreated with the execution's host and path prefix after
// checking that no other project owns the host.
func (s *Store) UpdateContainerExecutionRuntime(ctx context.Context, container Container, execution ContainerExecution, dockerContainerID, target string) (int64, error) {
	if container.ProjectID == uuid.Nil || container.ID == uuid.Nil || execution.ID == uuid.Nil || dockerContainerID == "" || target == "" {
		return 0, fmt.Errorf("update container runtime: identifiers, Docker container and target are required: %w", fs.ErrInvalid)
	}
	var version int64
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Raw("SELECT version FROM route_snapshot WHERE id = 1 FOR UPDATE").Row().Scan(&version); err != nil {
			return fmt.Errorf("lock route snapshot version: %w", err)
		}
		result := tx.Model(&ContainerExecution{}).
			Where("project_id = ? AND container_id = ? AND id = ? AND state = 'running'", container.ProjectID, container.ID, execution.ID).
			Updates(map[string]any{
				"docker_container_id": dockerContainerID,
				"target":              target,
				"observed_state":      ContainerObservedRunning,
				"observed_at":         gorm.Expr("CURRENT_TIMESTAMP"),
				"observation_version": gorm.Expr("observation_version + 1"),
			})
		if result.Error != nil {
			return fmt.Errorf("record container execution %s runtime: %w", execution.ID, result.Error)
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("container execution %s is not running", execution.ID)
		}
		route := tx.Model(&ProjectRoute{}).
			Where("project_id = ? AND resource = ?", container.ProjectID.String(), container.ID.String()).
			Updates(map[string]any{"target": target, "updated_at": gorm.Expr("CURRENT_TIMESTAMP")})
		if route.Error != nil {
			return fmt.Errorf("update container route target: %w", route.Error)
		}
		if route.RowsAffected == 0 {
			if err := checkContainerRoute(tx, container.ProjectID, execution.Hostname, execution.PathPrefix); err != nil {
				return err
			}
			restored := ProjectRoute{
				ID:         uuid.NewString(),
				ProjectID:  container.ProjectID.String(),
				Resource:   container.ID.String(),
				Host:       execution.Hostname,
				PathPrefix: execution.PathPrefix,
				Target:     target,
			}
			if err := tx.Create(&restored).Error; err != nil {
				return routeWriteError("restore container route", err)
			}
		}
		return tx.Raw("UPDATE route_snapshot SET version = version + 1 WHERE id = 1 RETURNING version").Row().Scan(&version)
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	return version, err
}

// FailContainerTakeover records a container that could not be adopted after its
// route and capacity were cleaned up. The container returns to failed so a
// later restart can create a new execution from the saved configuration.
func (s *Store) FailContainerTakeover(ctx context.Context, projectID, containerID, executionID uuid.UUID, cause error) error {
	if projectID == uuid.Nil || containerID == uuid.Nil || executionID == uuid.Nil {
		return fmt.Errorf("fail container takeover: identifiers are required: %w", fs.ErrInvalid)
	}
	if cause == nil {
		return fmt.Errorf("fail container takeover: cause is required: %w", fs.ErrInvalid)
	}
	message := cause.Error()
	if message == "" {
		message = "container takeover failed"
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&ContainerExecution{}).
			Where("project_id = ? AND container_id = ? AND id = ?", projectID, containerID, executionID).
			Updates(map[string]any{
				"state":               "failed",
				"failure":             message,
				"target":              "",
				"observed_state":      "",
				"observed_at":         nil,
				"observation_version": gorm.Expr("observation_version + 1"),
			})
		if result.Error != nil {
			return fmt.Errorf("fail container execution %s: %w", executionID, result.Error)
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("container execution %s does not exist", executionID)
		}
		result = tx.Model(&Container{}).
			Where("project_id = ? AND id = ? AND active_execution_id = ?", projectID, containerID, executionID).
			Updates(map[string]any{"active_execution_id": nil, "state": "failed", "failure": message})
		if result.Error != nil {
			return fmt.Errorf("fail container %s: %w", containerID, result.Error)
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("container %s is no longer active", containerID)
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}

// DeleteContainer removes the logical container and all execution records after
// the route and Docker container are gone. Operations remain as audit records.
func (s *Store) DeleteContainer(ctx context.Context, projectID, containerID uuid.UUID) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&Container{}).
			Where("project_id = ? AND id = ?", projectID, containerID).
			Update("active_execution_id", nil).Error; err != nil {
			return fmt.Errorf("clear active execution for container %s: %w", containerID, err)
		}
		if err := tx.Where("project_id = ? AND container_id = ?", projectID, containerID).
			Delete(&ContainerExecution{}).Error; err != nil {
			return fmt.Errorf("delete container %s executions: %w", containerID, err)
		}
		if err := tx.Where("project_id = ? AND id = ?", projectID, containerID).
			Delete(&Container{}).Error; err != nil {
			return fmt.Errorf("delete container %s: %w", containerID, err)
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}

// CheckContainerRoute validates a prospective public route before starting Docker.
func (s *Store) CheckContainerRoute(ctx context.Context, projectID uuid.UUID, host, prefix string) error {
	return checkContainerRoute(s.DB.WithContext(ctx), projectID, host, prefix)
}

func checkContainerRoute(tx *gorm.DB, projectID uuid.UUID, host, prefix string) error {
	var conflict bool
	if err := tx.Raw(`
		SELECT EXISTS (SELECT 1 FROM project_routes WHERE host = ? AND (project_id <> ? OR path_prefix = ?))`,
		host, projectID, prefix).Row().Scan(&conflict); err != nil {
		return fmt.Errorf("check container route %s%s: %w", host, prefix, err)
	}
	if conflict {
		return ErrRouteConflict
	}
	return nil
}

// NotifyContainerExit deduplicates repeated Docker observations of one execution.
func (s *Store) NotifyContainerExit(ctx context.Context, projectID, containerID, executionID uuid.UUID, code int, oom bool) error {
	return s.DB.WithContext(ctx).Exec(`INSERT INTO webhook_events(subscription_id,execution_id,kind,resource,summary)
 SELECT id,?,'container.exited',?,? FROM webhook_subscriptions WHERE project_id=?
 ON CONFLICT(subscription_id,execution_id) DO NOTHING`, executionID, containerID.String(),
		fmt.Sprintf("容器异常退出，退出码 %d，OOM=%t", code, oom), projectID).Error
}
