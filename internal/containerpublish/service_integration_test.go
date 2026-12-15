//go:build integration

package containerpublish_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	cerrdefs "github.com/containerd/errdefs"
	"github.com/google/uuid"
	"github.com/moby/moby/client"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/capacity"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/containerpublish"
	"github.com/wendaining/cloudlet/internal/containers"
	"github.com/wendaining/cloudlet/internal/controlplane"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/gateway"
	"github.com/wendaining/cloudlet/internal/routes"
	"github.com/wendaining/cloudlet/internal/staticdeploy"
)

func dockerClock(t *testing.T, ctx context.Context, docker *client.Client) time.Time {
	t.Helper()
	info, err := docker.Info(ctx, client.InfoOptions{})
	if err != nil {
		t.Fatal(err)
	}
	now, err := time.Parse(time.RFC3339Nano, info.Info.SystemTime)
	if err != nil {
		t.Fatal(err)
	}
	return now.UTC()
}

func TestContainerPublicationHTTP(t *testing.T) {
	testContainerPublicationHTTP(t, "")
}

func TestContainerPostgresBindingHTTP(t *testing.T) {
	testContainerPublicationHTTP(t, "postgres")
}

func TestContainerS3BindingHTTP(t *testing.T) {
	testContainerPublicationHTTP(t, "s3")
}

func testContainerPublicationHTTP(t *testing.T, bindingKind string) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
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
		postgres.WithPassword("container-integration-password"),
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
	docker, err := client.New(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatal(err)
	}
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
		for _, execution := range executions {
			if execution.DockerContainerID == "" {
				continue
			}
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
			_, err := docker.ContainerRemove(cleanupCtx, execution.DockerContainerID, client.ContainerRemoveOptions{Force: true})
			cleanupCancel()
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
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
			_, err := docker.VolumeRemove(cleanupCtx, volume, client.VolumeRemoveOptions{Force: true})
			cleanupCancel()
			if err != nil && !cerrdefs.IsNotFound(err) {
				t.Error(err)
			}
		}
		var projects []string
		if err := store.DB.Model(&database.Project{}).Pluck("id", &projects).Error; err != nil {
			t.Error(err)
			return
		}
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		adapter, err := containers.New(cleanupCtx, docker)
		if err != nil {
			t.Error(err)
			return
		}
		for _, project := range projects {
			err := adapter.RemoveNetwork(cleanupCtx, containers.NetworkSpec{Environment: "container-test", Project: project})
			if err != nil && !errors.Is(err, containers.ErrNetworkNotFound) {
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
	sites, err := staticdeploy.New(store, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := sites.Close(); err != nil {
			t.Error(err)
		}
	})
	publisher, err := routes.NewPublisherWithSites(store, front, sites.Handler)
	if err != nil {
		t.Fatal(err)
	}
	configuration := config.ContainerRuntime{
		HostID:       "container-" + uuid.NewString(),
		HostBudget:   config.ResourceBudget{CPUMillis: 4000, MemoryBytes: 4 << 30, Instances: 4},
		ProjectQuota: config.ResourceBudget{CPUMillis: 4000, MemoryBytes: 4 << 30, Instances: 4},
	}
	service, err := containerpublish.NewService(ctx, store, docker, publisher, configuration, "container-test", make([]byte, 32), slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := service.Close(); err != nil {
			t.Error(err)
		}
	})
	if duplicate, err := containerpublish.NewService(ctx, store, docker, publisher, configuration, "container-test", make([]byte, 32), slog.Default()); err == nil {
		duplicate.Close()
		t.Fatal("second container controller accepted")
	}
	public := httptest.NewServer(front)
	api := httptest.NewUnstartedServer(nil)
	cfg := config.Config{Instance: "container-test", PublicOrigin: "http://localhost", GatewayAddress: public.Listener.Addr().String()}
	handler, closeSessions, err := controlplane.NewHandlerWithMCPWorkersAndContainers(store, sites, nil, cfg, slog.Default(), "http://"+api.Listener.Addr().String(), nil, publisher, service)
	if err != nil {
		t.Fatal(err)
	}
	api.Config.Handler = handler
	api.Start()
	t.Cleanup(func() {
		api.Close()
		public.Close()
		closeSessions()
	})

	const password = "container-integration-account-password"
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
	owner, ownerUser := login("container-owner@cloudlet.local")
	viewer, viewerUser := login("container-viewer@cloudlet.local")
	developer, developerUser := login("container-developer@cloudlet.local")
	outsider, outsiderUser := login("container-outsider@cloudlet.local")
	project, err := store.CreateProject(ctx, ownerUser.ID, "Container integration")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertProjectMember(ctx, project.ID, viewerUser.ID, "viewer"); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertProjectMember(ctx, project.ID, developerUser.ID, "developer"); err != nil {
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
	decode := func(data []byte) apigen.Container {
		t.Helper()
		var value apigen.Container
		if err := json.Unmarshal(data, &value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	collectionPath := func(projectID string) string {
		return "/api/v1/projects/" + projectID + "/containers"
	}
	itemPath := func(projectID string, id uuid.UUID) string {
		return collectionPath(projectID) + "/" + id.String()
	}
	runInContainer := func(id, command string) string {
		t.Helper()
		output, err := exec.CommandContext(ctx, "docker", "exec", id, "sh", "-c", command).CombinedOutput()
		if err != nil {
			t.Fatalf("docker exec %s: %v\n%s", id, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	volumeExists := func(name string) bool {
		t.Helper()
		if _, err := docker.VolumeInspect(ctx, name, client.VolumeInspectOptions{}); err == nil {
			return true
		} else if !cerrdefs.IsNotFound(err) {
			t.Fatal(err)
		}
		return false
	}

	path := collectionPath(project.ID)
	if bindingKind == "s3" {
		sameProject := projectFixtureNetwork(t, ctx, docker, "container-test", project.ID)
		endpoint, ca, admin := integrationS3(t, ctx, sameProject)
		appURL := serveS3TestApp(t, ctx, images.ContainerHTTP, sameProject)
		secret, err := json.Marshal(map[string]string{"access_key_id": s3AccessKey, "secret_access_key": s3SecretKey})
		if err != nil {
			t.Fatal(err)
		}
		seed := func(projectID, name string) uuid.UUID {
			t.Helper()
			version, err := store.CreateProjectSecretVersion(ctx, projectID, "APP_S3", string(secret), make([]byte, 32))
			if err != nil {
				t.Fatal(err)
			}
			id := uuid.MustParse(version.ID)
			created, err := store.CreateS3Binding(ctx, database.S3Binding{
				ProjectID: projectID, Name: name, Endpoint: endpoint, Region: "us-east-1",
				Bucket: s3AllowedBucket, SecretVersionID: id, VerifiedAt: time.Now(),
			})
			if err != nil || !created {
				t.Fatalf("seed S3 binding: created=%t error=%v", created, err)
			}
			return id
		}
		name := "assets"
		versionID := seed(project.ID, name)
		foreign, err := store.CreateProject(ctx, outsiderUser.ID, "Foreign S3 binding")
		if err != nil {
			t.Fatal(err)
		}
		foreignName := "foreign-assets"
		seed(foreign.ID, foreignName)
		app := containerpublish.Request{
			Name: "s3-app", Image: images.ContainerHTTP, Port: 8080, Hostname: "s3-app.localhost",
			User: "101:101", CPUMillis: 500, MemoryBytes: 128 << 20, S3Binding: &name,
			Command: []string{"/bin/sh", "-ec", `wget -q -O /tmp/s3app "$FIXTURE_BINARY"; chmod 700 /tmp/s3app; exec /tmp/s3app`},
			Env:     []string{"FIXTURE_BINARY=" + appURL, "FIXTURE_CA=" + ca, "FIXTURE_DENIED_BUCKET=" + s3DeniedBucket},
		}
		unauthorized := app
		unauthorized.S3Binding = &foreignName
		request(owner, http.MethodPost, path, "unknown-s3-binding", unauthorized, http.StatusNotFound)
		request(developer, http.MethodPost, path, "developer-s3-binding", app, http.StatusForbidden)
		_, data := request(owner, http.MethodPost, path, "create-s3-app", app, http.StatusCreated)
		bound := decode(data)
		assertSource := func(body []byte, want uuid.UUID) {
			t.Helper()
			value := decode(body)
			if value.S3Binding == nil || value.S3Binding.Name != name || value.S3Binding.SecretVersionId != want {
				t.Fatal("container lost S3 binding source metadata")
			}
			for _, key := range []string{s3AccessKey, s3SecretKey, s3RotatedAccessKey, s3RotatedSecretKey} {
				if bytes.Contains(body, []byte(key)) {
					t.Fatal("container management response leaked an S3 key")
				}
			}
		}
		assertSource(data, versionID)
		_, data = request(viewer, http.MethodGet, itemPath(project.ID, bound.Id), "", nil, http.StatusOK)
		assertSource(data, versionID)
		var env string
		if err := store.SQL.QueryRowContext(ctx, "SELECT env FROM container_executions WHERE id = $1", bound.ExecutionId).Scan(&env); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(env, s3AccessKey) || strings.Contains(env, s3SecretKey) {
			t.Fatal("stored execution environment contains an S3 key")
		}
		inspected, err := docker.ContainerInspect(ctx, bound.DockerContainerId, client.ContainerInspectOptions{})
		if err != nil {
			t.Fatal(err)
		}
		runtimeEnv := strings.Join(inspected.Container.Config.Env, "\n")
		if !slices.Contains(inspected.Container.Config.Env, "CLOUDLET_S3_CONFIG_FILE=/cloudlet-s3-config.json") ||
			strings.Contains(runtimeEnv, s3AccessKey) || strings.Contains(runtimeEnv, s3SecretKey) {
			t.Fatal("Docker environment did not keep credentials in the mounted file")
		}
		listed, err := admin.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String(s3AllowedBucket)})
		if err != nil || len(listed.Contents) != 1 || aws.ToString(listed.Contents[0].Key) != "uploaded-picture" {
			t.Fatalf("authorized object was not stored: %v", err)
		}
		listed, err = admin.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String(s3DeniedBucket)})
		if err != nil || len(listed.Contents) != 0 {
			t.Fatalf("foreign bucket contains unexpected objects: %v", err)
		}
		rotatedSecret, err := json.Marshal(map[string]string{"access_key_id": s3RotatedAccessKey, "secret_access_key": s3RotatedSecretKey})
		if err != nil {
			t.Fatal(err)
		}
		secretB, err := store.CreateProjectSecretVersion(ctx, project.ID, "APP_S3", string(rotatedSecret), make([]byte, 32))
		if err != nil {
			t.Fatal(err)
		}
		versionB := uuid.MustParse(secretB.ID)
		rotated, err := store.RotateS3BindingCredential(ctx, database.S3Binding{
			ProjectID: project.ID, Name: name, SecretVersionID: versionB, VerifiedAt: time.Now(),
		}, versionID)
		if err != nil || !rotated {
			t.Fatalf("rotate S3 binding: %t %v", rotated, err)
		}
		next := app
		next.Name, next.Hostname = "s3-app-b", "s3-app-b.localhost"
		_, data = request(owner, http.MethodPost, path, "create-rotated-s3-app", next, http.StatusCreated)
		second := decode(data)
		assertSource(data, versionB)
		_, data = request(viewer, http.MethodGet, itemPath(project.ID, bound.Id), "", nil, http.StatusOK)
		assertSource(data, versionID)
		var historical uuid.UUID
		if err := store.SQL.QueryRowContext(ctx, "SELECT s3_secret_version_id FROM container_executions WHERE id = $1", bound.ExecutionId).Scan(&historical); err != nil || historical != versionID {
			t.Fatalf("original execution lost its credential version: %s (%v)", historical, err)
		}
		request(owner, http.MethodDelete, itemPath(project.ID, second.Id), "delete-s3-b", nil, http.StatusNoContent)
		request(owner, http.MethodPost, itemPath(project.ID, bound.Id)+"/stop", "stop-s3", nil, http.StatusOK)
		_, data = request(owner, http.MethodPost, itemPath(project.ID, bound.Id)+"/restart", "restart-s3", nil, http.StatusOK)
		assertSource(data, versionID)
		request(owner, http.MethodDelete, itemPath(project.ID, bound.Id), "delete-s3", nil, http.StatusNoContent)
		return
	}
	if bindingKind == "postgres" {
		business, businessHost, ca := businessPostgres(t, ctx, images.Postgres, projectFixtureNetwork(t, ctx, docker, "container-test", project.ID))
		secretKey := make([]byte, 32)
		credentials, err := json.Marshal(map[string]string{"username": businessUser, "password": businessPassword})
		if err != nil {
			t.Fatal(err)
		}
		seedBinding := func(projectID, name string) uuid.UUID {
			t.Helper()
			secret, err := store.CreateProjectSecretVersion(ctx, projectID, "APP_DB", string(credentials), secretKey)
			if err != nil {
				t.Fatal(err)
			}
			version := uuid.MustParse(secret.ID)
			found, err := store.CreatePostgresBinding(ctx, database.PostgresBinding{
				ProjectID: projectID, Name: name, Host: businessHost, Port: 5432,
				Database: businessDatabase, SecretVersionID: version, VerifiedAt: time.Now(),
			})
			if err != nil || !found {
				t.Fatalf("seed real database binding: %t %v", found, err)
			}
			return version
		}
		foreignProject, err := store.CreateProject(ctx, outsiderUser.ID, "Foreign database binding")
		if err != nil {
			t.Fatal(err)
		}
		foreignBinding := "foreign-db"
		seedBinding(foreignProject.ID, foreignBinding)
		name := "business-db"
		version := seedBinding(project.ID, name)
		app := containerpublish.Request{
			Name: "business-app", Image: images.Postgres, Port: 8080, Hostname: "business-app.localhost",
			CPUMillis: 500, MemoryBytes: 128 << 20,
			Command: []string{"/bin/sh", "-ec", businessAppCommand},
			Env:     []string{"FIXTURE_CA=" + ca}, PostgresBinding: &name,
		}
		unauthorized := app
		unauthorized.PostgresBinding = &foreignBinding
		request(owner, http.MethodPost, path, "foreign-db-present", unauthorized, http.StatusNotFound)
		request(developer, http.MethodPost, path, "developer-bind", app, http.StatusForbidden)
		reservedEnv := app
		reservedEnv.Env = []string{"CLOUDLET_POSTGRES_URL_FILE=/somewhere"}
		request(owner, http.MethodPost, path, "env-file-override", reservedEnv, http.StatusBadRequest)
		assertBusinessResponse := func(hostname, want string) {
			t.Helper()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, public.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Host = hostname
			response, err := public.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			body, err := io.ReadAll(response.Body)
			if err != nil || response.StatusCode != http.StatusOK || string(body) != want {
				t.Fatalf("business app: HTTP %d, body %q, want %q, error %v", response.StatusCode, body, want, err)
			}
		}
		assertBinding := func(data []byte, want uuid.UUID) apigen.Container {
			t.Helper()
			value := decode(data)
			if value.PostgresBinding == nil || value.PostgresBinding.Name != name || value.PostgresBinding.SecretVersionId != want {
				t.Fatal("response did not retain the authorized binding and Secret version")
			}
			if bytes.Contains(data, []byte(businessPassword)) || bytes.Contains(data, []byte("rotated-test-password")) || bytes.Contains(data, []byte("postgres://")) {
				t.Fatal("container response includes connection credentials")
			}
			return value
		}
		_, data := request(owner, http.MethodPost, path, "create-business-app", app, http.StatusCreated)
		bound := assertBinding(data, version)
		_, data = request(viewer, http.MethodGet, itemPath(project.ID, bound.Id), "", nil, http.StatusOK)
		assertBinding(data, version)
		assertBusinessRows(t, ctx, business, 1)
		assertBusinessResponse(app.Hostname, "1")
		var onPlatform bool
		if err := store.SQL.QueryRowContext(ctx, "SELECT to_regclass('issue172_business_rows') IS NOT NULL").Scan(&onPlatform); err != nil || onPlatform {
			t.Fatalf("business table in platform database = %t: %v", onPlatform, err)
		}
		var storedEnvironment string
		if err := store.SQL.QueryRowContext(ctx, "SELECT env FROM container_executions WHERE id = $1", bound.ExecutionId).Scan(&storedEnvironment); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(storedEnvironment, businessPassword) || strings.Contains(storedEnvironment, "postgres://") {
			t.Fatal("platform stored credentials with the execution environment")
		}
		inspected, err := docker.ContainerInspect(ctx, bound.DockerContainerId, client.ContainerInspectOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(inspected.Container.Config.Env, "CLOUDLET_POSTGRES_URL_FILE=/cloudlet-postgres-url") {
			t.Fatal("container is missing the credential file reference")
		}
		if strings.Contains(strings.Join(inspected.Container.Config.Env, " "), businessPassword) {
			t.Fatal("Docker configuration contains the plaintext password")
		}
		request(developer, http.MethodPost, itemPath(project.ID, bound.Id)+"/stop", "stop-business", nil, http.StatusOK)
		for _, statement := range []string{
			"CREATE ROLE rotated_app LOGIN PASSWORD 'rotated-test-password'",
			"GRANT USAGE, CREATE ON SCHEMA public TO rotated_app",
			"GRANT SELECT, INSERT ON issue172_business_rows TO rotated_app",
			"GRANT USAGE ON SEQUENCE issue172_business_rows_id_seq TO rotated_app",
		} {
			if _, err := business.Exec(ctx, statement); err != nil {
				t.Fatal(err)
			}
		}
		newSecret, err := store.CreateProjectSecretVersion(ctx, project.ID, "APP_DB", `{"username":"rotated_app","password":"rotated-test-password"}`, secretKey)
		if err != nil {
			t.Fatal(err)
		}
		versionB := uuid.MustParse(newSecret.ID)
		rotated, err := store.RotatePostgresBindingCredential(ctx, database.PostgresBinding{
			ProjectID: project.ID, Name: name, SecretVersionID: versionB, VerifiedAt: time.Now(),
		}, version)
		if err != nil || !rotated {
			t.Fatalf("rotate PostgreSQL binding: %t %v", rotated, err)
		}
		_, data = request(developer, http.MethodPost, itemPath(project.ID, bound.Id)+"/restart", "restart-business", nil, http.StatusOK)
		restartedBinding := assertBinding(data, version)
		if restartedBinding.ExecutionId == bound.ExecutionId || restartedBinding.Generation != bound.Generation+1 {
			t.Fatal("restart did not create a new execution of the saved binding")
		}
		assertBusinessRows(t, ctx, business, 2)
		assertBusinessResponse(app.Hostname, "2")
		next := app
		next.Name, next.Hostname = "business-app-b", "business-app-b.localhost"
		_, data = request(owner, http.MethodPost, path, "create-rotated-business-app", next, http.StatusCreated)
		second := assertBinding(data, versionB)
		if _, err := business.Exec(ctx, "ALTER ROLE application NOLOGIN"); err != nil {
			t.Fatal(err)
		}
		request(owner, http.MethodPost, itemPath(project.ID, second.Id)+"/stop", "stop-business-b", nil, http.StatusOK)
		_, data = request(owner, http.MethodPost, itemPath(project.ID, second.Id)+"/restart", "restart-business-b", nil, http.StatusOK)
		assertBinding(data, versionB)
		assertBusinessRows(t, ctx, business, 4)
		assertBusinessResponse(next.Hostname, "4")
		_, data = request(viewer, http.MethodGet, itemPath(project.ID, bound.Id), "", nil, http.StatusOK)
		assertBinding(data, version)
		var historical uuid.UUID
		if err := store.SQL.QueryRowContext(ctx, "SELECT postgres_secret_version_id FROM container_executions WHERE id = $1", bound.ExecutionId).Scan(&historical); err != nil || historical != version {
			t.Fatalf("original execution lost its credential version: %s (%v)", historical, err)
		}
		request(owner, http.MethodDelete, itemPath(project.ID, second.Id), "delete-business-b", nil, http.StatusNoContent)
		request(owner, http.MethodDelete, itemPath(project.ID, bound.Id), "delete-business", nil, http.StatusNoContent)
		return
	}

	valid := containerpublish.Request{
		Name: "web", Image: images.ContainerHTTP, Port: 8080, Hostname: "container.localhost",
		CPUMillis: 500, MemoryBytes: 128 << 20, User: "101:101",
		Command:    []string{"/bin/sh", "-c", `(echo cloudlet-log-stdout-1; echo cloudlet-log-stderr-1 >&2; echo cloudlet-log-stdout-2; echo cloudlet-log-stderr-2 >&2); exec nginx -g "daemon off;"`},
		Env:        []string{"CLOUDLET_CONTAINER_TEST=1"},
		DataVolume: &containerpublish.DataVolumeRequest{MountPath: "/data", Directory: "state"},
	}
	request(viewer, http.MethodPost, path, "viewer", valid, http.StatusForbidden)
	request(outsider, http.MethodPost, path, "outsider", valid, http.StatusNotFound)
	request(&http.Client{Timeout: 10 * time.Second}, http.MethodPost, path, "anonymous", valid, http.StatusUnauthorized)
	request(owner, http.MethodPost, path, "", valid, http.StatusBadRequest)
	request(owner, http.MethodPost, path, "unknown-fields", map[string]any{
		"name": "unknown", "image": images.ContainerHTTP, "port": 8080, "hostname": "unknown.localhost",
		"cpu_millis": 500, "memory_bytes": 128 << 20, "volumes": []string{},
	}, http.StatusBadRequest)
	tagOnly := valid
	tagOnly.Image = "nginx:latest"
	request(owner, http.MethodPost, path, "tag-only", tagOnly, http.StatusBadRequest)
	rootUser := valid
	rootUser.User = "0"
	request(owner, http.MethodPost, path, "root-user", rootUser, http.StatusBadRequest)
	withPort := valid
	withPort.Hostname = "container.localhost:8080"
	request(owner, http.MethodPost, path, "host-port", withPort, http.StatusBadRequest)
	reservedHost := valid
	reservedHost.Name, reservedHost.Hostname = "reserved", "reserved.localhost"
	request(owner, http.MethodPost, path, "reserved-host", reservedHost, http.StatusBadRequest)

	headers, data := request(owner, http.MethodPost, path, "web-key", valid, http.StatusCreated)
	created := decode(data)
	if created.State != "active" || created.ExecutionState != "running" || created.OperationOutcome != "succeeded" {
		t.Fatalf("container state: %+v", created)
	}
	if created.DockerContainerId == "" || created.Target == "" || !strings.HasPrefix(created.Target, "http://127.0.0.1:") {
		t.Fatalf("container endpoint: %+v", created)
	}
	if want := itemPath(project.ID, created.Id); headers.Get("Location") != want {
		t.Errorf("Location = %q, want %q", headers.Get("Location"), want)
	}
	if digest := images.ContainerHTTP[strings.Index(images.ContainerHTTP, "@")+1:]; created.ImageDigest != digest {
		t.Errorf("image digest = %q, want %q", created.ImageDigest, digest)
	}
	if created.User != "101:101" || created.Pids != 256 || created.OpenFiles != 1024 {
		t.Fatalf("container limits: %+v", created)
	}
	if created.Env == nil || !slices.Equal(*created.Env, []string{"CLOUDLET_CONTAINER_TEST=1"}) {
		t.Fatalf("container environment: %+v", created.Env)
	}
	if created.DataVolume == nil || created.DataVolume.Name == "" || created.DataVolume.MountPath != "/data" || created.DataVolume.Directory != "state" {
		t.Fatalf("container data volume: %+v", created.DataVolume)
	}
	volume, err := docker.VolumeInspect(ctx, created.DataVolume.Name, client.VolumeInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if volume.Volume.Labels[containers.LabelProject] != project.ID || volume.Volume.Labels[containers.LabelResource] != created.Id.String() || volume.Volume.Labels[containers.LabelVolume] != "writable" {
		t.Fatalf("data volume labels: %+v", volume.Volume.Labels)
	}
	runInContainer(created.DockerContainerId, "printf cloudlet-volume > /data/state/note.txt")

	// 只读卷共享源容器的目录，不取得独占写入；读取方重启后仍可读取原数据。
	readerRequest := valid
	readerRequest.Name, readerRequest.Hostname = "reader", "reader.localhost"
	readerRequest.DataVolume = &containerpublish.DataVolumeRequest{
		MountPath: "/read", ReadOnly: true, SourceContainer: created.Name,
	}
	_, readerData := request(owner, http.MethodPost, path, "reader-key", readerRequest, http.StatusCreated)
	reader := decode(readerData)
	if reader.DataVolume == nil || !reader.DataVolume.ReadOnly || reader.DataVolume.SourceContainer == nil ||
		*reader.DataVolume.SourceContainer != created.Name {
		t.Fatalf("read-only volume response = %+v", reader.DataVolume)
	}
	if reader.DataVolume.Name != created.DataVolume.Name || reader.DataVolume.Directory != created.DataVolume.Directory {
		t.Fatalf("read-only volume identity = %+v, want %s/%s", reader.DataVolume, created.DataVolume.Name, created.DataVolume.Directory)
	}
	if got := runInContainer(reader.DockerContainerId, "cat /read/note.txt"); got != "cloudlet-volume" {
		t.Fatalf("read-only volume content = %q", got)
	}
	if output, err := exec.CommandContext(ctx, "docker", "exec", reader.DockerContainerId, "sh", "-c", "printf changed > /read/note.txt").CombinedOutput(); err == nil {
		t.Fatalf("write through read-only mount succeeded: %s", output)
	}
	if got := runInContainer(created.DockerContainerId, "cat /data/state/note.txt"); got != "cloudlet-volume" {
		t.Fatalf("read-only write changed the source volume: %q", got)
	}
	readerInspect, err := docker.ContainerInspect(ctx, reader.DockerContainerId, client.ContainerInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	readOnlyMount := false
	for _, dataMount := range readerInspect.Container.Mounts {
		if dataMount.Destination == "/read" {
			readOnlyMount = !dataMount.RW
		}
	}
	if !readOnlyMount {
		t.Fatalf("read-only volume mount is not read-only: %+v", readerInspect.Container.Mounts)
	}

	missingSource := valid
	missingSource.Name, missingSource.Hostname = "missing-reader", "missing-reader.localhost"
	missingSource.DataVolume = &containerpublish.DataVolumeRequest{
		MountPath: "/read", ReadOnly: true, SourceContainer: "missing",
	}
	request(owner, http.MethodPost, path, "missing-reader", missingSource, http.StatusUnprocessableEntity)

	plainRequest := valid
	plainRequest.Name, plainRequest.Hostname = "plain", "plain.localhost"
	plainRequest.DataVolume = nil
	_, plainData := request(owner, http.MethodPost, path, "plain-key", plainRequest, http.StatusCreated)
	plain := decode(plainData)
	if plain.Target == "" || plain.Target == created.Target || plain.Target == reader.Target || created.Target == reader.Target {
		t.Fatalf("three services on port 8080 need distinct published endpoints: %q %q %q", created.Target, reader.Target, plain.Target)
	}
	collision := plainRequest
	collision.Name = "duplicate-endpoint"
	_, occupied := request(owner, http.MethodPost, path, "duplicate-endpoint", collision, http.StatusConflict)
	if !strings.Contains(string(occupied), database.ErrRouteConflict.Error()) {
		t.Fatalf("expected an explicit route conflict for %s: %s", collision.Hostname, occupied)
	}
	_, retained := request(viewer, http.MethodGet, itemPath(project.ID, plain.Id), "", nil, http.StatusOK)
	if saved := decode(retained); saved.Target != plain.Target || saved.ActualState == nil || *saved.ActualState != "running" {
		t.Fatalf("endpoint conflict disturbed the running service: %+v", saved)
	}
	t.Logf("distinct endpoints %s, %s, %s; duplicate hostname rejected with HTTP 409", created.Target, reader.Target, plain.Target)
	noVolumeSource := valid
	noVolumeSource.Name, noVolumeSource.Hostname = "no-volume-reader", "no-volume-reader.localhost"
	noVolumeSource.DataVolume = &containerpublish.DataVolumeRequest{
		MountPath: "/read", ReadOnly: true, SourceContainer: plain.Name,
	}
	request(owner, http.MethodPost, path, "no-volume-reader", noVolumeSource, http.StatusUnprocessableEntity)
	request(owner, http.MethodDelete, itemPath(project.ID, plain.Id), "delete-plain", nil, http.StatusNoContent)

	request(owner, http.MethodPost, itemPath(project.ID, reader.Id)+"/stop", "stop-reader", nil, http.StatusOK)
	_, readerData = request(owner, http.MethodPost, itemPath(project.ID, reader.Id)+"/restart", "restart-reader", nil, http.StatusOK)
	restartedReader := decode(readerData)
	if restartedReader.DataVolume == nil || !restartedReader.DataVolume.ReadOnly ||
		restartedReader.DataVolume.Name != created.DataVolume.Name {
		t.Fatalf("restarted read-only volume = %+v", restartedReader.DataVolume)
	}
	if got := runInContainer(restartedReader.DockerContainerId, "cat /read/note.txt"); got != "cloudlet-volume" {
		t.Fatalf("restarted read-only volume content = %q", got)
	}
	request(owner, http.MethodDelete, itemPath(project.ID, reader.Id), "delete-reader", nil, http.StatusNoContent)
	if !volumeExists(created.DataVolume.Name) {
		t.Fatal("deleting the read-only container removed the source volume")
	}

	inspect, err := docker.ContainerInspect(ctx, created.DockerContainerId, client.ContainerInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	projectNetwork := containers.NetworkSpec{Environment: "container-test", Project: project.ID}
	if got := string(inspect.Container.HostConfig.NetworkMode); got != projectNetwork.Name() {
		t.Fatalf("execution uses network %q, want project network %q", got, projectNetwork.Name())
	}
	if inspect.Container.State == nil || !inspect.Container.State.Running {
		t.Fatalf("container is not running: %+v", inspect.Container.State)
	}
	if inspect.Container.Config.User != "101:101" || inspect.Container.HostConfig.NanoCPUs != 500*1_000_000 || inspect.Container.HostConfig.Memory != 128<<20 {
		t.Fatalf("container limits: user=%q cpu=%d memory=%d", inspect.Container.Config.User, inspect.Container.HostConfig.NanoCPUs, inspect.Container.HostConfig.Memory)
	}
	if !slices.Contains(inspect.Container.Config.Env, "CLOUDLET_CONTAINER_TEST=1") {
		t.Fatalf("container environment: %v", inspect.Container.Config.Env)
	}
	labels := inspect.Container.Config.Labels
	if labels[containers.LabelProject] != project.ID || labels[containers.LabelResource] != created.Id.String() || labels[containers.LabelGeneration] != "1" {
		t.Fatalf("container labels: %+v", labels)
	}
	published := false
	for port, bindings := range inspect.Container.NetworkSettings.Ports {
		if port.Num() != 8080 || port.Proto() != "tcp" {
			continue
		}
		published = len(bindings) > 0
		for _, binding := range bindings {
			if !binding.HostIP.IsLoopback() {
				t.Errorf("published port is not loopback: %s", binding.HostIP)
			}
		}
	}
	if !published {
		t.Fatal("container port 8080/tcp was not published")
	}

	// 详情查询把已保存的配置、最近操作与 Docker 观测到的实际状态一起返回。
	_, detailBody := request(viewer, http.MethodGet, itemPath(project.ID, created.Id), "", nil, http.StatusOK)
	detail := decode(detailBody)
	if detail.ActualState == nil || *detail.ActualState != "running" {
		t.Fatalf("actual state of a running container = %v", detail.ActualState)
	}
	if detail.ExecutionState != "running" || detail.OperationId != created.OperationId || detail.OperationOutcome != "succeeded" {
		t.Fatalf("detail execution and operation = %+v", detail)
	}
	if detail.ImageDigest != created.ImageDigest || detail.CpuMillis != inspect.Container.HostConfig.NanoCPUs/1_000_000 ||
		detail.MemoryBytes != inspect.Container.HostConfig.Memory {
		t.Fatalf("detail configuration does not match docker inspect: %+v", detail)
	}
	if inspect.Container.HostConfig.PidsLimit == nil || detail.Pids != *inspect.Container.HostConfig.PidsLimit {
		t.Fatalf("detail process limit does not match docker inspect: %+v", detail)
	}
	var runningResources apigen.ProjectResources
	_, runningResBody := request(viewer, http.MethodGet, "/api/v1/projects/"+project.ID+"/resources", "", nil, http.StatusOK)
	if err := json.Unmarshal(runningResBody, &runningResources); err != nil {
		t.Fatal(err)
	}
	if len(runningResources.Containers) != 1 || runningResources.Containers[0].Id != created.Id ||
		runningResources.Containers[0].ActiveExecutionId == nil ||
		*runningResources.Containers[0].ActiveExecutionId != created.ExecutionId ||
		runningResources.Containers[0].DesiredState != "active" ||
		runningResources.Containers[0].ExecutionState != "running" ||
		runningResources.Containers[0].ActualState != "running" ||
		runningResources.Containers[0].OperationId != created.OperationId ||
		runningResources.Containers[0].OperationAction != "container.create:web" {
		t.Fatalf("running project resources = %+v", runningResources.Containers)
	}
	request(outsider, http.MethodGet, "/api/v1/projects/"+project.ID+"/resources", "", nil, http.StatusNotFound)

	publicClient := &http.Client{Timeout: 10 * time.Second}
	t.Cleanup(publicClient.CloseIdleConnections)
	getPublic := func(host string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, public.URL+"/", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		response, err := publicClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusOK || !strings.Contains(strings.ToLower(string(body)), "nginx") {
			t.Fatalf("public container: status=%d body=%s", response.StatusCode, body)
		}
	}
	getPublic("CONTAINER.localhost.:8081")
	publicStatus := func(host string) int {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, public.URL+"/", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		response, err := publicClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		return response.StatusCode
	}
	getPublicPath := func(path string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, public.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = "container.localhost"
		response, err := publicClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if _, err := io.Copy(io.Discard, response.Body); err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusOK {
			t.Fatalf("public request %s: status=%d", path, response.StatusCode)
		}
	}
	decodeLogs := func(data []byte) apigen.ContainerLogs {
		t.Helper()
		var value apigen.ContainerLogs
		if err := json.Unmarshal(data, &value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	logText := func(value apigen.ContainerLogs) string {
		var text strings.Builder
		for _, entry := range value.Entries {
			text.WriteString(entry.Message)
		}
		return text.String()
	}
	waitForAPILogs := func(path string, ready func(string) bool) string {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		var last string
		for {
			_, body := request(viewer, http.MethodGet, path, "", nil, http.StatusOK)
			last = logText(decodeLogs(body))
			if ready(last) {
				return last
			}
			if time.Now().After(deadline) {
				t.Fatalf("logs did not include expected content: %q", last)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	getPublicPath("/?tail=one")
	getPublicPath("/?tail=two")

	beforeSnapshot := dockerClock(t, ctx, docker)
	_, defaultLogsBody := request(viewer, http.MethodGet, itemPath(project.ID, created.Id)+"/logs", "", nil, http.StatusOK)
	afterSnapshot := dockerClock(t, ctx, docker)
	var defaultLogs apigen.ContainerLogs
	if err := json.Unmarshal(defaultLogsBody, &defaultLogs); err != nil {
		t.Fatal(err)
	}
	if defaultLogs.Tail != 200 {
		t.Fatalf("default logs tail = %d, want 200", defaultLogs.Tail)
	}
	if defaultLogs.Until.Before(beforeSnapshot) || defaultLogs.Until.After(afterSnapshot) ||
		defaultLogs.Until.Sub(defaultLogs.Since) != containers.DefaultLogWindow {
		t.Fatalf("snapshot window %s to %s, expected last %s ending between Docker times %s and %s", defaultLogs.Since, defaultLogs.Until, containers.DefaultLogWindow, beforeSnapshot, afterSnapshot)
	}
	logQuery := func(values url.Values) string {
		return itemPath(project.ID, created.Id) + "/logs?" + values.Encode()
	}
	logsPath := itemPath(project.ID, created.Id) + "/logs?tail=100"
	logsHeaders, logsBody := request(viewer, http.MethodGet, logsPath, "", nil, http.StatusOK)
	if got := logsHeaders.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("logs Cache-Control = %q, want no-store", got)
	}
	var logs apigen.ContainerLogs
	if err := json.Unmarshal(logsBody, &logs); err != nil {
		t.Fatal(err)
	}
	if logs.Tail != 100 || logs.Bytes <= 0 || len(logs.Entries) == 0 || logs.Truncated {
		t.Fatalf("container logs = %+v", logs)
	}
	if logs.Since.IsZero() || logs.Until.IsZero() || !logs.Since.Before(logs.Until) {
		t.Fatalf("container log window = %s .. %s", logs.Since, logs.Until)
	}
	logStreams := map[string]bool{}
	for _, entry := range logs.Entries {
		logStreams[string(entry.Stream)] = true
	}
	if !logStreams["stdout"] || !logStreams["stderr"] {
		t.Fatalf("log streams = %v, want stdout and stderr", logStreams)
	}
	messages := logText(logs)
	if logs.Bytes != int64(len(messages)) {
		t.Fatalf("log bytes = %d, text bytes = %d", logs.Bytes, len(messages))
	}
	for _, marker := range []string{"cloudlet-log-stdout-1", "cloudlet-log-stderr-1", "cloudlet-log-stdout-2", "cloudlet-log-stderr-2"} {
		if !strings.Contains(messages, marker) {
			t.Fatalf("container log messages do not contain %q: %q", marker, messages)
		}
	}
	waitForAPILogs(logQuery(url.Values{"tail": {"100"}}), func(text string) bool {
		return strings.Contains(text, "/?tail=one") && strings.Contains(text, "/?tail=two")
	})
	_, tailBody := request(viewer, http.MethodGet, logQuery(url.Values{"tail": {"2"}}), "", nil, http.StatusOK)
	tailLogs := decodeLogs(tailBody)
	tailText := logText(tailLogs)
	if tailLogs.Tail != 2 || strings.Count(tailText, "\n") != 2 {
		t.Fatalf("tail=2 logs = %+v, text = %q", tailLogs, tailText)
	}
	if !strings.Contains(tailText, "/?tail=one") || !strings.Contains(tailText, "/?tail=two") {
		t.Fatalf("tail=2 did not return the last two lines: %q", tailText)
	}
	if strings.Contains(tailText, "cloudlet-log-stdout-1") || strings.Contains(tailText, "cloudlet-log-stderr-1") {
		t.Fatalf("tail=2 returned older logs: %q", tailText)
	}

	sinceWindow := dockerClock(t, ctx, docker)
	getPublicPath("/?since-marker")
	sinceText := waitForAPILogs(logQuery(url.Values{
		"since": {sinceWindow.Format(time.RFC3339Nano)},
		"tail":  {"100"},
	}), func(text string) bool { return strings.Contains(text, "/?since-marker") })
	if strings.Contains(sinceText, "cloudlet-log-stdout-1") || strings.Contains(sinceText, "/?tail=one") {
		t.Fatalf("since filter returned older logs: %q", sinceText)
	}

	untilWindow := dockerClock(t, ctx, docker)
	getPublicPath("/?until-marker")
	waitForAPILogs(logQuery(url.Values{
		"since": {untilWindow.Add(-time.Minute).Format(time.RFC3339Nano)},
		"tail":  {"100"},
	}), func(text string) bool { return strings.Contains(text, "/?until-marker") })
	_, untilBody := request(viewer, http.MethodGet, logQuery(url.Values{
		"since": {untilWindow.Add(-time.Minute).Format(time.RFC3339Nano)},
		"until": {untilWindow.Format(time.RFC3339Nano)},
		"tail":  {"100"},
	}), "", nil, http.StatusOK)
	untilText := logText(decodeLogs(untilBody))
	if !strings.Contains(untilText, "/?since-marker") || strings.Contains(untilText, "/?until-marker") {
		t.Fatalf("until filter must keep the preceding request only: %q", untilText)
	}

	request(developer, http.MethodGet, logsPath, "", nil, http.StatusOK)
	request(outsider, http.MethodGet, logsPath, "", nil, http.StatusNotFound)
	request(&http.Client{Timeout: 10 * time.Second}, http.MethodGet, logsPath, "", nil, http.StatusUnauthorized)
	request(owner, http.MethodGet, collectionPath(project.ID)+"/not-a-uuid/logs", "", nil, http.StatusNotFound)
	request(owner, http.MethodGet, itemPath(project.ID, uuid.New())+"/logs", "", nil, http.StatusNotFound)
	foreignLogsProject, err := store.CreateProject(ctx, outsiderUser.ID, "Outsider logs")
	if err != nil {
		t.Fatal(err)
	}
	request(outsider, http.MethodGet, itemPath(foreignLogsProject.ID, created.Id)+"/logs", "", nil, http.StatusNotFound)
	logNow := dockerClock(t, ctx, docker)
	invalidLogQueries := map[string]url.Values{
		"zero end":          {"until": {time.Time{}.Format(time.RFC3339)}},
		"zero start":        {"since": {time.Time{}.Format(time.RFC3339)}},
		"zero tail":         {"tail": {"0"}},
		"tail too large":    {"tail": {"1001"}},
		"window too wide":   {"since": {logNow.Add(-2 * time.Hour).Format(time.RFC3339)}, "until": {logNow.Format(time.RFC3339)}},
		"since after until": {"since": {logNow.Format(time.RFC3339)}, "until": {logNow.Add(-time.Hour).Format(time.RFC3339)}},
		"until in future":   {"until": {logNow.Add(time.Hour).Format(time.RFC3339)}},
		"malformed since":   {"since": {"not-a-time"}},
		"malformed tail":    {"tail": {"many"}},
	}
	for name, values := range invalidLogQueries {
		t.Logf("invalid logs query: %s", name)
		request(owner, http.MethodGet, logQuery(values), "", nil, http.StatusBadRequest)
	}
	request(viewer, http.MethodGet, logQuery(url.Values{"tail": {"1"}}), "", nil, http.StatusOK)
	request(viewer, http.MethodGet, logQuery(url.Values{
		"since": {logNow.Add(-time.Minute).Format(time.RFC3339)},
		"until": {logNow.Format(time.RFC3339)},
		"tail":  {"1000"},
	}), "", nil, http.StatusOK)

	adapter, err := containers.New(ctx, docker)
	if err != nil {
		t.Fatal(err)
	}
	otherOwnership := containers.Ownership{Environment: "container-test", Project: uuid.NewString(), Resource: created.Id.String(), Generation: 1}
	if _, err := adapter.EnsureDataVolume(ctx, otherOwnership, containers.DataVolume{Name: created.DataVolume.Name, MountPath: "/data", Directory: "state"}); !errors.Is(err, containers.ErrNotOwned) {
		t.Fatalf("another ownership accepted the data volume: %v", err)
	}

	otherProject, err := store.CreateProject(ctx, outsiderUser.ID, "Isolated application")
	if err != nil {
		t.Fatal(err)
	}
	crossProject := valid
	crossProject.Name, crossProject.Hostname = "cross-reader", "cross-reader.localhost"
	crossProject.DataVolume = &containerpublish.DataVolumeRequest{
		MountPath: "/read", ReadOnly: true, SourceContainer: "web",
	}
	request(outsider, http.MethodPost, collectionPath(otherProject.ID), "cross-reader", crossProject, http.StatusUnprocessableEntity)
	otherRequest := valid
	otherRequest.Hostname = "isolated-container.localhost"
	_, data = request(outsider, http.MethodPost, collectionPath(otherProject.ID), "project-b", otherRequest, http.StatusCreated)
	otherContainer := decode(data)
	if otherContainer.DataVolume == nil || otherContainer.DataVolume.Name == created.DataVolume.Name {
		t.Fatal("separate projects share an application data volume")
	}
	runInContainer(otherContainer.DockerContainerId, "test ! -e /data/state/note.txt && printf other-project > /data/state/note.txt")
	otherReaderRequest := otherRequest
	otherReaderRequest.Name, otherReaderRequest.Hostname = "other-reader", "other-reader.localhost"
	otherReaderRequest.DataVolume = &containerpublish.DataVolumeRequest{
		MountPath: "/read", ReadOnly: true, SourceContainer: otherContainer.Name,
	}
	_, data = request(outsider, http.MethodPost, collectionPath(otherProject.ID), "other-reader", otherReaderRequest, http.StatusCreated)
	otherReader := decode(data)
	if got := runInContainer(otherReader.DockerContainerId, "cat /read/note.txt"); got != "other-project" {
		t.Fatalf("other project's read-only volume = %q, want its own data", got)
	}
	request(outsider, http.MethodDelete, itemPath(otherProject.ID, otherReader.Id), "delete-other-reader", nil, http.StatusNoContent)
	if got := runInContainer(created.DockerContainerId, "cat /data/state/note.txt"); got != "cloudlet-volume" {
		t.Fatalf("other project's write changed the original volume: %q", got)
	}
	request(owner, http.MethodGet, itemPath(otherProject.ID, otherContainer.Id), "", nil, http.StatusNotFound)
	request(outsider, http.MethodGet, itemPath(project.ID, created.Id), "", nil, http.StatusNotFound)
	otherNetwork := containers.NetworkSpec{Environment: "container-test", Project: otherProject.ID}
	otherInspect, err := docker.ContainerInspect(ctx, otherContainer.DockerContainerId, client.ContainerInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if string(otherInspect.Container.HostConfig.NetworkMode) != otherNetwork.Name() ||
		otherInspect.Container.NetworkSettings.Networks[projectNetwork.Name()] != nil {
		t.Fatalf("second application joined an unexpected network")
	}
	originalEndpoint := inspect.Container.NetworkSettings.Networks[projectNetwork.Name()]
	otherEndpoint := otherInspect.Container.NetworkSettings.Networks[otherNetwork.Name()]
	if originalEndpoint == nil || otherEndpoint == nil || !originalEndpoint.IPAddress.IsValid() || !otherEndpoint.IPAddress.IsValid() {
		t.Fatal("missing private project network addresses")
	}
	for _, check := range []struct {
		container, reachable, forbidden string
	}{
		{created.DockerContainerId, originalEndpoint.IPAddress.String(), otherEndpoint.IPAddress.String()},
		{otherContainer.DockerContainerId, otherEndpoint.IPAddress.String(), originalEndpoint.IPAddress.String()},
	} {
		runInContainer(check.container, "wget -T 2 -q -O /dev/null http://"+check.reachable+":8080/ && ! wget -T 2 -q -O /dev/null http://"+check.forbidden+":8080/")
	}
	getPublic(otherRequest.Hostname)
	// A stopped Docker container still references its project network.
	if _, err := docker.ContainerStop(ctx, otherContainer.DockerContainerId, client.ContainerStopOptions{}); err != nil {
		t.Fatal(err)
	}
	otherRuntimeOwnership := containers.Ownership{Environment: "container-test", Project: otherProject.ID, Resource: otherContainer.Id.String(), Generation: 1}
	if err := adapter.ReclaimProjectNetwork(ctx, otherRuntimeOwnership); err != nil {
		t.Fatal(err)
	}
	if _, found, err := adapter.FindNetwork(ctx, otherNetwork); err != nil || !found {
		t.Fatalf("reclaimed the network of a stopped container: found=%t (%v)", found, err)
	}
	request(outsider, http.MethodDelete, itemPath(otherProject.ID, otherContainer.Id), "delete-project-b", nil, http.StatusNoContent)
	if _, found, err := adapter.FindNetwork(ctx, otherNetwork); err != nil || found {
		t.Fatalf("last container deletion retained its project network: found=%t (%v)", found, err)
	}

	_, replay := request(developer, http.MethodPost, path, "web-key", valid, http.StatusOK)
	replayed := decode(replay)
	if replayed.Id != created.Id || replayed.DockerContainerId != created.DockerContainerId {
		t.Fatalf("idempotent replay changed the container: %+v", replayed)
	}
	var executionCount int64
	if err := store.DB.Model(&database.ContainerExecution{}).Where("container_id = ?", created.Id).Count(&executionCount).Error; err != nil {
		t.Fatal(err)
	}
	if executionCount != 1 {
		t.Fatalf("container executions = %d, want 1", executionCount)
	}
	_, nameConflictBody := request(owner, http.MethodPost, path, "web-other-key", valid, http.StatusConflict)
	_, replayNameConflictBody := request(owner, http.MethodPost, path, "web-other-key", valid, http.StatusConflict)
	if string(replayNameConflictBody) != string(nameConflictBody) || !strings.Contains(string(nameConflictBody), database.ErrContainerAlreadyActive.Error()) {
		t.Fatalf("idempotent name conflict replay = %s, want %s", replayNameConflictBody, nameConflictBody)
	}
	differentRequest := valid
	differentRequest.CPUMillis = 600
	request(owner, http.MethodPost, path, "web-key", differentRequest, http.StatusConflict)
	_, data = request(viewer, http.MethodGet, itemPath(project.ID, created.Id), "", nil, http.StatusOK)
	if decode(data).Id != created.Id {
		t.Fatal("viewer read returned a different container")
	}
	request(outsider, http.MethodGet, itemPath(project.ID, created.Id), "", nil, http.StatusNotFound)
	request(owner, http.MethodGet, collectionPath(project.ID)+"/not-a-uuid", "", nil, http.StatusNotFound)

	capacityStore, err := capacity.NewStore(store.DB)
	if err != nil {
		t.Fatal(err)
	}
	usage, err := capacityStore.ProjectUsage(ctx, uuid.MustParse(project.ID))
	if err != nil {
		t.Fatal(err)
	}
	if usage.Used != (capacity.Resources{CPUMillis: 500, MemoryBytes: 128 << 20, Instances: 1}) {
		t.Fatalf("project usage = %+v", usage.Used)
	}

	stopPath := itemPath(project.ID, created.Id) + "/stop"
	restartPath := itemPath(project.ID, created.Id) + "/restart"
	// 被拒绝的生命周期请求留下确定的失败操作，详情不会返回停在进行中的操作。
	_, restartConflictBody := request(owner, http.MethodPost, restartPath, "web-restart-rejected", nil, http.StatusConflict)
	_, rejectedBody := request(viewer, http.MethodGet, itemPath(project.ID, created.Id), "", nil, http.StatusOK)
	rejectedRestart := decode(rejectedBody)
	if rejectedRestart.OperationOutcome != "failed" || rejectedRestart.OperationId == created.OperationId {
		t.Fatalf("detail after a rejected restart = %+v", rejectedRestart)
	}
	_, replayBody := request(owner, http.MethodPost, restartPath, "web-restart-rejected", nil, http.StatusConflict)
	if string(replayBody) != string(restartConflictBody) {
		t.Fatalf("rejected restart replay = %s, want %s", replayBody, restartConflictBody)
	}
	request(viewer, http.MethodPost, stopPath, "viewer-stop", nil, http.StatusForbidden)
	request(outsider, http.MethodPost, stopPath, "outsider-stop", nil, http.StatusNotFound)
	request(owner, http.MethodPost, stopPath, "", nil, http.StatusBadRequest)
	_, data = request(owner, http.MethodPost, stopPath, "web-stop", nil, http.StatusOK)
	stopped := decode(data)
	if stopped.State != "stopped" || stopped.ExecutionState != "stopped" || stopped.Target != "" {
		t.Fatalf("stopped container: %+v", stopped)
	}
	if stopped.ActualState == nil || *stopped.ActualState != "absent" {
		t.Fatalf("stopped container actual state = %v", stopped.ActualState)
	}
	if stopped.OperationId == created.OperationId {
		t.Fatal("stop response reported the creation operation")
	}
	if status := publicStatus("container.localhost"); status != http.StatusNotFound {
		t.Fatalf("stopped container public status = %d", status)
	}
	if _, err := docker.ContainerInspect(ctx, created.DockerContainerId, client.ContainerInspectOptions{}); !cerrdefs.IsNotFound(err) {
		t.Fatalf("stopped container still exists: %v", err)
	}
	if !volumeExists(created.DataVolume.Name) {
		t.Fatal("stopping the container removed its data volume")
	}
	request(viewer, http.MethodGet, logsPath, "", nil, http.StatusConflict)
	usage, err = capacityStore.ProjectUsage(ctx, uuid.MustParse(project.ID))
	if err != nil {
		t.Fatal(err)
	}
	if usage.Used != (capacity.Resources{}) {
		t.Fatalf("stopped container retained capacity: %+v", usage.Used)
	}
	_, data = request(owner, http.MethodPost, stopPath, "web-stop", nil, http.StatusOK)
	if decode(data).State != "stopped" {
		t.Fatal("idempotent stop did not return the stopped state")
	}
	_, data = request(viewer, http.MethodGet, itemPath(project.ID, created.Id), "", nil, http.StatusOK)
	afterStop := decode(data)
	if afterStop.State != "stopped" {
		t.Fatal("stopped container is not readable")
	}
	var stoppedResources apigen.ProjectResources
	_, stoppedResBody := request(viewer, http.MethodGet, "/api/v1/projects/"+project.ID+"/resources", "", nil, http.StatusOK)
	if err := json.Unmarshal(stoppedResBody, &stoppedResources); err != nil {
		t.Fatal(err)
	}
	if len(stoppedResources.Containers) != 1 || stoppedResources.Containers[0].ActiveExecutionId != nil ||
		stoppedResources.Containers[0].DesiredState != "stopped" ||
		stoppedResources.Containers[0].ExecutionState != "stopped" ||
		stoppedResources.Containers[0].ActualState != "absent" ||
		stoppedResources.Containers[0].OperationId != stopped.OperationId ||
		stoppedResources.Containers[0].OperationAction != "container.stop:"+created.Id.String() {
		t.Fatalf("stopped project resources = %+v", stoppedResources.Containers)
	}
	if afterStop.OperationId != stopped.OperationId || afterStop.OperationOutcome != "succeeded" {
		t.Fatalf("detail after stop = %s/%s, want the stop operation", afterStop.OperationId, afterStop.OperationOutcome)
	}
	if afterStop.ActualState == nil || *afterStop.ActualState != "absent" {
		t.Fatalf("actual state after stop = %v", afterStop.ActualState)
	}
	differentVolume := valid
	differentVolume.DataVolume = &containerpublish.DataVolumeRequest{MountPath: "/other", Directory: "state"}
	request(owner, http.MethodPost, path, "web-volume-change", differentVolume, http.StatusConflict)
	// 被拒绝的创建尝试同样属于该容器，详情返回这条最新操作。
	_, data = request(viewer, http.MethodGet, itemPath(project.ID, created.Id), "", nil, http.StatusOK)
	if rejected := decode(data); rejected.State != "stopped" || rejected.OperationId == afterStop.OperationId || rejected.OperationOutcome != "failed" {
		t.Fatalf("detail after a rejected creation = %+v", rejected)
	}

	request(viewer, http.MethodPost, restartPath, "viewer-restart", nil, http.StatusForbidden)
	_, data = request(owner, http.MethodPost, restartPath, "web-restart", nil, http.StatusOK)
	restarted := decode(data)
	if restarted.State != "active" || restarted.ExecutionState != "running" || restarted.Generation != 2 {
		t.Fatalf("restarted container: %+v", restarted)
	}
	if restarted.ActualState == nil || *restarted.ActualState != "running" {
		t.Fatalf("restarted container actual state = %v", restarted.ActualState)
	}
	if restarted.OperationId == stopped.OperationId {
		t.Fatal("restart response reported the stop operation")
	}
	if restarted.DockerContainerId == "" || restarted.DockerContainerId == created.DockerContainerId {
		t.Fatalf("restart Docker container = %q, want a new container", restarted.DockerContainerId)
	}
	if restarted.DataVolume == nil || restarted.DataVolume.Name != created.DataVolume.Name {
		t.Fatalf("restarted data volume = %+v, want %s", restarted.DataVolume, created.DataVolume.Name)
	}
	if got := runInContainer(restarted.DockerContainerId, "cat /data/state/note.txt"); got != "cloudlet-volume" {
		t.Fatalf("persisted volume content = %q", got)
	}
	getPublic("container.localhost")
	request(viewer, http.MethodGet, logsPath, "", nil, http.StatusOK)
	request(owner, http.MethodPost, restartPath, "web-restart-active", nil, http.StatusConflict)
	usage, err = capacityStore.ProjectUsage(ctx, uuid.MustParse(project.ID))
	if err != nil {
		t.Fatal(err)
	}
	if usage.Used != (capacity.Resources{CPUMillis: 500, MemoryBytes: 128 << 20, Instances: 1}) {
		t.Fatalf("restarted container capacity = %+v", usage.Used)
	}

	// 平台外部停止容器后，详情查询报告 Docker 的实际状态，已记录状态保持不变。
	if output, err := exec.CommandContext(ctx, "docker", "stop", restarted.DockerContainerId).CombinedOutput(); err != nil {
		t.Fatalf("stop container outside the platform: %v\n%s", err, output)
	}
	_, data = request(viewer, http.MethodGet, itemPath(project.ID, created.Id), "", nil, http.StatusOK)
	observed := decode(data)
	if observed.ActualState == nil || *observed.ActualState != "exited" {
		t.Fatalf("actual state after an external stop = %v", observed.ActualState)
	}
	if observed.State != "active" || observed.ExecutionState != "running" {
		t.Fatalf("external stop changed the recorded state: %+v", observed)
	}
	// Docker 事件把实际状态写入执行记录；再模拟断线期间漏掉的事件，验证重新对账。
	executionID := uuid.UUID(restarted.ExecutionId)
	waitForObservedState(t, store, project.ID, executionID, "exited")
	if err := store.DB.Exec(
		"UPDATE container_executions SET observed_state = 'running', observation_version = observation_version + 1 WHERE project_id = ? AND id = ?",
		project.ID, executionID,
	).Error; err != nil {
		t.Fatal(err)
	}
	if err := service.ReconcileObservations(ctx); err != nil {
		t.Fatal(err)
	}
	waitForObservedState(t, store, project.ID, executionID, "exited")

	request(viewer, http.MethodDelete, itemPath(project.ID, created.Id), "viewer-delete", nil, http.StatusForbidden)
	request(outsider, http.MethodDelete, itemPath(project.ID, created.Id), "outsider-delete", nil, http.StatusNotFound)
	request(owner, http.MethodDelete, itemPath(project.ID, created.Id), "", nil, http.StatusBadRequest)
	request(owner, http.MethodDelete, itemPath(project.ID, created.Id), "web-delete", nil, http.StatusNoContent)
	if status := publicStatus("container.localhost"); status != http.StatusNotFound {
		t.Fatalf("deleted container public status = %d", status)
	}
	request(viewer, http.MethodGet, itemPath(project.ID, created.Id), "", nil, http.StatusNotFound)
	request(viewer, http.MethodGet, logsPath, "", nil, http.StatusNotFound)
	var deletedContainers, deletedExecutions int64
	if err := store.DB.Model(&database.Container{}).Where("project_id = ? AND id = ?", project.ID, created.Id).Count(&deletedContainers).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.DB.Model(&database.ContainerExecution{}).Where("project_id = ? AND container_id = ?", project.ID, created.Id).Count(&deletedExecutions).Error; err != nil {
		t.Fatal(err)
	}
	if deletedContainers != 0 || deletedExecutions != 0 {
		t.Fatalf("deleted container rows = %d, executions = %d", deletedContainers, deletedExecutions)
	}
	if _, err := docker.ContainerInspect(ctx, restarted.DockerContainerId, client.ContainerInspectOptions{}); !cerrdefs.IsNotFound(err) {
		t.Fatalf("deleted container still exists: %v", err)
	}
	if volumeExists(created.DataVolume.Name) {
		t.Fatal("deleting the container retained its data volume")
	}
	usage, err = capacityStore.ProjectUsage(ctx, uuid.MustParse(project.ID))
	if err != nil {
		t.Fatal(err)
	}
	if usage.Used != (capacity.Resources{}) {
		t.Fatalf("deleted container retained capacity: %+v", usage.Used)
	}
	request(owner, http.MethodDelete, itemPath(project.ID, created.Id), "web-delete", nil, http.StatusNoContent)

	t.Run("publish site and container paths through MCP", func(t *testing.T) {
		const hostname = "shared-gallery.localhost"
		const prefix = "/index.html"
		var archive bytes.Buffer
		zipper := zip.NewWriter(&archive)
		index, err := zipper.Create("index.html")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(index, "gallery site root"); err != nil {
			t.Fatal(err)
		}
		if err := zipper.Close(); err != nil {
			t.Fatal(err)
		}
		version, err := sites.Upload(ctx, project.ID, "gallery", &archive, nil)
		if err != nil {
			t.Fatal(err)
		}
		connect := func(httpClient *http.Client) *mcp.ClientSession {
			t.Helper()
			mcpClient := mcp.NewClient(&mcp.Implementation{Name: "gallery-integration", Version: "1.0.0"}, nil)
			session, err := mcpClient.Connect(ctx, &mcp.StreamableClientTransport{
				Endpoint: api.URL + "/mcp", HTTPClient: httpClient, DisableStandaloneSSE: true,
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := session.Close(); err != nil {
					t.Error(err)
				}
			})
			return session
		}
		call := func(session *mcp.ClientSession, name string, input map[string]any, wantError bool) *mcp.CallToolResult {
			t.Helper()
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: input})
			if err != nil || result.IsError != wantError {
				t.Fatalf("call %s: %+v (%v)", name, result, err)
			}
			return result
		}
		ownerMCP, outsiderMCP := connect(owner), connect(outsider)
		publish := map[string]any{"project_id": project.ID, "site_name": "gallery", "version_id": version.ID.String(), "hostname": hostname}
		call(outsiderMCP, "publish_static_site_version", publish, true)
		call(ownerMCP, "publish_static_site_version", publish, false)

		container := apigen.CreateContainerRequest{
			Name: "gallery-api", Image: images.ContainerHTTP, Port: 8080, Hostname: hostname, PathPrefix: new(prefix),
			CpuMillis: 500, MemoryBytes: 128 << 20, User: new("101:101"),
		}
		deploy := map[string]any{"project_id": project.ID, "idempotency_key": "gallery-api", "container": container}
		result := call(ownerMCP, "create_container", deploy, false)
		if result.StructuredContent == nil {
			t.Fatal("MCP did not return the container identity")
		}
		created, _, err := store.ContainerByName(ctx, uuid.MustParse(project.ID), container.Name)
		if err != nil {
			t.Fatal(err)
		}
		for routePath, want := range map[string]string{"/": "gallery site root", prefix: "Welcome to nginx"} {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, public.URL+routePath, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Host = hostname
			response, err := public.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(response.Body)
			response.Body.Close()
			if err != nil || response.StatusCode != http.StatusOK || !strings.Contains(string(body), want) {
				t.Fatalf("shared route %s: %d %q (%v)", routePath, response.StatusCode, body, err)
			}
		}
		conflict := container
		conflict.Name = "duplicate"
		request(owner, http.MethodPost, path, "duplicate-prefix", conflict, http.StatusConflict)
		foreign, err := store.CreateProject(ctx, outsiderUser.ID, "Foreign gallery")
		if err != nil {
			t.Fatal(err)
		}
		conflict.PathPrefix = new("/another")
		request(outsider, http.MethodPost, collectionPath(foreign.ID), "foreign-prefix", conflict, http.StatusConflict)
		request(owner, http.MethodDelete, itemPath(project.ID, created.ID), "delete-gallery-api", nil, http.StatusNoContent)
		if err := sites.Unpublish(ctx, publisher, project.ID, "gallery"); err != nil {
			t.Fatal(err)
		}
	})

	failureProject, err := store.CreateProject(ctx, ownerUser.ID, "Container failure")
	if err != nil {
		t.Fatal(err)
	}
	broken := valid
	broken.Name, broken.Hostname = "broken", "broken.localhost"
	broken.Command = []string{"/bin/sh", "-c", "exit 1"}
	broken.HealthCheckTimeoutMS = 3000
	_, data = request(owner, http.MethodPost, collectionPath(failureProject.ID), "broken-key", broken, http.StatusUnprocessableEntity)
	brokenResult := decode(data)
	if brokenResult.State != "failed" || brokenResult.ExecutionState != "failed" || brokenResult.OperationOutcome != "failed" || brokenResult.Failure == "" {
		t.Fatalf("failed container state: %+v", brokenResult)
	}
	if brokenResult.DockerContainerId == "" {
		t.Fatal("failed container did not record its Docker container")
	}
	_, replay = request(owner, http.MethodPost, collectionPath(failureProject.ID), "broken-key", broken, http.StatusOK)
	if replayedFailure := decode(replay); replayedFailure.State != "failed" {
		t.Fatalf("failed container replay did not return the recorded failure: %+v", replayedFailure)
	}
	if _, err := docker.ContainerInspect(ctx, brokenResult.DockerContainerId, client.ContainerInspectOptions{}); !cerrdefs.IsNotFound(err) {
		t.Fatalf("failed container still exists: %v", err)
	}
	if _, found, err := adapter.FindNetwork(ctx, containers.NetworkSpec{Environment: "container-test", Project: failureProject.ID}); err != nil || found {
		t.Fatalf("failed first execution retained its project network: found=%t (%v)", found, err)
	}
	if brokenResult.DataVolume == nil || volumeExists(brokenResult.DataVolume.Name) {
		t.Fatalf("failed container retained its data volume: %+v", brokenResult.DataVolume)
	}
	usage, err = capacityStore.ProjectUsage(ctx, uuid.MustParse(failureProject.ID))
	if err != nil {
		t.Fatal(err)
	}
	if usage.Used != (capacity.Resources{}) {
		t.Fatalf("failed container retained capacity: %+v", usage.Used)
	}

	tooBig := valid
	tooBig.Name, tooBig.Hostname, tooBig.CPUMillis = "too-big", "too-big.localhost", 5000
	_, data = request(owner, http.MethodPost, collectionPath(failureProject.ID), "too-big-key", tooBig, http.StatusTooManyRequests)
	tooBigResult := decode(data)
	if tooBigResult.State != "failed" || tooBigResult.OperationOutcome != "failed" || tooBigResult.DockerContainerId != "" {
		t.Fatalf("over-quota container: %+v", tooBigResult)
	}
	if tooBigResult.DataVolume == nil || volumeExists(tooBigResult.DataVolume.Name) {
		t.Fatalf("over-quota container retained its data volume: %+v", tooBigResult.DataVolume)
	}

	if _, err := publisher.PublishProject(ctx, failureProject.ID, []routes.Route{{Resource: "site", Host: "taken.localhost", Target: "http://127.0.0.1:1"}}); err != nil {
		t.Fatal(err)
	}
	conflict := valid
	conflict.Name, conflict.Hostname = "conflict", "taken.localhost"
	_, conflictBody := request(owner, http.MethodPost, collectionPath(project.ID), "conflict-key", conflict, http.StatusConflict)
	if !strings.Contains(string(conflictBody), database.ErrRouteConflict.Error()) {
		t.Fatalf("route conflict response = %s", conflictBody)
	}
	_, replayConflictBody := request(owner, http.MethodPost, collectionPath(project.ID), "conflict-key", conflict, http.StatusConflict)
	if string(replayConflictBody) != string(conflictBody) {
		t.Fatalf("idempotent conflict replay = %s, want %s", replayConflictBody, conflictBody)
	}
	var conflictCount int64
	if err := store.DB.Model(&database.Container{}).Where("project_id = ? AND name = ?", project.ID, "conflict").Count(&conflictCount).Error; err != nil {
		t.Fatal(err)
	}
	if conflictCount != 0 {
		t.Fatalf("route conflict created %d container rows", conflictCount)
	}

	retry := valid
	retry.Name, retry.Hostname = "broken", "broken-retry.localhost"
	retry.Command = nil
	_, data = request(owner, http.MethodPost, collectionPath(failureProject.ID), "broken-retry-key", retry, http.StatusCreated)
	retried := decode(data)
	if retried.State != "active" || retried.Generation != 2 || retried.DockerContainerId == "" {
		t.Fatalf("retry after failure: %+v", retried)
	}
}

func waitForObservedState(t *testing.T, store *database.Store, projectID string, executionID uuid.UUID, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var execution database.ContainerExecution
		if err := store.DB.Where("project_id = ? AND id = ?", projectID, executionID).Take(&execution).Error; err != nil {
			t.Fatal(err)
		}
		if execution.ObservedState == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("execution %s observed state = %q, want %q", executionID, execution.ObservedState, want)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
