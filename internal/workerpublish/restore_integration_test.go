//go:build integration

package workerpublish_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/google/uuid"
	"github.com/moby/moby/client"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/capacity"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/controlplane"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/gateway"
	"github.com/wendaining/cloudlet/internal/routes"
	"github.com/wendaining/cloudlet/internal/workerpublish"
	sharedclient "github.com/wendaining/cloudlet/pkg/client"
)

func TestWorkerDeploymentRestoreHTTP(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	store, docker := openWorkerIntegrationRuntime(t, ctx)
	configuration := config.WorkerRuntime{
		Directory:             t.TempDir(),
		HostID:                "restore-" + uuid.NewString(),
		HostBudget:            config.ResourceBudget{CPUMillis: 16000, MemoryBytes: 8 << 30, Instances: 16},
		ProjectQuota:          config.ResourceBudget{CPUMillis: 12000, MemoryBytes: 6 << 30, Instances: 12},
		ServiceGatewayAddress: freeServiceGatewayAddress(t),
	}
	secretSum := sha256.Sum256([]byte("worker-restore-integration-secret"))
	secretKey := secretSum[:]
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
	handler, closeSessions, err := controlplane.NewHandlerWithMCPAndWorkers(store, nil, nil, cfg, slog.Default(), "http://"+server.Listener.Addr().String(), publication, nil)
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

	const password = "worker-restore-integration-password"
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
		browser := &http.Client{Jar: jar, Timeout: 70 * time.Second}
		body, err := json.Marshal(apigen.LoginRequest{Email: email, Password: password})
		if err != nil {
			t.Fatal(err)
		}
		response, err := browser.Post(server.URL+"/api/v1/auth/login", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("login: %d", response.StatusCode)
		}
		return browser, user
	}
	owner, ownerUser := login("restore-owner@cloudlet.local")
	viewer, viewerUser := login("restore-viewer@cloudlet.local")
	outsider, outsiderUser := login("restore-outsider@cloudlet.local")
	project, err := store.CreateProject(ctx, ownerUser.ID, "Worker restore")
	if err != nil {
		t.Fatal(err)
	}
	otherProject, err := store.CreateProject(ctx, outsiderUser.ID, "Other restore project")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertProjectMember(ctx, project.ID, viewerUser.ID, "viewer"); err != nil {
		t.Fatal(err)
	}

	request := func(t *testing.T, browser *http.Client, method, path, key string, body any, expected int) (http.Header, []byte) {
		t.Helper()
		var reader io.Reader
		if body != nil {
			data, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			reader = bytes.NewReader(data)
		}
		req, err := http.NewRequestWithContext(ctx, method, server.URL+path, reader)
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
		if err != nil || response.StatusCode != expected {
			t.Fatalf("%s %s: status=%d body=%s error=%v", method, path, response.StatusCode, data, err)
		}
		return response.Header, data
	}
	deployPath := func(projectID, name string) string {
		return "/api/v1/projects/" + projectID + "/workers/" + name + "/deployments"
	}
	deploymentPath := func(projectID string, id uuid.UUID) string {
		return "/api/v1/projects/" + projectID + "/worker-deployments/" + id.String()
	}
	restorePath := func(projectID string, id uuid.UUID) string {
		return deploymentPath(projectID, id) + "/restore"
	}
	decode := func(data []byte) apigen.WorkerDeployment {
		return decodeWorkerMetadata(t, data)
	}
	publicBody := func(t *testing.T, host string) string {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, public.URL+"/", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		response, err := public.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != http.StatusOK {
			t.Fatalf("public request for %s: status=%d body=%s error=%v", host, response.StatusCode, data, err)
		}
		return string(data)
	}
	reservations, err := capacity.NewStore(store.DB)
	if err != nil {
		t.Fatal(err)
	}
	projectUUID := uuid.MustParse(project.ID)
	assertCapacity := func(t *testing.T, want int64) {
		t.Helper()
		usage, err := reservations.Usage(ctx, configuration.HostID, projectUUID)
		if err != nil {
			t.Fatal(err)
		}
		if usage.ProjectUsed.Instances != want {
			t.Fatalf("project used instances = %d, want %d", usage.ProjectUsed.Instances, want)
		}
	}
	executionCount := func(t *testing.T, name string) int64 {
		t.Helper()
		var count int64
		if err := store.DB.Table("worker_executions").
			Joins("JOIN workers ON workers.id = worker_executions.worker_id").
			Where("workers.project_id = ? AND workers.name = ?", project.ID, name).
			Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		return count
	}

	const mainHost = "restore.localhost"
	secret, err := store.CreateProjectSecretVersion(ctx, project.ID, "TOKEN", "secret-a", secretKey)
	if err != nil {
		t.Fatal(err)
	}
	moduleA := `export default { fetch(request, env) { return new Response("A:" + env.MESSAGE + ":" + env.TOKEN); } };`
	requestA := workerpublish.Request{
		Module: moduleA, CompatibilityDate: "2026-10-12", Hostname: mainHost,
		Environment: map[string]string{"MESSAGE": "alpha"},
		Secrets:     []workerpublish.SecretBinding{{Name: "TOKEN", SecretVersionID: secret.ID}},
	}
	_, data := request(t, owner, http.MethodPost, deployPath(project.ID, "restore"), "restore-a", requestA, http.StatusCreated)
	versionA := decode(data)
	requestB := workerpublish.Request{
		Module:            `export default { fetch() { return new Response("B"); } };`,
		CompatibilityDate: "2026-10-12", Hostname: mainHost, Stage: true,
	}
	_, data = request(t, owner, http.MethodPost, deployPath(project.ID, "restore"), "restore-b", requestB, http.StatusCreated)
	versionB := decode(data)
	request(t, owner, http.MethodPost, deploymentPath(project.ID, versionB.Id)+"/activate", "", nil, http.StatusOK)
	if got := publicBody(t, mainHost); got != "B" {
		t.Fatalf("active version B returned %q", got)
	}
	var restoredVersion apigen.WorkerDeployment

	t.Run("restore historical version and switch traffic", func(t *testing.T) {
		headers, data := request(t, owner, http.MethodPost, restorePath(project.ID, versionA.Id), "restore-a-first", nil, http.StatusCreated)
		restored := decode(data)
		restoredVersion = restored
		if headers.Get("Location") != deploymentPath(project.ID, restored.Id) {
			t.Fatalf("restore Location = %q", headers.Get("Location"))
		}
		if restored.Id == versionA.Id || restored.Id == versionB.Id || restored.State != "active" || restored.OperationOutcome != "succeeded" {
			t.Fatalf("restored deployment = %+v", restored)
		}
		if restored.WorkerId != versionA.WorkerId || restored.Hostname != mainHost ||
			restored.ArtifactDigest != versionA.ArtifactDigest || restored.ConfigDigest != versionA.ConfigDigest ||
			len(restored.Secrets) != 1 || restored.Secrets[0].Name != "TOKEN" || restored.Secrets[0].SecretVersionId.String() != secret.ID {
			t.Fatalf("restored deployment did not preserve version A: %+v", restored)
		}
		if got := publicBody(t, mainHost); got != "A:alpha:secret-a" {
			t.Fatalf("restored public response = %q", got)
		}
		if _, err := docker.ContainerInspect(ctx, versionB.ContainerId, client.ContainerInspectOptions{}); !cerrdefs.IsNotFound(err) {
			t.Fatalf("previous active container %s still exists: %v", versionB.ContainerId, err)
		}
		assertCapacity(t, 1)
		var page apigen.WorkerDeploymentPage
		_, data = request(t, owner, http.MethodGet, deployPath(project.ID, "restore")+"?limit=10", "", nil, http.StatusOK)
		if err := json.Unmarshal(data, &page); err != nil {
			t.Fatal(err)
		}
		if page.ActiveDeploymentId == nil || *page.ActiveDeploymentId != restored.Id {
			t.Fatalf("history active deployment = %v, want %s", page.ActiveDeploymentId, restored.Id)
		}
		alphaDigest := fmt.Sprintf("%x", sha256.Sum256([]byte("alpha")))
		if err := os.Remove(filepath.Join(configuration.Directory, alphaDigest)); err != nil {
			t.Fatal(err)
		}
		_, replayedData := request(t, owner, http.MethodPost, restorePath(project.ID, versionA.Id), "restore-a-first", nil, http.StatusOK)
		replayed := decode(replayedData)
		if replayed.Id != restored.Id || replayed.OperationId != restored.OperationId {
			t.Fatalf("restored replay changed deployment: %+v", replayed)
		}
		if executionCount(t, "restore") != 3 {
			t.Fatalf("restore replay created another execution: %d", executionCount(t, "restore"))
		}
	})

	t.Run("restore permissions and state conflicts", func(t *testing.T) {
		request(t, viewer, http.MethodPost, restorePath(project.ID, versionA.Id), "viewer-restore", nil, http.StatusForbidden)
		request(t, outsider, http.MethodPost, restorePath(project.ID, versionA.Id), "outsider-restore", nil, http.StatusNotFound)
		request(t, outsider, http.MethodPost, restorePath(otherProject.ID, versionA.Id), "other-project-restore", nil, http.StatusNotFound)
		request(t, &http.Client{}, http.MethodPost, restorePath(project.ID, versionA.Id), "anonymous-restore", nil, http.StatusUnauthorized)
		request(t, owner, http.MethodPost, restorePath(project.ID, versionA.Id), "", nil, http.StatusBadRequest)
		request(t, owner, http.MethodPost, restorePath(project.ID, versionA.Id), "restore-a-first", nil, http.StatusOK)
		request(t, owner, http.MethodPost, restorePath(project.ID, versionB.Id), "restore-a-first", nil, http.StatusConflict)
		request(t, owner, http.MethodPost, restorePath(project.ID, restoredVersion.Id), "restore-active", nil, http.StatusConflict)
	})

	t.Run("missing binding rejects restore and keeps active version", func(t *testing.T) {
		const host = "broken-binding.localhost"
		const environmentValue = "binding-value-to-remove"
		requestX := workerpublish.Request{
			Module:            `export default { fetch(request, env) { return new Response("X:" + env.MESSAGE); } };`,
			CompatibilityDate: "2026-10-12", Hostname: host, Environment: map[string]string{"MESSAGE": environmentValue},
		}
		_, data := request(t, owner, http.MethodPost, deployPath(project.ID, "broken-binding"), "broken-binding-x", requestX, http.StatusCreated)
		versionX := decode(data)
		requestY := workerpublish.Request{
			Module:            `export default { fetch() { return new Response("Y"); } };`,
			CompatibilityDate: "2026-10-12", Hostname: host, Stage: true,
		}
		_, data = request(t, owner, http.MethodPost, deployPath(project.ID, "broken-binding"), "broken-binding-y", requestY, http.StatusCreated)
		versionY := decode(data)
		request(t, owner, http.MethodPost, deploymentPath(project.ID, versionY.Id)+"/activate", "", nil, http.StatusOK)
		if got := publicBody(t, host); got != "Y" {
			t.Fatalf("active version Y returned %q", got)
		}
		valueDigest := fmt.Sprintf("%x", sha256.Sum256([]byte(environmentValue)))
		if err := os.Remove(filepath.Join(configuration.Directory, valueDigest)); err != nil {
			t.Fatal(err)
		}
		before := executionCount(t, "broken-binding")
		request(t, owner, http.MethodPost, restorePath(project.ID, versionX.Id), "restore-broken", nil, http.StatusUnprocessableEntity)
		request(t, owner, http.MethodPost, restorePath(project.ID, versionX.Id), "restore-broken", nil, http.StatusUnprocessableEntity)
		if got := publicBody(t, host); got != "Y" {
			t.Fatalf("failed restore changed public response to %q", got)
		}
		if after := executionCount(t, "broken-binding"); after != before {
			t.Fatalf("failed restore created execution: count %d to %d", before, after)
		}
		var worker database.Worker
		if err := store.DB.Where("project_id = ? AND name = ?", project.ID, "broken-binding").Take(&worker).Error; err != nil {
			t.Fatal(err)
		}
		if worker.ActiveDeploymentID == nil || *worker.ActiveDeploymentID != versionY.Id {
			t.Fatalf("failed restore changed active deployment: %v", worker.ActiveDeploymentID)
		}
	})

	t.Run("missing secret binding rejects restore", func(t *testing.T) {
		const host = "broken-secret.localhost"
		secret2, err := store.CreateProjectSecretVersion(ctx, project.ID, "TOKEN_TWO", "secret-two", secretKey)
		if err != nil {
			t.Fatal(err)
		}
		requestX := workerpublish.Request{
			Module:            `export default { fetch(request, env) { return new Response(env.TOKEN_TWO); } };`,
			CompatibilityDate: "2026-10-12", Hostname: host,
			Secrets: []workerpublish.SecretBinding{{Name: "TOKEN_TWO", SecretVersionID: secret2.ID}},
		}
		_, data := request(t, owner, http.MethodPost, deployPath(project.ID, "broken-secret"), "broken-secret-x", requestX, http.StatusCreated)
		versionX := decode(data)
		requestY := workerpublish.Request{
			Module:            `export default { fetch() { return new Response("secret-Y"); } };`,
			CompatibilityDate: "2026-10-12", Hostname: host, Stage: true,
		}
		_, data = request(t, owner, http.MethodPost, deployPath(project.ID, "broken-secret"), "broken-secret-y", requestY, http.StatusCreated)
		versionY := decode(data)
		request(t, owner, http.MethodPost, deploymentPath(project.ID, versionY.Id)+"/activate", "", nil, http.StatusOK)
		if err := store.DB.Exec("DELETE FROM worker_deployment_secrets WHERE deployment_id = ?", versionX.Id).Error; err != nil {
			t.Fatal(err)
		}
		if err := store.DB.Exec("DELETE FROM project_secret_versions WHERE id = ?", secret2.ID).Error; err != nil {
			t.Fatal(err)
		}
		request(t, owner, http.MethodPost, restorePath(project.ID, versionX.Id), "restore-missing-secret", nil, http.StatusUnprocessableEntity)
		if got := publicBody(t, host); got != "secret-Y" {
			t.Fatalf("failed secret restore changed public response to %q", got)
		}
	})

	t.Run("legacy deployment without manifest restores when config matches", func(t *testing.T) {
		const host = "legacy-restore.localhost"
		requestX := workerpublish.Request{
			Module:            `export default { fetch() { return new Response("legacy-X"); } };`,
			CompatibilityDate: "2026-10-12", Hostname: host,
		}
		_, data := request(t, owner, http.MethodPost, deployPath(project.ID, "legacy-restore"), "legacy-x", requestX, http.StatusCreated)
		versionX := decode(data)
		if err := store.DB.Model(&database.WorkerDeployment{}).Where("id = ?", versionX.Id).Update("manifest_digest", "").Error; err != nil {
			t.Fatal(err)
		}
		requestY := workerpublish.Request{
			Module:            `export default { fetch() { return new Response("legacy-Y"); } };`,
			CompatibilityDate: "2026-10-12", Hostname: host, Stage: true,
		}
		_, data = request(t, owner, http.MethodPost, deployPath(project.ID, "legacy-restore"), "legacy-y", requestY, http.StatusCreated)
		versionY := decode(data)
		request(t, owner, http.MethodPost, deploymentPath(project.ID, versionY.Id)+"/activate", "", nil, http.StatusOK)
		_, data = request(t, owner, http.MethodPost, restorePath(project.ID, versionX.Id), "restore-legacy-x", nil, http.StatusCreated)
		restored := decode(data)
		if restored.State != "active" || restored.ArtifactDigest != versionX.ArtifactDigest {
			t.Fatalf("legacy restore result = %+v", restored)
		}
		if got := publicBody(t, host); got != "legacy-X" {
			t.Fatalf("legacy restored response = %q", got)
		}
	})

	t.Run("shared client restores and reuses operation", func(t *testing.T) {
		const host = "client-restore.localhost"
		requestX := workerpublish.Request{
			Module:            `export default { fetch() { return new Response("client-X"); } };`,
			CompatibilityDate: "2026-10-12", Hostname: host,
		}
		_, data := request(t, owner, http.MethodPost, deployPath(project.ID, "client-restore"), "client-x", requestX, http.StatusCreated)
		versionX := decode(data)
		requestY := workerpublish.Request{
			Module:            `export default { fetch() { return new Response("client-Y"); } };`,
			CompatibilityDate: "2026-10-12", Hostname: host, Stage: true,
		}
		_, data = request(t, owner, http.MethodPost, deployPath(project.ID, "client-restore"), "client-y", requestY, http.StatusCreated)
		versionY := decode(data)
		request(t, owner, http.MethodPost, deploymentPath(project.ID, versionY.Id)+"/activate", "", nil, http.StatusOK)
		api, err := sharedclient.New(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		apiURL, err := url.Parse(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		cookieRequest := &http.Request{Header: make(http.Header)}
		for _, cookie := range owner.Jar.Cookies(apiURL) {
			cookieRequest.AddCookie(cookie)
		}
		if err := api.SetSessionCookie(cookieRequest.Header.Get("Cookie")); err != nil {
			t.Fatal(err)
		}
		restored, err := api.RestoreWorkerDeployment(ctx, project.ID, versionX.Id.String(), "client-restore-key")
		if err != nil || restored.State != "active" {
			t.Fatalf("shared client restore: %+v %v", restored, err)
		}
		replayed, err := api.RestoreWorkerDeployment(ctx, project.ID, versionX.Id.String(), "client-restore-key")
		if err != nil || replayed.Id != restored.Id {
			t.Fatalf("shared client restore replay: %+v %v", replayed, err)
		}
	})
}
