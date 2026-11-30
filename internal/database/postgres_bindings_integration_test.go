//go:build integration

package database_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/controlplane"
)

func TestPostgresBindingHTTP(t *testing.T) {
	ctx := t.Context()
	store, _, _ := openIntegrationDatabase(t, ctx)
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	business, dsn, _ := openIntegrationDatabase(t, ctx)
	if _, err := business.SQL.ExecContext(ctx, `CREATE ROLE old_app LOGIN PASSWORD 'expired-test-password' VALID UNTIL '2000-01-01'`); err != nil {
		t.Fatal(err)
	}
	if _, err := business.SQL.ExecContext(ctx, `CREATE ROLE new_app LOGIN PASSWORD 'new-test-password'`); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		"CREATE ROLE readonly_app LOGIN PASSWORD 'readonly-test-password'",
		"CREATE TABLE public.rotation_probe (id uuid PRIMARY KEY)",
		"GRANT SELECT ON public.rotation_probe TO readonly_app",
		"GRANT SELECT, INSERT ON public.rotation_probe TO new_app",
	} {
		if _, err := business.SQL.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	endpoint, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(endpoint.Port())
	if err != nil {
		t.Fatal(err)
	}
	const password = "integration-account-password"
	emails := []string{"db-owner@cloudlet.local", "db-other@cloudlet.local"}
	owner, other := makeProjectOwners(t, store, emails, password)
	key := make([]byte, 32)
	createSecret := func(project, name, value string) uuid.UUID {
		t.Helper()
		version, err := store.CreateProjectSecretVersion(ctx, project, name, value, key)
		if err != nil {
			t.Fatal(err)
		}
		return uuid.MustParse(version.ID)
	}
	valid := createSecret(owner.ID, "business", `{"username":"cloudlet","password":"integration-database-password"}`)
	replacement := createSecret(owner.ID, "business", `{"username":"new_app","password":"new-test-password"}`)
	readonly := createSecret(owner.ID, "business", `{"username":"readonly_app","password":"readonly-test-password"}`)
	expired := createSecret(owner.ID, "expired", `{"username":"old_app","password":"expired-test-password"}`)
	foreign := createSecret(other.ID, "business", `{"username":"foreign","password":"foreign-secret"}`)

	handler, cleanup := controlplane.NewHandler(store, config.Config{Instance: "integration", Environment: "development", PublicOrigin: "http://localhost", SecretKey: key}, slog.Default())
	t.Cleanup(cleanup)
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	ownerHTTP := newSessionClient(t)
	otherHTTP := newSessionClient(t)
	authenticatedAPI(t, server.URL, ownerHTTP, emails[0], password)
	authenticatedAPI(t, server.URL, otherHTTP, emails[1], password)

	root := server.URL + "/api/v1/projects/" + owner.ID + "/postgres-bindings"
	body := func(response *http.Response) string {
		t.Helper()
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"integration-database-password", "expired-test-password", "new-test-password", "readonly-test-password", "foreign-secret"} {
			if strings.Contains(string(data), secret) {
				t.Fatal("response contains a secret")
			}
		}
		return string(data)
	}
	input := apigen.PostgresBindingInput{Name: "orders", Host: endpoint.Hostname(), Port: port, Database: "cloudlet", SecretVersionId: valid}
	createdResponse := memberRequest(t, ownerHTTP, http.MethodPost, root, input, http.StatusCreated)
	if createdResponse.Header.Get("Location") != "/api/v1/projects/"+owner.ID+"/postgres-bindings/orders" {
		t.Fatal("incorrect binding location")
	}
	var created, read apigen.PostgresBinding
	if err := json.Unmarshal([]byte(body(createdResponse)), &created); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(body(memberRequest(t, ownerHTTP, http.MethodGet, root+"/orders", nil, http.StatusOK))), &read); err != nil {
		t.Fatal(err)
	}
	if created.Name != input.Name || created.Host != input.Host || created.Port != input.Port ||
		created.Database != input.Database || created.SecretVersionId != valid || created.VerifiedAt.IsZero() || created != read {
		t.Fatalf("unexpected binding: created=%+v read=%+v", created, read)
	}
	body(memberRequest(t, ownerHTTP, http.MethodPost, root, input, http.StatusConflict))
	body(memberRequest(t, otherHTTP, http.MethodGet, root+"/orders", nil, http.StatusNotFound))

	bindingURL := root + "/orders"
	rotation := apigen.PostgresBindingCredentialRotation{ExpectedSecretVersionId: valid, SecretVersionId: replacement, ProbeTable: "public.rotation_probe"}
	invalidProbe := rotation
	invalidProbe.ProbeTable = "rotation_probe"
	body(memberRequest(t, ownerHTTP, http.MethodPatch, bindingURL, invalidProbe, http.StatusBadRequest))
	body(memberRequest(t, otherHTTP, http.MethodPatch, bindingURL, rotation, http.StatusNotFound))
	otherUser, err := store.UserByEmail(ctx, emails[1])
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertProjectMember(ctx, owner.ID, otherUser.ID, "viewer"); err != nil {
		t.Fatal(err)
	}
	body(memberRequest(t, otherHTTP, http.MethodPatch, bindingURL, rotation, http.StatusForbidden))
	body(memberRequest(t, ownerHTTP, http.MethodPatch, root+"/missing", rotation, http.StatusNotFound))
	rotation.SecretVersionId = foreign
	body(memberRequest(t, ownerHTTP, http.MethodPatch, bindingURL, rotation, http.StatusNotFound))
	rotation.SecretVersionId = readonly
	if failed := body(memberRequest(t, ownerHTTP, http.MethodPatch, bindingURL, rotation, http.StatusUnprocessableEntity)); !strings.Contains(failed, "验证表读写失败") {
		t.Fatalf("read-only role did not fail the read/write probe: %s", failed)
	}
	rotation.SecretVersionId = expired
	body(memberRequest(t, ownerHTTP, http.MethodPatch, bindingURL, rotation, http.StatusUnprocessableEntity))
	if err := json.Unmarshal([]byte(body(memberRequest(t, ownerHTTP, http.MethodGet, bindingURL, nil, http.StatusOK))), &read); err != nil || read != created {
		t.Fatalf("failed rotation changed binding: %+v (%v)", read, err)
	}
	rotation.SecretVersionId = replacement
	var rotated apigen.PostgresBinding
	if err := json.Unmarshal([]byte(body(memberRequest(t, ownerHTTP, http.MethodPatch, bindingURL, rotation, http.StatusOK))), &rotated); err != nil {
		t.Fatal(err)
	}
	if rotated.SecretVersionId != replacement || rotated.VerifiedAt.IsZero() ||
		!(rotated.Name == created.Name && rotated.Host == created.Host && rotated.Port == created.Port && rotated.Database == created.Database) {
		t.Fatalf("unexpected rotated binding: %+v, original: %+v, want version: %s", rotated, created, replacement)
	}
	var probeRows int
	if err := business.SQL.QueryRowContext(ctx, "SELECT count(*) FROM public.rotation_probe").Scan(&probeRows); err != nil || probeRows != 0 {
		t.Fatalf("read/write probe left %d rows: %v", probeRows, err)
	}
	body(memberRequest(t, ownerHTTP, http.MethodPatch, bindingURL, rotation, http.StatusConflict))
	rotation.ExpectedSecretVersionId = replacement
	if err := json.Unmarshal([]byte(body(memberRequest(t, ownerHTTP, http.MethodPatch, bindingURL, rotation, http.StatusOK))), &read); err != nil || read != rotated {
		t.Fatalf("already active version changed binding: %+v (%v)", read, err)
	}

	input.Name, input.SecretVersionId = "expired", expired
	failed := body(memberRequest(t, ownerHTTP, http.MethodPost, root, input, http.StatusUnprocessableEntity))
	if !strings.Contains(failed, "身份验证失败") {
		t.Fatalf("expected authentication diagnostic, got %s", failed)
	}
	body(memberRequest(t, ownerHTTP, http.MethodGet, root+"/expired", nil, http.StatusNotFound))

	input.Name, input.SecretVersionId = "foreign", foreign
	body(memberRequest(t, ownerHTTP, http.MethodPost, root, input, http.StatusNotFound))
	body(memberRequest(t, ownerHTTP, http.MethodGet, root+"/foreign", nil, http.StatusNotFound))
}
