package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
)

func TestLocalTeamInstructions(t *testing.T) {
	d := apigen.WorkTaskDetail{}
	single, err := prompt(d, "", false)
	if err != nil {
		t.Fatal(err)
	}
	team, err := buildPrompt(d, "", false, collaborationInstructions)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(single), "cloudlet_*") || !strings.Contains(string(team), "local cloudlet_*") || strings.Contains(string(team), "or invoke Cloudlet.") {
		t.Fatal("协作权限与执行方式不一致")
	}
}

func TestWriteScopes(t *testing.T) {
	for _, path := range []string{"../source", ".", "/tmp", "x/.git", "src/*.go", "a\\b", "a/.env"} {
		if validWritePath(path) {
			t.Fatalf("接受无效的写入范围 %q", path)
		}
	}
	if overlap("web", "web2") || !overlap("web", "web/src") || !overlap("src/a", "src") || !overlap("x", "x") {
		t.Fatal("写入范围交集计算有误")
	}
}
func TestReviewPreservesLocalWork(t *testing.T) {
	ctx := t.Context()
	source := checkoutRepo(t)
	work, err := newWorktrees(ctx, source, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	dir, lock, err := work.checkout(ctx, uuid.New(), id)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	base, err := git(ctx, dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	team := localTeam{programs: programs{directory: dir}, task: apigen.WorkTask{Id: id}}
	file := filepath.Join(dir, "notes")
	if err := os.WriteFile(file, []byte("pending"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err = team.merge(ctx, &localChild{base: base, commit: base, branch: "HEAD", reviewHead: base})
	if !errors.Is(err, errMergeDecision) {
		t.Fatalf("未保护工作目录 %v", err)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "pending" {
		t.Fatalf("丢失文件: %s %v", data, err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if _, err := git(ctx, dir, "commit", "--allow-empty", "-m", "feat: update parent"); err != nil {
		t.Fatal(err)
	}
	_, err = team.merge(ctx, &localChild{base: base, commit: base, branch: "HEAD", reviewHead: base})
	if !errors.Is(err, errMergeDecision) {
		t.Fatalf("未拒绝过期审查 %v", err)
	}
	if current, err := git(ctx, source, "rev-parse", "HEAD"); err != nil || current != base {
		t.Fatal("源分支意外变化")
	}
}

func TestArchiveAtExactCommit(t *testing.T) {
	ctx := t.Context()
	dir := checkoutRepo(t)
	root := filepath.Join(dir, "public")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "index.html")
	save := func(s string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	save("first")
	for _, args := range [][]string{{"add", "public"}, {"commit", "-m", "feat: initial page"}} {
		if _, err := git(ctx, dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	sha, err := git(ctx, dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	save("not committed")
	snap, err := snapshotFiles(ctx, dir, "public", sha, nil)
	if err != nil || snap.Files["index.html"] != "first" {
		t.Fatalf("归档不符: %v %v", snap, err)
	}
	if err := os.Symlink(file, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := git(ctx, dir, "add", "public"); err != nil {
		t.Fatal(err)
	}
	if _, err := git(ctx, dir, "commit", "-m", "feat: add link"); err != nil {
		t.Fatal(err)
	}
	next, err := git(ctx, dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := snapshotFiles(ctx, dir, "public", next, &sha); err == nil {
		t.Fatal("允许归档符号链接")
	}
}

func TestPrivateTraceBoundary(t *testing.T) {
	for _, word := range []string{"token=credential", "Bearer privatevalue", "api_key: credential"} {
		if strings.Contains(publicText(word, 256), "credential") || strings.Contains(publicText(word, 256), "privatevalue") {
			t.Fatal("敏感内容未过滤")
		}
	}
	if !strings.HasSuffix(publicText("任务轨迹", 4), "…") {
		t.Fatal("未保留 UTF-8 边界")
	}
	team := localTeam{}
	if _, err := team.call(context.Background(), "main", "cloudlet_send", []byte(`{"name":"another-team","message":"hello"}`)); err == nil {
		t.Fatal("允许跨任务通信")
	}
}
