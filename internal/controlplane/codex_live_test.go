//go:build integration && codex

package controlplane_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/pkg/client"
)

func revisionCheckout(t *testing.T) (string, string, []byte) {
	t.Helper()
	dir := t.TempDir()
	git := func(args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s %v", args, out, err)
		}
		return out
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Build metadata\n\nRecord the exact Git revision for the current build.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "README.md")
	git("-c", "user.name=Cloudlet", "-c", "user.email=build@cloudlet.local", "-c", "commit.gpgsign=false", "commit", "-qm", "docs: describe the release manifest")
	revision := git("rev-parse", "HEAD")
	expected := filepath.Join(t.TempDir(), "expected")
	if err := os.WriteFile(expected, revision, 0600); err != nil {
		t.Fatal(err)
	}
	return dir, expected, revision
}

// This test requires an authenticated Codex CLI and uses real model calls.
func TestCodexExecution(t *testing.T) {
	b := newBoardTest(t)
	api, err := client.New(b.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Login(t.Context(), "owner@board.local", "workboard-integration-password"); err != nil {
		t.Fatal(err)
	}
	dir, expected, revision := revisionCheckout(t)
	task, err := api.CreateWorkTask(t.Context(), b.project.String(), apigen.CreateWorkTaskRequest{
		Title:       "在项目根目录保存当前 Git 提交编号",
		Description: new("先用 decision 向负责人询问文件名，选项为 VERSION 和 REVISION。没有答复时禁止写入文件。已有答复时，按该文件名写入 git rev-parse HEAD 的完整输出，保留换行。核实文件后返回 done。不要提交更改。"),
	})
	if err != nil {
		t.Fatal(err)
	}
	b.queue(t, task, 1)
	build := boardCommand(t, b)
	run := func() {
		t.Helper()
		cmd := build("agent", "watch", "--workspace", dir, "--name", "lab", "--sandbox", "workspace-write", "--timeout", "5m", "--turns", "2", "--once", "--", "cmp", expected, "VERSION")
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
	}
	run()
	d := b.detail(t, task.Id)
	if len(d.Requests) != 1 || d.Task.Status != "human_review" {
		t.Fatal("需要先发起决策")
	}
	if status, err := exec.CommandContext(t.Context(), "git", "-C", dir, "status", "--porcelain").Output(); err != nil || len(status) != 0 {
		t.Fatal("决策前工作区检查失败", err, string(status))
	}
	if _, err := api.AnswerWorkRequest(t.Context(), b.project.String(), d.Requests[0].Id.String(), apigen.AnswerWorkRequestRequest{Answer: "VERSION"}); err != nil {
		t.Fatal(err)
	}
	run()
	actual, err := os.ReadFile(filepath.Join(dir, "VERSION"))
	if err != nil || !bytes.Equal(actual, revision) {
		t.Fatalf("版本文件 %q 和提交 %q 不符: %v", actual, revision, err)
	}
	d = b.detail(t, task.Id)
	if d.Task.Status != "done" || len(d.Runs) != 2 || d.Runs[0].State != "succeeded" || d.Runs[1].State != "waiting" {
		t.Fatal(d.Runs)
	}
	t.Logf("核对 git rev-parse HEAD 与 VERSION 成功，提交 %s，执行次数 %d，事件 %d", bytes.TrimSpace(actual), len(d.Runs), len(d.Activity))
}
