//go:build integration

package database_test

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/pressly/goose/v3"
	"github.com/wendaining/cloudlet/internal/artifacts"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/gateway"
	"github.com/wendaining/cloudlet/internal/routes"
	"github.com/wendaining/cloudlet/internal/siteartifact"
	"github.com/wendaining/cloudlet/internal/staticdeploy"
	"github.com/wendaining/cloudlet/migrations"
)

func TestStaticSiteDomainsMigrationPreservesPublication(t *testing.T) {
	ctx := t.Context()
	store, _, _ := openIntegrationDatabase(t, ctx)
	migrator, err := goose.NewProvider(goose.DialectPostgres, store.SQL, migrations.Files)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrator.UpTo(ctx, 30); err != nil {
		t.Fatalf("apply schema 30: %v", err)
	}
	if version, err := migrator.GetDBVersion(ctx); err != nil || version != 30 {
		t.Fatalf("starting schema = %d, want 30: %v", version, err)
	}
	upgrade := func(next int64) {
		t.Helper()
		applied, err := migrator.UpTo(ctx, next)
		if err != nil {
			t.Fatalf("apply schema %d: %v", next, err)
		}
		if len(applied) != 1 || applied[0].Source.Version != next {
			t.Fatalf("expected exactly migration %d, got %v", next, applied)
		}
	}
	owner, _ := makeProjectOwners(t, store, []string{"site-migration@cloudlet.local", "other-site-migration@cloudlet.local"}, "site-migration-integration-password")
	const (
		siteName = "migrated"
		primary  = "before-upgrade.localhost"
		alias    = "after-upgrade.localhost"
		content  = "existing site content"
		policy   = "default-src 'self'"
	)
	storage := t.TempDir()
	sites, err := staticdeploy.New(store, storage)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := sites.Close(); err != nil {
			t.Error(err)
		}
	})
	archives, err := artifacts.New(filepath.Join(storage, "archives"), staticdeploy.MaxUploadBytes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := archives.Close(); err != nil {
			t.Error(err)
		}
	})
	digest, err := archives.Put(bytes.NewReader(siteZIP(t, content)))
	if err != nil {
		t.Fatal(err)
	}
	directory, err := siteartifact.Extract(archives, digest, filepath.Join(storage, "versions"), siteartifact.Limits{MaxEntries: 10, MaxBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}

	// The schema 30 fixture uses its original columns, before either upgrade.
	siteID, versionID := uuid.New(), uuid.New()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := store.SQL.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO static_sites (id, project_id, name) VALUES ($1, $2, $3)", siteID, owner.ID, siteName)
	exec("INSERT INTO static_site_versions (id, site_id, artifact_digest, directory) VALUES ($1, $2, $3, $4)",
		versionID, siteID, digest, filepath.Base(directory))
	exec(`INSERT INTO project_routes (id, project_id, resource, host, path_prefix, target, static_site_version_id)
		VALUES ($1, $2, $3, $4, '/', '', $5)`, uuid.New(), owner.ID, siteID.String(), primary, versionID)
	exec("UPDATE route_snapshot SET version = version + 1 WHERE id = 1")

	upgrade(31)
	var headers string
	var active uuid.UUID
	if err := store.SQL.QueryRowContext(ctx, `SELECT v.response_headers::text, r.static_site_version_id
		FROM static_site_versions v JOIN project_routes r ON r.static_site_version_id = v.id
		WHERE r.project_id = $1 AND r.host = $2`, owner.ID, primary).Scan(&headers, &active); err != nil {
		t.Fatal(err)
	}
	if headers != "{}" || active != versionID {
		t.Fatalf("schema 31 changed the legacy publication: headers=%q version=%s", headers, active)
	}
	exec("UPDATE static_site_versions SET response_headers = jsonb_build_object('Content-Security-Policy', $1::text) WHERE id = $2", policy, versionID)

	upgrade(32)
	// 00033 only adds container observation columns. Apply it so the store is
	// at the version required by the current code before using the publication.
	upgrade(33)
	if err := store.CheckVersion(ctx); err != nil {
		t.Fatal(err)
	}
	publication, err := store.StaticSitePublication(ctx, owner.ID, siteName)
	if err != nil || publication.SiteID != siteID || publication.VersionID != versionID || publication.Host != primary {
		t.Fatalf("schema 32 changed the active publication: %+v (%v)", publication, err)
	}
	newGateway := func() (*httptest.Server, *routes.Publisher) {
		t.Helper()
		handler, err := gateway.NewHandler(config.Config{
			APIAddress: "127.0.0.1:0", GatewayAddress: "127.0.0.1:0",
		}, slog.Default())
		if err != nil {
			t.Fatal(err)
		}
		publisher, err := routes.NewPublisherWithSites(store, handler, sites.Handler)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := publisher.Sync(ctx); err != nil {
			t.Fatal(err)
		}
		server := httptest.NewServer(handler)
		t.Cleanup(server.Close)
		return server, publisher
	}
	checkHost := func(server *httptest.Server, host string) {
		t.Helper()
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Host = host
		response, err := server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != http.StatusOK || string(body) != content || response.Header.Get("Content-Security-Policy") != policy {
			t.Fatalf("GET %s returned %d, body %q, CSP %q (%v)", host, response.StatusCode, body, response.Header.Get("Content-Security-Policy"), err)
		}
	}

	front, publisher := newGateway()
	checkHost(front, primary)
	if domain, err := publisher.UpdateStaticSiteDomain(ctx, owner.ID, siteName, alias, true); err != nil ||
		domain.Host != alias || domain.StaticSitePrimary {
		t.Fatalf("attach alias after upgrade: %+v (%v)", domain, err)
	}
	checkHost(front, alias)
	restarted, _ := newGateway()
	checkHost(restarted, primary)
	checkHost(restarted, alias)
}
