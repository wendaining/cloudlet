//go:build integration

package controlplane_test

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/controlplane"
	"github.com/wendaining/cloudlet/internal/gateway"
	"github.com/wendaining/cloudlet/internal/routes"
	"github.com/wendaining/cloudlet/internal/staticdeploy"
	"github.com/wendaining/cloudlet/pkg/client"
)

func newPreviewBoard(t *testing.T) (*boardTest, *client.Client) {
	t.Helper()
	ctx := t.Context()
	store := newProjectTestStore(t, ctx)
	const email = "preview-owner@board.local"
	password := uuid.NewString()
	if err := store.SeedUser(ctx, email, password); err != nil {
		t.Fatal(err)
	}
	owner, err := store.Authenticate(ctx, email, password)
	if err != nil {
		t.Fatal(err)
	}
	project := createProject(t, ctx, store, owner.ID, "交付验收")
	sites, err := staticdeploy.New(store, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sites.Close() })
	cfg := config.Config{SiteStorageDirectory: t.TempDir(), Instance: "queue", PublicOrigin: "http://localhost", APIAddress: "127.0.0.1:0", GatewayAddress: "127.0.0.1:0"}
	handler, err := gateway.NewHandler(cfg, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	publisher, err := routes.NewPublisherWithSites(store, handler, sites.Handler)
	if err != nil {
		t.Fatal(err)
	}
	front := httptest.NewServer(handler)
	t.Cleanup(front.Close)
	cfg.GatewayAddress = front.Listener.Addr().String()
	server := httptest.NewUnstartedServer(nil)
	t.Cleanup(server.Close)
	h, cleanup, err := controlplane.NewHandlerWithMCPAndWorkers(store, sites, nil, cfg, slog.Default(), "http://"+server.Listener.Addr().String(), nil, publisher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	server.Config.Handler = h
	server.Start()
	api, err := client.New(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Login(ctx, email, password); err != nil {
		t.Fatal(err)
	}
	return &boardTest{
		store: store, project: project, server: server, base: server.URL + "/api/v1/projects/" + project.String(),
		owner: login(t, server, email, password), ownerID: uuid.MustParse(owner.ID),
	}, api
}

func TestWorkCheckPage(t *testing.T) {
	b, api := newPreviewBoard(t)
	ctx := t.Context()
	task := b.create(t, "交付版本报告")
	const site = "release"
	const page = "<h1>构建清单</h1><script>document.title='modified'</script>"
	publish := func(html string, previous *apigen.StaticSiteActivePublication) {
		t.Helper()
		var data bytes.Buffer
		archive := zip.NewWriter(&data)
		entry, err := archive.Create("index.html")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(entry, html); err != nil {
			t.Fatal(err)
		}
		if err := archive.Close(); err != nil {
			t.Fatal(err)
		}
		version, err := api.UploadPreview(ctx, b.project.String(), site, data.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := api.ActivatePreview(ctx, b.project.String(), site, version, previous); err != nil {
			t.Fatal(err)
		}
	}
	publish(page, nil)
	check, err := api.CheckWorkSite(ctx, b.project.String(), task.Id.String(), apigen.CheckWorkSiteRequest{
		SiteName: site, ExpectedText: "构建清单", ExpectedVersion: task.Version,
	})
	if err != nil || !check.Passed {
		t.Fatalf("验收页面: %+v, %v", check, err)
	}
	active, err := api.SitePublication(ctx, b.project.String(), site)
	if err != nil || active == nil {
		t.Fatalf("读取活动版本: %v", err)
	}
	publish("<h1>下一版本</h1>", active)
	path := b.base + "/checks/" + check.Id.String() + "/page"
	requestJSON(t, http.DefaultClient, "GET", path, nil, 401, nil)
	other := createProject(t, ctx, b.store, b.ownerID.String(), "其他项目")
	requestJSON(t, b.owner, "GET", fmt.Sprintf("%s/api/v1/projects/%s/checks/%s/page", b.server.URL, other, check.Id), nil, 404, nil)
	const email = "reader@board.local"
	password := uuid.NewString()
	if err := b.store.SeedUser(ctx, email, password); err != nil {
		t.Fatal(err)
	}
	reader := login(t, b.server, email, password)
	requestJSON(t, reader, "GET", path, nil, 404, nil)
	user, err := b.store.Authenticate(ctx, email, password)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.store.UpsertProjectMember(ctx, b.project.String(), user.ID, "viewer"); err != nil {
		t.Fatal(err)
	}
	resp, err := reader.Get(path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK || string(body) != page {
		t.Fatalf("读取验收版本: HTTP %d %q, %v", resp.StatusCode, body, err)
	}
	if resp.Header.Get("Content-Type") != "text/html; charset=utf-8" || resp.Header.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(resp.Header.Get("Cache-Control"), "no-store") || resp.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("验收页面响应头不符: %v", resp.Header)
	}
	csp := resp.Header.Get("Content-Security-Policy")
	for _, rule := range []string{"sandbox;", "default-src 'none'", "frame-ancestors 'none'", "form-action 'none'", "base-uri 'none'"} {
		if !strings.Contains(csp, rule) {
			t.Fatalf("验收页面缺少限制 %s: %s", rule, csp)
		}
	}
}
