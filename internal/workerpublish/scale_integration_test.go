//go:build integration

package workerpublish_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/google/uuid"
	"github.com/moby/moby/client"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/capacity"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/controlplane"
	"github.com/wendaining/cloudlet/internal/gateway"
	"github.com/wendaining/cloudlet/internal/routes"
	"github.com/wendaining/cloudlet/internal/workerpublish"
)

func TestWorkerReplicaScalingHTTP(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	store, docker := openWorkerIntegrationRuntime(t, ctx)
	configuration := config.WorkerRuntime{
		Directory: t.TempDir(), HostID: "replicas-" + uuid.NewString(),
		HostBudget:            config.ResourceBudget{CPUMillis: 8000, MemoryBytes: 2 << 30, Instances: 8},
		ProjectQuota:          config.ResourceBudget{CPUMillis: 3000, MemoryBytes: 768 << 20, Instances: 3},
		ServiceGatewayAddress: freeServiceGatewayAddress(t),
	}
	secretKey := make([]byte, 32)
	front, err := gateway.NewHandler(config.Config{APIAddress: "127.0.0.1:0", GatewayAddress: "127.0.0.1:0"}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	publisher, err := routes.NewPublisher(store, front)
	if err != nil {
		t.Fatal(err)
	}
	publication, err := workerpublish.NewService(ctx, store, docker, publisher, configuration, "publication", secretKey)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Instance: "publication", PublicOrigin: "http://localhost", SecretKey: secretKey}
	server := httptest.NewUnstartedServer(nil)
	endpoint := "http://" + server.Listener.Addr().String()
	handler, closeSessions, err := controlplane.NewHandlerWithMCPAndWorkers(store, nil, nil, cfg, slog.Default(), endpoint, publication, nil)
	if err != nil {
		server.Close()
		t.Fatal(err)
	}
	server.Config.Handler = handler
	server.Start()
	public := httptest.NewServer(front)
	t.Cleanup(func() {
		server.Close()
		closeSessions()
		public.Close()
		if err := publication.Close(); err != nil {
			t.Error(err)
		}
	})

	const email = "worker-replicas-owner@cloudlet.local"
	const password = "worker-integration-account-password"
	if err := store.SeedUser(ctx, email, password); err != nil {
		t.Fatal(err)
	}
	user, err := store.Authenticate(ctx, email, password)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, user.ID, "Worker replica scaling")
	if err != nil {
		t.Fatal(err)
	}
	projectID := uuid.MustParse(project.ID)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	browser := &http.Client{Jar: jar, Timeout: 70 * time.Second}
	loginBody, err := json.Marshal(apigen.LoginRequest{Email: email, Password: password})
	if err != nil {
		t.Fatal(err)
	}
	response, err := browser.Post(server.URL+"/api/v1/auth/login", "application/json", bytes.NewReader(loginBody))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("login returned HTTP %d", response.StatusCode)
	}

	do := func(method, path, key string, body any) (int, []byte, error) {
		t.Helper()
		var reader io.Reader
		if body != nil {
			data, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			reader = bytes.NewReader(data)
		}
		request, err := http.NewRequestWithContext(ctx, method, server.URL+path, reader)
		if err != nil {
			t.Fatal(err)
		}
		if body != nil {
			request.Header.Set("Content-Type", "application/json")
		}
		if key != "" {
			request.Header.Set("Idempotency-Key", key)
		}
		response, err := browser.Do(request)
		if err != nil {
			return 0, nil, err
		}
		data, readErr := io.ReadAll(response.Body)
		closeErr := response.Body.Close()
		return response.StatusCode, data, errors.Join(readErr, closeErr)
	}
	call := func(method, path, key string, body any, want int) []byte {
		t.Helper()
		status, data, err := do(method, path, key, body)
		if err != nil || status != want {
			t.Fatalf("%s %s: status=%d want=%d body=%s error=%v", method, path, status, want, data, err)
		}
		return data
	}
	decodeReplicaSet := func(data []byte) apigen.WorkerReplicaSet {
		t.Helper()
		var result apigen.WorkerReplicaSet
		if err := json.Unmarshal(data, &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	deployPath := func(name string) string {
		return "/api/v1/projects/" + project.ID + "/workers/" + name + "/deployments"
	}
	scalePath := func(name string) string {
		return "/api/v1/projects/" + project.ID + "/workers/" + name + "/scale"
	}
	metadataPath := func(id any) string {
		return fmt.Sprintf("/api/v1/projects/%s/worker-deployments/%s", project.ID, id)
	}
	hostname := "replica.localhost"
	publicRequest := func(path string) (*http.Response, error) {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, public.URL+path, nil)
		if err != nil {
			return nil, err
		}
		request.Host = hostname
		return browser.Do(request)
	}
	publicBody := func(path string) string {
		t.Helper()
		response, err := publicRequest(path)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != http.StatusOK {
			t.Fatalf("public Worker %s: status=%d body=%s error=%v", path, response.StatusCode, data, err)
		}
		return string(data)
	}

	const module = `let instance;
const encoder = new TextEncoder();
export default {
  async fetch(request, env) {
    instance ??= crypto.randomUUID();
    if (new URL(request.url).pathname === "/slow") {
      return new Response(new ReadableStream({
        start(controller) {
          controller.enqueue(encoder.encode(instance + ":" + env.MODE + ":start\n"));
        },
        async pull(controller) {
          await new Promise(resolve => setTimeout(resolve, 1500));
          controller.enqueue(encoder.encode(instance + ":" + env.MODE + ":done\n"));
          controller.close();
        }
      }));
    }
    return new Response(instance + ":" + env.MODE);
  }
};`
	initial := decodeWorkerMetadata(t, call(http.MethodPost, deployPath("replica"), "replica-v1", workerpublish.Request{
		Module: module, CompatibilityDate: "2026-10-12", Hostname: hostname,
		Environment: map[string]string{"MODE": "replica"},
	}, http.StatusCreated))
	if initial.State != "active" || initial.DesiredReplicas != 1 || len(initial.Replicas) != 1 || initial.Replicas[0].State != "running" {
		t.Fatalf("initial deployment: %+v", initial)
	}
	initialBody := publicBody("/")
	if !strings.HasSuffix(initialBody, ":replica") {
		t.Fatalf("initial Worker response = %q", initialBody)
	}

	scaled := decodeReplicaSet(call(http.MethodPost, scalePath("replica"), "replica-scale-2", map[string]any{"replicas": 2}, http.StatusOK))
	if scaled.OperationOutcome != "succeeded" || scaled.DesiredReplicas != 2 || scaled.ReadyReplicas != 2 {
		t.Fatalf("scale to two replicas: %+v", scaled)
	}
	containers := make(map[string]bool)
	for _, replica := range scaled.Replicas {
		if replica.State == "running" {
			containers[replica.ContainerId] = true
		}
	}
	if len(containers) != 2 {
		t.Fatalf("running replica containers = %v", containers)
	}
	for containerID := range containers {
		info, err := docker.ContainerInspect(ctx, containerID, client.ContainerInspectOptions{})
		if err != nil || !info.Container.State.Running {
			t.Fatalf("replica container %s is not running: %+v %v", containerID, info.Container.State, err)
		}
	}
	seen := make(map[string]bool)
	for range 8 {
		body := publicBody("/")
		if !strings.HasSuffix(body, ":replica") {
			t.Fatalf("scaled Worker response = %q", body)
		}
		seen[body] = true
	}
	if len(seen) != 2 {
		t.Fatalf("Gateway did not distribute requests across both replicas: %v", seen)
	}
	resource := func() apigen.WorkerResourceStatus {
		t.Helper()
		var list apigen.ProjectResources
		data := call(http.MethodGet, "/api/v1/projects/"+project.ID+"/resources", "", nil, http.StatusOK)
		if err := json.Unmarshal(data, &list); err != nil || len(list.Workers) != 1 || list.ProjectId != projectID || list.ObservedAt.IsZero() {
			t.Fatalf("read project resources: %s %v", data, err)
		}
		return list.Workers[0]
	}
	if r := resource(); r.ActualState != "running" || r.OperationId != scaled.OperationId || r.RunningReplicas != 2 || r.DesiredReplicas != 2 {
		t.Fatalf("healthy replicas or latest scale missing from resource: %+v", r)
	}
	paused := scaled.Replicas[1].ContainerId
	if _, err := docker.ContainerPause(ctx, paused, client.ContainerPauseOptions{}); err != nil {
		t.Fatal(err)
	}
	partial := resource()
	if _, err := docker.ContainerUnpause(ctx, paused, client.ContainerUnpauseOptions{}); err != nil {
		t.Fatal(err)
	}
	if partial.ActualState != "mixed" || partial.DesiredState != "active" || partial.ActiveDeploymentId == nil || *partial.ActiveDeploymentId != initial.Id {
		t.Fatalf("one paused replica must remain visible without changing the desired deployment: %+v", partial)
	}
	if partial.RunningReplicas != 1 || partial.DesiredReplicas != 2 || len(partial.Replicas) != 2 ||
		partial.Replicas[0].ActualState != "running" || partial.Replicas[1].ActualState != "paused" ||
		partial.Replicas[1].ExecutionId != scaled.Replicas[1].ExecutionId {
		t.Fatalf("incomplete observations: %+v", partial)
	}
	if r := resource(); r.ActualState != "running" {
		t.Fatalf("resumed replicas: %+v", r)
	}
	stored := decodeWorkerMetadata(t, call(http.MethodGet, metadataPath(initial.Id), "", nil, http.StatusOK))
	if stored.DesiredReplicas != 2 || len(stored.Replicas) != 2 {
		t.Fatalf("deployment replica metadata: %+v", stored)
	}
	snapshotBeforeReplay, _, err := store.RouteSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	replayed := decodeReplicaSet(call(http.MethodPost, scalePath("replica"), "replica-scale-2", map[string]any{"replicas": 2}, http.StatusOK))
	if replayed.OperationId != scaled.OperationId || replayed.OperationOutcome != "succeeded" {
		t.Fatalf("replayed scale: %+v", replayed)
	}
	snapshotAfterReplay, _, err := store.RouteSnapshot(ctx)
	if err != nil || snapshotAfterReplay != snapshotBeforeReplay {
		t.Fatalf("replayed scale rewrote route snapshot: %d to %d, %v", snapshotBeforeReplay, snapshotAfterReplay, err)
	}

	failed := decodeReplicaSet(call(http.MethodPost, scalePath("replica"), "replica-scale-4", map[string]any{"replicas": 4}, http.StatusTooManyRequests))
	if failed.OperationOutcome != "failed" || failed.Failure == "" || failed.DesiredReplicas != 4 || failed.ReadyReplicas != 2 {
		t.Fatalf("capacity-limited scale: %+v", failed)
	}
	replayedFailure := decodeReplicaSet(call(http.MethodPost, scalePath("replica"), "replica-scale-4", map[string]any{"replicas": 4}, http.StatusTooManyRequests))
	if replayedFailure.OperationId != failed.OperationId || replayedFailure.Failure != failed.Failure {
		t.Fatalf("capacity failure replay: %+v, want %+v", replayedFailure, failed)
	}
	stored = decodeWorkerMetadata(t, call(http.MethodGet, metadataPath(initial.Id), "", nil, http.StatusOK))
	if stored.DesiredReplicas != 2 {
		t.Fatalf("failed scale changed desired replicas: %+v", stored)
	}
	reservations, err := capacity.NewStore(store.DB)
	if err != nil {
		t.Fatal(err)
	}
	usage, err := reservations.Usage(ctx, configuration.HostID, projectID)
	if err != nil || usage.ProjectUsed.Instances != 2 {
		t.Fatalf("capacity usage after rejected scale: %+v %v", usage, err)
	}

	firstSlow, err := publicRequest("/slow")
	if err != nil {
		t.Fatal(err)
	}
	firstReader := bufio.NewReader(firstSlow.Body)
	firstLine, err := firstReader.ReadString('\n')
	if err != nil || !strings.HasSuffix(strings.TrimSpace(firstLine), ":start") {
		t.Fatalf("first slow request start: %q %v", firstLine, err)
	}
	secondSlow, err := publicRequest("/slow")
	if err != nil {
		t.Fatal(err)
	}
	secondReader := bufio.NewReader(secondSlow.Body)
	secondLine, err := secondReader.ReadString('\n')
	if err != nil || !strings.HasSuffix(strings.TrimSpace(secondLine), ":start") {
		t.Fatalf("second slow request start: %q %v", secondLine, err)
	}
	if firstLine == secondLine {
		t.Fatalf("slow requests reached the same replica: %q", firstLine)
	}

	type scaleResponse struct {
		status int
		body   []byte
		err    error
	}
	scaleDone := make(chan scaleResponse, 1)
	go func() {
		status, data, err := do(http.MethodPost, scalePath("replica"), "replica-scale-1", map[string]any{"replicas": 1})
		scaleDone <- scaleResponse{status: status, body: data, err: err}
	}()
	select {
	case result := <-scaleDone:
		t.Fatalf("scale down finished while the removed replica still had an in-flight request: %+v", result)
	case <-time.After(400 * time.Millisecond):
	}
	for _, stream := range []struct {
		response *http.Response
		reader   *bufio.Reader
	}{
		{response: firstSlow, reader: firstReader},
		{response: secondSlow, reader: secondReader},
	} {
		rest, err := io.ReadAll(stream.reader)
		closeErr := stream.response.Body.Close()
		if err != nil || closeErr != nil || !strings.HasSuffix(strings.TrimSpace(string(rest)), ":done") {
			t.Fatalf("slow request did not finish before scale completed: %q %v", rest, errors.Join(err, closeErr))
		}
	}
	var down scaleResponse
	select {
	case down = <-scaleDone:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if down.err != nil || down.status != http.StatusOK {
		t.Fatalf("scale down response: status=%d body=%s error=%v", down.status, down.body, down.err)
	}
	downResult := decodeReplicaSet(down.body)
	if downResult.OperationOutcome != "succeeded" || downResult.DesiredReplicas != 1 || downResult.ReadyReplicas != 1 {
		t.Fatalf("scale down result: %+v", downResult)
	}
	existing := 0
	for containerID := range containers {
		info, err := docker.ContainerInspect(ctx, containerID, client.ContainerInspectOptions{})
		if cerrdefs.IsNotFound(err) {
			continue
		}
		if err != nil || !info.Container.State.Running {
			t.Fatalf("retained replica container %s: %+v %v", containerID, info.Container.State, err)
		}
		existing++
	}
	if existing != 1 {
		t.Fatalf("running replica containers after scale down = %d, want 1", existing)
	}
	if r := resource(); r.DesiredReplicas != 1 || r.RunningReplicas != 1 || len(r.Replicas) != 1 || r.OperationId != downResult.OperationId {
		t.Fatalf("removed replica still counted: %+v", r)
	}
	remaining := make(map[string]bool)
	for range 6 {
		remaining[publicBody("/")] = true
	}
	if len(remaining) != 1 {
		t.Fatalf("Gateway kept routing to multiple replicas after scale down: %v", remaining)
	}

	again := decodeReplicaSet(call(http.MethodPost, scalePath("replica"), "replica-scale-2b", map[string]any{"replicas": 2}, http.StatusOK))
	if again.OperationOutcome != "succeeded" || again.ReadyReplicas != 2 {
		t.Fatalf("scale before version switch: %+v", again)
	}
	oldActive := make([]string, 0, 2)
	for _, replica := range again.Replicas {
		if replica.State == "running" {
			oldActive = append(oldActive, replica.ContainerId)
		}
	}
	if len(oldActive) != 2 {
		t.Fatalf("old active replica containers = %v", oldActive)
	}
	candidate := decodeWorkerMetadata(t, call(http.MethodPost, deployPath("replica"), "replica-v2", workerpublish.Request{
		Module:            `export default { fetch() { return new Response("B"); } };`,
		CompatibilityDate: "2026-10-12", Hostname: hostname, Stage: true,
	}, http.StatusCreated))
	if candidate.State != "ready" || candidate.DesiredReplicas != 1 {
		t.Fatalf("staged candidate: %+v", candidate)
	}
	status, activationBody, err := do(http.MethodPost, metadataPath(candidate.Id)+"/activate", "", nil)
	if err != nil || status != http.StatusOK {
		t.Fatalf("activate candidate: status=%d body=%s error=%v", status, activationBody, err)
	}
	var activated apigen.Operation
	if err := json.Unmarshal(activationBody, &activated); err != nil || activated.Outcome != "succeeded" {
		t.Fatalf("activation result: %+v %v", activated, err)
	}
	for _, containerID := range oldActive {
		if _, err := docker.ContainerInspect(ctx, containerID, client.ContainerInspectOptions{}); !cerrdefs.IsNotFound(err) {
			t.Fatalf("retired replica container %s still exists: %v", containerID, err)
		}
	}
	if body := publicBody("/"); body != "B" {
		t.Fatalf("new active version response = %q, want B", body)
	}
	usage, err = reservations.Usage(ctx, configuration.HostID, projectID)
	if err != nil || usage.ProjectUsed.Instances != 1 {
		t.Fatalf("capacity usage after multi-replica switch: %+v %v", usage, err)
	}

	readyUntil := time.Now().Add(3 * time.Second).UnixMilli()
	unreadyModule := fmt.Sprintf(`const readyUntil = %d;
let instance;
export default {
  fetch(request) {
    instance ??= crypto.randomUUID();
    if (new URL(request.url).pathname === "/") {
      return new Response("ready", { status: Date.now() < readyUntil ? 200 : 503 });
    }
    return new Response(instance);
  }
};`, readyUntil)
	unready := decodeWorkerMetadata(t, call(http.MethodPost, deployPath("unready"), "unready-v1", workerpublish.Request{
		Module: unreadyModule, CompatibilityDate: "2026-10-12", Hostname: "unready.localhost",
	}, http.StatusCreated))
	if unready.State != "active" || unready.DesiredReplicas != 1 {
		t.Fatalf("unready Worker initial deployment: %+v", unready)
	}
	remainingUntil := time.Until(time.UnixMilli(readyUntil))
	if remainingUntil > 0 {
		time.Sleep(remainingUntil + 100*time.Millisecond)
	}
	unreadyFailure := decodeReplicaSet(call(http.MethodPost, scalePath("unready"), "unready-scale-2", map[string]any{"replicas": 2}, http.StatusUnprocessableEntity))
	if unreadyFailure.OperationOutcome != "failed" || unreadyFailure.Failure == "" || unreadyFailure.DesiredReplicas != 2 || unreadyFailure.ReadyReplicas != 1 {
		t.Fatalf("unready scale result: %+v", unreadyFailure)
	}
	unreadyStored := decodeWorkerMetadata(t, call(http.MethodGet, metadataPath(unready.Id), "", nil, http.StatusOK))
	if unreadyStored.DesiredReplicas != 1 {
		t.Fatalf("failed readiness scale changed desired replicas: %+v", unreadyStored)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, public.URL+"/probe", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Host = "unready.localhost"
	response, err = browser.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	body, readErr := io.ReadAll(response.Body)
	closeErr := response.Body.Close()
	if readErr != nil || closeErr != nil || response.StatusCode != http.StatusOK || len(body) == 0 {
		t.Fatalf("active unready Worker stopped serving: status=%d body=%q error=%v", response.StatusCode, body, errors.Join(readErr, closeErr))
	}
	usage, err = reservations.Usage(ctx, configuration.HostID, projectID)
	if err != nil || usage.ProjectUsed.Instances != 2 {
		t.Fatalf("capacity usage after readiness failure: %+v %v", usage, err)
	}
	t.Logf("active Worker %s served with %d replicas, scaled down to 1, and rejected capacity and readiness failures", initial.Id, len(containers))

	// Stop one immutable version, then replay its operation after a new publication.
	{
		const stop = "/stop"
		call(http.MethodPost, metadataPath(initial.Id)+stop, "", nil, http.StatusConflict)
		if got := publicBody("/"); got != "B" {
			t.Fatalf("stale stop disturbed the active version: %s", got)
		}
		ready := decodeWorkerMetadata(t, call(http.MethodPost, deployPath("replica"), "discard-ready", workerpublish.Request{
			Module: module, CompatibilityDate: "2026-10-12", Hostname: hostname, Stage: true,
		}, http.StatusCreated))
		call(http.MethodPost, metadataPath(candidate.Id)+stop, "", nil, http.StatusConflict)
		call(http.MethodPost, metadataPath(ready.Id)+stop, "", nil, http.StatusOK)
		if got := publicBody("/"); got != "B" {
			t.Fatalf("discarding the staged version disturbed the active version: %s", got)
		}
		last := decodeReplicaSet(call(http.MethodPost, scalePath("replica"), "scale-for-stop", map[string]any{"replicas": 2}, http.StatusOK))
		if last.ReadyReplicas != 2 {
			t.Fatal(last)
		}
		endpoint := metadataPath(candidate.Id) + stop
		var stopped apigen.Operation
		if err := json.Unmarshal(call(http.MethodPost, endpoint, "", nil, http.StatusOK), &stopped); err != nil || stopped.Outcome != "succeeded" || stopped.Action != "worker.stop" {
			t.Fatal(stopped, err)
		}
		for _, replica := range last.Replicas {
			if _, err := docker.ContainerInspect(ctx, replica.ContainerId, client.ContainerInspectOptions{}); !cerrdefs.IsNotFound(err) {
				t.Fatalf("replica %s still present: %v", replica.ContainerId, err)
			}
		}
		missing, err := publicRequest("/")
		if err != nil {
			t.Fatal(err)
		}
		missing.Body.Close()
		if missing.StatusCode != http.StatusNotFound {
			t.Fatalf("removed route returned %d", missing.StatusCode)
		}
		used, err := reservations.Usage(ctx, configuration.HostID, projectID)
		if err != nil || used.ProjectUsed.Instances != 1 {
			t.Fatalf("stop affected unrelated service or retained capacity: %+v, %v", used, err)
		}
		resources, err := publication.List(ctx, projectID)
		if err != nil {
			t.Fatal(err)
		}
		var found bool
		for _, r := range resources {
			if r.Worker.ID == candidate.WorkerId {
				found = true
				if r.Worker.ActiveDeploymentID != nil || r.ActualState != "absent" || r.Operation.ID != stopped.Id || r.Deployment.State != "retired" {
					t.Fatalf("unexpected stopped resource: %+v", r)
				}
			}
		}
		if !found {
			t.Fatal("missing stopped Worker")
		}
		next := decodeWorkerMetadata(t, call(http.MethodPost, deployPath("replica"), "after-stop", workerpublish.Request{
			Module: module, CompatibilityDate: "2026-10-12", Hostname: hostname, Environment: map[string]string{"MODE": "returned"},
		}, http.StatusCreated))
		if next.WorkerId != candidate.WorkerId || next.Id == candidate.Id {
			t.Fatal(next)
		}
		var replay apigen.Operation
		if err := json.Unmarshal(call(http.MethodPost, endpoint, "", nil, http.StatusOK), &replay); err != nil || replay.Id != stopped.Id {
			t.Fatal(replay, err)
		}
		if got := publicBody("/"); !strings.HasSuffix(got, ":returned") {
			t.Fatalf("old request stopped newer deployment: %q", got)
		}
	}
}
