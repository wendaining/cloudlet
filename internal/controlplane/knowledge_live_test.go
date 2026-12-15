//go:build integration && codex

package controlplane_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
)

func TestCodexPinnedKnowledge(t *testing.T) {
	b := newBoardTest(t)
	dir, expected, revision := revisionCheckout(t)
	var task apigen.WorkTask
	requestJSON(t, b.owner, "POST", b.base+"/tasks", map[string]any{
		"title":       "依照任务引用的交付约定保存提交编号",
		"description": "使用引用知识中规定的文件名，在项目根目录保存 git rev-parse HEAD 的完整输出，保留末尾换行。核对后返回 done。仅生成这一个文件，不要提交。",
	}, 201, &task)
	filename := "release-" + uuid.NewString() + ".txt"
	create := func(name string) apigen.WorkKnowledgeEntry {
		t.Helper()
		var entry apigen.WorkKnowledgeEntry
		requestJSON(t, b.owner, "POST", b.base+"/knowledge", map[string]string{
			"title": "交付约定", "body": "提交编号文件名为 " + name,
		}, 201, &entry)
		return entry
	}
	chosen := create(filename)
	create("other.txt")
	requestJSON(t, b.owner, "POST", b.base+"/tasks/"+task.Id.String()+"/knowledge", apigen.PinWorkKnowledgeRequest{
		EntryId: chosen.Id, EntryVersion: chosen.Version, ExpectedVersion: task.Version,
	}, 201, nil)
	requestJSON(t, b.owner, "PATCH", b.base+"/knowledge/"+chosen.Id.String(), map[string]any{
		"expected_version": chosen.Version, "body": "提交编号文件名为 latest.txt", "archived": true,
	}, 200, nil)
	b.queue(t, b.detail(t, task.Id).Task, 0)
	// A single turn prevents verification feedback from revealing the filename.
	cmd := boardCommand(t, b)("agent", "watch", "--workspace", dir, "--name", "lab", "--sandbox", "workspace-write",
		"--timeout", "4m", "--turns", "1", "--once", "--", "cmp", expected, filename)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("执行带知识的任务: %v %s", err, out)
	}
	got, err := os.ReadFile(filepath.Join(dir, filename))
	if err != nil || !bytes.Equal(got, revision) {
		t.Fatalf("交付文件内容为 %q，预期为 %q: %v", got, revision, err)
	}
	for _, name := range []string{"other.txt", "latest.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("生成了其他知识版本中的文件", name, err)
		}
	}
	d := b.detail(t, task.Id)
	if d.Task.Status != "done" || len(d.Runs) != 1 || d.Runs[0].State != "succeeded" {
		t.Fatal("引用知识的任务未通过验收", d.Runs)
	}
	t.Logf("交付文件 %s 符合第 %d 版约定，提交为 %s", filename, chosen.Version, bytes.TrimSpace(got))
}
