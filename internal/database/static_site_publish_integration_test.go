//go:build integration

package database_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/controlplane"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/gateway"
	"github.com/wendaining/cloudlet/internal/routes"
	"github.com/wendaining/cloudlet/internal/staticdeploy"
)

func TestFirstStaticSitePublicationHTTP(t *testing.T) {
	store, _, _ := openIntegrationDatabase(t, t.Context())
	if err := store.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	const password = "site-publish-integration-password"
	emails := []string{"publish@cloudlet.local", "other-publish@cloudlet.local"}
	owner, other := makeProjectOwners(t, store, emails, password)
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

	upstreamFiles := t.TempDir()
	if err := os.WriteFile(filepath.Join(upstreamFiles, "index.html"), []byte("existing project route"), 0o600); err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.FileServer(http.Dir(upstreamFiles)))
	t.Cleanup(upstream.Close)
	cfg := config.Config{
		Instance: "site-publish", PublicOrigin: "http://localhost",
		APIAddress: "127.0.0.1:0", GatewayAddress: "127.0.0.1:0",
		Routes: []config.Route{{Host: "reserved.localhost", Target: upstream.URL}},
	}
	newFront := func() (*httptest.Server, *routes.Publisher) {
		t.Helper()
		front, err := gateway.NewHandler(cfg, slog.Default())
		if err != nil {
			t.Fatal(err)
		}
		publisher, err := routes.NewPublisherWithSites(store, front, sites.Handler)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := publisher.Sync(t.Context()); err != nil {
			t.Fatal(err)
		}
		server := httptest.NewServer(front)
		t.Cleanup(server.Close)
		return server, publisher
	}
	front, publisher := newFront()
	if _, err := publisher.PublishProject(t.Context(), owner.ID, []routes.Route{{
		Resource: "worker", Host: "worker.localhost", Target: upstream.URL,
	}}); err != nil {
		t.Fatal(err)
	}

	if _, err := publisher.PublishProject(t.Context(), other.ID, []routes.Route{{
		Resource: "foreign", Host: "foreign.localhost", Target: upstream.URL,
	}}); err != nil {
		t.Fatal(err)
	}

	cfg.GatewayAddress = front.Listener.Addr().String()
	api := httptest.NewUnstartedServer(nil)
	handler, cleanup, err := controlplane.NewHandlerWithMCPAndWorkers(store, sites, nil, cfg, slog.Default(), "http://"+api.Listener.Addr().String(), nil, publisher)
	if err != nil {
		api.Close()
		t.Fatal(err)
	}
	api.Config.Handler = handler
	api.Start()
	t.Cleanup(func() { api.Close(); cleanup() })
	ownerHTTP, otherHTTP := newSessionClient(t), newSessionClient(t)
	ownerAPI := authenticatedAPI(t, api.URL, ownerHTTP, emails[0], password)
	otherAPI := authenticatedAPI(t, api.URL, otherHTTP, emails[1], password)
	headersA := `{"Cache-Control":"no-store","Content-Security-Policy":"default-src 'self'","X-Content-Type-Options":"nosniff"}`
	headersB := `{"Cache-Control":"public, max-age=120, immutable","Referrer-Policy":"no-referrer","X-Frame-Options":"DENY"}`
	first, err := ownerAPI.UploadStaticSiteVersionWithBodyWithResponse(t.Context(), owner.ID, "site", &apigen.UploadStaticSiteVersionParams{XCloudletSiteHeaders: &headersA}, "application/zip", bytes.NewReader(siteZIP(t, "first", "app.css")))
	if err != nil || first.JSON201 == nil {
		t.Fatalf("upload first version: %v, %v", first, err)
	}
	second, err := ownerAPI.UploadStaticSiteVersionWithBodyWithResponse(t.Context(), owner.ID, "site", &apigen.UploadStaticSiteVersionParams{XCloudletSiteHeaders: &headersB}, "application/zip", bytes.NewReader(siteZIP(t, "second", "private.css")))
	if err != nil || second.JSON201 == nil {
		t.Fatalf("upload second version: %v, %v", second, err)
	}
	otherVersion, err := otherAPI.UploadStaticSiteVersionWithBodyWithResponse(t.Context(), other.ID, "site", nil, "application/zip", bytes.NewReader(siteZIP(t, "other")))
	if err != nil || otherVersion.JSON201 == nil {
		t.Fatalf("upload other project version: %v, %v", otherVersion, err)
	}

	publish := func(client *http.Client, project string, version uuid.UUID, hostname string, want int) string {
		t.Helper()
		endpoint := api.URL + "/api/v1/projects/" + project + "/sites/site/versions/" + version.String() + "/publish"
		response := memberRequest(t, client, http.MethodPost, endpoint, map[string]string{"hostname": hostname}, want)
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	check := func(server *httptest.Server, host, path string, status int, want string) http.Header {
		t.Helper()
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+path, nil)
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
		if err != nil || response.StatusCode != status || string(body) != want {
			t.Fatalf("GET %s%s: got %d and %q (%v), want %d and %q", host, path, response.StatusCode, body, err, status, want)
		}
		return response.Header
	}
	assertHeaders := func(headers http.Header, want map[string]string) {
		t.Helper()
		for name, value := range want {
			if got := headers.Get(name); got != value {
				t.Fatalf("response header %s = %q, want %q", name, got, value)
			}
		}
	}
	expectedA := map[string]string{
		"Cache-Control": "no-store", "Content-Security-Policy": "default-src 'self'",
		"X-Content-Type-Options": "nosniff", "X-Frame-Options": "",
	}
	expectedB := map[string]string{
		"Cache-Control": "public, max-age=120, immutable", "Referrer-Policy": "no-referrer",
		"X-Frame-Options": "DENY", "Content-Security-Policy": "",
	}
	const host = "site.localhost"
	const notFound = "404 page not found\n"
	const alias = "alias.localhost"
	domainURL := api.URL + "/api/v1/projects/" + owner.ID + "/sites/site/domains"
	listDomains := func(client *http.Client) []apigen.StaticSiteDomain {
		t.Helper()
		res := memberRequest(t, client, http.MethodGet, domainURL, nil, http.StatusOK)
		defer res.Body.Close()
		var list apigen.StaticSiteDomainList
		if err := json.NewDecoder(res.Body).Decode(&list); err != nil {
			t.Fatal(err)
		}
		return list.Items
	}
	if domains := listDomains(ownerHTTP); domains == nil || len(domains) != 0 {
		t.Fatalf("unpublished site should have an empty list, got %+v", domains)
	}
	check(front, host, "/", http.StatusNotFound, notFound)
	publish(ownerHTTP, owner.ID, uuid.New(), host, http.StatusNotFound)
	publish(otherHTTP, owner.ID, first.JSON201.Id, host, http.StatusNotFound)
	publish(ownerHTTP, owner.ID, otherVersion.JSON201.Id, host, http.StatusNotFound)
	publish(newSessionClient(t), owner.ID, first.JSON201.Id, host, http.StatusUnauthorized)
	publish(ownerHTTP, owner.ID, first.JSON201.Id, "reserved.localhost", http.StatusConflict)
	publish(ownerHTTP, owner.ID, first.JSON201.Id, "worker.localhost", http.StatusConflict)
	publish(ownerHTTP, owner.ID, first.JSON201.Id, "bad.localhost:80", http.StatusBadRequest)
	answer := publish(ownerHTTP, owner.ID, first.JSON201.Id, "SITE.localhost.", http.StatusOK)
	var publication apigen.StaticSitePublication
	base, err := url.Parse(front.URL)
	if err != nil {
		t.Fatal(err)
	}
	wantURL := "http://" + host + ":" + base.Port() + "/"
	if err := json.Unmarshal([]byte(answer), &publication); err != nil ||
		publication.SiteId != first.JSON201.SiteId || publication.VersionId != first.JSON201.Id ||
		publication.Hostname != host || publication.Url != wantURL {
		t.Fatalf("publish returned %s (%v), expected activated version and %s", answer, err, wantURL)
	}
	activeSnapshot, _, err := store.RouteSnapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	unsupported := `{"Set-Cookie":"session=test"}`
	rejected, err := ownerAPI.UploadStaticSiteVersionWithBodyWithResponse(t.Context(), owner.ID, "site",
		&apigen.UploadStaticSiteVersionParams{XCloudletSiteHeaders: &unsupported},
		"application/zip", bytes.NewReader(siteZIP(t, "invalid headers")))
	if err != nil || rejected.StatusCode() != http.StatusBadRequest {
		t.Fatalf("unsupported response headers: %v (%v)", rejected, err)
	}
	versions, err := store.ListStaticSiteVersions(t.Context(), owner.ID, "site", nil, 10)
	if err != nil || len(versions) != 2 {
		t.Fatalf("rejected header config changed registered versions: %d (%v)", len(versions), err)
	}
	assertHeaders(check(front, host, "/", http.StatusOK, "first"), expectedA)
	publish(ownerHTTP, owner.ID, first.JSON201.Id, host, http.StatusOK)
	if snapshot, _, err := store.RouteSnapshot(t.Context()); err != nil || snapshot != activeSnapshot {
		t.Fatalf("retry changed snapshot from %d to %d: %v", activeSnapshot, snapshot, err)
	}
	publish(ownerHTTP, owner.ID, second.JSON201.Id, host, http.StatusConflict)
	publish(otherHTTP, other.ID, otherVersion.JSON201.Id, host, http.StatusConflict)
	version, err := sites.Version(t.Context(), other.ID, "site", otherVersion.JSON201.Id)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(storage, "versions", version.Directory, "index.html")); err != nil {
		t.Fatal(err)
	}
	publish(otherHTTP, other.ID, otherVersion.JSON201.Id, "unready.localhost", http.StatusConflict)
	check(front, "unready.localhost", "/", http.StatusNotFound, notFound)
	viewer, err := store.Authenticate(t.Context(), emails[1], password)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertProjectMember(t.Context(), owner.ID, viewer.ID, "viewer"); err != nil {
		t.Fatal(err)
	}
	publish(otherHTTP, owner.ID, first.JSON201.Id, host, http.StatusForbidden)
	check(front, host, "/", http.StatusOK, "first")
	check(front, host, "/app.css", http.StatusOK, "")
	check(front, host, "/private.css", http.StatusNotFound, notFound)
	check(front, host, "/api/v1/version", http.StatusNotFound, notFound)
	check(front, "worker.localhost", "/", http.StatusOK, "existing project route")

	restarted, _ := newFront()
	assertHeaders(check(restarted, host, "/", http.StatusOK, "first"), expectedA)
	check(restarted, "worker.localhost", "/", http.StatusOK, "existing project route")

	t.Run("add and remove published domains", func(t *testing.T) {
		add := func(client *http.Client, hostname string, status int) {
			t.Helper()
			memberRequest(t, client, http.MethodPost, domainURL, map[string]string{"hostname": hostname}, status).Body.Close()
		}
		remove := func(client *http.Client, hostname string, status int) {
			t.Helper()
			memberRequest(t, client, http.MethodDelete, domainURL+"/"+hostname, nil, status).Body.Close()
		}
		primary := func(hostname string) apigen.StaticSiteActivePublication {
			t.Helper()
			response := memberRequest(t, ownerHTTP, http.MethodGet, api.URL+"/api/v1/projects/"+owner.ID+"/sites/site/publication", nil, http.StatusOK)
			defer response.Body.Close()
			var publication apigen.StaticSiteActivePublication
			if err := json.NewDecoder(response.Body).Decode(&publication); err != nil || publication.Hostname != hostname ||
				publication.VersionId != first.JSON201.Id {
				t.Fatalf("unexpected primary domain: %+v (%v)", publication, err)
			}
			return publication
		}

		add(newSessionClient(t), alias, http.StatusUnauthorized)
		add(otherHTTP, alias, http.StatusForbidden)
		remove(otherHTTP, host, http.StatusForbidden)
		add(ownerHTTP, "reserved.localhost", http.StatusConflict)
		add(ownerHTTP, "worker.localhost", http.StatusConflict)
		add(ownerHTTP, "foreign.localhost", http.StatusConflict)
		add(ownerHTTP, "invalid..localhost", http.StatusBadRequest)
		remove(ownerHTTP, host, http.StatusConflict)
		before := primary(host)

		add(ownerHTTP, "ALIAS.Localhost.", http.StatusOK)
		add(ownerHTTP, alias, http.StatusOK)
		if snapshot, _, err := store.RouteSnapshot(t.Context()); err != nil || snapshot != activeSnapshot+1 {
			t.Fatalf("add and retry advanced snapshot to %d: %v", snapshot, err)
		}
		domains := listDomains(otherHTTP)
		if len(domains) != 2 || !domains[0].Primary || domains[0].Hostname != host ||
			domains[1].Primary || domains[1].Hostname != alias {
			t.Fatalf("unexpected published domains: %+v", domains)
		}
		check(front, alias, "/", http.StatusOK, "first")
		check(front, host, "/", http.StatusOK, "first")

		remove(ownerHTTP, host, http.StatusNoContent)
		remove(ownerHTTP, host, http.StatusNoContent)
		after := primary(alias)
		if !after.Revision.After(before.Revision) {
			t.Fatal("primary change did not advance the publication revision")
		}
		check(front, host, "/", http.StatusNotFound, notFound)
		check(front, alias, "/", http.StatusOK, "first")
		if snapshot, _, err := store.RouteSnapshot(t.Context()); err != nil || snapshot != activeSnapshot+2 {
			t.Fatalf("remove and retry advanced snapshot to %d: %v", snapshot, err)
		}
		recovered, _ := newFront()
		check(recovered, host, "/", http.StatusNotFound, notFound)
		check(recovered, alias, "/", http.StatusOK, "first")

		add(ownerHTTP, host, http.StatusOK)
		remove(ownerHTTP, alias, http.StatusNoContent)
		primary(host)
		add(ownerHTTP, alias, http.StatusOK)
		check(front, "foreign.localhost", "/", http.StatusOK, "existing project route")
		for index := range database.MaxStaticSiteDomains - 2 {
			add(ownerHTTP, fmt.Sprintf("extra-%d.localhost", index), http.StatusOK)
		}
		limitSnapshot, _, err := store.RouteSnapshot(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		add(ownerHTTP, alias, http.StatusOK)
		add(ownerHTTP, "overflow.localhost", http.StatusConflict)
		if snapshot, _, err := store.RouteSnapshot(t.Context()); err != nil || snapshot != limitSnapshot {
			t.Fatalf("a duplicate or rejected domain changed the snapshot to %d: %v", snapshot, err)
		}
		if domains := listDomains(ownerHTTP); len(domains) != database.MaxStaticSiteDomains {
			t.Fatalf("unexpected number of domains: %d", len(domains))
		}
		check(front, "overflow.localhost", "/", http.StatusNotFound, notFound)
		remove(ownerHTTP, "extra-0.localhost", http.StatusNoContent)
		add(ownerHTTP, "overflow.localhost", http.StatusOK)
		remove(ownerHTTP, "overflow.localhost", http.StatusNoContent)
		for index := 1; index < database.MaxStaticSiteDomains-2; index++ {
			remove(ownerHTTP, fmt.Sprintf("extra-%d.localhost", index), http.StatusNoContent)
		}
	})
	activeSnapshot, _, err = store.RouteSnapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	t.Run("switch and restore published versions", func(t *testing.T) {
		type activePublication struct {
			VersionID uuid.UUID `json:"version_id"`
			Hostname  string    `json:"hostname"`
			URL       string    `json:"url"`
			Revision  time.Time `json:"revision"`
		}
		sitePath := api.URL + "/api/v1/projects/" + owner.ID + "/sites/site"
		activateURL := func(version uuid.UUID) string {
			return sitePath + "/versions/" + version.String() + "/activate"
		}
		decode := func(response *http.Response) activePublication {
			t.Helper()
			defer response.Body.Close()
			var result activePublication
			if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
				t.Fatal(err)
			}
			return result
		}
		read := func(client *http.Client) activePublication {
			t.Helper()
			return decode(memberRequest(t, client, http.MethodGet, sitePath+"/publication", nil, http.StatusOK))
		}
		activate := func(client *http.Client, id uuid.UUID, revision time.Time, want int) activePublication {
			t.Helper()
			response := memberRequest(t, client, http.MethodPost, activateURL(id), map[string]time.Time{"expected_revision": revision}, want)
			if want != http.StatusOK {
				response.Body.Close()
				return activePublication{}
			}
			return decode(response)
		}

		a, b := first.JSON201.Id, second.JSON201.Id
		initial := read(otherHTTP)
		if initial.VersionID != a || initial.Hostname != host || initial.URL != wantURL || initial.Revision.IsZero() {
			t.Fatalf("unexpected first publication: %+v", initial)
		}
		activate(otherHTTP, b, initial.Revision, http.StatusForbidden)
		activate(ownerHTTP, otherVersion.JSON201.Id, initial.Revision, http.StatusNotFound)
		activate(ownerHTTP, b, time.Time{}, http.StatusBadRequest)
		switched := activate(ownerHTTP, b, initial.Revision, http.StatusOK)
		if switched.VersionID != b || switched.Hostname != host || switched.URL != wantURL || !switched.Revision.After(initial.Revision) {
			t.Fatalf("unexpected switched publication: %+v", switched)
		}
		assertHeaders(check(front, host, "/", http.StatusOK, "second"), expectedB)
		assertHeaders(check(front, alias, "/", http.StatusOK, "second"), expectedB)
		check(front, host, "/private.css", http.StatusOK, "")

		replay := activate(ownerHTTP, b, initial.Revision, http.StatusOK)
		if replay != switched {
			t.Fatalf("retry changed publication: %+v != %+v", replay, switched)
		}
		if snapshot, _, err := store.RouteSnapshot(t.Context()); err != nil || snapshot != activeSnapshot+1 {
			t.Fatalf("switch and retry advanced the snapshot to %d: %v", snapshot, err)
		}
		activate(ownerHTTP, a, initial.Revision, http.StatusConflict)
		broken := uploadPublicationVersion(t, ownerAPI, owner.ID, "broken")
		brokenVersion, err := sites.Version(t.Context(), owner.ID, "site", broken)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(storage, "versions", brokenVersion.Directory, "index.html")); err != nil {
			t.Fatal(err)
		}
		activate(ownerHTTP, broken, switched.Revision, http.StatusConflict)
		assertHeaders(check(front, host, "/", http.StatusOK, "second"), expectedB)
		if current := read(ownerHTTP); current != switched {
			t.Fatalf("failed switches changed publication: %+v", current)
		}

		restored := activate(ownerHTTP, a, switched.Revision, http.StatusOK)
		if restored.VersionID != a || !restored.Revision.After(switched.Revision) {
			t.Fatalf("unexpected restored publication: %+v", restored)
		}
		check(front, host, "/", http.StatusOK, "first")
		activate(ownerHTTP, b, initial.Revision, http.StatusConflict)

		third := uploadPublicationVersion(t, ownerAPI, owner.ID, "third")
		type result struct {
			code   int
			target uuid.UUID
			err    error
		}
		start := make(chan struct{})
		results := make(chan result, 2)
		payload, err := json.Marshal(map[string]time.Time{"expected_revision": restored.Revision})
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range []uuid.UUID{b, third} {
			go func() {
				<-start
				request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, activateURL(id), bytes.NewReader(payload))
				if err != nil {
					results <- result{err: err}
					return
				}
				request.Header.Set("Content-Type", "application/json")
				response, err := ownerHTTP.Do(request)
				if err != nil {
					results <- result{err: err}
					return
				}
				response.Body.Close()
				results <- result{code: response.StatusCode, target: id}
			}()
		}
		close(start)
		var winner uuid.UUID
		var failures int
		for range 2 {
			outcome := <-results
			if outcome.err != nil {
				t.Fatal(outcome.err)
			}
			switch outcome.code {
			case http.StatusOK:
				winner = outcome.target
			case http.StatusConflict:
				failures++
			default:
				t.Fatalf("unexpected concurrent status %d", outcome.code)
			}
		}
		if failures != 1 || winner == uuid.Nil || read(ownerHTTP).VersionID != winner {
			t.Fatalf("unexpected concurrent result: winner=%s conflicts=%d", winner, failures)
		}
		if snapshot, _, err := store.RouteSnapshot(t.Context()); err != nil || snapshot != activeSnapshot+3 {
			t.Fatalf("unexpected snapshot after concurrent switches: %d (%v)", snapshot, err)
		}
		want := "second"
		if winner == third {
			want = "third"
		}
		check(front, host, "/", http.StatusOK, want)
		recovered, _ := newFront()
		for _, hostname := range []string{host, alias} {
			headers := check(recovered, hostname, "/", http.StatusOK, want)
			if winner == b {
				assertHeaders(headers, expectedB)
			} else {
				assertHeaders(headers, map[string]string{"Cache-Control": "no-cache", "X-Frame-Options": ""})
			}
		}
		check(recovered, "worker.localhost", "/", http.StatusOK, "existing project route")

		current := read(ownerHTTP)
		activate(ownerHTTP, a, current.Revision, http.StatusOK)
		oldTag := check(front, host, "/", http.StatusOK, "first").Get("ETag")
		newHeaders := `{"Cache-Control":"no-cache"}`
		same, err := ownerAPI.UploadStaticSiteVersionWithBodyWithResponse(t.Context(), owner.ID, "site",
			&apigen.UploadStaticSiteVersionParams{XCloudletSiteHeaders: &newHeaders},
			"application/zip", bytes.NewReader(siteZIP(t, "first", "app.css")))
		if err != nil || same.JSON201 == nil {
			t.Fatalf("upload same bytes with changed response headers: %v (%v)", same, err)
		}
		activate(ownerHTTP, same.JSON201.Id, read(ownerHTTP).Revision, http.StatusOK)
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, front.URL+"/", nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Host = host
		request.Header.Set("If-None-Match", oldTag)
		response, err := front.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		if err != nil || string(data) != "first" || response.StatusCode != http.StatusOK || response.Header.Get("ETag") == oldTag {
			t.Fatalf("old validator returned %d and %q: %v (%v)", response.StatusCode, data, response.Header, err)
		}
		assertHeaders(response.Header, map[string]string{"Content-Security-Policy": "", "Cache-Control": "no-cache", "Last-Modified": ""})
	})
	t.Run("unpublish", func(t *testing.T) {
		publicationURL := api.URL + "/api/v1/projects/" + owner.ID + "/sites/site/publication"
		memberRequest(t, newSessionClient(t), http.MethodDelete, publicationURL, nil, http.StatusUnauthorized).Body.Close()
		memberRequest(t, otherHTTP, http.MethodDelete, publicationURL, nil, http.StatusForbidden).Body.Close()
		memberRequest(t, ownerHTTP, http.MethodDelete, api.URL+"/api/v1/projects/"+other.ID+"/sites/site/publication", nil, http.StatusNotFound).Body.Close()
		memberRequest(t, ownerHTTP, http.MethodDelete, api.URL+"/api/v1/projects/"+owner.ID+"/sites/missing/publication", nil, http.StatusNotFound).Body.Close()
		snapshot, _, err := store.RouteSnapshot(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			memberRequest(t, ownerHTTP, http.MethodDelete, publicationURL, nil, http.StatusNoContent).Body.Close()
			actual, _, err := store.RouteSnapshot(t.Context())
			if err != nil || actual != snapshot+1 {
				t.Fatalf("unpublish snapshot = %d, want %d: %v", actual, snapshot+1, err)
			}
		}
		memberRequest(t, ownerHTTP, http.MethodGet, publicationURL, nil, http.StatusNotFound).Body.Close()
		memberRequest(t, ownerHTTP, http.MethodGet, api.URL+"/api/v1/projects/"+owner.ID+"/sites/site/versions/"+first.JSON201.Id.String(), nil, http.StatusOK).Body.Close()
		check(front, host, "/", http.StatusNotFound, notFound)
		check(front, "worker.localhost", "/", http.StatusOK, "existing project route")
		afterRestart, _ := newFront()
		check(afterRestart, host, "/", http.StatusNotFound, notFound)
		publish(ownerHTTP, owner.ID, first.JSON201.Id, host, http.StatusOK)
		check(front, host, "/", http.StatusOK, "first")
	})

	t.Run("publish response headers at the upload limit", func(t *testing.T) {
		const prefix = `{"Cache-Control":"no-cache","Content-Security-Policy":"default-src 'self'; report-uri /`
		const suffix = `"}`
		const remaining = 4096 - len(prefix) - len(suffix)
		// JSON escapes the backslashes, keeping the decoded header value within 2048 bytes.
		const policyPrefix = "default-src 'self'; report-uri /"
		padding := strings.Repeat("x", remaining%2)
		headers := prefix + strings.Repeat(`\\`, remaining/2) + padding + suffix
		upload := func(raw string) *apigen.UploadStaticSiteVersionResponse {
			t.Helper()
			uploaded, err := ownerAPI.UploadStaticSiteVersionWithBodyWithResponse(t.Context(), owner.ID, "header-limit",
				&apigen.UploadStaticSiteVersionParams{XCloudletSiteHeaders: &raw},
				"application/zip", bytes.NewReader(siteZIP(t, "header limit")))
			if err != nil {
				t.Fatal(err)
			}
			return uploaded
		}
		if rejected := upload(headers[:len(headers)-1] + " }"); rejected.StatusCode() != http.StatusBadRequest ||
			!bytes.Contains(rejected.Body, []byte("exceeds 4096 bytes")) {
			t.Fatalf("oversized upload returned %d: %s", rejected.StatusCode(), rejected.Body)
		}
		accepted := upload(headers)
		if accepted.JSON201 == nil {
			t.Fatalf("upload at the limit returned %d: %s", accepted.StatusCode(), accepted.Body)
		}
		endpoint := api.URL + "/api/v1/projects/" + owner.ID + "/sites/header-limit/versions/" + accepted.JSON201.Id.String() + "/publish"
		const hostname = "header-limit.localhost"
		memberRequest(t, ownerHTTP, http.MethodPost, endpoint, map[string]string{"hostname": hostname}, http.StatusOK).Body.Close()
		want := map[string]string{
			"Cache-Control": "no-cache", "Content-Security-Policy": policyPrefix + strings.Repeat(`\`, remaining/2) + padding,
		}
		assertHeaders(check(front, hostname, "/", http.StatusOK, "header limit"), want)
		restarted, _ := newFront()
		assertHeaders(check(restarted, hostname, "/", http.StatusOK, "header limit"), want)
	})
}

func uploadPublicationVersion(t *testing.T, client *apigen.ClientWithResponses, project, content string) uuid.UUID {
	t.Helper()
	response, err := client.UploadStaticSiteVersionWithBodyWithResponse(t.Context(), project, "site", nil, "application/zip", bytes.NewReader(siteZIP(t, content)))
	if err != nil || response.JSON201 == nil {
		t.Fatalf("upload %s: %v, %v", content, response, err)
	}
	return response.JSON201.Id
}
