package client

import (
	"context"
	"fmt"
	"time"

	"github.com/wendaining/cloudlet/internal/apigen"
)

type WorkerPublicationRequest = apigen.DeployWorkerRequest
type WorkerDeployment = apigen.WorkerDeployment
type WorkerDurableObjectNamespace = apigen.WorkerDurableObjectNamespace
type WorkerDurableObjectNamespaceList = apigen.WorkerDurableObjectNamespaceList
type WorkerReplicaSet = apigen.WorkerReplicaSet

func (c *Client) workerAPI() (*apigen.ClientWithResponses, error) {
	transport := *c.apiHTTP
	transport.Timeout = 95 * time.Second
	return apigen.NewClientWithResponses(c.endpoint.String(), apigen.WithHTTPClient(&transport), apigen.WithRequestEditorFn(c.addSessionCookie))
}

// PublishWorker uses the shared API with time for publication and failure cleanup.
func (c *Client) PublishWorker(ctx context.Context, projectID, name, key string, request WorkerPublicationRequest) (WorkerDeployment, error) {
	api, err := c.workerAPI()
	if err != nil {
		return WorkerDeployment{}, fmt.Errorf("create Worker publication client: %w", err)
	}
	response, err := api.DeployWorkerWithResponse(ctx, projectID, name, &apigen.DeployWorkerParams{IdempotencyKey: key}, request)
	if err != nil {
		return WorkerDeployment{}, fmt.Errorf("publish Worker %q in project %s: %w", name, projectID, err)
	}
	if response.JSON201 != nil {
		return *response.JSON201, nil
	}
	if response.JSON200 != nil {
		if response.JSON200.OperationOutcome == "failed" {
			return *response.JSON200, fmt.Errorf("publish Worker %q: %s (operation %s)", name, response.JSON200.Failure, response.JSON200.OperationId)
		}
		return *response.JSON200, nil
	}
	for _, failure := range []*apigen.WorkerDeployment{response.JSON422, response.JSON429} {
		if failure != nil {
			return *failure, fmt.Errorf("publish Worker %q: %s (HTTP %d, operation %s)", name, failure.Failure, response.StatusCode(), failure.OperationId)
		}
	}
	return WorkerDeployment{}, responseError("publish Worker", response.StatusCode(), response.JSON400, response.JSON401, response.JSON403, response.JSON404, response.JSON409, response.JSON500, response.JSON503, response.JSONDefault)
}

// ListWorkerDurableObjectNamespaces returns a Worker's namespaces with their
// current execution owner and migration status.
func (c *Client) ListWorkerDurableObjectNamespaces(ctx context.Context, projectID, name string) (WorkerDurableObjectNamespaceList, error) {
	response, err := c.api.ListWorkerDurableObjectNamespacesWithResponse(ctx, projectID, name)
	if err != nil {
		return WorkerDurableObjectNamespaceList{}, fmt.Errorf("list Worker %q Durable Object namespaces in project %s: %w", name, projectID, err)
	}
	if response.JSON200 != nil {
		return *response.JSON200, nil
	}
	return WorkerDurableObjectNamespaceList{}, responseError("list Worker Durable Object namespaces", response.StatusCode(), response.JSON401, response.JSON404, response.JSON503, response.JSONDefault)
}

func (c *Client) GetWorkerDeployment(ctx context.Context, projectID, deploymentID string) (WorkerDeployment, error) {
	response, err := c.api.GetWorkerDeploymentWithResponse(ctx, projectID, deploymentID)
	if err != nil {
		return WorkerDeployment{}, fmt.Errorf("get Worker deployment %q: %w", deploymentID, err)
	}
	if response.JSON200 != nil {
		return *response.JSON200, nil
	}
	return WorkerDeployment{}, responseError("get Worker deployment", response.StatusCode(), response.JSON401, response.JSON404, response.JSON503, response.JSONDefault)
}

// ActivateWorkerDeployment switches a ready version and returns its durable operation.
func (c *Client) ActivateWorkerDeployment(ctx context.Context, projectID, deploymentID string) (apigen.Operation, error) {
	api, err := c.workerAPI()
	if err != nil {
		return apigen.Operation{}, fmt.Errorf("create Worker activation client: %w", err)
	}
	response, err := api.ActivateWorkerDeploymentWithResponse(ctx, projectID, deploymentID)
	if err != nil {
		return apigen.Operation{}, fmt.Errorf("activate Worker deployment %s in project %s: %w", deploymentID, projectID, err)
	}
	if response.JSON200 != nil {
		return *response.JSON200, nil
	}
	return apigen.Operation{}, responseError("activate Worker deployment", response.StatusCode(), response.JSON401, response.JSON403, response.JSON404, response.JSON409, response.JSON422, response.JSON503, response.JSONDefault)
}

// StopWorkerDeployment retires the specific version and returns its durable operation.
func (c *Client) StopWorkerDeployment(ctx context.Context, projectID, deploymentID string) (apigen.Operation, error) {
	api, err := c.workerAPI()
	if err != nil {
		return apigen.Operation{}, fmt.Errorf("create Worker stop client: %w", err)
	}
	response, err := api.StopWorkerDeploymentWithResponse(ctx, projectID, deploymentID)
	if err != nil {
		return apigen.Operation{}, fmt.Errorf("stop Worker deployment %s in project %s: %w", deploymentID, projectID, err)
	}
	if response.JSON200 != nil {
		return *response.JSON200, nil
	}
	return apigen.Operation{}, responseError("stop Worker deployment", response.StatusCode(), response.JSON401, response.JSON403, response.JSON404, response.JSON409, response.JSON503, response.JSONDefault)
}

// RestoreWorkerDeployment creates a new deployment from a retired stateless
// Worker version, activates it and returns its durable operation.
func (c *Client) RestoreWorkerDeployment(ctx context.Context, projectID, deploymentID, key string) (WorkerDeployment, error) {
	api, err := c.workerAPI()
	if err != nil {
		return WorkerDeployment{}, fmt.Errorf("create Worker restore client: %w", err)
	}
	response, err := api.RestoreWorkerDeploymentWithResponse(ctx, projectID, deploymentID, &apigen.RestoreWorkerDeploymentParams{IdempotencyKey: key})
	if err != nil {
		return WorkerDeployment{}, fmt.Errorf("restore Worker deployment %q in project %s: %w", deploymentID, projectID, err)
	}
	if response.JSON201 != nil {
		return *response.JSON201, nil
	}
	if response.JSON200 != nil {
		if response.JSON200.OperationOutcome == "failed" {
			return *response.JSON200, fmt.Errorf("restore Worker deployment %q: %s (operation %s)", deploymentID, response.JSON200.Failure, response.JSON200.OperationId)
		}
		return *response.JSON200, nil
	}
	if response.JSON429 != nil {
		return *response.JSON429, fmt.Errorf("restore Worker deployment %q: %s (HTTP %d, operation %s)", deploymentID, response.JSON429.Failure, response.StatusCode(), response.JSON429.OperationId)
	}
	return WorkerDeployment{}, responseError("restore Worker deployment", response.StatusCode(), response.JSON400, response.JSON401, response.JSON403, response.JSON404, response.JSON409, response.JSON422, response.JSON500, response.JSON503, response.JSONDefault)
}

// ScaleWorker sets the desired replica count for a Worker's active deployment.
func (c *Client) ScaleWorker(ctx context.Context, projectID, name, key string, replicas int64) (WorkerReplicaSet, error) {
	api, err := c.workerAPI()
	if err != nil {
		return WorkerReplicaSet{}, fmt.Errorf("create Worker scale client: %w", err)
	}
	response, err := api.ScaleWorkerWithResponse(ctx, projectID, name, &apigen.ScaleWorkerParams{IdempotencyKey: key}, apigen.ScaleWorkerRequest{Replicas: replicas})
	if err != nil {
		return WorkerReplicaSet{}, fmt.Errorf("scale Worker %q in project %s: %w", name, projectID, err)
	}
	if response.JSON200 != nil {
		return *response.JSON200, nil
	}
	for _, failure := range []*apigen.WorkerReplicaSet{response.JSON422, response.JSON429} {
		if failure != nil {
			return *failure, fmt.Errorf("scale Worker %q: %s (HTTP %d, operation %s)", name, failure.Failure, response.StatusCode(), failure.OperationId)
		}
	}
	return WorkerReplicaSet{}, responseError("scale Worker", response.StatusCode(), response.JSON400, response.JSON401, response.JSON403, response.JSON404, response.JSON409, response.JSON500, response.JSON503, response.JSONDefault)
}
