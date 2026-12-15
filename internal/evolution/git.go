package evolution

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-git/go-git/v5/plumbing"
)

const (
	maxInspectBytes = 128 << 10
	maxVerifyBytes  = 64 << 10
	maxListFiles    = 500
	maxDiffFiles    = 100
)

func validateCommand(argv []string) ([]string, error) {
	if len(argv) == 0 || len(argv) > 32 {
		return nil, fmt.Errorf("%w: 验证命令参数数量必须在 1 到 32 之间", ErrInvalidInput)
	}
	for _, arg := range argv {
		if arg == "" || len(arg) > 8192 || strings.ContainsRune(arg, '\x00') || !utf8.ValidString(arg) {
			return nil, fmt.Errorf("%w: 验证命令参数为空、过长或格式无效", ErrInvalidInput)
		}
	}
	if _, ok := verificationImages[argv[0]]; !ok {
		return nil, fmt.Errorf("%w: 未配置验证工具 %q 的隔离环境", ErrInvalidInput, argv[0])
	}
	return argv, nil
}

func validateRelPath(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if !fs.ValidPath(raw) || raw == "." || len(raw) > 4096 || strings.ContainsAny(raw, "\\\x00") || strings.HasPrefix(raw, "-") {
		return "", fmt.Errorf("%w: 请使用仓库内的相对路径", ErrInvalidInput)
	}
	for part := range strings.SplitSeq(raw, "/") {
		if strings.EqualFold(part, ".git") {
			return "", fmt.Errorf("%w: 路径包含 Git 管理目录", ErrInvalidInput)
		}
	}
	return raw, nil
}

func validateRef(raw string) (string, error) {
	ref := strings.TrimSpace(raw)
	if ref == "" || len(ref) > 128 || strings.HasPrefix(ref, "-") || strings.ContainsRune(ref, '\x00') || plumbing.NewBranchReferenceName(ref).Validate() != nil {
		return "", fmt.Errorf("%w: 提交引用格式无效", ErrInvalidInput)
	}
	return ref, nil
}

func runGit(ctx context.Context, dir string, args ...string) ([]byte, error) {
	output, err := gitOutput(ctx, dir, 1<<20, args...)
	if err != nil {
		return nil, err
	}
	if output.truncated {
		return nil, fmt.Errorf("%w: Git 响应超过 1 MiB", ErrGitOperation)
	}
	return output.data.Bytes(), nil
}

func gitOutput(ctx context.Context, dir string, limit int, args ...string) (*cappedOutput, error) {
	git, err := exec.LookPath("git")
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrGitUnavailable, err)
	}
	runCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	flags := []string{"-c", "credential.helper=", "-c", "core.hooksPath=/dev/null", "-c", "http.followRedirects=false", "-c", "fetch.fsckObjects=true", "-c", "gc.auto=0"}
	cmd := exec.CommandContext(runCtx, git, append(flags, args...)...)
	cmd.Dir = dir
	// Never send the management service's environment, auth helpers, rewrite
	// rules, global filters or filesystem access protocols to a Git remote.
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "HOME=/nonexistent", "GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_ALLOW_PROTOCOL=http:https",
		"GIT_LITERAL_PATHSPECS=1", "GIT_NO_REPLACE_OBJECTS=1",
	}
	cmd.WaitDelay = 3 * time.Second
	stdout, stderr := &cappedOutput{limit: limit}, &cappedOutput{limit: 8192}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Run(); err != nil {
		if runCtx.Err() != nil {
			return nil, fmt.Errorf("%w: %w", ErrGitOperation, runCtx.Err())
		}
		msg, _ := stderr.text()
		return nil, fmt.Errorf("%w: %w: %s", ErrGitOperation, err, strings.TrimSpace(msg))
	}
	return stdout, nil
}

func CloneMirror(ctx context.Context, repoURL, mirrorDir string) error {
	remote, err := ValidateRepoURL(repoURL)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(mirrorDir), 0700); err != nil {
		return fmt.Errorf("创建镜像目录: %w", err)
	}
	if err := os.Mkdir(mirrorDir, 0700); err != nil {
		return fmt.Errorf("分配独立仓库镜像: %w", err)
	}
	if _, err := runGit(ctx, "", "clone", "--mirror", "--no-local", "--no-recurse-submodules", "--", remote, mirrorDir); err != nil {
		return errors.Join(err, os.RemoveAll(mirrorDir))
	}
	return nil
}

func ResolveCommit(ctx context.Context, mirrorDir, ref string) (string, error) {
	clean, err := validateRef(ref)
	if err != nil {
		return "", err
	}
	out, err := runGit(ctx, "", "--git-dir="+mirrorDir, "rev-parse", "--verify", "--quiet", "--end-of-options", clean+"^{commit}")
	if err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 1 {
			return "", fmt.Errorf("%w: %s", ErrCommitNotFound, clean)
		}
		return "", err
	}
	sha := strings.TrimSpace(string(out))
	if !plumbing.IsHash(sha) {
		return "", fmt.Errorf("%w: %s", ErrCommitNotFound, clean)
	}
	return sha, nil
}

func CheckoutWorktree(ctx context.Context, mirrorDir, worktreeDir, fullSHA string) error {
	if !plumbing.IsHash(fullSHA) {
		return ErrCommitNotFound
	}
	info, err := os.Lstat(worktreeDir)
	switch {
	case err == nil:
		if !info.IsDir() {
			return fmt.Errorf("%w: 检出位置必须为目录", ErrInvalidInput)
		}
		out, err := runGit(ctx, worktreeDir, "rev-parse", "HEAD")
		if err != nil {
			return err
		}
		if strings.TrimSpace(string(out)) != fullSHA {
			return fmt.Errorf("%w: 检出版本已改变", ErrGitOperation)
		}
		dirty, err := runGit(ctx, worktreeDir, "status", "--porcelain", "--untracked-files=normal", "--ignored")
		if err != nil {
			return err
		}
		if len(dirty) > 0 {
			return fmt.Errorf("%w: 工作目录已有修改，请先清理检出", ErrInvalidInput)
		}
		return nil
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	if err := os.MkdirAll(filepath.Dir(worktreeDir), 0700); err != nil {
		return fmt.Errorf("创建检出目录: %w", err)
	}
	if _, err := runGit(ctx, "", "--git-dir="+mirrorDir, "worktree", "add", "--detach", "--", worktreeDir, fullSHA); err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if rmErr := os.RemoveAll(worktreeDir); rmErr != nil {
			return errors.Join(err, rmErr)
		}
		_, pruneErr := runGit(cleanup, "", "--git-dir="+mirrorDir, "worktree", "prune", "--expire", "now")
		return errors.Join(err, pruneErr)
	}
	return nil
}

func CleanupWorktree(ctx context.Context, mirrorDir, worktreeDir string) error {
	if _, err := os.Lstat(worktreeDir); err == nil {
		if _, err := runGit(ctx, "", "--git-dir="+mirrorDir, "worktree", "remove", "--force", "--", worktreeDir); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := runGit(ctx, "", "--git-dir="+mirrorDir, "worktree", "prune", "--expire", "now"); err != nil {
		return err
	}
	if _, err := os.Stat(worktreeDir); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("Git 未移除检出目录 %s", worktreeDir)
	}
	return nil
}

func InspectWorktree(ctx context.Context, mirrorDir, worktreeDir, fullSHA, relPath, baseRef string) (InspectResult, error) {
	clean, err := validateRelPath(relPath)
	if err != nil {
		return InspectResult{}, err
	}
	res := InspectResult{CommitSHA: fullSHA, Path: clean}
	if baseRef != "" {
		baseSHA, err := ResolveCommit(ctx, mirrorDir, baseRef)
		if err != nil {
			return InspectResult{}, err
		}
		args := []string{"--git-dir=" + mirrorDir, "diff", "--no-ext-diff", "--no-textconv", baseSHA, fullSHA}
		if clean != "" {
			args = append(args, "--", clean)
		}
		data, err := gitOutput(ctx, "", maxInspectBytes, args...)
		if err != nil {
			return InspectResult{}, err
		}
		res.Mode, res.BaseSHA = "diff", baseSHA
		res.Content, res.Truncated = data.text()
		return res, nil
	}
	root, err := os.OpenRoot(worktreeDir)
	if err != nil {
		return InspectResult{}, err
	}
	defer root.Close()
	if clean == "" {
		res.Mode = "tree"
		res.Files = []string{}
		err := fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if strings.EqualFold(path.Base(name), ".git") {
				if entry.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if entry.IsDir() {
				return nil
			}
			if len(res.Files) >= maxListFiles {
				res.Truncated = true
				return fs.SkipAll
			}
			res.Files = append(res.Files, plainText(name))
			return nil
		})
		return res, err
	}
	// Reject links in every component, including links to a .git pointer file.
	for name := clean; name != "."; name = path.Dir(name) {
		info, err := root.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			return InspectResult{}, fmt.Errorf("%w: 文件 %s 不存在", ErrNotFound, clean)
		}
		if err != nil {
			return InspectResult{}, fmt.Errorf("%w: 无法读取 %s", ErrInvalidInput, clean)
		}
		if info.Mode()&os.ModeSymlink != 0 || name == clean && !info.Mode().IsRegular() {
			return InspectResult{}, fmt.Errorf("%w: 只能读取普通文件", ErrInvalidInput)
		}
	}
	f, err := root.Open(clean)
	if err != nil {
		return InspectResult{}, err
	}
	defer f.Close()
	output := &cappedOutput{limit: maxInspectBytes}
	if _, err := io.Copy(output, io.LimitReader(f, maxInspectBytes+1)); err != nil {
		return InspectResult{}, err
	}
	res.Mode = "file"
	res.Content, res.Truncated = output.text()
	return res, nil
}
