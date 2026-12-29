//go:build integration && codex

package controlplane_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
)

// Run two independent writers, a revision after review and a fan-in task in
// one watcher. The verifier lives outside every Codex checkout.
func TestCodexWorkPlan(t *testing.T) {
	b, _ := newPreviewBoard(t)
	source, expected, revision := revisionCheckout(t)
	for _, entry := range [][2]string{{"user.name", "Cloudlet"}, {"user.email", "build@cloudlet.local"}, {"commit.gpgsign", "false"}} {
		if out, err := exec.CommandContext(t.Context(), "git", "-C", source, "config", entry[0], entry[1]).CombinedOutput(); err != nil {
			t.Fatalf("configure checkout: %s %v", out, err)
		}
	}
	root := t.TempDir()
	want := "<pre>" + string(revision) + string(revision) + "ready\n</pre>\n"
	combined := filepath.Join(t.TempDir(), "combined")
	if err := os.WriteFile(combined, []byte(want), 0600); err != nil {
		t.Fatal(err)
	}
	body := map[string]any{
		"request_id": uuid.New(), "title": "发布清单", "max_parallel": 2, "agents": []string{"local"},
		"instructions": "只修改任务明确要求的文件，保留末尾换行。完成后返回 done，不提交更改。",
		"tasks": []map[string]any{
			{"key": "catalog", "title": "整理目录构建版本", "review": true,
				"description": "首次执行时只把 git rev-parse HEAD 的完整输出写入 CATALOG。收到退回意见后保留 CATALOG 的原始内容，按意见另加文件。"},
			{"key": "assets", "title": "整理静态资源版本", "description": "只把 git rev-parse HEAD 的完整输出写入 ASSETS。"},
			{"key": "release", "title": "汇总构建清单", "depends_on": []string{"catalog", "assets"},
				"description": "创建 public/index.html。先写入 <pre>，其后不换行，紧接着按顺序原样拼接已合并的 CATALOG、ASSETS 和 STAGE，最后写入 </pre> 和一个换行。保留三个原文件。"},
		},
	}
	var view apigen.WorkPlanDetail
	requestJSON(t, b.owner, "POST", b.base+"/plans", body, 201, &view)
	path := b.base + "/plans/" + view.Plan.Id.String()
	verify := `case "$CLOUDLET_TASK_KEY" in
  catalog) cmp "$1" CATALOG ;;
  assets) cmp "$1" ASSETS ;;
  release) cmp "$2" public/index.html ;;
  *) exit 2 ;;
esac`
	watch := boardCommand(t, b)("agent", "watch", "--workspace", source, "--worktrees", root, "--parallel", "2",
		"--plan", view.Plan.Id.String(), "--name", "local", "--poll", "1s", "--turns", "2", "--sandbox", "workspace-write",
		"--preview-task", "release", "--preview-site", "release", "--preview-dir", "public", "--preview-contains", strings.TrimSpace(string(revision)),
		"--", "sh", "-c", verify, "verify", expected, combined)
	var output bytes.Buffer
	watch.Stdout = &output
	watch.Stderr = &output
	if err := watch.Start(); err != nil {
		t.Fatal(err)
	}
	stopped := make(chan error, 1)
	go func() { stopped <- watch.Wait() }()
	finished := false
	defer func() {
		if !finished {
			if err := watch.Process.Signal(os.Interrupt); err != nil && !errors.Is(err, os.ErrProcessDone) {
				t.Error(err)
			}
			<-stopped
		}
		if t.Failed() {
			t.Log(output.String())
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Minute)
	defer cancel()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for view.Plan.DoneCount < 3 {
		select {
		case err := <-stopped:
			finished = true
			t.Fatalf("watch stopped: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
			var current apigen.WorkPlanDetail
			requestJSON(t, b.owner, "GET", path, nil, 200, &current)
			view = current
		}
		for _, n := range view.Nodes {
			if n.Run.State == "failed" || n.Run.State == "interrupted" {
				t.Fatalf("%s: %s", n.Key, n.Run.Summary)
			}
		}
		catalog := view.Nodes[0]
		if catalog.Task.Status != "human_review" {
			continue
		}
		if len(catalog.Requests) != 1 || catalog.Requests[0].ReviewRunId == nil || view.Nodes[2].Task.Status != "waiting" {
			t.Fatal("验收期间任务状态不符")
		}
		var answer map[string]string
		switch catalog.Run.Attempt {
		case 1:
			answer = map[string]string{"verdict": "revise", "answer": "保留 CATALOG 内容，在项目根目录新增 STAGE，文件只写入小写 ready 和换行。"}
		case 2:
			stage, err := os.ReadFile(filepath.Join(root, catalog.Task.Id.String(), "STAGE"))
			if err != nil || string(stage) != "ready\n" {
				t.Fatalf("验收退回结果 %q: %v", stage, err)
			}
			answer = map[string]string{"verdict": "approve", "answer": "版本和阶段已核对"}
		default:
			t.Fatalf("意外的执行次数 %d", catalog.Run.Attempt)
		}
		requestJSON(t, b.owner, "POST", b.base+"/requests/"+catalog.Requests[0].Id.String()+"/answer", answer, 200, nil)
	}
	other, final := view.Nodes[1], view.Nodes[2]
	history := b.detail(t, view.Nodes[0].Task.Id)
	if len(history.Runs) != 2 || history.Runs[1].Attempt != 1 || history.Runs[0].State != "succeeded" {
		t.Fatalf("验收执行记录不符 %+v", history.Runs)
	}
	first := history.Runs[1]
	if first.StartedAt == nil || first.FinishedAt == nil || other.Run.StartedAt == nil || other.Run.FinishedAt == nil || !first.StartedAt.Before(*other.Run.FinishedAt) || !other.Run.StartedAt.Before(*first.FinishedAt) {
		t.Fatalf("两个独立任务的执行区间没有重叠 %v 至 %v，%v 至 %v", first.StartedAt, first.FinishedAt, other.Run.StartedAt, other.Run.FinishedAt)
	}
	dir := filepath.Join(root, final.Task.Id.String())
	data, err := os.ReadFile(filepath.Join(dir, "public", "index.html"))
	if err != nil || string(data) != want || final.Task.GitCommit == nil {
		t.Fatalf("汇总结果 %q: %v", data, err)
	}
	check := b.detail(t, final.Task.Id).Check
	if check == nil || !check.Passed || check.Host != "release.localhost" || check.ResponseDigest != fmt.Sprintf("%x", sha256.Sum256(data)) {
		t.Fatalf("最终页面验收结果 %+v", check)
	}
	for _, node := range view.Nodes[:2] {
		if b.detail(t, node.Task.Id).Check != nil {
			t.Fatalf("前置任务 %s 发布了站点", node.Key)
		}
		if node.Task.GitCommit == nil {
			t.Fatal("前置版本缺失")
		}
		if err := exec.CommandContext(ctx, "git", "-C", dir, "merge-base", "--is-ancestor", *node.Task.GitCommit, *final.Task.GitCommit).Run(); err != nil {
			t.Fatalf("未合并任务 %s: %v", node.Key, err)
		}
	}
	status, err := exec.CommandContext(ctx, "git", "-C", source, "status", "--porcelain").Output()
	if err != nil || len(status) != 0 {
		t.Fatalf("源目录 %s: %v", status, err)
	}
	t.Logf("已汇合两个并发分支和一次退回修改，基础版本 %s，交付版本 %s", strings.TrimSpace(string(revision)), *final.Task.GitCommit)
}

func TestCodexPlanOnce(t *testing.T) {
	b := newBoardTest(t)
	source, _, revision := revisionCheckout(t)
	ordinary := b.create(t, "保留给普通队列的任务")
	b.queue(t, ordinary, 0)
	var view apigen.WorkPlanDetail
	requestJSON(t, b.owner, "POST", b.base+"/plans", map[string]any{
		"request_id": uuid.New(), "title": "分别验收", "agents": []string{"lab"}, "max_parallel": 2,
		"tasks": []map[string]string{
			{"key": "manual", "title": "确认配置", "priority": "high"},
			{"key": "version", "title": "核对构建版本", "description": "读取 git rev-parse HEAD 的完整编号，记录在 summary 中，返回 done。"},
		},
	}, 201, &view)
	path := b.base + "/tasks/" + view.Nodes[0].Task.Id.String() + "/checklist"
	requestJSON(t, b.owner, "POST", path, map[string]string{"title": "与负责人核对配置"}, 201, nil)
	cmd := boardCommand(t, b)("agent", "watch", "--once", "--parallel", "2", "--name", "lab", "--workspace", source,
		"--worktrees", t.TempDir(), "--all-plans", "--turns", "1", "--timeout", "3m", "--", "git", "rev-parse", "HEAD")
	out, err := cmd.CombinedOutput()
	if err == nil || !bytes.Contains(out, []byte("检查项尚未完成")) {
		t.Fatalf("未报告人工检查结果 %s: %v", out, err)
	}
	requestJSON(t, b.owner, "GET", b.base+"/plans/"+view.Plan.Id.String(), nil, 200, &view)
	task := view.Nodes[1].Task
	if view.Nodes[0].Run.State != "failed" || task.Status != "done" || task.GitCommit == nil || *task.GitCommit != strings.TrimSpace(string(revision)) {
		t.Fatalf("并发执行结果 %s 和 %s: %s", view.Nodes[0].Run.State, view.Nodes[1].Run.State, out)
	}
	if b.detail(t, ordinary.Id).Runs[0].State != "queued" {
		t.Fatal("项目任务组执行端领取了普通任务")
	}
}
