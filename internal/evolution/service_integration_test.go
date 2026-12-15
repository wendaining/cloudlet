//go:build integration

package evolution_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/controlplane"
	"github.com/wendaining/cloudlet/internal/database"
)

func setupIntegrationGitRepo(t *testing.T) (string, []string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git executable not available")
	}

	tmp := t.TempDir()
	work := filepath.Join(tmp, "work")
	bare := filepath.Join(tmp, "repo.git")

	run := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		if dir != "" {
			cmd.Dir = dir
		}
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Cloudlet Test",
			"GIT_AUTHOR_EMAIL=test@cloudlet.local",
			"GIT_COMMITTER_NAME=Cloudlet Test",
			"GIT_COMMITTER_EMAIL=test@cloudlet.local",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	run("", "init", "-b", "main", work)
	if err := os.WriteFile(filepath.Join(work, "router.go"), []byte("package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"minimal\")\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(work, "add", "router.go")
	run(work, "commit", "-m", "feat(router): minimal router implementation")
	c1 := run(work, "rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(work, "router.go"), []byte("package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"minimal\")\n\tfmt.Println(\"validation\")\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(work, "add", "router.go")
	run(work, "commit", "-m", "fix(router): add validation check")
	c2 := run(work, "rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(work, "README.md"), []byte("# Router\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(work, "add", "README.md")
	run(work, "commit", "-m", "docs(router): document router behavior")
	c3 := run(work, "rev-parse", "HEAD")

	run("", "clone", "--bare", work, bare)
	run("", "--git-dir="+bare, "update-server-info")

	srv := httptest.NewServer(http.FileServer(http.Dir(bare)))
	t.Cleanup(srv.Close)
	return srv.URL, []string{c1, c2, c3}
}

func TestEvolutionEndToEndViaMCPAndPermissions(t *testing.T) {
	ctx := context.Background()
	imagesFile, err := os.ReadFile(filepath.Join("..", "..", "configs", "images.json"))
	if err != nil {
		t.Fatal(err)
	}
	var images map[string]string
	if err := json.Unmarshal(imagesFile, &images); err != nil {
		t.Fatal(err)
	}
	container, err := postgres.Run(ctx, images["postgres"],
		postgres.WithDatabase("cloudlet"), postgres.WithUsername("cloudlet"),
		postgres.WithPassword("evolution-integration-password"),
		testcontainers.WithCmd("postgres"), postgres.BasicWaitStrategies())
	if container != nil {
		t.Cleanup(func() {
			if err := container.Terminate(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	if err != nil {
		t.Fatal(err)
	}
	connection, err := container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	store, err := database.Open(ctx, connection)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.SQL.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	const ownerEmail, ownerPass = "evo-owner@cloudlet.local", "evo-owner-integration-password"
	const viewerEmail, viewerPass = "evo-viewer@cloudlet.local", "evo-viewer-integration-password"
	const otherEmail, otherPass = "evo-other@cloudlet.local", "evo-other-integration-password"
	for _, u := range []struct{ e, p string }{
		{ownerEmail, ownerPass},
		{viewerEmail, viewerPass},
		{otherEmail, otherPass},
	} {
		if err := store.SeedUser(ctx, u.e, u.p); err != nil {
			t.Fatal(err)
		}
	}
	owner, err := store.Authenticate(ctx, ownerEmail, ownerPass)
	if err != nil {
		t.Fatal(err)
	}
	viewer, err := store.Authenticate(ctx, viewerEmail, viewerPass)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, owner.ID, "Evolution Integration Project")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertProjectMember(ctx, project.ID, viewer.ID, "viewer"); err != nil {
		t.Fatal(err)
	}

	storageDir := t.TempDir()
	srv := httptest.NewUnstartedServer(nil)
	endpoint := "http://" + srv.Listener.Addr().String()
	handler, closeSessions, err := controlplane.NewHandlerWithMCP(store, nil, nil, config.Config{
		Instance:             "evolution-integration",
		Environment:          "development",
		PublicOrigin:         "http://localhost",
		SiteStorageDirectory: storageDir,
	}, slog.Default(), endpoint)
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = handler
	srv.Start()
	t.Cleanup(func() {
		srv.Close()
		closeSessions()
	})

	login := func(email, password string) *http.Client {
		t.Helper()
		jar, err := cookiejar.New(nil)
		if err != nil {
			t.Fatal(err)
		}
		client := &http.Client{
			Jar:       jar,
			Transport: &http.Transport{Proxy: nil},
		}
		body, _ := json.Marshal(map[string]string{"email": email, "password": password})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/api/v1/auth/login", strings.NewReader(string(body)))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("login status = %d", resp.StatusCode)
		}
		return client
	}

	ownerHTTP := login(ownerEmail, ownerPass)
	viewerHTTP := login(viewerEmail, viewerPass)
	otherHTTP := login(otherEmail, otherPass)

	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "evolution-test", Version: "1.0.0"}, nil)
	session, err := mcpClient.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:             srv.URL + "/mcp",
		HTTPClient:           ownerHTTP,
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })

	callMCP := func(name string, args map[string]any, dst any) {
		t.Helper()
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("MCP %s failed: %v", name, err)
		}
		if res.IsError {
			t.Fatalf("MCP %s returned error: %+v", name, res.Content)
		}
		raw, err := json.Marshal(res.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, dst); err != nil {
			t.Fatalf("decode %s: %v", name, err)
		}
	}

	repoURL, commits := setupIntegrationGitRepo(t)

	var created apigen.EvolutionRunSummary
	callMCP("create_evolution_run", map[string]any{
		"project_id":             project.ID,
		"title":                  "Router Evolution",
		"repo_url":               repoURL,
		"feature_query":          "router",
		"default_verify_command": []string{"go", "run", "router.go"},
	}, &created)
	if created.Source != "mcp" || !created.MirrorReady {
		t.Fatalf("unexpected created run: %+v", created)
	}

	var hist struct {
		Entries []apigen.EvolutionHistoryEntry `json:"entries"`
	}
	callMCP("search_evolution_history", map[string]any{
		"project_id": project.ID,
		"run_id":     created.Id.String(),
		"query":      "minimal",
	}, &hist)
	if len(hist.Entries) != 1 || hist.Entries[0].CommitSha != commits[0] {
		t.Fatalf("unexpected history: %+v", hist)
	}

	var checkout apigen.EvolutionCheckout
	callMCP("checkout_evolution_commit", map[string]any{
		"project_id": project.ID,
		"run_id":     created.Id.String(),
		"commit_ref": commits[0],
	}, &checkout)
	if checkout.State != "active" {
		t.Fatalf("expected active checkout, got %+v", checkout)
	}

	var inspected apigen.EvolutionInspectResult
	callMCP("inspect_evolution_commit", map[string]any{
		"project_id": project.ID,
		"run_id":     created.Id.String(),
		"commit_ref": commits[1],
		"path":       "router.go",
		"base_ref":   commits[0],
	}, &inspected)
	if inspected.Mode != "diff" || inspected.Content == nil || !strings.Contains(*inspected.Content, "+	fmt.Println(\"validation\")") {
		t.Fatalf("unexpected inspect diff: %+v", inspected)
	}

	var verified apigen.EvolutionVerification
	callMCP("verify_evolution_commit", map[string]any{
		"project_id": project.ID,
		"run_id":     created.Id.String(),
		"commit_ref": commits[0],
	}, &verified)
	if verified.Status != "passed" || verified.ExitCode != 0 {
		t.Fatalf("unexpected verification: %+v", verified)
	}

	var saved apigen.EvolutionRunDetail
	callMCP("save_evolution_graph", map[string]any{
		"project_id": project.ID,
		"run_id":     created.Id.String(),
		"summary":    "Two-stage router evolution",
		"stages": []map[string]any{
			{"stage_key": "stage-1", "title": "Minimal Prototype", "summary": "Initial minimal router", "goal": "Core routing"},
			{"stage_key": "stage-2", "title": "Hardening & Docs", "summary": "Add validation and docs", "goal": "Reliability"},
		},
		"commits": []map[string]any{
			{"commit_ref": commits[0], "stage_key": "stage-1", "role": "minimal_intro", "change_summary": "Minimal implementation"},
			{"commit_ref": commits[1], "stage_key": "stage-2", "role": "evolution", "change_summary": "Validation added"},
			{"commit_ref": commits[2], "stage_key": "stage-2", "role": "current", "change_summary": "Documentation added"},
		},
	}, &saved)
	if len(saved.Stages) != 2 || len(saved.Commits) != 3 || saved.Commits[0].LatestVerification == nil {
		t.Fatalf("unexpected saved graph: %+v", saved)
	}

	var cleanupRes struct {
		RunID        string `json:"run_id"`
		CleanedCount int    `json:"cleaned_count"`
	}
	callMCP("cleanup_evolution_checkouts", map[string]any{
		"project_id": project.ID,
		"run_id":     created.Id.String(),
	}, &cleanupRes)
	if cleanupRes.CleanedCount != 2 {
		t.Fatalf("expected 2 cleaned checkouts, got %+v", cleanupRes)
	}

	// Verify fake commit SHA is rejected with 400.
	badGraphBody := strings.NewReader(`{"stages":[{"stage_key":"s1","title":"Bad"}],"commits":[{"commit_ref":"deadbeefdeadbeef","stage_key":"s1","role":"minimal_intro"}]}`)
	badReq, _ := http.NewRequestWithContext(ctx, http.MethodPut, srv.URL+"/api/v1/projects/"+project.ID+"/evolutions/"+created.Id.String()+"/graph", badGraphBody)
	badReq.Header.Set("Content-Type", "application/json")
	badResp, err := ownerHTTP.Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for nonexistent commit SHA, got %d", badResp.StatusCode)
	}

	// Verify viewer can read but cannot write/cleanup (403).
	vGet, err := viewerHTTP.Get(srv.URL + "/api/v1/projects/" + project.ID + "/evolutions/" + created.Id.String())
	if err != nil {
		t.Fatal(err)
	}
	vGet.Body.Close()
	if vGet.StatusCode != http.StatusOK {
		t.Fatalf("viewer GET status = %d", vGet.StatusCode)
	}
	vPost, err := viewerHTTP.Post(srv.URL+"/api/v1/projects/"+project.ID+"/evolutions/"+created.Id.String()+"/actions", "application/json", strings.NewReader(`{"action":"cleanup"}`))
	if err != nil {
		t.Fatal(err)
	}
	vPost.Body.Close()
	if vPost.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer POST cleanup status = %d", vPost.StatusCode)
	}

	// Verify non-member gets 404.
	oGet, err := otherHTTP.Get(srv.URL + "/api/v1/projects/" + project.ID + "/evolutions")
	if err != nil {
		t.Fatal(err)
	}
	oGet.Body.Close()
	if oGet.StatusCode != http.StatusNotFound {
		t.Fatalf("non-member GET status = %d", oGet.StatusCode)
	}
}
