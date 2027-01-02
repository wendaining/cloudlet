package agent

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
)

const deliveryLimit = 4 << 20

func (cfg Config) validateDelivery() error {
	if cfg.ArchiveDir == "" {
		if len(cfg.Readers) > 0 || cfg.Team {
			return errors.New("--team and --workspace-reader require --archive-dir")
		}
		return nil
	}
	if cfg.PlanID == nil || cfg.Worktrees == "" || !fs.ValidPath(cfg.ArchiveDir) || strings.ContainsAny(cfg.ArchiveDir, "\\:") || strings.HasPrefix(cfg.ArchiveDir, ".") || strings.Contains(cfg.ArchiveDir, "/.") {
		return errors.New("--archive-dir requires --plan, --worktrees and a relative source directory")
	}
	if len(cfg.Readers) > 32 {
		return errors.New("at most 32 workspace readers")
	}
	for _, id := range cfg.Readers {
		if _, err := uuid.Parse(id); err != nil {
			return fmt.Errorf("workspace reader: %w", err)
		}
	}
	return nil
}

func (r *runner) saveEntry(ctx context.Context, c apigen.WorkClaim, in apigen.WorkspaceSubmission) error {
	in.RunId = c.Run.Id
	in.LeaseToken = c.LeaseToken
	in.Id = uuid.New()
	in.Readers = make([]uuid.UUID, 0, len(r.cfg.Readers))
	for _, id := range r.cfg.Readers {
		in.Readers = append(in.Readers, uuid.MustParse(id))
	}
	_, err := r.api.RecordWorkspaceItem(ctx, c.Run.ProjectId, c.Run.TaskId, in)
	return err
}

func (r *runner) trace(ctx context.Context, c apigen.WorkClaim, event apigen.WorkspaceEvent) error {
	return r.saveEntry(ctx, c, apigen.WorkspaceSubmission{Event: event})
}

func snapshotFiles(ctx context.Context, dir, folder, commit string, previous *string) (*apigen.WorkspaceFiles, error) {
	if !fs.ValidPath(folder) || strings.HasPrefix(folder, ".") || strings.ContainsAny(folder, ":\\") {
		return nil, errors.New("归档范围无效")
	}
	f, err := os.CreateTemp("", "cloudlet-source-*.zip")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	cmd := command(ctx, dir, []string{"git", "archive", "--format=zip", commit + ":" + folder})
	cmd.Stdout = f
	var diag excerpt
	cmd.Stderr = &diag
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("导出提交 %s 的 %s: %w: %s", commit, folder, err, diag.buf.String())
	}
	stat, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if stat.Size() > deliveryLimit+1<<20 {
		return nil, errors.New("提交归档太大")
	}
	z, err := zip.NewReader(f, stat.Size())
	if err != nil {
		return nil, err
	}
	a := apigen.WorkspaceFiles{Files: map[string]string{}}
	remaining := int64(deliveryLimit)
	for _, item := range z.File {
		if item.FileInfo().IsDir() {
			continue
		}
		name := item.Name
		if !fs.ValidPath(name) || !item.Mode().IsRegular() || len(a.Files) >= 512 || strings.HasPrefix(name, ".") || strings.Contains(name, "/.") || item.UncompressedSize64 > uint64(remaining) {
			return nil, fmt.Errorf("不能归档 %s，检查路径、类型和大小", name)
		}
		in, err := item.Open()
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(in, remaining+1))
		if err = errors.Join(err, in.Close()); err != nil {
			return nil, err
		}
		remaining -= int64(len(data))
		if remaining < 0 || !utf8.Valid(data) || bytes.IndexByte(data, 0) != -1 {
			return nil, fmt.Errorf("文件 %s 超过限制或不是 UTF-8 文本", name)
		}
		a.Files[name] = string(data)
	}
	if previous != nil {
		delta, err := git(ctx, dir, "--literal-pathspecs", "diff", "--no-ext-diff", "--no-textconv", *previous, commit, "--", folder)
		if err != nil {
			return nil, err
		}
		if len(delta) > int(remaining) {
			return nil, errors.New("源码和差异超过 4 MiB")
		}
		a.Diff = delta
	}
	return &a, nil
}

func (r *runner) beginArchive(ctx context.Context, c apigen.WorkClaim) (string, error) {
	dir := r.programs.directory
	current, err := git(ctx, dir, "rev-parse", "HEAD^{commit}")
	if err != nil {
		return "", err
	}
	history, err := r.api.GetTaskWorkspace(ctx, c.Run.ProjectId, c.Run.TaskId)
	if err != nil {
		return "", err
	}
	for _, record := range history.Records {
		if record.Commit == nil {
			continue
		}
		if *record.Commit != current {
			return "", fmt.Errorf("分支 HEAD %s 与已记录的提交 %s 不一致", current, *record.Commit)
		}
		return current, nil
	}
	base, err := r.trees.planBase(ctx, c.Detail.Plan.Id)
	if err != nil {
		return "", err
	}
	if current != base {
		return "", errors.New("分支起点与任务组起点不一致")
	}
	files, err := snapshotFiles(ctx, dir, r.cfg.ArchiveDir, base, nil)
	if err != nil {
		return "", err
	}
	return base, r.saveEntry(ctx, c, apigen.WorkspaceSubmission{Commit: &base, Archive: files, Event: apigen.WorkspaceEvent{Kind: "base", Thread: "main", Summary: "初始提交"}})
}

func (r *runner) finishArchive(ctx context.Context, c apigen.WorkClaim, base, head string) error {
	if base == head {
		return nil
	}
	dir := r.programs.directory
	// Include each first-parent change so an integration commit and a later edit
	// keep their actual Git ancestry. Only the opted-in directory leaves this host.
	commits, err := git(ctx, dir, "rev-list", "--reverse", "--first-parent", base+".."+head)
	if err != nil {
		return err
	}
	sequence := strings.Fields(commits)
	if len(sequence) == 0 || len(sequence) > 64 || sequence[len(sequence)-1] != head {
		return errors.New("交付历史无效或超过 64 次提交")
	}
	for _, sha := range sequence {
		ids, err := git(ctx, dir, "show", "-s", "--format=%P", sha)
		if err != nil {
			return err
		}
		parents := strings.Fields(ids)
		if len(parents) == 0 || parents[0] != base {
			return errors.New("提交未从已登记的 HEAD 继续")
		}
		files, err := snapshotFiles(ctx, dir, r.cfg.ArchiveDir, sha, &base)
		if err != nil {
			return err
		}
		if err := r.saveEntry(ctx, c, apigen.WorkspaceSubmission{Commit: &sha, ExpectedHead: &base, Parents: &parents, Archive: files, Event: apigen.WorkspaceEvent{Kind: "version", Thread: "main", Summary: "已验证的提交 " + sha[:10]}}); err != nil {
			return err
		}
		base = sha
	}
	return nil
}
