package workerpublish

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/capacity"
	"github.com/wendaining/cloudlet/internal/containers"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/executions"
	"github.com/wendaining/cloudlet/internal/operations"
	"github.com/wendaining/cloudlet/internal/workers"
	"gorm.io/gorm"
)

var (
	ErrWorkerDeploymentNotRetired      = errors.New("Worker deployment is not retired")
	ErrWorkerDeploymentBindingsInvalid = errors.New("Worker deployment artifacts or bindings are invalid")
	ErrWorkerDeploymentNotStateless    = errors.New("Worker deployment declares Durable Object bindings")
)

func validateRestoreRequest(projectID, deploymentID uuid.UUID, key string) error {
	if projectID == uuid.Nil || deploymentID == uuid.Nil {
		return fmt.Errorf("restore Worker deployment requires project and deployment identifiers: %w", fs.ErrInvalid)
	}
	if len(key) > 256 || strings.TrimSpace(key) == "" || strings.ContainsRune(key, 0) || !utf8.ValidString(key) {
		return fmt.Errorf("restore Worker deployment requires a valid Idempotency-Key: %w", fs.ErrInvalid)
	}
	return nil
}

// Restore recreates a retired stateless deployment from its immutable
// artifacts and bindings, then activates the new deployment and drains the
// previously active execution.
func (s *Service) Restore(ctx context.Context, projectID, sourceDeploymentID uuid.UUID, key string) (result Result, created bool, err error) {
	if err := validateRestoreRequest(projectID, sourceDeploymentID, key); err != nil {
		return result, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	stopCancellation := context.AfterFunc(s.controlContext, cancel)
	defer stopCancellation()
	if err := s.Ready(ctx); err != nil {
		return result, false, fmt.Errorf("verify Worker controller ownership: %w", err)
	}
	source, _, err := s.store.WorkerDeployment(ctx, projectID, sourceDeploymentID)
	if err != nil {
		return result, false, err
	}
	worker, err := s.store.WorkerByID(ctx, projectID, source.WorkerID)
	if err != nil {
		return result, false, err
	}
	registration := operations.Registration{
		ProjectID: projectID, Action: "worker.restore:" + worker.Name,
		IdempotencyKey: key, RequestFingerprint: sourceDeploymentID.String(),
	}
	existing, found, err := s.operations.Find(ctx, registration)
	if err != nil {
		return result, false, err
	}
	if found {
		result.Operation = existing
		return s.replayRestore(ctx, result)
	}

	if source.State != "retired" {
		err = fmt.Errorf("%w: deployment %s is %s", ErrWorkerDeploymentNotRetired, source.ID, source.State)
		return result, false, err
	}
	if worker.ActiveDeploymentID == nil || *worker.ActiveDeploymentID == source.ID {
		err = fmt.Errorf("%w: Worker %s has no different active deployment", ErrWorkerDeploymentNotRetired, worker.Name)
		return result, false, err
	}
	if s.publisher.ReservedHost(source.Hostname) {
		err = fmt.Errorf("Worker hostname %q is reserved: %w", source.Hostname, fs.ErrInvalid)
		return result, false, err
	}
	if err = s.store.CheckWorkerPublication(ctx, projectID, worker.Name, source.Hostname, true); err != nil {
		return result, false, err
	}
	hasDurableStorage, err := s.store.WorkerHasDurableStorage(ctx, projectID, worker.ID)
	if err != nil {
		return result, false, err
	}
	if hasDurableStorage {
		err = fmt.Errorf("%w: Worker %s has Durable Object storage", ErrWorkerDeploymentNotStateless, worker.ID)
		return result, false, err
	}
	prepared, secretRefs, manifestDigest, err := s.prepareRestoredDeployment(ctx, projectID, source)
	if err != nil {
		return result, false, err
	}
	op, fresh, err := s.operations.Register(ctx, registration)
	if err != nil {
		return result, false, err
	}
	result.Operation = op
	if !fresh {
		return s.replayRestore(ctx, result)
	}

	reserved, retained, recorded := false, false, false
	defer func() {
		if err != nil && context.Cause(s.controlContext) != nil {
			err = errors.Join(err, context.Cause(s.controlContext))
		}
		if err == nil || retained {
			return
		}
		cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cleanupCancel()
		cleaned := !reserved
		if reserved {
			cleanupErr := s.executions.Stop(cleanupCtx, executions.StopRequest{
				ExecutionID: result.Execution.ID, ProjectID: projectID,
				Ownership: s.ownership(result), ContainerID: result.Execution.ContainerID,
			})
			cleaned = cleanupErr == nil
			err = errors.Join(err, cleanupErr)
		}
		if recorded {
			err = errors.Join(err, s.store.FailWorkerRestore(cleanupCtx, projectID, result.Deployment.ID, result.Execution.ID, err, cleaned))
			result.Deployment.State, result.Deployment.Failure = "failed", err.Error()
			if cleaned {
				result.Execution.State = "stopped"
			}
		}
		if cleaned && result.Operation.Outcome == operations.InProgress {
			err = errors.Join(err, s.advance(cleanupCtx, &result, operations.Progress{Phase: result.Operation.Phase, Outcome: operations.Failed}))
		}
	}()

	deployment, workerExecution, err := s.store.CreateWorkerDeployment(ctx, worker.Name, database.WorkerDeployment{
		ID: uuid.New(), ProjectID: projectID, OperationID: op.ID,
		ArtifactDigest: source.ArtifactDigest, ConfigDigest: source.ConfigDigest, ManifestDigest: manifestDigest,
		Entry: prepared.Entry, CompatibilityDate: prepared.CompatibilityDate, RuntimeVersion: workers.RuntimeVersion, RuntimeImage: s.image,
		Hostname: source.Hostname, CompatibilityFlags: prepared.CompatibilityFlags, Secrets: secretRefs,
		CPUMillis: source.CPUMillis, MemoryBytes: source.MemoryBytes, State: "pending",
	}, true)
	if err != nil {
		return result, true, err
	}
	result.Deployment, result.Execution = deployment, workerExecution
	recorded = true
	if source.CPUMillis <= 0 || source.MemoryBytes <= 0 {
		err = fmt.Errorf("Worker deployment %s has invalid resource requirements: %w", source.ID, fs.ErrInvalid)
		return result, true, err
	}
	quota := s.configuration.ProjectQuota
	if err = s.store.DB.WithContext(ctx).Exec("INSERT INTO capacity_project_quotas (project_id, cpu_millis, memory_bytes, instances) VALUES (?, ?, ?, ?) ON CONFLICT (project_id) DO NOTHING", projectID, quota.CPUMillis, quota.MemoryBytes, quota.Instances).Error; err != nil {
		return result, true, err
	}
	ownership := s.ownership(result)
	if _, _, err = s.reservations.Reserve(ctx, capacity.Request{
		ExecutionID: result.Execution.ID, HostID: s.configuration.HostID, ProjectID: projectID,
		Resources: capacity.Resources{CPUMillis: source.CPUMillis, MemoryBytes: source.MemoryBytes, Instances: 1},
		Binding: capacity.Binding{
			Environment: ownership.Environment, Project: ownership.Project, Resource: ownership.Resource,
			Generation: ownership.Generation, Image: s.image,
		},
	}); err != nil {
		return result, true, err
	}
	reserved = true
	if result.Operation.Phase == operations.Received {
		if err = s.advance(ctx, &result, operations.Progress{Phase: operations.Preflight, Outcome: operations.InProgress}); err != nil {
			return result, true, err
		}
	}
	if _, err = workers.Preflight(ctx, s.docker, prepared); err != nil {
		return result, true, err
	}
	if err = s.advance(ctx, &result, operations.Progress{Phase: operations.Preparing, Outcome: operations.InProgress}); err != nil {
		return result, true, err
	}
	files := []containers.File{
		{Path: "worker/config.capnp", Data: prepared.Config},
		{Path: "worker/worker.mjs", Data: prepared.Module},
	}
	for _, binding := range prepared.Environment {
		files = append(files, containers.File{Path: "worker/" + binding.FilePath(), Data: []byte(binding.Value)})
	}
	started, err := s.executions.Start(ctx, executions.StartRequest{
		ExecutionID: result.Execution.ID, ProjectID: projectID,
		Spec: containers.Spec{
			Ownership: ownership, Image: s.image, User: "1000:1000", Port: workers.HTTPPort, Access: containers.AccessProjectPublished,
			Command: workers.ServeArgs(),
			Limits:  containers.Limits{CPUMillis: source.CPUMillis, MemoryBytes: source.MemoryBytes, PIDs: 128, OpenFiles: 1024},
			Files:   files,
		},
	})
	result.Execution.ContainerID = started.Container.ID
	if result.Execution.ContainerID != "" {
		err = errors.Join(err, s.store.SetWorkerExecutionContainer(ctx, projectID, result.Execution.ID, result.Execution.ContainerID))
	}
	if err != nil {
		return result, true, err
	}
	target, err := s.waitReady(ctx, ownership, started.Container.ID)
	if err != nil {
		return result, true, err
	}
	if err = s.store.ReadyWorkerDeployment(ctx, result.Deployment, result.Execution); err != nil {
		checkCtx, checkCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer checkCancel()
		actual, _, checkErr := s.store.WorkerDeployment(checkCtx, projectID, result.Deployment.ID)
		retained = checkErr != nil || actual.State == "ready"
		return result, true, errors.Join(err, checkErr)
	}
	result.Deployment.State, result.Execution.State = "ready", "running"
	if err = s.activateRestoredDeployment(ctx, &result, target, &retained); err != nil {
		return result, true, err
	}
	return result, true, nil
}

func (s *Service) replayRestore(ctx context.Context, result Result) (Result, bool, error) {
	var err error
	result.Deployment, result.Execution, err = s.store.WorkerDeploymentByOperation(ctx, result.Operation.ProjectID, result.Operation.ID)
	if err != nil {
		return result, false, errors.Join(ErrPublicationIncomplete, err)
	}
	if result.Operation.Outcome != operations.InProgress {
		return result, false, nil
	}
	return s.resumeRestore(ctx, result)
}

func (s *Service) resumeRestore(ctx context.Context, result Result) (Result, bool, error) {
	switch result.Deployment.State {
	case "active":
		activation, err := s.store.WorkerActivationByDeployment(ctx, result.Operation.ProjectID, result.Deployment.ID)
		if err != nil {
			return result, false, errors.Join(ErrPublicationIncomplete, err)
		}
		if activation.OperationID != result.Operation.ID {
			return result, false, fmt.Errorf("%w: activation %s does not match restore operation %s", ErrPublicationIncomplete, activation.OperationID, result.Operation.ID)
		}
		finished, err := s.finishActivation(ctx, result.Deployment.Hostname, activation, result.Operation)
		result.Operation = finished
		return result, false, err
	case "ready":
		target, err := s.waitReady(ctx, s.ownership(result), result.Execution.ContainerID)
		if err != nil {
			return result, false, err
		}
		protected := false
		if err := s.activateRestoredDeployment(ctx, &result, target, &protected); err != nil {
			return result, false, err
		}
		return result, false, nil
	default:
		if result.Deployment.Failure != "" {
			return result, false, fmt.Errorf("%w: %s", ErrPublicationIncomplete, result.Deployment.Failure)
		}
		return result, false, fmt.Errorf("%w: deployment %s is %s", ErrPublicationIncomplete, result.Deployment.ID, result.Deployment.State)
	}
}

func (s *Service) activateRestoredDeployment(ctx context.Context, result *Result, target string, protected *bool) error {
	if result.Operation.Phase != operations.Activating {
		if err := s.advance(ctx, result, operations.Progress{Phase: operations.Activating, Outcome: operations.InProgress}); err != nil {
			return err
		}
	}
	activation, err := s.store.SwitchWorkerDeployment(ctx, result.Deployment, result.Operation.ID, target)
	if err != nil {
		checkCtx, checkCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer checkCancel()
		actual, _, checkErr := s.store.WorkerDeployment(checkCtx, result.Deployment.ProjectID, result.Deployment.ID)
		if checkErr != nil || actual.State == "active" {
			*protected = true
			result.Deployment.State = "active"
			return errors.Join(err, checkErr)
		}
		return err
	}
	*protected = true
	result.Deployment.State, result.Execution.State = "active", "running"
	op, err := s.finishActivation(ctx, result.Deployment.Hostname, activation, result.Operation)
	result.Operation = op
	return err
}

func (s *Service) prepareRestoredDeployment(ctx context.Context, projectID uuid.UUID, source database.WorkerDeployment) (workers.RuntimeConfig, []database.WorkerDeploymentSecret, string, error) {
	if source.RuntimeVersion != workers.RuntimeVersion || source.RuntimeImage != s.image {
		return workers.RuntimeConfig{}, nil, "", fmt.Errorf("%w: stored runtime %s (%s) does not match %s (%s)",
			ErrWorkerDeploymentBindingsInvalid, source.RuntimeVersion, source.RuntimeImage, workers.RuntimeVersion, s.image)
	}
	module, err := s.readVerifiedArtifact("module", source.ArtifactDigest, MaxModuleBytes)
	if err != nil {
		return workers.RuntimeConfig{}, nil, "", fmt.Errorf("%w: %v", ErrWorkerDeploymentBindingsInvalid, err)
	}
	config, err := s.readVerifiedArtifact("config", source.ConfigDigest, MaxModuleBytes)
	if err != nil {
		return workers.RuntimeConfig{}, nil, "", fmt.Errorf("%w: %v", ErrWorkerDeploymentBindingsInvalid, err)
	}
	if source.ManifestDigest == "" {
		return s.prepareLegacyRestoredDeployment(ctx, projectID, source, module, config)
	}
	manifestBytes, err := s.readVerifiedArtifact("manifest", source.ManifestDigest, maxDeploymentManifestBytes)
	if err != nil {
		return workers.RuntimeConfig{}, nil, "", fmt.Errorf("%w: %v", ErrWorkerDeploymentBindingsInvalid, err)
	}
	manifest, err := decodeDeploymentManifest(manifestBytes)
	if err != nil {
		return workers.RuntimeConfig{}, nil, "", fmt.Errorf("%w: %v", ErrWorkerDeploymentBindingsInvalid, err)
	}
	if err := validateManifestForDeployment(manifest, source); err != nil {
		return workers.RuntimeConfig{}, nil, "", fmt.Errorf("%w: %v", ErrWorkerDeploymentBindingsInvalid, err)
	}
	if len(manifest.DurableObjects) != 0 {
		return workers.RuntimeConfig{}, nil, "", fmt.Errorf("%w: deployment %s has Durable Object bindings", ErrWorkerDeploymentNotStateless, source.ID)
	}
	environment, err := s.restoreManifestEnvironment(ctx, projectID, source, manifest)
	if err != nil {
		return workers.RuntimeConfig{}, nil, "", err
	}
	prepared, err := workers.PrepareModuleWithFlagsAndEnvironment(module, source.CompatibilityDate, source.CompatibilityFlags, environment)
	if err != nil {
		return workers.RuntimeConfig{}, nil, "", fmt.Errorf("%w: prepare historical Worker module: %v", ErrWorkerDeploymentBindingsInvalid, err)
	}
	if err := verifyPreparedDeployment(prepared, source, config); err != nil {
		return workers.RuntimeConfig{}, nil, "", fmt.Errorf("%w: %v", ErrWorkerDeploymentBindingsInvalid, err)
	}
	return prepared, append([]database.WorkerDeploymentSecret(nil), source.Secrets...), source.ManifestDigest, nil
}

func (s *Service) prepareLegacyRestoredDeployment(ctx context.Context, projectID uuid.UUID, source database.WorkerDeployment, module, config []byte) (workers.RuntimeConfig, []database.WorkerDeploymentSecret, string, error) {
	environment := make(map[string]string, len(source.Secrets))
	for _, binding := range source.Secrets {
		secret, err := s.store.ProjectSecretValue(ctx, projectID.String(), binding.SecretVersionID.String(), s.secretKey)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return workers.RuntimeConfig{}, nil, "", fmt.Errorf("%w: secret binding %q version %s is missing", ErrWorkerDeploymentBindingsInvalid, binding.Name, binding.SecretVersionID)
		}
		if errors.Is(err, database.ErrSecretKeyMismatch) {
			return workers.RuntimeConfig{}, nil, "", fmt.Errorf("%w: secret binding %q version %s: %w", ErrSecretKeyUnavailable, binding.Name, binding.SecretVersionID, err)
		}
		if err != nil {
			return workers.RuntimeConfig{}, nil, "", fmt.Errorf("%w: read secret binding %q version %s: %w", ErrWorkerDeploymentBindingsInvalid, binding.Name, binding.SecretVersionID, err)
		}
		digest := digestBytes([]byte(secret.Value))
		stored, err := s.readVerifiedArtifact("secret binding", digest, workers.MaxEnvironmentBytes)
		if err != nil || !bytes.Equal(stored, []byte(secret.Value)) {
			return workers.RuntimeConfig{}, nil, "", fmt.Errorf("%w: secret binding %q version %s artifact is unavailable", ErrWorkerDeploymentBindingsInvalid, binding.Name, binding.SecretVersionID)
		}
		environment[binding.Name] = secret.Value
	}
	prepared, err := workers.PrepareModuleWithFlagsAndEnvironment(module, source.CompatibilityDate, source.CompatibilityFlags, environment)
	if err != nil {
		return workers.RuntimeConfig{}, nil, "", fmt.Errorf("%w: prepare historical Worker module: %v", ErrWorkerDeploymentBindingsInvalid, err)
	}
	if err := verifyPreparedDeployment(prepared, source, config); err != nil {
		return workers.RuntimeConfig{}, nil, "", fmt.Errorf("%w: historical deployment has no binding manifest and cannot be verified: %v", ErrWorkerDeploymentBindingsInvalid, err)
	}
	_, manifestBytes, err := buildDeploymentManifest(prepared, source.ArtifactDigest, source.ConfigDigest, source.Secrets, nil)
	if err != nil {
		return workers.RuntimeConfig{}, nil, "", fmt.Errorf("%w: build historical deployment manifest: %v", ErrWorkerDeploymentBindingsInvalid, err)
	}
	manifestDigest, err := s.artifacts.Put(bytes.NewReader(manifestBytes))
	if err != nil {
		return workers.RuntimeConfig{}, nil, "", fmt.Errorf("store restored Worker deployment manifest: %w", err)
	}
	return prepared, append([]database.WorkerDeploymentSecret(nil), source.Secrets...), manifestDigest, nil
}

func (s *Service) restoreManifestEnvironment(ctx context.Context, projectID uuid.UUID, source database.WorkerDeployment, manifest deploymentManifest) (map[string]string, error) {
	secrets := make(map[string]database.WorkerDeploymentSecret, len(source.Secrets))
	for _, binding := range source.Secrets {
		secrets[binding.Name] = binding
	}
	seenSecrets := make(map[string]struct{}, len(source.Secrets))
	environment := make(map[string]string, len(manifest.Environment))
	for _, binding := range manifest.Environment {
		var value string
		if binding.SecretVersionID != "" {
			versionID, err := uuid.Parse(binding.SecretVersionID)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid secret version for binding %q", ErrWorkerDeploymentBindingsInvalid, binding.Name)
			}
			recorded, ok := secrets[binding.Name]
			if !ok || recorded.SecretVersionID != versionID {
				return nil, fmt.Errorf("%w: secret binding %q version %s is missing", ErrWorkerDeploymentBindingsInvalid, binding.Name, versionID)
			}
			secret, err := s.store.ProjectSecretValue(ctx, projectID.String(), versionID.String(), s.secretKey)
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, fmt.Errorf("%w: secret binding %q version %s is missing", ErrWorkerDeploymentBindingsInvalid, binding.Name, versionID)
			}
			if errors.Is(err, database.ErrSecretKeyMismatch) {
				return nil, fmt.Errorf("%w: secret binding %q version %s: %w", ErrSecretKeyUnavailable, binding.Name, versionID, err)
			}
			if err != nil {
				return nil, fmt.Errorf("%w: read secret binding %q version %s: %w", ErrWorkerDeploymentBindingsInvalid, binding.Name, versionID, err)
			}
			value = secret.Value
			actual := digestBytes([]byte(value))
			if actual != binding.ValueDigest {
				return nil, fmt.Errorf("%w: secret binding %q version %s differs from its deployment manifest", ErrWorkerDeploymentBindingsInvalid, binding.Name, versionID)
			}
			stored, err := s.readVerifiedArtifact("secret binding", binding.ValueDigest, workers.MaxEnvironmentBytes)
			if err != nil || !bytes.Equal(stored, []byte(value)) {
				return nil, fmt.Errorf("%w: secret binding %q version %s artifact is unavailable", ErrWorkerDeploymentBindingsInvalid, binding.Name, versionID)
			}
			seenSecrets[binding.Name] = struct{}{}
		} else {
			stored, err := s.readVerifiedArtifact("environment binding "+binding.Name, binding.ValueDigest, workers.MaxEnvironmentBytes)
			if err != nil {
				return nil, fmt.Errorf("%w: %v", ErrWorkerDeploymentBindingsInvalid, err)
			}
			value = string(stored)
		}
		environment[binding.Name] = value
	}
	for name := range secrets {
		if _, ok := seenSecrets[name]; !ok {
			return nil, fmt.Errorf("%w: secret binding %q is missing from the deployment manifest", ErrWorkerDeploymentBindingsInvalid, name)
		}
	}
	return environment, nil
}

func verifyPreparedDeployment(prepared workers.RuntimeConfig, source database.WorkerDeployment, storedConfig []byte) error {
	if prepared.Entry != source.Entry {
		return fmt.Errorf("prepared entry %q differs from recorded entry %q", prepared.Entry, source.Entry)
	}
	if prepared.CompatibilityDate != source.CompatibilityDate {
		return fmt.Errorf("prepared compatibility date %q differs from recorded date %q", prepared.CompatibilityDate, source.CompatibilityDate)
	}
	if !slices.Equal(normalizeFlags(prepared.CompatibilityFlags), normalizeFlags(source.CompatibilityFlags)) {
		return fmt.Errorf("prepared compatibility flags differ from recorded flags")
	}
	configDigest := digestBytes(prepared.Config)
	if configDigest != source.ConfigDigest || !bytes.Equal(prepared.Config, storedConfig) {
		return fmt.Errorf("prepared configuration does not match recorded config digest %s", source.ConfigDigest)
	}
	return nil
}
