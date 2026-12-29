package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
)

// Every task owns a local branch. All members of a plan work from a common
// base, adding only Git versions reported by completed prerequisites.
type worktrees struct {
	source string
	root   string
	common string
}

func (r *runner) gitFailure(number int64, summary string, err error) (apigen.ReportWorkRunRequest, error) {
	if writeErr := r.writeLog(number, "git", err.Error()); writeErr != nil {
		return apigen.ReportWorkRunRequest{}, errors.Join(err, writeErr)
	}
	return apigen.ReportWorkRunRequest{Kind: "fail", Summary: summary}, nil
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := command(ctx, dir, append([]string{"git"}, args...))
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0")
	var diagnostic excerpt
	cmd.Stderr = &diagnostic
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s in %s: %w: %s", args[0], dir, err, strings.TrimSpace(diagnostic.buf.String()))
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}

func newWorktrees(ctx context.Context, source, root string) (*worktrees, error) {
	if !filepath.IsAbs(root) {
		return nil, errors.New("worktrees require an absolute directory")
	}
	top, err := git(ctx, source, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	if top != source {
		return nil, errors.New("use the root of the Git checkout with --worktrees")
	}
	common, err := git(ctx, source, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	ancestor := filepath.Clean(root)
	for {
		if _, err := os.Lstat(ancestor); !errors.Is(err, os.ErrNotExist) {
			break
		}
		ancestor = filepath.Dir(ancestor)
	}
	if inWorkspace(source, ancestor) || inWorkspace(common, ancestor) {
		return nil, errors.New("choose a worktree directory outside the source checkout and Git metadata")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, fmt.Errorf("create worktree directory: %w", err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("resolve worktree directory: %w", err)
	}
	if root == "/" || inWorkspace(source, root) || inWorkspace(common, root) {
		return nil, errors.New("choose a worktree directory outside the source checkout and Git metadata")
	}
	return &worktrees{source: source, root: root, common: common}, nil
}

func (w *worktrees) planBase(ctx context.Context, plan uuid.UUID) (string, error) {
	if plan == uuid.Nil {
		return "", errors.New("missing plan ID")
	}
	// Pin the source once, including across restarts and other named watchers
	// using the same repository. The empty old value prevents replacing a ref.
	ref := "refs/cloudlet/plans/" + plan.String() + "/base"
	base, err := git(ctx, w.source, "for-each-ref", "--format=%(objectname)", ref)
	if err != nil || base != "" {
		return base, err
	}
	base, err = git(ctx, w.source, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return "", err
	}
	if _, err := git(ctx, w.source, "update-ref", ref, base, ""); err != nil {
		current, readErr := git(ctx, w.source, "rev-parse", "--verify", ref)
		if readErr != nil || current != base {
			return "", errors.Join(err, readErr)
		}
	}
	return base, nil
}

func taskBranch(id uuid.UUID) string {
	return "cloudlet/" + id.String()
}

func (w *worktrees) checkout(ctx context.Context, plan, id uuid.UUID) (string, *os.File, error) {
	if id == uuid.Nil {
		return "", nil, errors.New("missing task ID")
	}
	dir := filepath.Join(w.root, id.String())
	info, err := os.Lstat(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		base, err := w.planBase(ctx, plan)
		if err != nil {
			return "", nil, err
		}
		if _, err := git(ctx, w.source, "worktree", "add", "--no-track", "-b", taskBranch(id), dir, base); err != nil {
			return "", nil, err
		}
	case err != nil:
		return "", nil, fmt.Errorf("inspect task worktree: %w", err)
	case !info.IsDir():
		return "", nil, fmt.Errorf("expected a directory at %s", dir)
	}
	common, err := git(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", nil, err
	}
	top, err := git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", nil, err
	}
	if common != w.common || top != dir {
		return "", nil, fmt.Errorf("task %s is in a different checkout", id)
	}
	gitdir, err := git(ctx, dir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", nil, err
	}
	lock, err := lockWorkspace(gitdir)
	if err != nil {
		return "", nil, err
	}
	if err := checkTaskBranch(ctx, dir, id); err != nil {
		return "", nil, errors.Join(err, lock.Close())
	}
	return dir, lock, nil
}

func checkTaskBranch(ctx context.Context, dir string, id uuid.UUID) error {
	branch, err := git(ctx, dir, "symbolic-ref", "HEAD")
	if err != nil {
		return err
	}
	if branch != "refs/heads/"+taskBranch(id) {
		return fmt.Errorf("unexpected branch %q for task %s", branch, id)
	}
	return nil
}

func mergeDependencies(ctx context.Context, dir string, dependencies []apigen.WorkDependency) error {
	for _, dep := range dependencies {
		if dep.BlockerCommit == nil {
			continue
		}
		if dep.BlockerStatus != apigen.WorkTaskStatusDone {
			return fmt.Errorf("dependency #%d is incomplete", dep.BlockerNumber)
		}
		ref := "refs/heads/" + taskBranch(dep.BlockerId)
		commit, err := git(ctx, dir, "rev-parse", "--verify", ref+"^{commit}")
		if err != nil {
			return fmt.Errorf("locate dependency #%d: %w", dep.BlockerNumber, err)
		}
		if commit != *dep.BlockerCommit {
			return fmt.Errorf("dependency #%d is at %s, expected %s", dep.BlockerNumber, commit, *dep.BlockerCommit)
		}
		message := fmt.Sprintf("chore: integrate task #%d", dep.BlockerNumber)
		if _, err := git(ctx, dir, "merge", "--no-edit", "-m", message, commit); err != nil {
			return fmt.Errorf("merge dependency #%d: %w", dep.BlockerNumber, err)
		}
	}
	return nil
}

// Stage the candidate before the independent verifier starts. Its generated
// files must not become part of the reported revision.
func (p programs) candidateTree(ctx context.Context, task apigen.WorkTask) (string, error) {
	if err := checkTaskBranch(ctx, p.directory, task.Id); err != nil {
		return "", err
	}
	if p.sandbox == "workspace-write" {
		if _, err := git(ctx, p.directory, "add", "--all"); err != nil {
			return "", err
		}
	}
	return git(ctx, p.directory, "write-tree")
}

func (p programs) commitVerified(ctx context.Context, task apigen.WorkTask, candidate string) (string, error) {
	if err := checkTaskBranch(ctx, p.directory, task.Id); err != nil {
		return "", err
	}
	tree, err := git(ctx, p.directory, "write-tree")
	if err != nil {
		return "", err
	}
	if tree != candidate {
		return "", errors.New("Git index changed during verification")
	}
	if _, err := git(ctx, p.directory, "diff", "--quiet"); err != nil {
		return "", fmt.Errorf("check verified files: %w", err)
	}
	headTree, err := git(ctx, p.directory, "rev-parse", "HEAD^{tree}")
	if err != nil {
		return "", err
	}
	if tree != headTree {
		if p.sandbox != "workspace-write" {
			return "", errors.New("read-only worktree contains staged changes")
		}
		if _, err := git(ctx, p.directory, "commit", "-m", fmt.Sprintf("feat: complete task #%d", task.Number)); err != nil {
			return "", err
		}
		actual, err := git(ctx, p.directory, "rev-parse", "HEAD^{tree}")
		if err != nil {
			return "", err
		}
		if actual != candidate {
			return "", errors.New("committed tree differs from the verified files")
		}
	}
	return git(ctx, p.directory, "rev-parse", "--verify", "HEAD^{commit}")
}
