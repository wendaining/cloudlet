package evolution

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRepositoryCredentialsAndPaths(t *testing.T) {
	for _, raw := range []string{
		"https://example.com/repository?token=private",
		"https://example.com/repository#private",
		"https://127.0.0.1/internal",
		"https://localhost/internal",
		"https://[::1]/internal",
		"https://10.0.0.1/repo.git",
		"https://github.com:65536/repo.git",
		"https://github.com/org/repo%00.git",
	} {
		if _, err := ValidateRepoURL(raw); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("accepted sensitive or invalid repository URL %q: %v", raw, err)
		}
	}
	for _, name := range []string{"pkg/../router.go", "pkg/.git/config", ".GIT", "repo/.Git/config", "./a", "nested//file"} {
		if _, err := validateRelPath(name); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("accepted noncanonical path %q", name)
		}
	}
}

func TestGitHistoryPreservesArbitrarySubjects(t *testing.T) {
	repoURL, _ := setupHTTPGitRepo(t)
	mirror := filepath.Join(t.TempDir(), "mirror.git")
	ctx := t.Context()
	if err := CloneMirror(ctx, repoURL, mirror); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(t.TempDir(), "work")
	head, err := ResolveCommit(ctx, mirror, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckoutWorktree(ctx, mirror, work, head); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "two words.txt"), []byte("first line\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, work, "add", "two words.txt"); err != nil {
		t.Fatal(err)
	}
	const subject = "docs: preserve @@@ in subjects"
	if _, err := runGit(ctx, work, "-c", "user.name=History", "-c", "user.email=history@example.com", "commit", "-m", subject); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, work, "branch", "-f", "main", "HEAD"); err != nil {
		t.Fatal(err)
	}
	list, err := SearchHistory(ctx, mirror, "preserve", "", 10)
	if err != nil || len(list) != 1 || list[0].Subject != subject || list[0].FilesChanged != 1 {
		t.Fatalf("history lost a valid commit: %+v %v", list, err)
	}
}

func TestReadFileBoundaries(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("local git metadata"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(".git", filepath.Join(dir, "metadata")); err != nil {
		t.Fatal(err)
	}
	if got, err := InspectWorktree(context.Background(), "", dir, "", "metadata", ""); !errors.Is(err, ErrInvalidInput) || strings.Contains(got.Content, "metadata") {
		t.Fatalf("protected checkout metadata was readable: %v", err)
	}
}

func TestGitHostPolicy(t *testing.T) {
	prod, err := newRepositoryPolicy(false, []string{"git.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"https://git.example.com/team/app.git", "https://github.com/team/app"} {
		if _, err := prod.repositoryURL(raw); err != nil {
			t.Fatal(err)
		}
	}
	for _, raw := range []string{"http://127.0.0.1:8080/project.git", "https://github.com.other.org/path", "https://other.org/project.git", "https://git.example.com:8080/project.git"} {
		if _, err := prod.repositoryURL(raw); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("accepted origin: %s (%v)", raw, err)
		}
	}
	for _, host := range []string{"*.example.com", "github.com:22", "127.0.0.1", "ssh://github.com", "localhost", "user@host.example"} {
		if _, err := newRepositoryPolicy(false, []string{host}); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("accepted host: %s (%v)", host, err)
		}
	}
}

func TestRunOwnershipAndSerialization(t *testing.T) {
	s := Service{}
	project := "1734e005-08ac-46e1-8cdd-d97abdfeda14"
	run := "0e1178ca-9a22-458f-8487-e9843ccbbdfe"
	if _, err := s.lockRun(t.Context(), project, "../other"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	release, err := s.lockRun(t.Context(), project, run)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.lockRun(ctx, project, run); !errors.Is(err, context.Canceled) {
		t.Fatalf("waiting action continued: %v", err)
	}
	release()
	next, err := s.lockRun(t.Context(), project, run)
	if err != nil {
		t.Fatal(err)
	}
	next()
}

func TestOutputBounds(t *testing.T) {
	out := cappedOutput{limit: 5}
	if n, err := out.Write([]byte("中文")); err != nil || n != 6 {
		t.Fatal(n, err)
	}
	if v, truncated := out.text(); v != "中" || !truncated {
		t.Fatal(v, truncated)
	}
}
