//go:build integration && codex

package controlplane_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
)

func TestCodexTeamDelivery(t *testing.T) {
	b, _ := newPreviewBoard(t)
	source, _, _ := revisionCheckout(t)
	if err := os.Mkdir(filepath.Join(source, "public"), 0700); err != nil {
		t.Fatal(err)
	}
	page := filepath.Join(source, "public", "index.html")
	if err := os.WriteFile(page, []byte("<h1>Vote</h1>"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"config", "user.name", "Cloudlet"}, {"config", "user.email", "build@cloudlet.local"}, {"config", "commit.gpgsign", "false"}, {"add", "public"}, {"commit", "-qm", "feat: voting page"}} {
		if output, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", source}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, output)
		}
	}
	var detail apigen.WorkPlanDetail
	requestJSON(t, b.owner, "POST", b.base+"/plans", map[string]any{"request_id": uuid.New(), "title": "投票页", "max_parallel": 1, "agents": []string{"local"}, "tasks": []map[string]any{{"key": "page", "title": "完善投票入口", "description": "必须调用 cloudlet_delegate，名称 layout，mode 为 worktree，files 仅 public/index.html。委派内容是把首页改成 <h1>Vote</h1><button id=vote>投票</button> 并用 cloudlet_send 向 main 汇报，要求子任务不要自行提交。在主任务用 cloudlet_result 等待并审查差异，调用 cloudlet_review 批准正确的子提交，读 cloudlet_inbox，再返回 done。"}}}, 201, &detail)
	args := []string{"agent", "watch", "--team"}
	if image := os.Getenv("CLOUDLET_TEST_AGENT_IMAGE"); image != "" {
		args = append(args, "--runsc-image", image, "--model-network", os.Getenv("CLOUDLET_TEST_AGENT_NETWORK"), "--magpie")
	}
	args = append(args, "--archive-dir", "public", "--once", "--plan", detail.Plan.Id.String(), "--worktrees", t.TempDir(), "--workspace", source, "--name", "local", "--sandbox", "workspace-write", "--timeout", "7m", "--", "grep", "-q", "投票", "public/index.html")
	cmd := boardCommand(t, b)(args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("真实协作运行: %s %v", out, err)
	}
	taskID := detail.Nodes[0].Task.Id
	var view apigen.TaskWorkspace
	requestJSON(t, b.owner, "GET", b.base+"/tasks/"+taskID.String()+"/workspace", nil, 200, &view)
	seen := map[string]bool{}
	for _, r := range view.Records {
		seen[r.Event.Kind] = true
	}
	for _, kind := range []string{"base", "started", "message", "review", "merge", "version"} {
		if !seen[kind] {
			t.Fatalf("缺少 %s: %+v %s", kind, seen, out)
		}
	}
	if d := b.detail(t, taskID); d.Task.Status != "done" || d.Task.GitCommit == nil {
		t.Fatal("未记录最终提交")
	}
	original, err := os.ReadFile(page)
	if err != nil || string(original) != "<h1>Vote</h1>" {
		t.Fatalf("源仓库发生变化: %s %v", original, err)
	}
}
