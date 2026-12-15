//go:build integration && codex

package controlplane_test

import (
	"bytes"
	"context"
	"errors"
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

// Use a single real watcher and verifier. The first task is a read-only
// inspection; the second explicitly asks for the missing deliverable.
func TestCodexWatchQueue(t *testing.T) {
	b, api := newPreviewBoard(t)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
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
	write := create("生成版本文件", "在项目根目录创建 VERSION，写入 git rev-parse HEAD 的完整结果和末尾换行。在 public/index.html 写一个显示该完整提交编号的独立 UTF-8 页面。用命令检查后返回 done。不要提交更改，不要请求决策。")
	b.queue(t, inspect, 1)
	b.queue(t, write, 1)
	build := boardCommand(t, b)
	command := func(once bool) *exec.Cmd {
		args := []string{"agent", "watch", "--workspace", dir, "--name", "lab", "--sandbox", "workspace-write", "--timeout", "3m", "--turns", "1",
			"--preview-dir", "public", "--preview-site", "revision", "--preview-contains", strings.TrimSpace(string(revision))}
		if once {
			args = append(args, "--once")
		}
		return build(append(args, "--", "cmp", expected, "VERSION")...)
	}
	watch := command(false)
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
			t.Fatalf("watch stopped before processing both tasks: %v\n%s", err, output.String())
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
			t.Fatalf("second task ended in %s: %s", done.Runs[0].State, done.Runs[0].Summary)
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
	if len(done.Runs) != 1 || done.Runs[0].State != "succeeded" || done.Runs[0].StartedAt == nil || failed.Runs[0].FinishedAt == nil || !done.Runs[0].StartedAt.After(*failed.Runs[0].FinishedAt) {
		t.Fatal("watcher did not finish the first failure before taking the next task")
	}
	actual, err := os.ReadFile(filepath.Join(dir, "VERSION"))
	if err != nil || !bytes.Equal(actual, revision) {
		t.Fatalf("version=%q expected=%q: %v", actual, revision, err)
	}
	if done.Check == nil || !done.Check.Passed || done.Check.StatusCode != 200 || done.Check.ExpectedText != strings.TrimSpace(string(revision)) {
		t.Fatal("已通过本地验收的任务未完成站点核验")
	}
	t.Logf("one watcher, first task %s, second task %s, revision %s", failed.Runs[0].State, done.Runs[0].State, bytes.TrimSpace(revision))
	blocked := create("核对发布批准", "仅检查版本编号，无须执行其他操作。")
	item, err := api.AddWorkChecklistItem(ctx, b.project.String(), blocked.Id.String(), apigen.AddWorkChecklistItemRequest{Title: "确认人工批准"})
	if err != nil {
		t.Fatal(err)
	}
	b.queue(t, b.detail(t, blocked.Id).Task, 1)
	once := command(true)
	outputOnce, err := once.CombinedOutput()
	if err == nil || !bytes.Contains(outputOnce, []byte("检查项")) {
		t.Fatalf("single attempt should report checklist failure: %s (%v)", outputOnce, err)
	}
	result := b.detail(t, blocked.Id)
	if len(result.Runs) != 1 || result.Runs[0].State != "failed" || len(result.Checklist) != 1 || result.Checklist[0].Id != item.Id || result.Checklist[0].CompletedAt != nil {
		t.Fatal("checklist did not block the run with a recorded failure")
	}
	observed, err := api.SitePublication(ctx, b.project.String(), "revision")
	if err != nil || observed == nil || observed.VersionId != done.Check.VersionId {
		t.Fatal("未勾选的检查项没有阻止站点切换", err)
	}
	for _, id := range []uuid.UUID{failed.Task.Id, blocked.Id} {
		list, err := api.ListWorkResources(ctx, b.project.String(), &apigen.ListWorkResourcesParams{TaskId: &id})
		if err != nil || len(list.Resources) != 0 {
			t.Fatal("验收未通过的任务上传了交付文件", err)
		}
	}
	t.Logf("blocked task %s, retained verified site version %s", result.Runs[0].State, observed.VersionId)
}
