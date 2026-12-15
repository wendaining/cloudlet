//go:build integration

package database_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/moby/moby/client"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/browser"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/controlplane"
	"github.com/wendaining/cloudlet/internal/staticdeploy"
	"github.com/wendaining/cloudlet/internal/workboard"
)

func TestTaskResourceLedger(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	runtimeDir, imageID := browserRuntimeImage(t, ctx)
	store, _, _ := openIntegrationDatabase(t, ctx)
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	const password = "task-resource-integration-password"
	emails := []string{"resources@cloudlet.local", "other@cloudlet.local"}
	project, _ := makeProjectOwners(t, store, emails, password)
	pid := uuid.MustParse(project.ID)
	docker, err := client.New(client.FromEnv)
	if err != nil {
		t.Fatal(err)
	}
	defer docker.Close()
	cfg := config.Config{Instance: "resource-ledger", Environment: "development", PublicOrigin: "http://localhost", SecretKey: make([]byte, 32)}
	service, err := browser.NewService(ctx, store, docker, cfg.Instance, imageID, filepath.Join(runtimeDir, "seccomp.json"), filepath.Join(t.TempDir(), "screenshots"), cfg.SecretKey)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	storage := t.TempDir()
	sites, err := staticdeploy.New(store, storage)
	if err != nil {
		t.Fatal(err)
	}
	defer sites.Close()
	server := httptest.NewUnstartedServer(nil)
	defer server.Close()
	handler, cleanup, err := controlplane.NewHandlerWithMCP(store, sites, service, cfg, slog.Default(), "http://"+server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	server.Config.Handler = handler
	server.Start()
	api := authenticatedAPI(t, server.URL, newSessionClient(t), emails[0], password)
	other := authenticatedAPI(t, server.URL, newSessionClient(t), emails[1], password)
	task := func(name string) uuid.UUID {
		t.Helper()
		created, err := api.CreateWorkTaskWithResponse(ctx, pid, apigen.CreateWorkTaskRequest{Title: name})
		if err != nil || created.JSON201 == nil {
			t.Fatal(err, created)
		}
		return created.JSON201.Id
	}
	a, b := task("准备交付"), task("复查")
	db, dsn, _ := openIntegrationDatabase(t, ctx)
	endpoint, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(endpoint.Port())
	if err != nil {
		t.Fatal(err)
	}
	secret, err := store.CreateProjectSecretVersion(ctx, project.ID, "acceptance", `{"username":"cloudlet","password":"integration-database-password"}`, cfg.SecretKey)
	if err != nil {
		t.Fatal(err)
	}
	binding, err := api.CreatePostgresBindingWithResponse(ctx, project.ID, apigen.PostgresBindingInput{Name: "reports", Host: endpoint.Hostname(), Port: port, Database: "cloudlet", SecretVersionId: uuid.MustParse(secret.ID)})
	if err != nil || binding.JSON201 == nil {
		t.Fatal(err, binding)
	}
	session, err := api.CreateBrowserSessionWithResponse(ctx, project.ID)
	if err != nil || session.JSON201 == nil {
		t.Fatal(err, session)
	}
	sid := session.JSON201.Id
	defer service.CloseSession(context.WithoutCancel(ctx), pid, sid)
	version, err := api.UploadStaticSiteVersionWithBodyWithResponse(ctx, project.ID, "release", nil, "application/zip", bytes.NewReader(siteZIP(t, "构建报告")))
	if err != nil || version.JSON201 == nil {
		t.Fatal(err, version)
	}
	attach := func(kind apigen.WorkResourceKind, ref string, temp bool) apigen.WorkResource {
		t.Helper()
		res, err := api.AttachWorkResourceWithResponse(ctx, pid, a, apigen.AttachWorkResourceRequest{Kind: kind, Reference: ref, Reason: "交付前验收", Temporary: &temp})
		if err != nil || res.JSON201 == nil {
			t.Fatal(err, res)
		}
		return *res.JSON201
	}
	pg := attach("postgres", "reports", false)
	if pg.Observed != "registered" || pg.Label != "reports" || pg.Temporary {
		t.Fatal(pg)
	}
	file := attach("file", version.JSON201.Id.String(), false)
	if file.Identity != version.JSON201.ArtifactDigest {
		t.Fatal("归档摘要不匹配")
	}
	live := attach("browser", sid.String(), true)
	forbidden, err := other.ListWorkResourcesWithResponse(ctx, pid, nil)
	if err != nil || forbidden.StatusCode() != 404 {
		t.Fatal("跨项目读取", err)
	}
	manage := func(item apigen.WorkResource, action apigen.WorkResourceAction, target *uuid.UUID) apigen.WorkResource {
		t.Helper()
		res, err := api.ManageWorkResourceWithResponse(ctx, pid, item.Id, apigen.ManageWorkResourceRequest{Action: action, TaskId: target, Reason: "核对交付", ExpectedVersion: item.Version})
		if err != nil || res.JSON200 == nil {
			t.Fatal(err, res)
		}
		return *res.JSON200
	}
	borrowed := manage(live, "borrow", &b)
	if len(borrowed.Loans) != 1 {
		t.Fatal(borrowed)
	}
	conflict, err := api.ManageWorkResourceWithResponse(ctx, pid, live.Id, apigen.ManageWorkResourceRequest{Action: "retain", Reason: "旧版本请求", ExpectedVersion: live.Version})
	if err != nil || conflict.StatusCode() != 409 {
		t.Fatal("旧资源版本", err)
	}
	listed, err := api.ListWorkResourcesWithResponse(ctx, pid, &apigen.ListWorkResourcesParams{TaskId: &b})
	if err != nil || listed.JSON200 == nil || len(listed.JSON200.Resources) != 1 || listed.JSON200.Resources[0].Id != live.Id {
		t.Fatal("借用任务不可见", listed, err)
	}
	board, err := workboard.NewStore(store.DB, cfg.Instance)
	if err != nil {
		t.Fatal(err)
	}
	board = board.WithRuntime(workboard.Runtime{Browser: service, Sites: sites})
	closed, err := api.TransitionWorkTaskWithResponse(ctx, pid, a, apigen.TransitionWorkTaskRequest{Action: "close", ExpectedVersion: 1, ClosedReason: new("交付已移交")})
	if err != nil || closed.JSON200 == nil {
		t.Fatal(closed, err)
	}
	if err := board.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if liveSession, err := service.Session(ctx, pid, sid); err != nil || liveSession.Status != "ready" {
		t.Fatal("借用的浏览器不可用", liveSession, err)
	}
	manage(borrowed, "return", &b)
	for range 2 {
		if err := board.Reconcile(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if ended, err := service.Session(ctx, pid, sid); err != nil || ended.Status != "closed" {
		t.Fatal("浏览器未释放", ended, err)
	}
	if err := db.SQL.PingContext(ctx); err != nil {
		t.Fatal("外部数据库受到影响", err)
	}
	if count, err := staticdeploy.CleanExpiredVersions(ctx, store, storage, time.Now().UTC()); err != nil || count != 0 {
		t.Fatal("仍有引用的版本被清理", count, err)
	}
	manage(file, "release", nil)
	if count, err := staticdeploy.CleanExpiredVersions(ctx, store, storage, time.Now().UTC()); err != nil || count != 1 {
		t.Fatal("未引用的版本无法清理", count, err)
	}
}
