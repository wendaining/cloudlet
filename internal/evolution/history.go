package evolution

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
)

type commitMetadata struct {
	SHA         string
	ShortSHA    string
	Subject     string
	Author      string
	CommittedAt time.Time
}

func openMirror(dir string) (*git.Repository, error) {
	repo, err := git.PlainOpen(dir)
	if err != nil {
		return nil, fmt.Errorf("%w: 打开受管 Git 镜像: %w", ErrGitOperation, err)
	}
	return repo, nil
}

func commitInfo(repo *git.Repository, sha string) (*object.Commit, commitMetadata, error) {
	if !plumbing.IsHash(sha) {
		return nil, commitMetadata{}, ErrCommitNotFound
	}
	c, err := repo.CommitObject(plumbing.NewHash(sha))
	if err != nil {
		return nil, commitMetadata{}, fmt.Errorf("%w: 读取提交 %s: %w", ErrGitOperation, sha, err)
	}
	subject, _, _ := strings.Cut(strings.TrimSpace(c.Message), "\n")
	return c, commitMetadata{SHA: sha, ShortSHA: sha[:12], Subject: plainText(subject), Author: plainText(c.Author.Name), CommittedAt: c.Committer.When}, nil
}

func plainText(s string) string {
	return strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", "�"), "�")
}

// Let Git apply its path and history semantics. Only commit IDs cross the
// command boundary. go-git handles structured metadata and file statistics.
func SearchHistory(ctx context.Context, mirrorDir, query, pathFilter string, maxCount int) ([]HistoryEntry, error) {
	if maxCount == 0 {
		maxCount = 30
	}
	if maxCount < 1 || maxCount > 100 {
		return nil, fmt.Errorf("%w: 提交数量必须在 1 到 100 之间", ErrInvalidInput)
	}
	cleanPath, err := validateRelPath(pathFilter)
	if err != nil {
		return nil, err
	}
	args := []string{"--git-dir=" + mirrorDir, "rev-list", "-n", strconv.Itoa(maxCount)}
	if q := strings.TrimSpace(query); q != "" {
		if strings.ContainsRune(q, '\x00') || utf8.RuneCountInString(q) > 200 {
			return nil, fmt.Errorf("%w: 检索关键词无效", ErrInvalidInput)
		}
		args = append(args, "--regexp-ignore-case", "--fixed-strings", "--grep="+q)
	}
	args = append(args, "HEAD")
	if cleanPath != "" {
		args = append(args, "--", cleanPath)
	}
	out, err := runGit(ctx, "", args...)
	if err != nil {
		return nil, err
	}
	repo, err := openMirror(mirrorDir)
	if err != nil {
		return nil, err
	}
	entries := make([]HistoryEntry, 0, maxCount)
	for _, sha := range strings.Fields(string(out)) {
		c, meta, err := commitInfo(repo, sha)
		if err != nil {
			return nil, err
		}
		stats, err := commitStats(ctx, nil, c)
		if err != nil {
			return nil, err
		}
		entries = append(entries, HistoryEntry{CommitSHA: sha, ShortSHA: meta.ShortSHA, Subject: meta.Subject, Author: meta.Author, CommittedAt: meta.CommittedAt,
			FilesChanged: stats.files, Insertions: stats.additions, Deletions: stats.deletions})
	}
	return entries, nil
}

type commitDiff struct {
	files, additions, deletions int
	details                     []DiffFileStat
}

// The first node describes the change from its first parent. Subsequent
// nodes compare the two selected versions, even when commits were skipped.
func commitStats(ctx context.Context, previous, current *object.Commit) (commitDiff, error) {
	var result commitDiff
	to, err := current.Tree()
	if err != nil {
		return result, err
	}
	if previous == nil && current.NumParents() > 0 {
		previous, err = current.Parent(0)
		if err != nil {
			return result, err
		}
	}
	var from *object.Tree
	if previous != nil {
		from, err = previous.Tree()
		if err != nil {
			return result, err
		}
	}
	changes, err := object.DiffTreeContext(ctx, from, to)
	if err != nil {
		return result, fmt.Errorf("%w: 读取 %s 的变更: %w", ErrGitOperation, current.Hash, err)
	}
	if len(changes) > maxSourceFiles {
		return result, fmt.Errorf("%w: 变更超过 %d 个文件", ErrInvalidInput, maxSourceFiles)
	}
	result.files = len(changes)
	result.details = make([]DiffFileStat, 0, min(maxDiffFiles, len(changes)))
	var size int64
	for _, change := range changes {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		name := change.To.Name
		if name == "" {
			name = change.From.Name
		}
		detail := DiffFileStat{Path: plainText(name)}
		oldFile, newFile, err := change.Files()
		if err != nil {
			return result, err
		}
		for _, file := range []*object.File{oldFile, newFile} {
			if file == nil {
				continue
			}
			if file.Size > maxSourceBytes-size {
				return result, fmt.Errorf("%w: 变更内容超过 64 MiB", ErrInvalidInput)
			}
			size += file.Size
		}
		patch, err := change.PatchContext(ctx)
		if err != nil {
			return result, err
		}
		for _, entry := range patch.Stats() {
			detail.Insertions += entry.Addition
			detail.Deletions += entry.Deletion
		}
		result.additions += detail.Insertions
		result.deletions += detail.Deletions
		if len(result.details) < maxDiffFiles {
			result.details = append(result.details, detail)
		}
	}
	return result, nil
}
