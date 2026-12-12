package evolution

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateRepoURL(t *testing.T) {
	valid := []string{
		"https://github.com/wendaining/cloudlet.git",
		"http://127.0.0.1:8080/repo.git",
		"http://localhost:9000/test.git",
		"http://[::1]:8080/repo.git",
	}
	for _, raw := range valid {
		if _, err := ValidateRepoURL(raw); err != nil {
			t.Fatalf("expected valid URL %q, got %v", raw, err)
		}
	}

	invalid := []string{
		"",
		"   ",
		"-upload-pack=evil",
		"file:///etc/passwd",
		"ssh://git@github.com/org/repo.git",
		"http://example.com/repo.git",
		"https://user:pass@github.com/org/repo.git",
		"/local/path/repo",
	}
	for _, raw := range invalid {
		if _, err := ValidateRepoURL(raw); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for %q, got %v", raw, err)
		}
	}
}

func TestValidateRelPathAndRef(t *testing.T) {
	if _, err := validateRelPath("../secret"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for parent traversal, got %v", err)
	}
	if _, err := validateRelPath(".git/config"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for .git path, got %v", err)
	}
	if _, err := validateRelPath("/abs/path"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for abs path, got %v", err)
	}
	if got, err := validateRelPath("pkg/core.txt"); err != nil || got != "pkg/core.txt" {
		t.Fatalf("expected pkg/core.txt, got %q, %v", got, err)
	}
	if _, err := validateRef("--exec=evil"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for option-like ref, got %v", err)
	}
	if _, err := validateRef("HEAD~1"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for tilde ref, got %v", err)
	}
}

func setupHTTPGitRepo(t *testing.T) (string, []string) {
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
	if err := os.WriteFile(filepath.Join(work, "router.go"), []byte("package main\n\nimport (\n\t\"fmt\"\n\t\"os\"\n)\n\nfunc main() {\n\tfmt.Println(\"minimal\")\n\tif v := os.Getenv(\"CLOUDLET_SECRET_KEY\"); v != \"\" {\n\t\tfmt.Println(\"LEAKED=\" + v)\n\t}\n}\n"), 0o644); err != nil {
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

	if err := os.WriteFile(filepath.Join(work, "fail.go"), []byte("package main\n\nimport (\n\t\"fmt\"\n\t\"os\"\n)\n\nfunc main() {\n\tfmt.Fprintln(os.Stderr, \"boom\")\n\tos.Exit(2)\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(work, "add", "fail.go")
	run(work, "commit", "-m", "feat(router): add failure probe")
	c3 := run(work, "rev-parse", "HEAD")

	run("", "clone", "--bare", work, bare)
	run("", "--git-dir="+bare, "update-server-info")

	srv := httptest.NewServer(http.FileServer(http.Dir(bare)))
	t.Cleanup(srv.Close)

	return srv.URL, []string{c1, c2, c3}
}

func TestGitMirrorHistoryWorktreeInspectVerifyAndCleanup(t *testing.T) {
	ctx := context.Background()
	repoURL, commits := setupHTTPGitRepo(t)
	root := t.TempDir()
	mirrorDir := filepath.Join(root, "mirror.git")

	if err := CloneMirror(ctx, repoURL, mirrorDir); err != nil {
		t.Fatalf("CloneMirror: %v", err)
	}

	entries, err := SearchHistory(ctx, mirrorDir, "minimal", "", 10)
	if err != nil {
		t.Fatalf("SearchHistory: %v", err)
	}
	if len(entries) != 1 || entries[0].CommitSHA != commits[0] {
		t.Fatalf("unexpected history entries: %+v", entries)
	}

	wt1 := filepath.Join(root, "checkouts", commits[0][:12])
	wt2 := filepath.Join(root, "checkouts", commits[2][:12])
	if err := CheckoutWorktree(ctx, mirrorDir, wt1, commits[0]); err != nil {
		t.Fatalf("CheckoutWorktree c1: %v", err)
	}
	if err := CheckoutWorktree(ctx, mirrorDir, wt2, commits[2]); err != nil {
		t.Fatalf("CheckoutWorktree c3: %v", err)
	}

	treeRes, err := InspectWorktree(ctx, mirrorDir, wt1, commits[0], "", "")
	if err != nil {
		t.Fatalf("InspectWorktree tree: %v", err)
	}
	if treeRes.Mode != "tree" || len(treeRes.Files) != 1 || treeRes.Files[0] != "router.go" {
		t.Fatalf("unexpected tree inspect result: %+v", treeRes)
	}

	diffRes, err := InspectWorktree(ctx, mirrorDir, wt2, commits[2], "router.go", commits[0])
	if err != nil {
		t.Fatalf("InspectWorktree diff: %v", err)
	}
	if diffRes.Mode != "diff" || !strings.Contains(diffRes.Content, "+	fmt.Println(\"validation\")") {
		t.Fatalf("unexpected diff result: %+v", diffRes)
	}

	t.Setenv("CLOUDLET_SECRET_KEY", "should-not-leak")
	passRes, err := RunVerification(ctx, wt1, filepath.Join(root, "tmp"), []string{"go", "run", "router.go"}, 30)
	if err != nil {
		t.Fatalf("RunVerification pass: %v", err)
	}
	if passRes.Status != VerificationPassed || passRes.ExitCode != 0 || !strings.Contains(passRes.Output, "minimal") {
		t.Fatalf("unexpected pass verify result: %+v", passRes)
	}
	if strings.Contains(passRes.Output, "should-not-leak") {
		t.Fatalf("expected CLOUDLET_SECRET_KEY not to leak to verification subprocess, output: %q", passRes.Output)
	}

	failRes, err := RunVerification(ctx, wt2, filepath.Join(root, "tmp"), []string{"go", "run", "fail.go"}, 30)
	if err != nil {
		t.Fatalf("RunVerification fail: %v", err)
	}
	if failRes.Status != VerificationFailed || failRes.ExitCode != 1 || !strings.Contains(failRes.Output, "boom") {
		t.Fatalf("unexpected fail verify result: %+v", failRes)
	}

	if err := CleanupWorktree(ctx, mirrorDir, wt1); err != nil {
		t.Fatalf("CleanupWorktree wt1: %v", err)
	}
	if err := CleanupWorktree(ctx, mirrorDir, wt2); err != nil {
		t.Fatalf("CleanupWorktree wt2: %v", err)
	}
	if _, err := os.Stat(wt1); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected wt1 removed, got %v", err)
	}
}

func TestValidateCommandAllowlist(t *testing.T) {
	allowed := [][]string{
		{"go", "test", "./..."},
		{"npm", "test"},
		{"node", "--test", "a.test.mjs"},
		{"cargo", "test"},
	}
	for _, argv := range allowed {
		if _, err := validateCommand(argv); err != nil {
			t.Fatalf("expected command %v to be allowed, got %v", argv, err)
		}
	}

	rejected := [][]string{
		{"sh", "-c", "id"},
		{"bash", "script.sh"},
		{"/bin/sh", "script.sh"},
		{"./router.sh"},
		{"curl", "http://127.0.0.1:8080"},
	}
	for _, argv := range rejected {
		if _, err := validateCommand(argv); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for command %v, got %v", argv, err)
		}
	}
}
