package evolution

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

const (
	maxInspectBytes = 128 << 10
	maxVerifyBytes  = 64 << 10
	maxListFiles    = 500
	maxDiffFiles    = 100
)

// ValidateRepoURL ensures only HTTPS or loopback HTTP Git repository URLs are accepted.
// Loopback HTTP (localhost / 127.0.0.1 / ::1) is intentionally permitted for local
// development and test Git repositories. Evolution clone/verify actions are trusted-member
// (owner/developer) capabilities and are not isolated from host-local loopback services in
// multi-tenant deployments.
func ValidateRepoURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 512 || strings.HasPrefix(trimmed, "-") {
		return "", fmt.Errorf("%w: 仓库地址无效", ErrInvalidInput)
	}
	if strings.ContainsRune(trimmed, '\x00') || !utf8.ValidString(trimmed) {
		return "", fmt.Errorf("%w: 仓库地址包含非法字符", ErrInvalidInput)
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("%w: 仓库地址包含控制字符", ErrInvalidInput)
		}
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || !parsed.IsAbs() {
		return "", fmt.Errorf("%w: 仓库地址必须是有效的绝对 URL", ErrInvalidInput)
	}
	if parsed.User != nil {
		return "", fmt.Errorf("%w: 仓库地址不能包含内嵌凭据", ErrInvalidInput)
	}
	scheme := strings.ToLower(parsed.Scheme)
	host := parsed.Hostname()
	if host == "" {
		return "", fmt.Errorf("%w: 仓库地址缺少主机名", ErrInvalidInput)
	}
	switch scheme {
	case "https":
		return parsed.String(), nil
	case "http":
		if isLoopbackHost(host) {
			return parsed.String(), nil
		}
		return "", fmt.Errorf("%w: 非本地回环地址必须使用 HTTPS", ErrInvalidInput)
	default:
		return "", fmt.Errorf("%w: 仅支持 HTTPS 或本地回环 HTTP Git 仓库地址", ErrInvalidInput)
	}
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

var allowedVerifyExecutables = map[string]struct{}{
	"go":      {},
	"make":    {},
	"npm":     {},
	"npx":     {},
	"node":    {},
	"pnpm":    {},
	"yarn":    {},
	"cargo":   {},
	"pytest":  {},
	"python":  {},
	"python3": {},
	"mvn":     {},
	"gradle":  {},
	"dotnet":  {},
	"ctest":   {},
	"cmake":   {},
	"git":     {},
}

var verifyEnvAllowlist = []string{
	"PATH",
	"HOME",
	"USER",
	"LANG",
	"LC_ALL",
	"LC_CTYPE",
	"GOPATH",
	"GOMODCACHE",
	"GOCACHE",
	"GOROOT",
	"GOTOOLCHAIN",
	"CARGO_HOME",
	"RUSTUP_HOME",
	"NODE_ENV",
	"NO_PROXY",
	"no_proxy",
}

func validateCommand(argv []string) ([]string, error) {
	if len(argv) == 0 || len(argv) > 32 {
		return nil, fmt.Errorf("%w: 验证命令参数数量必须在 1 到 32 之间", ErrInvalidInput)
	}
	cleaned := make([]string, 0, len(argv))
	for _, item := range argv {
		if item == "" || strings.ContainsRune(item, '\x00') || !utf8.ValidString(item) {
			return nil, fmt.Errorf("%w: 验证命令包含空参数或非法字符", ErrInvalidInput)
		}
		cleaned = append(cleaned, item)
	}
	exe := cleaned[0]
	if strings.ContainsAny(exe, `/\`) {
		return nil, fmt.Errorf("%w: 验证命令可执行文件不允许包含路径分隔符", ErrInvalidInput)
	}
	if _, ok := allowedVerifyExecutables[exe]; !ok {
		return nil, fmt.Errorf("%w: 验证命令可执行文件 %q 不在允许的构建/测试工具白名单内", ErrInvalidInput, exe)
	}
	return cleaned, nil
}

func buildVerifyEnv(scratchDir string) []string {
	env := make([]string, 0, len(verifyEnvAllowlist)+4)
	for _, key := range verifyEnvAllowlist {
		if val, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+val)
		}
	}
	return append(env,
		"TMPDIR="+scratchDir,
		"TEMP="+scratchDir,
		"TMP="+scratchDir,
		"GIT_TERMINAL_PROMPT=0",
	)
}

func validateRelPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if strings.ContainsRune(trimmed, '\x00') || strings.HasPrefix(trimmed, "-") || strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, `\`) {
		return "", fmt.Errorf("%w: 路径格式无效", ErrInvalidInput)
	}
	if strings.Contains(trimmed, `\`) {
		return "", fmt.Errorf("%w: 路径必须使用正斜杠", ErrInvalidInput)
	}
	cleaned := path.Clean(trimmed)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || cleaned == ".git" || strings.HasPrefix(cleaned, ".git/") {
		return "", fmt.Errorf("%w: 路径越界或指向受保护目录", ErrInvalidInput)
	}
	return cleaned, nil
}

func validateRef(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 128 || strings.HasPrefix(trimmed, "-") {
		return "", fmt.Errorf("%w: commit 引用格式无效", ErrInvalidInput)
	}
	if strings.ContainsAny(trimmed, "\x00 \t\r\n~^:?*[\\") || strings.Contains(trimmed, "..") {
		return "", fmt.Errorf("%w: commit 引用包含非法字符", ErrInvalidInput)
	}
	return trimmed, nil
}

func runGit(ctx context.Context, dir string, args ...string) ([]byte, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrGitUnavailable, err)
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"LC_ALL=C",
		"NO_PROXY="+mergeNoProxy(os.Getenv("NO_PROXY")),
		"no_proxy="+mergeNoProxy(os.Getenv("no_proxy")),
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("%w: %s", ErrGitOperation, msg)
	}
	return stdout.Bytes(), nil
}

func CloneMirror(ctx context.Context, repoURL, mirrorDir string) error {
	if err := os.RemoveAll(mirrorDir); err != nil {
		return fmt.Errorf("prepare mirror directory: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(mirrorDir), 0o755); err != nil {
		return fmt.Errorf("create mirror parent: %w", err)
	}
	if _, err := runGit(ctx, "", "clone", "--mirror", "--", repoURL, mirrorDir); err != nil {
		_ = os.RemoveAll(mirrorDir)
		return err
	}
	return nil
}

func ResolveCommit(ctx context.Context, mirrorDir, ref string) (string, error) {
	cleanRef, err := validateRef(ref)
	if err != nil {
		return "", err
	}
	out, err := runGit(ctx, "", "--git-dir="+mirrorDir, "rev-parse", "--verify", "--quiet", cleanRef+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("%w: %s", ErrCommitNotFound, cleanRef)
	}
	sha := strings.TrimSpace(string(out))
	if len(sha) != 40 {
		return "", fmt.Errorf("%w: %s", ErrCommitNotFound, cleanRef)
	}
	return sha, nil
}

type commitMetadata struct {
	SHA         string
	ShortSHA    string
	Subject     string
	Author      string
	CommittedAt time.Time
}

func readCommitMetadata(ctx context.Context, mirrorDir, sha string) (commitMetadata, error) {
	out, err := runGit(ctx, "", "--git-dir="+mirrorDir, "show", "-s", "--format=%H%x00%h%x00%s%x00%an%x00%aI", sha)
	if err != nil {
		return commitMetadata{}, err
	}
	parts := strings.SplitN(strings.TrimSuffix(string(out), "\n"), "\x00", 5)
	if len(parts) != 5 {
		return commitMetadata{}, fmt.Errorf("%w: unexpected git show metadata format", ErrGitOperation)
	}
	committedAt, err := time.Parse(time.RFC3339, strings.TrimSpace(parts[4]))
	if err != nil {
		return commitMetadata{}, fmt.Errorf("%w: parse commit timestamp: %v", ErrGitOperation, err)
	}
	return commitMetadata{
		SHA:         parts[0],
		ShortSHA:    parts[1],
		Subject:     parts[2],
		Author:      parts[3],
		CommittedAt: committedAt,
	}, nil
}

func SearchHistory(ctx context.Context, mirrorDir, query, pathFilter string, maxCount int) ([]HistoryEntry, error) {
	if maxCount <= 0 {
		maxCount = 30
	}
	if maxCount > 100 {
		maxCount = 100
	}
	cleanPath, err := validateRelPath(pathFilter)
	if err != nil {
		return nil, err
	}
	args := []string{
		"--git-dir=" + mirrorDir,
		"log",
		"--date=iso-strict",
		"--numstat",
		"--format=@@@%H%x00%h%x00%s%x00%an%x00%aI",
		"-n", strconv.Itoa(maxCount),
	}
	if q := strings.TrimSpace(query); q != "" {
		if strings.ContainsRune(q, '\x00') || len(q) > 200 {
			return nil, fmt.Errorf("%w: 检索关键词无效", ErrInvalidInput)
		}
		args = append(args, "--regexp-ignore-case", "--fixed-strings", "--grep="+q)
	}
	if cleanPath != "" {
		args = append(args, "--", cleanPath)
	}
	out, err := runGit(ctx, "", args...)
	if err != nil {
		return nil, err
	}
	return parseGitLogNumstat(string(out))
}

func parseGitLogNumstat(raw string) ([]HistoryEntry, error) {
	chunks := strings.Split(raw, "@@@")
	entries := make([]HistoryEntry, 0, len(chunks))
	for _, chunk := range chunks {
		chunk = strings.TrimSpace(chunk)
		if chunk == "" {
			continue
		}
		lines := strings.Split(chunk, "\n")
		parts := strings.SplitN(lines[0], "\x00", 5)
		if len(parts) != 5 {
			continue
		}
		committedAt, err := time.Parse(time.RFC3339, strings.TrimSpace(parts[4]))
		if err != nil {
			continue
		}
		files, ins, del, _ := parseNumstatLines(lines[1:])
		entries = append(entries, HistoryEntry{
			CommitSHA:    parts[0],
			ShortSHA:     parts[1],
			Subject:      parts[2],
			Author:       parts[3],
			CommittedAt:  committedAt,
			FilesChanged: files,
			Insertions:   ins,
			Deletions:    del,
		})
	}
	return entries, nil
}

func ComputeCommitStats(ctx context.Context, mirrorDir, prevSHA, curSHA string) (int, int, int, []DiffFileStat, error) {
	var out []byte
	var err error
	if prevSHA == "" {
		out, err = runGit(ctx, "", "--git-dir="+mirrorDir, "show", "--numstat", "--format=", curSHA)
	} else {
		out, err = runGit(ctx, "", "--git-dir="+mirrorDir, "diff", "--numstat", prevSHA, curSHA)
	}
	if err != nil {
		return 0, 0, 0, nil, err
	}
	files, ins, del, stats := parseNumstatLines(strings.Split(string(out), "\n"))
	return files, ins, del, stats, nil
}

func parseNumstatLines(lines []string) (int, int, int, []DiffFileStat) {
	var totalFiles, totalIns, totalDel int
	stats := make([]DiffFileStat, 0)
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.SplitN(line, "\t", 3)
		if len(fields) != 3 {
			continue
		}
		ins, _ := strconv.Atoi(fields[0])
		del, _ := strconv.Atoi(fields[1])
		totalFiles++
		totalIns += ins
		totalDel += del
		if len(stats) < maxDiffFiles {
			stats = append(stats, DiffFileStat{
				Path:       fields[2],
				Insertions: ins,
				Deletions:  del,
			})
		}
	}
	return totalFiles, totalIns, totalDel, stats
}

func CheckoutWorktree(ctx context.Context, mirrorDir, worktreeDir, fullSHA string) error {
	if _, err := os.Stat(worktreeDir); err == nil {
		headOut, headErr := runGit(ctx, worktreeDir, "rev-parse", "HEAD")
		if headErr == nil && strings.TrimSpace(string(headOut)) == fullSHA {
			return nil
		}
		if err := CleanupWorktree(ctx, mirrorDir, worktreeDir); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(worktreeDir), 0o755); err != nil {
		return fmt.Errorf("create worktree parent: %w", err)
	}
	_, err := runGit(ctx, "", "--git-dir="+mirrorDir, "worktree", "add", "--detach", "--", worktreeDir, fullSHA)
	return err
}

func CleanupWorktree(ctx context.Context, mirrorDir, worktreeDir string) error {
	if _, err := os.Stat(worktreeDir); err == nil {
		_, _ = runGit(ctx, "", "--git-dir="+mirrorDir, "worktree", "remove", "--force", "--", worktreeDir)
		if err := os.RemoveAll(worktreeDir); err != nil {
			return fmt.Errorf("remove worktree directory: %w", err)
		}
	}
	_, _ = runGit(ctx, "", "--git-dir="+mirrorDir, "worktree", "prune")
	if _, err := os.Stat(worktreeDir); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("worktree directory still exists after cleanup")
	}
	return nil
}

func InspectWorktree(ctx context.Context, mirrorDir, worktreeDir, fullSHA, relPath, baseRef string) (InspectResult, error) {
	cleanPath, err := validateRelPath(relPath)
	if err != nil {
		return InspectResult{}, err
	}
	if strings.TrimSpace(baseRef) != "" {
		baseSHA, err := ResolveCommit(ctx, mirrorDir, baseRef)
		if err != nil {
			return InspectResult{}, err
		}
		args := []string{"--git-dir=" + mirrorDir, "diff", baseSHA, fullSHA}
		if cleanPath != "" {
			args = append(args, "--", cleanPath)
		}
		out, err := runGit(ctx, "", args...)
		if err != nil {
			return InspectResult{}, err
		}
		content, truncated := truncateUTF8(out, maxInspectBytes)
		return InspectResult{
			CommitSHA: fullSHA,
			Mode:      "diff",
			Path:      cleanPath,
			BaseSHA:   baseSHA,
			Content:   content,
			Truncated: truncated,
		}, nil
	}
	if cleanPath == "" {
		out, err := runGit(ctx, worktreeDir, "ls-files")
		if err != nil {
			return InspectResult{}, err
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		files := make([]string, 0, len(lines))
		truncated := false
		for _, line := range lines {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			if len(files) >= maxListFiles {
				truncated = true
				break
			}
			files = append(files, line)
		}
		return InspectResult{
			CommitSHA: fullSHA,
			Mode:      "tree",
			Files:     files,
			Truncated: truncated,
		}, nil
	}
	resolvedRoot, err := filepath.EvalSymlinks(worktreeDir)
	if err != nil {
		return InspectResult{}, fmt.Errorf("resolve worktree root: %w", err)
	}
	target := filepath.Join(resolvedRoot, filepath.FromSlash(cleanPath))
	resolvedTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return InspectResult{}, fmt.Errorf("%w: 文件 %s 不存在", ErrNotFound, cleanPath)
		}
		return InspectResult{}, fmt.Errorf("resolve file path: %w", err)
	}
	relCheck, err := filepath.Rel(resolvedRoot, resolvedTarget)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return InspectResult{}, fmt.Errorf("%w: 文件路径超出工作区范围", ErrInvalidInput)
	}
	info, err := os.Stat(resolvedTarget)
	if err != nil {
		return InspectResult{}, err
	}
	if info.IsDir() {
		return InspectResult{}, fmt.Errorf("%w: 目标路径是目录而非文件", ErrInvalidInput)
	}
	data, err := os.ReadFile(resolvedTarget)
	if err != nil {
		return InspectResult{}, err
	}
	content, truncated := truncateUTF8(data, maxInspectBytes)
	return InspectResult{
		CommitSHA: fullSHA,
		Mode:      "file",
		Path:      cleanPath,
		Content:   content,
		Truncated: truncated,
	}, nil
}

type VerifyExecutionResult struct {
	Status     string
	ExitCode   int
	DurationMS int64
	Output     string
	Truncated  bool
}

func RunVerification(ctx context.Context, worktreeDir, tmpRoot string, argv []string, timeoutSeconds int) (VerifyExecutionResult, error) {
	cleaned, err := validateCommand(argv)
	if err != nil {
		return VerifyExecutionResult{}, err
	}
	if timeoutSeconds <= 0 {
		timeoutSeconds = 60
	}
	if timeoutSeconds < 5 || timeoutSeconds > 120 {
		return VerifyExecutionResult{}, fmt.Errorf("%w: 超时时间必须在 5 到 120 秒之间", ErrInvalidInput)
	}
	scratchDir := filepath.Join(tmpRoot, "verify-"+uuid.NewString())
	if err := os.MkdirAll(scratchDir, 0o755); err != nil {
		return VerifyExecutionResult{}, fmt.Errorf("create verification scratch dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(scratchDir) }()

	runCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSeconds)*time.Second)
	defer cancel()

	cmd := exec.CommandContext(runCtx, cleaned[0], cleaned[1:]...)
	cmd.Dir = worktreeDir
	cmd.Env = buildVerifyEnv(scratchDir)
	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf

	started := time.Now()
	runErr := cmd.Run()
	durationMS := time.Since(started).Milliseconds()

	output, truncated := truncateUTF8(outBuf.Bytes(), maxVerifyBytes)
	if runErr == nil {
		return VerifyExecutionResult{
			Status:     VerificationPassed,
			ExitCode:   0,
			DurationMS: durationMS,
			Output:     output,
			Truncated:  truncated,
		}, nil
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		return VerifyExecutionResult{
			Status:     VerificationTimedOut,
			ExitCode:   -1,
			DurationMS: durationMS,
			Output:     output,
			Truncated:  truncated,
		}, nil
	}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		return VerifyExecutionResult{
			Status:     VerificationFailed,
			ExitCode:   exitErr.ExitCode(),
			DurationMS: durationMS,
			Output:     output,
			Truncated:  truncated,
		}, nil
	}
	return VerifyExecutionResult{
		Status:     VerificationFailed,
		ExitCode:   -1,
		DurationMS: durationMS,
		Output:     strings.TrimSpace(output + "\n" + runErr.Error()),
		Truncated:  truncated,
	}, nil
}

func mergeNoProxy(existing string) string {
	const loopback = "127.0.0.1,localhost,::1"
	if strings.TrimSpace(existing) == "" {
		return loopback
	}
	return existing + "," + loopback
}

func truncateUTF8(raw []byte, limit int) (string, bool) {
	if len(raw) <= limit {
		return string(raw), false
	}
	cut := raw[:limit]
	for len(cut) > 0 && !utf8.Valid(cut) {
		cut = cut[:len(cut)-1]
	}
	return string(cut), true
}
