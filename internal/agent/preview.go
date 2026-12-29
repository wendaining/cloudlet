package agent

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/sitehttp"
)

type Preview struct {
	Directory string
	Site      string
	Host      string
	Contains  string
}

// Only validation of the task's deliverable can return a public rejection.
// Filesystem, workspace safety and publication failures stop the watcher.
type previewRejection string

func (reason previewRejection) Error() string { return string(reason) }

var previewName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func (p Preview) enabled() bool { return p != (Preview{}) }

func (cfg Config) checkPreviewTask(nodes []apigen.WorkPlanNode) error {
	if cfg.PreviewTask == "" {
		return nil
	}
	for _, node := range nodes {
		if node.Key != cfg.PreviewTask {
			continue
		}
		if node.Agent != "" && node.Agent != cfg.Agent {
			return fmt.Errorf("preview task %q belongs to executor %q", node.Key, node.Agent)
		}
		return nil
	}
	return fmt.Errorf("preview task %q is missing from plan %s", cfg.PreviewTask, cfg.PlanID)
}

// Resolve validates the local preview settings and returns the canonical host.
func (p Preview) Resolve() (Preview, error) {
	if !p.enabled() {
		return p, nil
	}
	if !fs.ValidPath(p.Directory) || p.Directory == "." || strings.ContainsAny(p.Directory, "\\\x00") {
		return Preview{}, errors.New("preview directory must be a relative child of the workspace")
	}
	for part := range strings.SplitSeq(p.Directory, "/") {
		if strings.HasPrefix(part, ".") {
			return Preview{}, errors.New("hidden paths cannot be published")
		}
	}
	if !previewName.MatchString(p.Site) || len(p.Site) > 63 {
		return Preview{}, errors.New("invalid preview site name")
	}
	if p.Contains == "" || strings.TrimSpace(p.Contains) != p.Contains || utf8.RuneCountInString(p.Contains) > 500 {
		return Preview{}, errors.New("preview needs 1 to 500 characters of expected text")
	}
	if p.Host == "" {
		p.Host = p.Site + ".localhost"
	}
	host, err := sitehttp.PreviewHostname(p.Host)
	if err != nil {
		return Preview{}, err
	}
	p.Host = host
	return p, nil
}

// Package a single, explicitly selected document. Other files in the checkout
// and in the output directory never enter the upload.
func (p Preview) archive(workspace string) ([]byte, string, error) {
	if _, err := p.Resolve(); err != nil {
		return nil, "", err
	}
	return archiveIndex(workspace, p.Directory, p.Contains)
}

func previewPath(root *os.Root, name string) (os.FileInfo, error) {
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %w", previewRejection("未生成预览首页 index.html"), err)
	}
	return info, err
}

func archiveIndex(workspace, directory, contains string) ([]byte, string, error) {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	dir := "."
	for part := range strings.SplitSeq(directory, "/") {
		dir = path.Join(dir, part)
		info, err := previewPath(root, dir)
		if err != nil {
			return nil, "", err
		}
		if !info.IsDir() {
			return nil, "", fmt.Errorf("preview directory %s must not be a symbolic link", dir)
		}
	}
	filename := path.Join(directory, "index.html")
	info, err := previewPath(root, filename)
	if err != nil {
		return nil, "", err
	}
	if !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return nil, "", errors.New("preview index must be a regular file without links")
	}
	file, err := root.Open(filename)
	if err != nil {
		return nil, "", err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return nil, "", err
	}
	if !os.SameFile(info, opened) {
		return nil, "", errors.New("preview changed while opening")
	}
	const limit = 2 << 20
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, "", err
	}
	switch {
	case len(data) == 0:
		return nil, "", previewRejection("预览首页为空")
	case len(data) > limit:
		return nil, "", previewRejection("预览首页超过 2 MiB")
	case !utf8.Valid(data):
		return nil, "", previewRejection("预览首页需要使用 UTF-8 编码")
	case !bytes.Contains(data, []byte(contains)):
		return nil, "", previewRejection("预览首页缺少要求的正文")
	}
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	item, err := w.Create("index.html")
	if err != nil {
		return nil, "", err
	}
	if _, err := item.Write(data); err != nil {
		return nil, "", err
	}
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	return archive.Bytes(), fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

// A verifier can create an ignored or untracked page. Publish only bytes
// that another executor can obtain from the recorded Git commit.
func (p Preview) checkCommit(ctx context.Context, workspace, commit, indexDigest string) error {
	object := commit + ":" + path.Join(p.Directory, "index.html")
	cmd := command(ctx, workspace, []string{"git", "cat-file", "blob", object})
	hash := sha256.New()
	var diagnostic excerpt
	cmd.Stdout, cmd.Stderr = hash, &diagnostic
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("read committed preview %s: %w: %s", object, err, strings.TrimSpace(diagnostic.buf.String()))
	}
	if fmt.Sprintf("%x", hash.Sum(nil)) != indexDigest {
		return previewRejection("预览首页与已验收的 Git 提交不一致")
	}
	return nil
}

func (r *runner) preparePreview(ctx context.Context, c apigen.WorkClaim) (*apigen.StaticSiteActivePublication, error) {
	p := r.cfg.Preview
	if !p.enabled() {
		return nil, nil
	}
	if check := c.Detail.Check; check != nil && (check.SiteName != p.Site || check.Host != p.Host || check.ExpectedText != p.Contains) {
		return nil, errors.New("local preview settings conflict with this task's saved acceptance criteria")
	}
	return r.api.PreviewPublication(ctx, r.cfg.ProjectID, p.Site, p.Host)
}

func (r *runner) publishPreview(ctx context.Context, c apigen.WorkClaim, previous *apigen.StaticSiteActivePublication, commit *string) error {
	p := r.cfg.Preview
	project := r.cfg.ProjectID
	data, indexDigest, err := p.archive(r.programs.directory)
	if err != nil {
		return fmt.Errorf("package preview: %w", err)
	}
	if commit != nil {
		if err := p.checkCommit(ctx, r.programs.directory, *commit, indexDigest); err != nil {
			return err
		}
	}
	if _, err := r.api.RenewWorkRun(ctx, project, c.Run.Id.String(), apigen.RenewWorkRunRequest{LeaseToken: c.LeaseToken}); err != nil {
		return err
	}
	version, err := r.api.UploadPreview(ctx, project, p.Site, data)
	if err != nil {
		return err
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != version.ArtifactDigest {
		return errors.New("stored preview digest differs from the local archive")
	}
	if _, err := r.api.AttachWorkResource(ctx, project, c.Run.TaskId.String(), apigen.AttachWorkResourceRequest{
		Kind: "file", Reference: version.Id.String(), Reason: "保存本轮预览的交付物与验收依据",
	}); err != nil {
		return fmt.Errorf("record preview ownership: %w", err)
	}
	if _, err := r.api.RenewWorkRun(ctx, project, c.Run.Id.String(), apigen.RenewWorkRunRequest{LeaseToken: c.LeaseToken}); err != nil {
		return err
	}
	link, err := r.api.ActivatePreviewAt(ctx, project, p.Site, p.Host, version, previous)
	if err != nil {
		return err
	}
	evidence := fmt.Sprintf("%s\n版本 %s\nSHA-256 %s", link, version.Id, version.ArtifactDigest)
	if err := r.report(ctx, c, apigen.ReportWorkRunRequest{Kind: "artifact", Summary: "预览已发布", Detail: &evidence}); err != nil {
		return err
	}
	current, err := r.api.GetWorkTask(ctx, project, c.Run.TaskId.String())
	if err != nil {
		return err
	}
	check, err := r.verifySite(ctx, c, current, p.Site, p.Contains)
	if err != nil {
		return err
	}
	if !check.Passed || check.Host != p.Host || check.SiteName != p.Site || check.SiteId != version.SiteId ||
		check.ResponseDigest != indexDigest || check.ArtifactDigest != version.ArtifactDigest || check.VersionId != version.Id {
		return errors.New("the Gateway did not serve the verified local preview")
	}
	return nil
}

func (r *runner) verifySite(ctx context.Context, c apigen.WorkClaim, current apigen.WorkTaskDetail, site, expected string) (apigen.WorkCheck, error) {
	if current.Check != nil && (current.Check.SiteName != site || current.Check.ExpectedText != expected) {
		return apigen.WorkCheck{}, errors.New("saved acceptance criteria changed during the run")
	}
	return r.api.CheckWorkSite(ctx, r.cfg.ProjectID, c.Run.TaskId.String(), apigen.CheckWorkSiteRequest{
		ExpectedVersion: current.Task.Version, SiteName: site, ExpectedText: expected, RunId: &c.Run.Id, LeaseToken: c.LeaseToken,
	})
}
