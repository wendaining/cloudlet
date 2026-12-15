// Package workerpublish publishes stateless Worker deployments through
// durable artifacts, capacity admission, real workerd and atomic Gateway routes.
package workerpublish

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/moby/moby/client"
	"github.com/wendaining/cloudlet/internal/artifacts"
	"github.com/wendaining/cloudlet/internal/capacity"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/containers"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/durableobjects"
	"github.com/wendaining/cloudlet/internal/executions"
	"github.com/wendaining/cloudlet/internal/gateway"
	"github.com/wendaining/cloudlet/internal/operations"
	"github.com/wendaining/cloudlet/internal/routes"
	"github.com/wendaining/cloudlet/internal/workers"
	"gorm.io/gorm"
)

const MaxModuleBytes = 1 << 20

var (
	namePattern                 = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	ErrPublicationIncomplete    = errors.New("Worker publication is incomplete")
	ErrRuntimeNotReady          = errors.New("Worker execution is not ready")
	ErrObserveUnavailable       = errors.New("Worker 实际状态不可用")
	ErrSecretVersionNotFound    = errors.New("项目凭据版本不存在")
	ErrSecretKeyUnavailable     = errors.New("项目凭据解密密钥不可用")
	ErrServiceTargetNotFound    = errors.New("Worker 服务目标不存在")
	ErrServiceTargetUnavailable = errors.New("Worker 服务目标不可用")
)

type Request struct {
	Module             string                 `json:"module"`
	CompatibilityDate  string                 `json:"compatibility_date"`
	Hostname           string                 `json:"hostname"`
	CompatibilityFlags []string               `json:"compatibility_flags,omitempty"`
	Environment        map[string]string      `json:"environment,omitempty"`
	Secrets            []SecretBinding        `json:"secrets,omitempty"`
	ServiceBindings    []ServiceBinding       `json:"service_bindings,omitempty"`
	Stage              bool                   `json:"stage,omitempty"`
	DurableObjects     []DurableObjectBinding `json:"durable_objects,omitempty"`
}

// SecretBinding selects a project secret version to inject into the Worker.
// The deployment stores the version reference and never the plaintext.
type SecretBinding struct {
	Name            string `json:"name"`
	SecretVersionID string `json:"secret_version_id"`
}

// ServiceBinding references another Worker in the same project by its stable
// identifier. Runtime traffic follows that Worker's active route.
type ServiceBinding struct {
	Name           string `json:"name"`
	TargetWorkerID string `json:"target_worker_id"`
}

type DurableObjectBinding struct {
	ClassName string   `json:"class_name"`
	Bindings  []string `json:"bindings"`
}

// resolveSecrets decrypts each selected version inside the deploying project
// and returns the combined binding values plus the immutable version references.
func (s *Service) resolveSecrets(ctx context.Context, projectID uuid.UUID, environment map[string]string, bindings []SecretBinding) (map[string]string, []database.WorkerDeploymentSecret, error) {
	values := make(map[string]string, len(environment)+len(bindings))
	for name, value := range environment {
		values[name] = value
	}
	refs := make([]database.WorkerDeploymentSecret, 0, len(bindings))
	for _, binding := range bindings {
		versionID := uuid.MustParse(binding.SecretVersionID)
		secret, err := s.store.ProjectSecretValue(ctx, projectID.String(), versionID.String(), s.secretKey)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, fmt.Errorf("%w: %s", ErrSecretVersionNotFound, versionID)
		}
		if errors.Is(err, database.ErrSecretKeyMismatch) {
			return nil, nil, fmt.Errorf("%w: %s", ErrSecretKeyUnavailable, versionID)
		}
		if err != nil {
			return nil, nil, fmt.Errorf("read Worker secret binding %q version %s: %w", binding.Name, versionID, err)
		}
		values[binding.Name] = secret.Value
		refs = append(refs, database.WorkerDeploymentSecret{Name: binding.Name, SecretVersionID: versionID})
	}
	return values, refs, nil
}

func (s *Service) resolveServiceBindings(ctx context.Context, projectID uuid.UUID, bindings []ServiceBinding) ([]database.WorkerDeploymentServiceBinding, []workers.ServiceBinding, error) {
	records := make([]database.WorkerDeploymentServiceBinding, 0, len(bindings))
	runtimeBindings := make([]workers.ServiceBinding, 0, len(bindings))
	for _, binding := range bindings {
		targetID := uuid.MustParse(binding.TargetWorkerID)
		target, err := s.store.WorkerServiceTarget(ctx, projectID, targetID)
		switch {
		case errors.Is(err, database.ErrWorkerServiceTargetNotFound):
			return nil, nil, fmt.Errorf("%w: %s", ErrServiceTargetNotFound, targetID)
		case errors.Is(err, database.ErrWorkerServiceTargetUnavailable):
			return nil, nil, fmt.Errorf("%w: %s", ErrServiceTargetUnavailable, targetID)
		case err != nil:
			return nil, nil, fmt.Errorf("resolve Worker service binding %q target %s: %w", binding.Name, targetID, err)
		}
		records = append(records, database.WorkerDeploymentServiceBinding{
			Name:             binding.Name,
			TargetWorkerID:   target.Worker.ID,
			TargetWorkerName: target.Worker.Name,
			TargetHostname:   target.Deployment.Hostname,
		})
		runtimeBindings = append(runtimeBindings, workers.ServiceBinding{
			Name:           binding.Name,
			TargetHost:     target.Deployment.Hostname,
			GatewayAddress: s.configuration.ServiceGatewayAddress,
			GatewayToken:   s.serviceToken,
		})
	}
	return records, runtimeBindings, nil
}

func (r Request) namespaces(projectID uuid.UUID, worker string) ([]durableobjects.Namespace, error) {
	if len(r.DurableObjects) > 16 {
		return nil, fmt.Errorf("Worker supports up to 16 Durable Object classes: %w", fs.ErrInvalid)
	}
	var namespaces []durableobjects.Namespace
	for _, binding := range r.DurableObjects {
		if len(binding.ClassName) > 128 || len(binding.Bindings) > 16 {
			return nil, fmt.Errorf("Durable Object class or bindings exceed their limits: %w", fs.ErrInvalid)
		}
		for _, name := range binding.Bindings {
			if len(name) > 128 {
				return nil, fmt.Errorf("Durable Object binding exceeds 128 bytes: %w", fs.ErrInvalid)
			}
		}
		id := uuid.NewSHA1(projectID, []byte("cloudlet/durable-object/"+worker+"/"+binding.ClassName))
		namespaces = append(namespaces, durableobjects.Namespace{ID: id, ClassName: binding.ClassName, Bindings: binding.Bindings})
	}
	return namespaces, nil
}

func ValidateRequest(name, key string, request Request) (workers.RuntimeConfig, error) {
	if err := validateWorkerNameAndKey(name, key); err != nil {
		return workers.RuntimeConfig{}, err
	}
	if len(request.Module) > MaxModuleBytes || len(request.Hostname) > 253 {
		return workers.RuntimeConfig{}, fmt.Errorf("Worker module or hostname exceeds its size limit: %w", fs.ErrInvalid)
	}
	if err := config.ValidateRoutes([]config.Route{{Host: request.Hostname, Target: "http://127.0.0.1:8080"}}); err != nil {
		return workers.RuntimeConfig{}, fmt.Errorf("validate Worker hostname: %w: %w", fs.ErrInvalid, err)
	}
	if err := validateSecretBindings(request.Environment, request.Secrets); err != nil {
		return workers.RuntimeConfig{}, err
	}
	if err := validateRequestServiceBindings(request); err != nil {
		return workers.RuntimeConfig{}, err
	}
	prepared, err := workers.PrepareModuleWithFlagsAndEnvironment([]byte(request.Module), request.CompatibilityDate, request.CompatibilityFlags, request.Environment)
	if err != nil {
		return prepared, fmt.Errorf("validate Worker module: %w: %w", fs.ErrInvalid, err)
	}
	return prepared, nil
}

func validateRequestServiceBindings(request Request) error {
	if len(request.ServiceBindings) > workers.MaxServiceBindings {
		return fmt.Errorf("Worker supports up to %d service bindings: %w", workers.MaxServiceBindings, fs.ErrInvalid)
	}
	seen := make(map[string]struct{}, len(request.Environment)+len(request.Secrets)+len(request.ServiceBindings))
	for name := range request.Environment {
		seen[name] = struct{}{}
	}
	for _, binding := range request.Secrets {
		seen[binding.Name] = struct{}{}
	}
	for _, object := range request.DurableObjects {
		for _, name := range object.Bindings {
			seen[name] = struct{}{}
		}
	}
	for _, binding := range request.ServiceBindings {
		if !workers.ValidEnvironmentName(binding.Name) {
			return fmt.Errorf("invalid Worker service binding name %q: %w", binding.Name, fs.ErrInvalid)
		}
		if _, exists := seen[binding.Name]; exists {
			return fmt.Errorf("Worker service binding %q conflicts with another binding: %w", binding.Name, fs.ErrInvalid)
		}
		seen[binding.Name] = struct{}{}
		id, err := uuid.Parse(binding.TargetWorkerID)
		if err != nil || id == uuid.Nil {
			return fmt.Errorf("Worker service binding %q has an invalid target Worker ID: %w", binding.Name, fs.ErrInvalid)
		}
	}
	return nil
}

func validateWorkerNameAndKey(name, key string) error {
	if len(name) > 63 || !namePattern.MatchString(name) || len(key) > 256 || strings.TrimSpace(key) == "" || strings.ContainsRune(key, 0) || !utf8.ValidString(key) {
		return fmt.Errorf("Worker name and Idempotency-Key are invalid: %w", fs.ErrInvalid)
	}
	return nil
}

func validateSecretBindings(environment map[string]string, bindings []SecretBinding) error {
	if len(bindings) > workers.MaxEnvironmentBindings {
		return fmt.Errorf("Worker supports up to %d secret bindings: %w", workers.MaxEnvironmentBindings, fs.ErrInvalid)
	}
	seen := make(map[string]struct{}, len(bindings))
	for _, binding := range bindings {
		if !workers.ValidEnvironmentName(binding.Name) {
			return fmt.Errorf("invalid Worker secret binding name %q: %w", binding.Name, fs.ErrInvalid)
		}
		if _, exists := environment[binding.Name]; exists {
			return fmt.Errorf("Worker secret binding %q conflicts with an environment variable: %w", binding.Name, fs.ErrInvalid)
		}
		if _, exists := seen[binding.Name]; exists {
			return fmt.Errorf("duplicate Worker secret binding %q: %w", binding.Name, fs.ErrInvalid)
		}
		seen[binding.Name] = struct{}{}
		id, err := uuid.Parse(binding.SecretVersionID)
		if err != nil || id == uuid.Nil {
			return fmt.Errorf("Worker secret binding %q has an invalid secret version ID: %w", binding.Name, fs.ErrInvalid)
		}
	}
	if len(environment)+len(bindings) > workers.MaxEnvironmentBindings {
		return fmt.Errorf("Worker supports up to %d environment and secret bindings: %w", workers.MaxEnvironmentBindings, fs.ErrInvalid)
	}
	return nil
}

type Result struct {
	Deployment database.WorkerDeployment
	Execution  database.WorkerExecution
	Executions []database.WorkerExecution
	Operation  operations.Operation
}

// ResourceStatus describes one Worker in a project with its active or latest
// deployment, recorded execution state, live Docker actual state and most
// recent operation.
type ResourceStatus struct {
	Replicas           []ReplicaStatus
	RunningReplicas    int64
	Worker             database.Worker
	Deployment         database.WorkerDeployment
	Execution          database.WorkerExecution
	LatestDeploymentID uuid.UUID
	Operation          operations.Operation
	ActualState        string
}

type ReplicaStatus struct {
	ExecutionID    uuid.UUID
	Generation     uint64
	ExecutionState string
	ActualState    string
}

type Service struct {
	store          *database.Store
	artifacts      *artifacts.Store
	docker         *client.Client
	containers     *containers.Adapter
	reservations   *capacity.Store
	executions     *executions.Service
	operations     *operations.Store
	publisher      *routes.Publisher
	configuration  config.WorkerRuntime
	instance       string
	secretKey      []byte
	image          string
	controller     *sql.Conn
	controlContext context.Context
	stopController context.CancelCauseFunc
	monitorDone    chan struct{}
	serviceGateway *http.Server
	serviceDone    chan error
	serviceToken   string
	mu             sync.Mutex
}

// NewService verifies every configured dependency before enabling publication.
// A PostgreSQL session lock allows only one Worker controller for the host.
func NewService(ctx context.Context, store *database.Store, docker *client.Client, publisher *routes.Publisher, configuration config.WorkerRuntime, instance string, secretKey []byte) (service *Service, err error) {
	if store == nil || docker == nil || publisher == nil {
		return nil, fmt.Errorf("Worker publication requires database, Docker and Gateway: %w", fs.ErrInvalid)
	}
	if len(secretKey) != 32 {
		return nil, fmt.Errorf("Worker publication requires a 32-byte project secret key: %w", fs.ErrInvalid)
	}
	if err := configuration.Validate(); err != nil {
		return nil, err
	}
	if err := capacity.ValidateHostID(configuration.HostID); err != nil {
		return nil, err
	}
	if err := (containers.Ownership{Environment: instance, Project: uuid.NewString(), Resource: uuid.NewString(), Generation: 1}).Validate(); err != nil {
		return nil, err
	}
	runtime, err := containers.New(ctx, docker)
	if err != nil {
		return nil, err
	}
	image, err := runtime.PrepareImage(ctx, workers.RuntimeImage)
	if err != nil {
		return nil, fmt.Errorf("prepare Worker runtime image: %w", err)
	}
	if err := os.MkdirAll(configuration.Directory, 0o700); err != nil {
		return nil, fmt.Errorf("create Worker artifact directory %q: %w", configuration.Directory, err)
	}
	files, err := artifacts.New(configuration.Directory, MaxModuleBytes)
	if err != nil {
		return nil, err
	}
	s := &Service{store: store, docker: docker, containers: runtime, artifacts: files, configuration: configuration, instance: instance, secretKey: secretKey, image: image.Reference, publisher: publisher}
	defer func() {
		if err != nil {
			err = errors.Join(err, s.Close())
		}
	}()
	s.reservations, err = capacity.NewStore(store.DB)
	if err != nil {
		return nil, err
	}
	s.operations, err = operations.NewStore(store.DB)
	if err != nil {
		return nil, err
	}
	s.executions, err = executions.NewService(s.reservations, runtime, configuration.HostID)
	if err != nil {
		return nil, err
	}
	s.controller, err = store.SQL.Conn(ctx)
	if err != nil {
		return nil, err
	}
	var acquired bool
	if err = s.controller.QueryRowContext(ctx, "SELECT pg_try_advisory_lock(hashtextextended($1, 0))", "cloudlet-worker-controller:"+configuration.HostID).Scan(&acquired); err != nil {
		return nil, fmt.Errorf("lock Worker controller: %w", err)
	}
	if !acquired {
		return nil, errors.New("another Worker controller already owns this host")
	}
	s.serviceToken = serviceGatewayToken(secretKey, instance, configuration.ServiceGatewayAddress)
	if err = s.startServiceGateway(); err != nil {
		return nil, err
	}
	if _, err = s.reservations.SetHostCapacity(ctx, configuration.HostID, resources(configuration.HostBudget)); err != nil {
		return nil, err
	}
	if err = s.recoverWorkerController(ctx); err != nil {
		return nil, err
	}
	if _, err = s.publisher.Sync(ctx); err != nil {
		return nil, err
	}
	s.controlContext, s.stopController = context.WithCancelCause(context.Background())
	s.monitorDone = make(chan struct{})
	go s.monitorController()
	return s, nil
}

func (s *Service) startServiceGateway() error {
	_, port, err := net.SplitHostPort(s.configuration.ServiceGatewayAddress)
	if err != nil {
		return fmt.Errorf("parse Worker service gateway address %q: %w", s.configuration.ServiceGatewayAddress, err)
	}
	listener, err := net.Listen("tcp4", net.JoinHostPort("0.0.0.0", port))
	if err != nil {
		return fmt.Errorf("listen for Worker service bindings on port %s: %w", port, err)
	}
	s.serviceGateway = &http.Server{
		Handler:           s.serviceGatewayHandler(),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	s.serviceDone = make(chan error, 1)
	go func() {
		s.serviceDone <- s.serviceGateway.Serve(listener)
	}()
	return nil
}

func (s *Service) serviceGatewayHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received := r.Header.Get(workers.ServiceTokenHeader)
		if len(received) != len(s.serviceToken) || subtle.ConstantTimeCompare([]byte(received), []byte(s.serviceToken)) != 1 {
			http.NotFound(w, r)
			return
		}
		r.Header.Del(workers.ServiceTokenHeader)
		s.publisher.ServeHTTP(w, r)
	})
}

func serviceGatewayToken(secretKey []byte, instance, address string) string {
	mac := hmac.New(sha256.New, secretKey)
	_, _ = mac.Write([]byte("cloudlet-worker-service\x00"))
	_, _ = mac.Write([]byte(instance))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(address))
	return hex.EncodeToString(mac.Sum(nil))
}

func resources(b config.ResourceBudget) capacity.Resources {
	return capacity.Resources{CPUMillis: b.CPUMillis, MemoryBytes: b.MemoryBytes, Instances: b.Instances}
}

func (s *Service) Close() error {
	var err error
	if s.serviceGateway != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		shutdownErr := s.serviceGateway.Shutdown(ctx)
		if shutdownErr != nil {
			shutdownErr = errors.Join(shutdownErr, s.serviceGateway.Close())
		}
		cancel()
		if s.serviceDone != nil {
			serveErr := <-s.serviceDone
			if !errors.Is(serveErr, http.ErrServerClosed) {
				shutdownErr = errors.Join(shutdownErr, serveErr)
			}
		}
		s.serviceGateway = nil
		s.serviceDone = nil
		err = errors.Join(err, shutdownErr)
	}
	if s.stopController != nil {
		s.stopController(context.Canceled)
		<-s.monitorDone
	}
	if s.controller != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, unlockErr := s.controller.ExecContext(ctx, "SELECT pg_advisory_unlock(hashtextextended($1, 0))", "cloudlet-worker-controller:"+s.configuration.HostID)
		if unlockErr != nil {
			// Discard a connection whose advisory lock release is unconfirmed.
			unlockErr = errors.Join(unlockErr, s.controller.Raw(func(any) error { return driver.ErrBadConn }))
		}
		err = errors.Join(unlockErr, s.controller.Close())
	}
	return errors.Join(err, s.artifacts.Close())
}

func (s *Service) Ready(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if cause := context.Cause(s.controlContext); cause != nil {
		return cause
	}
	if err := s.controller.PingContext(ctx); err != nil {
		s.stopController(fmt.Errorf("Worker controller connection failed: %w", err))
		return context.Cause(s.controlContext)
	}
	return nil
}

func (s *Service) monitorController() {
	defer close(s.monitorDone)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.controlContext.Done():
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(s.controlContext, time.Second)
			err := s.Ready(ctx)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

// List returns every Worker in one project along with its active or latest
// deployment, most recent operation and live Docker actual state.
func (s *Service) List(ctx context.Context, projectID uuid.UUID) ([]ResourceStatus, error) {
	if projectID == uuid.Nil {
		return nil, fmt.Errorf("查询 Worker 列表需要项目标识: %w", fs.ErrInvalid)
	}
	records, err := s.store.ProjectWorkerResources(ctx, projectID)
	if err != nil {
		return nil, err
	}
	results := make([]ResourceStatus, 0, len(records))
	for _, record := range records {
		current, err := s.store.CurrentWorkerExecutions(ctx, projectID, record.Deployment.ID)
		if err != nil {
			return nil, err
		}
		replicas := make([]ReplicaStatus, 0, len(current))
		for _, execution := range current {
			actual, err := s.observeActualState(ctx, record.Deployment, execution)
			if err != nil {
				return nil, err
			}
			replicas = append(replicas, ReplicaStatus{ExecutionID: execution.ID, Generation: execution.Generation, ExecutionState: execution.State, ActualState: actual})
		}
		actual, running := summarizeReplicas(replicas)
		results = append(results, ResourceStatus{
			Replicas: replicas, RunningReplicas: running,
			Worker:             record.Worker,
			Deployment:         record.Deployment,
			Execution:          record.Execution,
			LatestDeploymentID: record.LatestDeploymentID,
			Operation:          record.Operation,
			ActualState:        actual,
		})
	}
	return results, nil
}

func (s *Service) Get(ctx context.Context, projectID, deploymentID uuid.UUID) (Result, error) {
	deployment, execution, err := s.store.WorkerDeployment(ctx, projectID, deploymentID)
	if err != nil {
		return Result{}, err
	}
	executions, err := s.store.WorkerExecutions(ctx, projectID, deploymentID)
	if err != nil {
		return Result{}, err
	}
	if deployment.State == "active" && (execution.State == "running" || execution.LastExit.Reason != "") {
		execution, err = s.observeExecution(ctx, deployment, execution)
		if err != nil {
			return Result{}, err
		}
		for index := range executions {
			if executions[index].ID == execution.ID {
				executions[index] = execution
				break
			}
		}
	}
	op, err := s.operations.Get(ctx, projectID, deployment.OperationID)
	return Result{Deployment: deployment, Execution: execution, Executions: executions, Operation: op}, err
}

// Deploy publishes a first version or prepares its replacement for activation.
func (s *Service) Deploy(ctx context.Context, projectID uuid.UUID, name, key string, request Request) (result Result, created bool, err error) {
	prepared, err := ValidateRequest(name, key, request)
	if err != nil {
		return result, false, err
	}
	if projectID == uuid.Nil || s.publisher.ReservedHost(request.Hostname) {
		return result, false, fmt.Errorf("Worker project or hostname is unavailable: %w", fs.ErrInvalid)
	}
	environment, secretRefs, err := s.resolveSecrets(ctx, projectID, request.Environment, request.Secrets)
	if err != nil {
		return result, false, err
	}
	namespaces, err := request.namespaces(projectID, name)
	if err != nil {
		return result, false, err
	}
	serviceRecords, serviceBindings, err := s.resolveServiceBindings(ctx, projectID, request.ServiceBindings)
	if err != nil {
		return result, false, err
	}
	prepared, err = workers.PrepareModuleWithBindings([]byte(request.Module), request.CompatibilityDate, request.CompatibilityFlags, environment, namespaces, serviceBindings)
	if err != nil {
		return result, false, fmt.Errorf("validate Worker bindings: %w: %w", fs.ErrInvalid, err)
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
	request.Hostname = gateway.CanonicalHost(request.Hostname)
	request.CompatibilityFlags = prepared.CompatibilityFlags
	encoded, err := json.Marshal(request)
	if err != nil {
		return result, false, err
	}
	op, fresh, err := s.operations.Register(ctx, operations.Registration{ProjectID: projectID, Action: "worker.deploy:" + name, IdempotencyKey: key, RequestFingerprint: fmt.Sprintf("%x", sha256.Sum256(encoded))})
	if err != nil {
		return result, false, err
	}
	result.Operation = op
	if !fresh {
		result.Deployment, result.Execution, err = s.store.WorkerDeploymentByOperation(ctx, projectID, op.ID)
		if err != nil {
			return result, false, errors.Join(ErrPublicationIncomplete, err)
		}
		result.Executions, err = s.store.WorkerExecutions(ctx, projectID, result.Deployment.ID)
		if err != nil {
			return result, false, err
		}
		if op.Outcome != operations.InProgress {
			return result, false, nil
		}
		if result.Deployment.State == "active" || result.Deployment.State == "ready" {
			err = s.finish(ctx, &result)
			return result, false, err
		}
		return result, false, fmt.Errorf("%w: %s", ErrPublicationIncomplete, result.Deployment.Failure)
	}
	reserved, committed, recorded := false, false, false
	defer func() {
		if err != nil && context.Cause(s.controlContext) != nil {
			err = errors.Join(err, context.Cause(s.controlContext))
		}
		if err == nil || committed {
			return
		}
		cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cleanupCancel()
		cleaned := !reserved
		if reserved {
			cleanupErr := s.executions.Stop(cleanupCtx, executions.StopRequest{ExecutionID: result.Execution.ID, ProjectID: projectID, Ownership: s.ownership(result), ContainerID: result.Execution.ContainerID})
			cleaned = cleanupErr == nil
			err = errors.Join(err, cleanupErr)
		}
		if recorded {
			err = errors.Join(err, s.store.FailWorkerDeployment(cleanupCtx, result.Deployment.ID, err, cleaned))
			result.Deployment.State, result.Deployment.Failure = "failed", err.Error()
			if cleaned {
				result.Execution.State = "stopped"
				for index := range result.Executions {
					result.Executions[index].State = "stopped"
				}
			}
		}
		if cleaned {
			advanceErr := s.advance(cleanupCtx, &result, operations.Progress{Phase: result.Operation.Phase, Outcome: operations.Failed})
			err = errors.Join(err, advanceErr)
		}
	}()
	var hostConflict bool
	if err = s.store.CheckWorkerPublication(ctx, projectID, name, request.Hostname, request.Stage); err != nil {
		return result, true, err
	}
	if !request.Stage {
		if err = s.store.DB.WithContext(ctx).Raw("SELECT EXISTS (SELECT 1 FROM project_routes WHERE host = ? AND (project_id <> ? OR path_prefix = '/'))", request.Hostname, projectID).Row().Scan(&hostConflict); err != nil {
			return result, true, err
		}
		if hostConflict {
			return result, true, database.ErrRouteConflict
		}
	}
	if err = s.advance(ctx, &result, operations.Progress{Phase: operations.Saving, Outcome: operations.InProgress}); err != nil {
		return result, true, err
	}
	moduleDigest, err := s.artifacts.Put(bytes.NewReader(prepared.Module))
	if err != nil {
		return result, true, err
	}
	files := []containers.File{{Path: "worker/config.capnp", Data: prepared.Config}, {Path: "worker/worker.mjs", Data: prepared.Module}}
	environmentFiles := make(map[string]string, len(prepared.Environment))
	for _, binding := range prepared.Environment {
		valueDigest, err := s.artifacts.Put(strings.NewReader(binding.Value))
		if err != nil {
			return result, true, fmt.Errorf("save Worker environment value %q: %w", binding.Name, err)
		}
		environmentFiles[binding.Name] = valueDigest
		files = append(files, containers.File{Path: "worker/" + binding.FilePath(), Data: []byte(binding.Value)})
	}
	configDigest, err := s.artifacts.Put(bytes.NewReader(prepared.Config))
	if err != nil {
		return result, true, err
	}
	_, manifestBytes, err := buildDeploymentManifest(prepared, moduleDigest, configDigest, secretRefs, namespaces)
	if err != nil {
		return result, true, err
	}
	manifestDigest, err := s.artifacts.Put(bytes.NewReader(manifestBytes))
	if err != nil {
		return result, true, err
	}
	deployment, workerExecution, err := s.store.CreateWorkerDeployment(ctx, name, database.WorkerDeployment{
		ID: uuid.New(), ProjectID: projectID, OperationID: op.ID, ArtifactDigest: moduleDigest, ConfigDigest: configDigest, ManifestDigest: manifestDigest,
		Entry: prepared.Entry, CompatibilityDate: prepared.CompatibilityDate, RuntimeVersion: workers.RuntimeVersion, RuntimeImage: s.image,
		Hostname: request.Hostname, CompatibilityFlags: prepared.CompatibilityFlags, Secrets: secretRefs, CPUMillis: 1000, MemoryBytes: 256 << 20, State: "pending",
		ServiceBindings: serviceRecords, DesiredReplicas: 1, EnvironmentFiles: environmentFiles,
	}, request.Stage)
	if err != nil {
		return result, true, err
	}
	result.Deployment, result.Execution = deployment, workerExecution
	result.Executions = []database.WorkerExecution{workerExecution}
	recorded = true
	quota := s.configuration.ProjectQuota
	if err = s.store.DB.WithContext(ctx).Exec("INSERT INTO capacity_project_quotas (project_id, cpu_millis, memory_bytes, instances) VALUES (?, ?, ?, ?) ON CONFLICT (project_id) DO NOTHING", projectID, quota.CPUMillis, quota.MemoryBytes, quota.Instances).Error; err != nil {
		return result, true, err
	}
	ownership := s.ownership(result)
	_, _, err = s.reservations.Reserve(ctx, capacity.Request{ExecutionID: result.Execution.ID, HostID: s.configuration.HostID, ProjectID: projectID, Resources: capacity.Resources{CPUMillis: 1000, MemoryBytes: 256 << 20, Instances: 1}, Binding: capacity.Binding{Environment: ownership.Environment, Project: ownership.Project, Resource: ownership.Resource, Generation: ownership.Generation, Image: s.image}})
	if err != nil {
		return result, true, err
	}
	reserved = true
	if err = s.advance(ctx, &result, operations.Progress{Phase: operations.Preflight, Outcome: operations.InProgress}); err != nil {
		return result, true, err
	}
	// Reject an incompatible Durable Object declaration before the candidate
	// claims the storage owner, so the serving version keeps its data.
	if err = s.validateDurableObjectMigration(ctx, projectID, result.Deployment.WorkerID, namespaces); err != nil {
		return result, true, err
	}
	if _, err = workers.Preflight(ctx, s.docker, prepared); err != nil {
		return result, true, err
	}
	if err = s.advance(ctx, &result, operations.Progress{Phase: operations.Preparing, Outcome: operations.InProgress}); err != nil {
		return result, true, err
	}
	var dataVolume *containers.DataVolume
	if len(namespaces) != 0 {
		dataVolume, err = s.claimDurableVolume(ctx, result.Execution, namespaces)
		if err != nil {
			return result, true, err
		}
	}
	execution, err := s.executions.Start(ctx, executions.StartRequest{ExecutionID: result.Execution.ID, ProjectID: projectID, Spec: containers.Spec{
		Ownership: ownership, Image: s.image, User: "1000:1000", Port: workers.HTTPPort, Access: containers.AccessProjectPublished, Command: workers.ServeArgs(),
		ExtraHosts: workerExtraHosts(serviceBindings),
		Limits:     containers.Limits{CPUMillis: 1000, MemoryBytes: 256 << 20, PIDs: 128, OpenFiles: 1024},
		Files:      files,
		DataVolume: dataVolume,
	}})
	result.Execution.ContainerID = execution.Container.ID
	for index := range result.Executions {
		if result.Executions[index].ID == result.Execution.ID {
			result.Executions[index].ContainerID = result.Execution.ContainerID
		}
	}
	if result.Execution.ContainerID != "" {
		err = errors.Join(err, s.store.SetWorkerExecutionContainer(ctx, projectID, result.Execution.ID, result.Execution.ContainerID))
	}
	if err != nil {
		return result, true, err
	}
	target, err := s.waitReady(ctx, ownership, execution.Container.ID)
	if err != nil {
		return result, true, err
	}
	if request.Stage {
		if err = s.store.ReadyWorkerDeployment(ctx, result.Deployment, result.Execution); err != nil {
			checkCtx, checkCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer checkCancel()
			actual, _, checkErr := s.store.WorkerDeployment(checkCtx, projectID, result.Deployment.ID)
			committed = checkErr != nil || actual.State == "ready"
			return result, true, errors.Join(err, checkErr)
		}
		committed = true
		result.Deployment.State, result.Execution.State = "ready", "running"
		updateResultExecution(&result, result.Execution)
		err = s.finish(ctx, &result)
		return result, true, err
	}
	if err = s.advance(ctx, &result, operations.Progress{Phase: operations.Activating, Outcome: operations.InProgress}); err != nil {
		return result, true, err
	}
	if _, err = s.store.ActivateWorkerDeployment(ctx, result.Deployment, result.Execution, target); err != nil {
		// A commit response may be lost. Never delete an execution until the
		// committed active pointer is known to remain unchanged.
		checkCtx, checkCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer checkCancel()
		actual, _, checkErr := s.store.WorkerDeployment(checkCtx, projectID, result.Deployment.ID)
		if checkErr != nil || actual.State == "active" {
			committed = true
			err = errors.Join(err, checkErr)
		}
		return result, true, err
	}
	committed = true
	result.Deployment.State, result.Execution.State = "active", "running"
	updateResultExecution(&result, result.Execution)
	err = s.finish(ctx, &result)
	return result, true, err
}

func workerExtraHosts(bindings []workers.ServiceBinding) []string {
	if len(bindings) == 0 {
		return nil
	}
	return []string{"host.docker.internal:host-gateway"}
}

func updateResultExecution(result *Result, execution database.WorkerExecution) {
	for index := range result.Executions {
		if result.Executions[index].ID == execution.ID {
			result.Executions[index] = execution
			return
		}
	}
	result.Executions = append(result.Executions, execution)
}

func (s *Service) ownership(result Result) containers.Ownership {
	return s.executionOwnership(result.Execution)
}

func (s *Service) executionOwnership(execution database.WorkerExecution) containers.Ownership {
	return containers.Ownership{Environment: s.instance, Project: execution.ProjectID.String(), Resource: execution.WorkerID.String(), Generation: execution.Generation}
}

func (s *Service) advance(ctx context.Context, result *Result, progress operations.Progress) error {
	op, err := s.operations.Advance(ctx, result.Operation.ProjectID, result.Operation.ID, result.Operation.Phase, progress)
	if err == nil {
		result.Operation = op
	}
	return err
}

func (s *Service) finish(ctx context.Context, result *Result) error {
	if result.Deployment.State == "active" {
		if _, err := s.publisher.Sync(ctx); err != nil {
			return fmt.Errorf("apply Worker Gateway route: %w", err)
		}
	}
	if result.Operation.Phase != operations.Finalizing {
		if err := s.advance(ctx, result, operations.Progress{Phase: operations.Finalizing, Outcome: operations.InProgress}); err != nil {
			return err
		}
	}
	return s.advance(ctx, result, operations.Progress{Phase: operations.Finalizing, Outcome: operations.Succeeded})
}

func (s *Service) waitReady(ctx context.Context, ownership containers.Ownership, containerID string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	client := &http.Client{Timeout: time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	var last error
	for {
		observation, err := s.containers.Observe(ctx, ownership, containerID)
		if err != nil {
			if ctx.Err() != nil {
				return "", fmt.Errorf("%w: execution %s: %w", ErrRuntimeNotReady, containerID, errors.Join(err, last))
			}
			return "", err
		}
		if !observation.Running {
			return "", fmt.Errorf("%w: execution %s exited with status %d", ErrRuntimeNotReady, containerID, observation.ExitCode)
		}
		for _, port := range observation.Ports {
			if port.ContainerPort != workers.HTTPPort || port.Protocol != "tcp" {
				continue
			}
			target := "http://" + port.HostAddress()
			request, err := http.NewRequestWithContext(ctx, http.MethodGet, target+"/", nil)
			if err != nil {
				return "", err
			}
			response, err := client.Do(request)
			if err == nil {
				closeErr := response.Body.Close()
				if closeErr != nil {
					return "", closeErr
				}
				if response.StatusCode >= 200 && response.StatusCode < 400 {
					return target, nil
				}
				last = fmt.Errorf("Worker readiness returned HTTP %d", response.StatusCode)
			} else {
				last = err
			}
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("%w: execution %s: %w", ErrRuntimeNotReady, containerID, errors.Join(ctx.Err(), last))
		case <-ticker.C:
		}
	}
}
