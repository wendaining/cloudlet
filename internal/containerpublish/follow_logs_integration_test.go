//go:build integration

package containerpublish_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/google/uuid"
	"github.com/moby/moby/client"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/containerpublish"
	"github.com/wendaining/cloudlet/internal/containers"
	"github.com/wendaining/cloudlet/internal/controlplane"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/gateway"
	"github.com/wendaining/cloudlet/internal/routes"
)

// TestContainerFollowLogsHTTP verifies the followed container log endpoint with
// a real Docker container that writes both streams periodically. It checks SSE
// events and order, connection release after the client disconnects, the
// terminal event after the container stops and project access rules.
func TestContainerFollowLogsHTTP(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
	defer cancel()

	imagesData, err := os.ReadFile(filepath.Join("..", "..", "configs", "images.json"))
	if err != nil {
		t.Fatal(err)
	}
	var images struct {
		Postgres      string `json:"postgres"`
		ContainerHTTP string `json:"container_http"`
	}
	if err := json.Unmarshal(imagesData, &images); err != nil {
		t.Fatal(err)
	}
	if images.ContainerHTTP == "" {
		t.Fatal("configs/images.json: container_http is required")
	}
	postgresContainer, err := postgres.Run(ctx, images.Postgres,
		postgres.WithDatabase("cloudlet"), postgres.WithUsername("cloudlet"),
		postgres.WithPassword("follow-logs-integration-password"),
		testcontainers.WithCmd("postgres"), postgres.BasicWaitStrategies())
	testcontainers.CleanupContainer(t, postgresContainer)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := postgresContainer.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	store, err := database.Open(ctx, connection)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.SQL.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	docker, logConnections := newCountingDockerClient(t)
	t.Cleanup(func() {
		if err := docker.Close(); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(func() {
		var executions []database.ContainerExecution
		if err := store.DB.Find(&executions).Error; err != nil {
			t.Error(err)
			return
		}
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		for _, execution := range executions {
			if execution.DockerContainerID == "" {
				continue
			}
			_, err := docker.ContainerRemove(cleanupCtx, execution.DockerContainerID, client.ContainerRemoveOptions{Force: true})
			if err != nil && !cerrdefs.IsNotFound(err) {
				t.Error(err)
			}
		}
		var volumes []string
		if err := store.DB.Model(&database.ContainerExecution{}).Where("volume_name <> ''").Pluck("volume_name", &volumes).Error; err != nil {
			t.Error(err)
			return
		}
		for _, volume := range volumes {
			if _, err := docker.VolumeRemove(cleanupCtx, volume, client.VolumeRemoveOptions{Force: true}); err != nil && !cerrdefs.IsNotFound(err) {
				t.Error(err)
			}
		}
		var projects []string
		if err := store.DB.Model(&database.Project{}).Pluck("id", &projects).Error; err != nil {
			t.Error(err)
			return
		}
		adapter, err := containers.New(cleanupCtx, docker)
		if err != nil {
			t.Error(err)
			return
		}
		for _, project := range projects {
			if err := adapter.RemoveNetwork(cleanupCtx, containers.NetworkSpec{Environment: "follow-test", Project: project}); err != nil && !errors.Is(err, containers.ErrNetworkNotFound) {
				t.Errorf("cleanup network for project %s: %v", project, err)
			}
		}
	})

	front, err := gateway.NewHandler(config.Config{
		APIAddress: "127.0.0.1:0", GatewayAddress: "127.0.0.1:0",
		Routes: []config.Route{{Host: "reserved.localhost", Target: "http://127.0.0.1:1"}},
	}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	publisher, err := routes.NewPublisherWithSites(store, front, nil)
	if err != nil {
		t.Fatal(err)
	}
	configuration := config.ContainerRuntime{
		HostID:       "follow-" + uuid.NewString(),
		HostBudget:   config.ResourceBudget{CPUMillis: 4000, MemoryBytes: 4 << 30, Instances: 4},
		ProjectQuota: config.ResourceBudget{CPUMillis: 4000, MemoryBytes: 4 << 30, Instances: 4},
	}
	service, err := containerpublish.NewService(ctx, store, docker, publisher, configuration, "follow-test", make([]byte, 32), slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := service.Close(); err != nil {
			t.Error(err)
		}
	})
	handler, closeSessions := controlplane.NewHandlerWithContainers(store, config.Config{Instance: "follow-test", PublicOrigin: "http://localhost"}, slog.Default(), service)
	api := httptest.NewServer(handler)
	t.Cleanup(func() {
		api.Close()
		closeSessions()
	})

	const password = "follow-logs-integration-password"
	login := func(email string) (*http.Client, database.User) {
		t.Helper()
		if err := store.SeedUser(ctx, email, password); err != nil {
			t.Fatal(err)
		}
		user, err := store.Authenticate(ctx, email, password)
		if err != nil {
			t.Fatal(err)
		}
		jar, err := cookiejar.New(nil)
		if err != nil {
			t.Fatal(err)
		}
		browser := &http.Client{Jar: jar, Timeout: 4 * time.Minute}
		body, err := json.Marshal(apigen.LoginRequest{Email: email, Password: password})
		if err != nil {
			t.Fatal(err)
		}
		response, err := browser.Post(api.URL+"/api/v1/auth/login", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("login: %d", response.StatusCode)
		}
		return browser, user
	}
	owner, ownerUser := login("follow-owner@cloudlet.local")
	viewer, viewerUser := login("follow-viewer@cloudlet.local")
	outsider, outsiderUser := login("follow-outsider@cloudlet.local")
	project, err := store.CreateProject(ctx, ownerUser.ID, "Follow logs")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertProjectMember(ctx, project.ID, viewerUser.ID, "viewer"); err != nil {
		t.Fatal(err)
	}
	otherProject, err := store.CreateProject(ctx, outsiderUser.ID, "Follow logs other")
	if err != nil {
		t.Fatal(err)
	}

	request := func(browser *http.Client, method, path, key string, body any, expected int) (http.Header, []byte) {
		t.Helper()
		var reader io.Reader
		if body != nil {
			data, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			reader = bytes.NewReader(data)
		}
		req, err := http.NewRequestWithContext(ctx, method, api.URL+path, reader)
		if err != nil {
			t.Fatal(err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		response, err := browser.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != expected {
			t.Fatalf("%s %s: status=%d body=%s", method, path, response.StatusCode, data)
		}
		return response.Header, data
	}

	create := containerpublish.Request{
		Name: "follow", Image: images.ContainerHTTP, Port: 8080, Hostname: "follow.localhost",
		CPUMillis: 500, MemoryBytes: 128 << 20, User: "101:101",
		Command: []string{"/bin/sh", "-c", `(i=0; while true; do echo "stream-stdout-$i"; echo "stream-stderr-$i" >&2; i=$((i+1)); sleep 1; done) & exec nginx -g "daemon off;"`},
	}
	collectionPath := "/api/v1/projects/" + project.ID + "/containers"
	_, data := request(owner, http.MethodPost, collectionPath, "follow-logs", create, http.StatusCreated)
	var created apigen.Container
	if err := json.Unmarshal(data, &created); err != nil {
		t.Fatal(err)
	}
	followPath := collectionPath + "/" + created.Id.String() + "/logs/stream"
	beforeFollow := dockerClock(t, ctx, docker)
	initial, err := service.FollowLogs(ctx, uuid.MustParse(project.ID), created.Id, containerpublish.FollowLogRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if err := initial.Close(); err != nil {
		t.Fatal(err)
	}
	afterFollow := dockerClock(t, ctx, docker)
	boundary := initial.Since.Add(containers.DefaultLogWindow)
	if boundary.Before(beforeFollow) || boundary.After(afterFollow) {
		t.Fatalf("follow window starts at %s, expected %s before Docker time between %s and %s", initial.Since, containers.DefaultLogWindow, beforeFollow, afterFollow)
	}
	logConnections.waitForOpenConnections(t, 0)

	// Access rules match the snapshot endpoint: viewers may follow, non-members
	// and other projects are not found, invalid parameters are rejected.
	request(outsider, http.MethodGet, followPath, "", nil, http.StatusNotFound)
	request(&http.Client{Timeout: 10 * time.Second}, http.MethodGet, followPath, "", nil, http.StatusUnauthorized)
	request(viewer, http.MethodGet, followPath+"?tail=0", "", nil, http.StatusBadRequest)
	request(viewer, http.MethodGet, followPath+"?tail=1001", "", nil, http.StatusBadRequest)
	request(viewer, http.MethodGet, followPath+"?since=not-a-time", "", nil, http.StatusBadRequest)
	request(viewer, http.MethodGet, followPath+"?since="+url.QueryEscape(time.Time{}.Format(time.RFC3339)), "", nil, http.StatusBadRequest)
	request(viewer, http.MethodGet, followPath+"?since="+url.QueryEscape(afterFollow.Add(time.Hour).Format(time.RFC3339)), "", nil, http.StatusBadRequest)
	request(viewer, http.MethodGet, collectionPath+"/"+uuid.NewString()+"/logs/stream", "", nil, http.StatusNotFound)
	request(outsider, http.MethodGet, "/api/v1/projects/"+otherProject.ID+"/containers/"+created.Id.String()+"/logs/stream", "", nil, http.StatusNotFound)

	openFollow := func(browser *http.Client, path, query string) (*http.Response, context.CancelFunc) {
		t.Helper()
		streamCtx, streamCancel := context.WithCancel(ctx)
		req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, api.URL+path+query, nil)
		if err != nil {
			streamCancel()
			t.Fatal(err)
		}
		response, err := browser.Do(req)
		if err != nil {
			streamCancel()
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(response.Body)
			response.Body.Close()
			streamCancel()
			t.Fatalf("follow logs: status=%d body=%s", response.StatusCode, body)
		}
		return response, streamCancel
	}
	followedIndex := func(message string) (string, int, bool) {
		message = strings.TrimSpace(message)
		var index int
		if _, err := fmt.Sscanf(message, "stream-stdout-%d", &index); err == nil {
			return "stdout", index, true
		}
		if _, err := fmt.Sscanf(message, "stream-stderr-%d", &index); err == nil {
			return "stderr", index, true
		}
		return "", 0, false
	}

	streamResponse, streamCancel := openFollow(viewer, followPath, "?tail=2&since="+url.QueryEscape(dockerClock(t, ctx, docker).Format(time.RFC3339Nano)))
	if got := streamResponse.Header.Get("Content-Type"); !strings.HasPrefix(got, "text/event-stream") {
		t.Fatalf("follow logs Content-Type = %q, want text/event-stream", got)
	}
	if got := streamResponse.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("follow logs Cache-Control = %q, want no-store", got)
	}
	streamReader := bufio.NewReader(streamResponse.Body)
	logConnections.waitForOpenConnections(t, 1)
	indexes := map[string][]int{}
	streamDeadline := time.Now().Add(30 * time.Second)
	for len(indexes["stdout"]) < 2 || len(indexes["stderr"]) < 2 {
		if time.Now().After(streamDeadline) {
			t.Fatalf("followed stream produced %v before the deadline", indexes)
		}
		payload := decodeSSELog(t, readSSEEvent(t, streamReader, 20*time.Second))
		if payload.Truncated {
			t.Fatalf("followed log record is truncated: %+v", payload)
		}
		streamName, index, ok := followedIndex(payload.Message)
		if !ok {
			continue
		}
		indexes[streamName] = append(indexes[streamName], index)
	}
	for streamName, values := range indexes {
		for position := 1; position < len(values); position++ {
			if values[position] != values[position-1]+1 {
				t.Fatalf("%s write order = %v, want consecutive records", streamName, values)
			}
		}
	}

	// Canceling the client request must close the Docker log connection.
	streamCancel()
	if err := streamResponse.Body.Close(); err != nil {
		t.Logf("close followed response: %v", err)
	}
	logConnections.waitForOpenConnections(t, 0)

	// Stopping the container ends a followed stream with a defined reason.
	secondResponse, secondCancel := openFollow(viewer, followPath, "?tail=1")
	secondReader := bufio.NewReader(secondResponse.Body)
	decodeSSELog(t, readSSEEvent(t, secondReader, 20*time.Second))
	request(owner, http.MethodPost, collectionPath+"/"+created.Id.String()+"/stop", "stop-follow-logs", nil, http.StatusOK)
	terminalDeadline := time.Now().Add(20 * time.Second)
	for {
		event := readSSEEvent(t, secondReader, time.Until(terminalDeadline))
		if event.Event == "log" {
			continue
		}
		if event.Event != "end" {
			t.Fatalf("followed stream terminal event = %q (data %s), want end", event.Event, event.Data)
		}
		var end sseEndPayload
		if err := json.Unmarshal(event.Data, &end); err != nil {
			t.Fatal(err)
		}
		if end.Reason != "container_stopped" {
			t.Fatalf("followed stream end reason = %q, want container_stopped", end.Reason)
		}
		break
	}
	if _, err := secondReader.ReadString('\n'); !errors.Is(err, io.EOF) {
		t.Fatalf("followed stream did not end after the end event: %v", err)
	}
	secondResponse.Body.Close()
	secondCancel()
	logConnections.waitForOpenConnections(t, 0)

	// A stopped container has no Docker log stream until it is started again.
	request(owner, http.MethodGet, followPath, "", nil, http.StatusConflict)

	// A container that writes its last records and exits immediately makes the
	// final record and the end of the stream arrive back to back. Every record
	// written before the exit must be delivered before the end event.
	exitRequest := create
	exitRequest.Name, exitRequest.Hostname = "exit", "exit.localhost"
	exitRequest.Command = []string{"/bin/sh", "-c", `nginx -g "daemon off;" & sleep 3; nginx -s quit; wait; echo "final-stdout"; echo "final-stderr" >&2`}
	_, data = request(owner, http.MethodPost, collectionPath, "exit-logs", exitRequest, http.StatusCreated)
	var exited apigen.Container
	if err := json.Unmarshal(data, &exited); err != nil {
		t.Fatal(err)
	}
	exitPath := collectionPath + "/" + exited.Id.String() + "/logs/stream"
	exitResponse, exitCancel := openFollow(viewer, exitPath, "?tail=100")
	exitReader := bufio.NewReader(exitResponse.Body)
	finalMarkers := map[string]bool{}
	var lastExitLog sseLogPayload
	exitDeadline := time.Now().Add(30 * time.Second)
	for {
		event := readSSEEvent(t, exitReader, time.Until(exitDeadline))
		if event.Event == "log" {
			lastExitLog = decodeSSELog(t, event)
			switch strings.TrimSpace(lastExitLog.Message) {
			case "final-stdout", "final-stderr":
				finalMarkers[strings.TrimSpace(lastExitLog.Message)] = true
			}
			continue
		}
		if event.Event != "end" {
			t.Fatalf("followed stream terminal event = %q (data %s), want end", event.Event, event.Data)
		}
		var end sseEndPayload
		if err := json.Unmarshal(event.Data, &end); err != nil {
			t.Fatal(err)
		}
		if end.Reason != "container_stopped" {
			t.Fatalf("followed stream end reason = %q, want container_stopped", end.Reason)
		}
		break
	}
	if !finalMarkers["final-stdout"] || !finalMarkers["final-stderr"] {
		t.Fatalf("followed stream dropped records written before EOF: %v (last record %+v)", finalMarkers, lastExitLog)
	}
	// The container has exited, so the snapshot of the same window returns the
	// last record Docker stored. It must be the last record the followed stream
	// delivered before the end event.
	_, snapshotData := request(viewer, http.MethodGet, collectionPath+"/"+exited.Id.String()+"/logs?tail=1", "", nil, http.StatusOK)
	var snapshot apigen.ContainerLogs
	if err := json.Unmarshal(snapshotData, &snapshot); err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Entries) != 1 {
		t.Fatalf("snapshot after exit returned %d records, want the last one", len(snapshot.Entries))
	}
	if got := snapshot.Entries[0]; string(got.Stream) != lastExitLog.Stream || got.Message != lastExitLog.Message {
		t.Fatalf("last followed record = %+v, want the last stored record %+v", lastExitLog, got)
	}
	exitResponse.Body.Close()
	exitCancel()
	logConnections.waitForOpenConnections(t, 0)
}

// logConnectionCounter counts open followed Docker log connections. A test can
// observe that a disconnected client released the Docker stream instead of
// leaving the Engine connection open.
type logConnectionCounter struct {
	base http.RoundTripper
	open atomic.Int64
}

func (c *logConnectionCounter) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := c.base.RoundTrip(request)
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(request.URL.Path, "/logs") || request.URL.Query().Get("follow") != "1" {
		return response, nil
	}
	c.open.Add(1)
	response.Body = &countedLogBody{ReadCloser: response.Body, counter: c}
	return response, nil
}

type countedLogBody struct {
	io.ReadCloser
	counter *logConnectionCounter
	once    sync.Once
}

func (b *countedLogBody) Close() error {
	b.once.Do(func() { b.counter.open.Add(-1) })
	return b.ReadCloser.Close()
}

// waitForOpenConnections polls until the expected number of followed log
// connections is open.
func (c *logConnectionCounter) waitForOpenConnections(t *testing.T, want int64) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		if got := c.open.Load(); got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("followed Docker log connections = %d, want %d", c.open.Load(), want)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// newCountingDockerClient creates a Docker client that reuses the configured
// daemon dialer and counts followed log connections.
func newCountingDockerClient(t *testing.T) (*client.Client, *logConnectionCounter) {
	t.Helper()
	base, err := client.New(client.FromEnv)
	if err != nil {
		t.Fatal(err)
	}
	dialer := base.Dialer()
	transport := &logConnectionCounter{base: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer(ctx)
		},
	}}
	tracked, err := client.New(client.FromEnv, client.WithHTTPClient(&http.Client{Transport: transport}), client.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		transport.base.(*http.Transport).CloseIdleConnections()
		_ = base.Close()
	})
	return tracked, transport
}

// sseEvent is one decoded Server-Sent Events frame. Comment-only frames used
// for keep-alive are not returned.
type sseEvent struct {
	Event string
	Data  []byte
}

type sseLogPayload struct {
	Stream    string `json:"stream"`
	Message   string `json:"message"`
	Truncated bool   `json:"truncated"`
}

type sseEndPayload struct {
	Reason string `json:"reason"`
}

// readSSEEvent reads the next event with a data payload. A read that does not
// produce an event before the deadline fails the test.
func readSSEEvent(t *testing.T, reader *bufio.Reader, timeout time.Duration) sseEvent {
	t.Helper()
	type result struct {
		event sseEvent
		err   error
	}
	done := make(chan result, 1)
	go func() {
		event, err := parseSSEEvent(reader)
		done <- result{event: event, err: err}
	}()
	select {
	case value := <-done:
		if value.err != nil {
			t.Fatalf("read container log stream: %v", value.err)
		}
		return value.event
	case <-time.After(timeout):
		t.Fatalf("container log stream produced no event within %s", timeout)
		return sseEvent{}
	}
}

func parseSSEEvent(reader *bufio.Reader) (sseEvent, error) {
	var event sseEvent
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return sseEvent{}, err
		}
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		switch {
		case line == "":
			if event.Event == "" {
				continue
			}
			return event, nil
		case strings.HasPrefix(line, ":"):
			continue
		case strings.HasPrefix(line, "event: "):
			event.Event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			event.Data = append(event.Data, []byte(strings.TrimPrefix(line, "data: "))...)
		default:
			return sseEvent{}, fmt.Errorf("unexpected SSE line %q", line)
		}
	}
}

func decodeSSELog(t *testing.T, event sseEvent) sseLogPayload {
	t.Helper()
	if event.Event != "log" {
		t.Fatalf("SSE event = %q, want log (data %s)", event.Event, event.Data)
	}
	var payload sseLogPayload
	if err := json.Unmarshal(event.Data, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Stream != "stdout" && payload.Stream != "stderr" {
		t.Fatalf("log stream = %q, want stdout or stderr", payload.Stream)
	}
	return payload
}
