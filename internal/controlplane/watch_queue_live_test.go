//go:build integration && codex

package controlplane_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/controlplane"
	"github.com/wendaining/cloudlet/internal/gateway"
	"github.com/wendaining/cloudlet/internal/routes"
	"github.com/wendaining/cloudlet/internal/staticdeploy"
	"github.com/wendaining/cloudlet/pkg/client"
)

func newPreviewBoard(t *testing.T) (*boardTest, *client.Client) {
	t.Helper()
	ctx := t.Context()
	store := newProjectTestStore(t, ctx)
	const email = "preview-owner@board.local"
	password := uuid.NewString()
	if err := store.SeedUser(ctx, email, password); err != nil {
		t.Fatal(err)
	}
	owner, err := store.Authenticate(ctx, email, password)
	if err != nil {
		t.Fatal(err)
	}
	project := createProject(t, ctx, store, owner.ID, "交付验收")
	sites, err := staticdeploy.New(store, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sites.Close() })
	cfg := config.Config{Instance: "queue", PublicOrigin: "http://localhost", APIAddress: "127.0.0.1:0", GatewayAddress: "127.0.0.1:0"}
	handler, err := gateway.NewHandler(cfg, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	publisher, err := routes.NewPublisherWithSites(store, handler, sites.Handler)
	if err != nil {
		t.Fatal(err)
	}
	front := httptest.NewServer(handler)
	t.Cleanup(front.Close)
	cfg.GatewayAddress = front.Listener.Addr().String()
	server := httptest.NewUnstartedServer(nil)
	t.Cleanup(server.Close)
	h, cleanup, err := controlplane.NewHandlerWithMCPAndWorkers(store, sites, nil, cfg, slog.Default(), "http://"+server.Listener.Addr().String(), nil, publisher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	server.Config.Handler = h
	server.Start()
	api, err := client.New(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Login(ctx, email, password); err != nil {
		t.Fatal(err)
	}
	return &boardTest{
		store: store, project: project, server: server, base: server.URL + "/api/v1/projects/" + project.String(),
		owner: login(t, server, email, password), ownerID: uuid.MustParse(owner.ID),
	}, api
}

// The same watcher must move past both a failed local command and a rejected
// preview before it can publish the final page.
func TestCodexWatchQueue(t *testing.T) {
	b, api := newPreviewBoard(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	dir := t.TempDir()
	git := func(args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return out
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Release procedure\n\nUse git rev-parse HEAD for the exact revision.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "README.md")
	git("-c", "user.name=Cloudlet", "-c", "user.email=build@cloudlet.local", "-c", "commit.gpgsign=false", "commit", "-qm", "docs: record the revision procedure")
	expected := filepath.Join(t.TempDir(), "expected")
	revision := git("rev-parse", "HEAD")
	if err := os.WriteFile(expected, revision, 0600); err != nil {
		t.Fatal(err)
	}
	create := func(title, description string) apigen.WorkTask {
		t.Helper()
		item, err := api.CreateWorkTask(ctx, b.project.String(), apigen.CreateWorkTaskRequest{Title: title, Description: &description})
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	inspect := create("核对版本说明", "只读检查 README.md 是否包含 git rev-parse HEAD。确认后返回 done。不要创建或修改任何文件，不要请求决策。")
	short := create("生成紧凑版本报告", "在项目根目录的 VERSION 中保存 git rev-parse HEAD 的完整结果和末尾换行。另在 public/index.html 创建独立 UTF-8 页面，内容仅为 git rev-parse --short HEAD 的短编号，页面中不要包含完整编号。核实后返回 done。不要提交更改，不要请求决策。")
	write := create("生成完整版本报告", "在项目根目录的 VERSION 中保存 git rev-parse HEAD 的完整结果和末尾换行。更新 public/index.html，写一个显示该完整提交编号的独立 UTF-8 页面。用命令检查后返回 done。不要提交更改，不要请求决策。")
	b.queue(t, inspect, 1)
	b.queue(t, short, 1)
	b.queue(t, write, 1)
	build := boardCommand(t, b)
	command := func(host string, once bool) *exec.Cmd {
		args := []string{"agent", "watch", "--workspace", dir, "--name", "lab", "--sandbox", "workspace-write", "--timeout", "3m", "--turns", "1",
			"--preview-dir", "public", "--preview-site", "revision", "--preview-host", host, "--preview-contains", strings.TrimSpace(string(revision))}
		if once {
			args = append(args, "--once")
		}
		return build(append(args, "--", "cmp", expected, "VERSION")...)
	}
	const host = "review.localhost"
	watch := command(host, false)
	var output bytes.Buffer
	watch.Stdout = &output
	watch.Stderr = &output
	if err := watch.Start(); err != nil {
		t.Fatal(err)
	}
	stopped := make(chan error, 1)
	finished := false
	go func() { stopped <- watch.Wait() }()
	defer func() {
		if !finished {
			if err := watch.Process.Signal(os.Interrupt); err != nil && !errors.Is(err, os.ErrProcessDone) {
				t.Error(err)
			}
			<-stopped
		}
	}()
	clock := time.NewTicker(300 * time.Millisecond)
	defer clock.Stop()
	var done apigen.WorkTaskDetail
	var err error
	for {
		select {
		case err := <-stopped:
			finished = true
			t.Fatalf("watch stopped before processing the queue: %v\n%s", err, output.String())
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-clock.C:
			done, err = api.GetWorkTask(ctx, b.project.String(), write.Id.String())
			if err != nil {
				t.Fatal(err)
			}
		}
		if done.Task.Status == "done" {
			break
		}
		if len(done.Runs) > 0 && done.Runs[0].FinishedAt != nil && done.Runs[0].State != "succeeded" {
			t.Fatalf("final task ended in %s: %s", done.Runs[0].State, done.Runs[0].Summary)
		}
	}
	if err := watch.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	<-stopped
	finished = true
	failed := b.detail(t, inspect.Id)
	if len(failed.Runs) != 1 || failed.Runs[0].State != "failed" || !strings.Contains(failed.Runs[0].Summary, "验收未通过") || failed.Task.Status != "ready" {
		t.Fatalf("failed task missing verifier result: %+v", failed.Runs)
	}
	rejected := b.detail(t, short.Id)
	if len(rejected.Runs) != 1 || rejected.Runs[0].State != "failed" || !strings.Contains(rejected.Runs[0].Summary, "预览首页缺少要求的正文") || rejected.Task.Status != "ready" || rejected.Check != nil {
		t.Fatalf("预览验收结果不符: %+v", rejected.Runs)
	}
	if rejected.Activity[0].Kind != "fail" || rejected.Activity[0].Detail != fmt.Sprintf("验收程序 cmp\n退出码 0\nSHA-256 %x", sha256.Sum256(nil)) {
		t.Fatal("预览验收未通过时没有保留 cmp 通过的证据")
	}
	if len(done.Runs) != 1 || done.Runs[0].State != "succeeded" {
		t.Fatal("未完成队列中的最后一项任务")
	}
	runs := []apigen.WorkRun{failed.Runs[0], rejected.Runs[0], done.Runs[0]}
	for i, previous := range runs[:2] {
		if previous.FinishedAt == nil || runs[i+1].StartedAt == nil || !runs[i+1].StartedAt.After(*previous.FinishedAt) {
			t.Fatal("执行端在登记失败前领取了下一项任务")
		}
	}
	actual, err := os.ReadFile(filepath.Join(dir, "VERSION"))
	if err != nil || !bytes.Equal(actual, revision) {
		t.Fatalf("version=%q expected=%q: %v", actual, revision, err)
	}
	if done.Check == nil || !done.Check.Passed || done.Check.StatusCode != 200 || done.Check.Host != host ||
		done.Check.SiteName != "revision" || done.Check.ExpectedText != strings.TrimSpace(string(revision)) {
		t.Fatal("已通过本地验收的任务未完成站点核验")
	}
	t.Logf("同一执行端依次记录 %s、%s、%s，提交 %s", runs[0].Summary, runs[1].Summary, runs[2].State, bytes.TrimSpace(revision))
	blocked := create("核对发布批准", "仅检查版本编号，无须执行其他操作。")
	item, err := api.AddWorkChecklistItem(ctx, b.project.String(), blocked.Id.String(), apigen.AddWorkChecklistItemRequest{Title: "确认人工批准"})
	if err != nil {
		t.Fatal(err)
	}
	b.queue(t, b.detail(t, blocked.Id).Task, 1)
	once := command(host, true)
	outputOnce, err := once.CombinedOutput()
	if err == nil || !bytes.Contains(outputOnce, []byte("检查项")) {
		t.Fatalf("single attempt should report checklist failure: %s (%v)", outputOnce, err)
	}
	result := b.detail(t, blocked.Id)
	if len(result.Runs) != 1 || result.Runs[0].State != "failed" || len(result.Checklist) != 1 || result.Checklist[0].Id != item.Id || result.Checklist[0].CompletedAt != nil {
		t.Fatal("checklist did not block the run with a recorded failure")
	}
	conflict := create("核对验收域名", "核对已经发布的版本报告。")
	saved, err := api.CheckWorkSite(ctx, b.project.String(), conflict.Id.String(), apigen.CheckWorkSiteRequest{
		SiteName: done.Check.SiteName, ExpectedText: done.Check.ExpectedText, ExpectedVersion: conflict.Version,
	})
	if err != nil || !saved.Passed || saved.Host != host {
		t.Fatal("保存站点验收条件失败", err)
	}
	b.queue(t, b.detail(t, conflict.Id).Task, 1)
	outputConflict, err := command("other.localhost", true).CombinedOutput()
	if err == nil || !bytes.Contains(outputConflict, []byte("saved acceptance criteria")) {
		t.Fatalf("未拒绝与验收记录冲突的预览域名: %s (%v)", outputConflict, err)
	}
	unchanged := b.detail(t, conflict.Id)
	if len(unchanged.Runs) != 1 || unchanged.Runs[0].State != "failed" || unchanged.Check == nil || unchanged.Check.Id != saved.Id {
		t.Fatal("预览域名冲突后没有保留原验收记录")
	}
	observed, err := api.SitePublication(ctx, b.project.String(), "revision")
	if err != nil || observed == nil || observed.VersionId != done.Check.VersionId || observed.Hostname != done.Check.Host {
		t.Fatal("执行前检查未通过的任务切换了站点", err)
	}
	versions, err := b.store.ListStaticSiteVersions(ctx, b.project.String(), "revision", nil, 2)
	if err != nil || len(versions) != 1 || versions[0].ID != done.Check.VersionId {
		t.Fatal("只有验收通过的页面可以上传", err)
	}
	for _, id := range []uuid.UUID{failed.Task.Id, rejected.Task.Id, blocked.Id, conflict.Id} {
		list, err := api.ListWorkResources(ctx, b.project.String(), &apigen.ListWorkResourcesParams{TaskId: &id})
		if err != nil || len(list.Resources) != 0 {
			t.Fatal("验收未通过的任务上传了交付文件", err)
		}
	}
	t.Logf("blocked task %s, retained verified site version %s", result.Runs[0].State, observed.VersionId)
}
