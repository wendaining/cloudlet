//go:build integration

package database_test

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/gateway"
	"github.com/wendaining/cloudlet/internal/routes"
	"github.com/wendaining/cloudlet/internal/staticdeploy"
	"gorm.io/gorm"
)

func TestStaticSiteVersionCleanup(t *testing.T) {
	ctx := t.Context()
	store, _, _ := openIntegrationDatabase(t, ctx)
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	owner, _ := makeProjectOwners(t, store, []string{"cleanup@cloudlet.local", "other-cleanup@cloudlet.local"}, "cleanup-integration-password")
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
	front, err := gateway.NewHandler(config.Config{APIAddress: "127.0.0.1:0", GatewayAddress: "127.0.0.1:0"}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	publisher, err := routes.NewPublisherWithSites(store, front, sites.Handler)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(front)
	t.Cleanup(server.Close)
	before := time.Now().UTC().Truncate(time.Second).Add(-24 * time.Hour)
	const name = "site"
	upload := func(content string, createdAt time.Time) database.StaticSiteVersion {
		t.Helper()
		version, err := sites.Upload(ctx, owner.ID, name, bytes.NewReader(siteZIP(t, content)), nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.DB.WithContext(ctx).Model(&version).Update("created_at", createdAt).Error; err != nil {
			t.Fatal(err)
		}
		return version
	}
	active := upload("active content", before.Add(-time.Hour))
	expired := upload("expired content", before.Add(-time.Hour))
	retained := upload("retained content", before)
	if _, _, err := sites.Publish(ctx, publisher, owner.ID, name, active.ID, "site.localhost"); err != nil {
		t.Fatal(err)
	}
	if _, err := sites.UpdateDomain(ctx, publisher, owner.ID, name, "alias.localhost", true); err != nil {
		t.Fatal(err)
	}
	expectFiles := func(version database.StaticSiteVersion, exists bool) {
		t.Helper()
		_, err := os.Stat(filepath.Join(storage, "versions", version.Directory, "index.html"))
		if (exists && err != nil) || (!exists && !errors.Is(err, os.ErrNotExist)) {
			t.Fatalf("version %s exists=%t: %v", version.ID, exists, err)
		}
	}
	clean := func(want int) {
		t.Helper()
		count, err := staticdeploy.CleanExpiredVersions(ctx, store, storage, before)
		if err != nil || count != want {
			t.Fatalf("cleanup removed %d, want %d: %v", count, want, err)
		}
	}
	clean(1)
	clean(0)
	expectFiles(active, true)
	expectFiles(expired, false)
	expectFiles(retained, true)
	for _, host := range []string{"site.localhost", "alias.localhost"} {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Host = host
		response, err := server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || response.StatusCode != http.StatusOK || string(body) != "active content" {
			t.Fatalf("published site %s: %d %q (%v)", host, response.StatusCode, body, err)
		}
	}
	if _, err := sites.Version(ctx, owner.ID, name, expired.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("expired version metadata still visible: %v", err)
	}
	if _, err := os.Stat(filepath.Join(storage, "archives", expired.ArtifactDigest)); err != nil {
		t.Fatalf("original ZIP was not preserved: %v", err)
	}

	interrupted := upload("interrupted cleanup", before.Add(-time.Hour))
	pending, err := store.PrepareStaticSiteCleanup(ctx, before, func(version database.StaticSiteVersion) error {
		_, err := os.Stat(filepath.Join(storage, "versions", version.Directory, "index.html"))
		return err
	})
	if err != nil || pending.ID != interrupted.ID {
		t.Fatalf("prepare interrupted cleanup: %+v, %v", pending, err)
	}
	if _, err := sites.Version(ctx, owner.ID, name, interrupted.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("pending version can still be looked up: %v", err)
	}
	publication, err := store.StaticSitePublication(ctx, owner.ID, name)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.SwitchStaticSiteVersion(ctx, owner.ID, active.SiteID, interrupted.ID, database.StaticSiteSwitch{ExpectedRevision: publication.Revision}); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("pending version can still be activated: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(storage, "versions", interrupted.Directory)); err != nil {
		t.Fatal(err)
	}
	clean(1)
	clean(0)

	replaced := upload("replaced directory", before.Add(-time.Hour))
	replacedPath := filepath.Join(storage, "versions", replaced.Directory)
	if err := os.RemoveAll(replacedPath); err != nil {
		t.Fatal(err)
	}
	external := t.TempDir()
	if err := os.WriteFile(filepath.Join(external, "index.html"), []byte("external"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, replacedPath); err != nil {
		t.Fatal(err)
	}
	if count, err := staticdeploy.CleanExpiredVersions(ctx, store, storage, before); count != 0 || !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("cleanup accepted a symbolic link: %d (%v)", count, err)
	}
	if _, err := sites.Version(ctx, owner.ID, name, replaced.ID); err != nil {
		t.Fatalf("metadata should remain after a failed ownership check: %v", err)
	}
	if _, err := os.Stat(filepath.Join(external, "index.html")); err != nil {
		t.Fatalf("cleanup touched an external file: %v", err)
	}
}
