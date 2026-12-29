package agent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
)

func checkoutRepo(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.name", "Cloudlet"},
		{"config", "user.email", "build@cloudlet.local"},
		{"config", "commit.gpgsign", "false"},
		{"commit", "--allow-empty", "-qm", "chore: initialize checkout"},
	} {
		if _, err := git(t.Context(), dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestWorktreeHandoff(t *testing.T) {
	ctx := t.Context()
	source, root, plan := checkoutRepo(t), t.TempDir(), uuid.New()
	set, err := newWorktrees(ctx, source, root)
	if err != nil {
		t.Fatal(err)
	}
	base, err := set.planBase(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	fork := func(name, contents string, number int64) apigen.WorkDependency {
		t.Helper()
		task := apigen.WorkTask{Id: uuid.New(), Number: number}
		dir, lock, err := set.checkout(ctx, plan, task.Id)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		if _, other, err := set.checkout(ctx, plan, task.Id); err == nil {
			other.Close()
			t.Fatal("允许并发写入同一任务")
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		p := programs{directory: dir, sandbox: "workspace-write", verify: []string{"cat", name}}
		tree, err := p.candidateTree(ctx, task)
		if err != nil {
			t.Fatal(err)
		}
		proof, output, err := p.verifyResult(ctx)
		if err != nil || *proof.ExitCode != 0 || output != contents {
			t.Fatalf("验收失败 %v %q", err, output)
		}
		if err := os.WriteFile(filepath.Join(dir, "verification.log"), []byte(output), 0600); err != nil {
			t.Fatal(err)
		}
		commit, err := p.commitVerified(ctx, task, tree)
		if err != nil {
			t.Fatal(err)
		}
		return apigen.WorkDependency{BlockerId: task.Id, BlockerNumber: task.Number, BlockerStatus: "done", BlockerCommit: &commit}
	}
	a := fork("catalog", "catalog build", 1)
	b := fork("assets", "assets build", 2)
	if _, err := git(ctx, source, "commit", "--allow-empty", "-qm", "chore: advance source"); err != nil {
		t.Fatal(err)
	}
	restarted, err := newWorktrees(ctx, source, root)
	if err != nil {
		t.Fatal(err)
	}
	if other, err := restarted.planBase(ctx, uuid.New()); err != nil || other == base {
		t.Fatalf("另一组没有使用新的基础版本: %s %v", other, err)
	}
	if original, err := restarted.planBase(ctx, plan); err != nil || original != base {
		t.Fatalf("任务组基础版本变化 %v", err)
	}
	id := uuid.New()
	dir, lock, err := restarted.checkout(ctx, plan, id)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if head, err := git(ctx, dir, "rev-parse", "HEAD"); err != nil || head != base {
		t.Fatalf("起始版本 %s %v", head, err)
	}
	for range 2 {
		if err := mergeDependencies(ctx, dir, []apigen.WorkDependency{a, b}); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"catalog", "assets"} {
		data, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil || string(data) != file+" build" {
			t.Fatalf("合并 %s: %v %s", file, err, data)
		}
	}
	for _, path := range []string{filepath.Join(dir, "verification.log"), filepath.Join(source, "catalog"), filepath.Join(source, "assets")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("工作树包含额外文件 %s: %v", path, err)
		}
	}
	stale := a
	stale.BlockerCommit = b.BlockerCommit
	if err := mergeDependencies(ctx, dir, []apigen.WorkDependency{stale}); err == nil {
		t.Fatal("接受已变化的前置提交")
	}
	conflict := fork("catalog", "different build", 3)
	if err := mergeDependencies(ctx, dir, []apigen.WorkDependency{conflict}); err == nil {
		t.Fatal("没有报告文件冲突")
	}
	if files, err := git(ctx, dir, "diff", "--name-only", "--diff-filter=U"); err != nil || files != "catalog" {
		t.Fatalf("缺少待解决的冲突 %s %v", files, err)
	}
}

func TestWorktreeBoundaries(t *testing.T) {
	ctx := t.Context()
	source, root, plan := checkoutRepo(t), t.TempDir(), uuid.New()
	inside := filepath.Join(source, "bad-tree")
	if _, err := newWorktrees(ctx, source, inside); err == nil {
		t.Fatal("允许在工作目录内创建工作树")
	}
	if _, err := os.Stat(inside); !os.IsNotExist(err) {
		t.Fatal("无效路径产生了目录")
	}
	set, err := newWorktrees(ctx, source, root)
	if err != nil {
		t.Fatal(err)
	}
	base, err := set.planBase(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	alias := uuid.New()
	if err := os.Symlink(source, filepath.Join(root, alias.String())); err != nil {
		t.Fatal(err)
	}
	if _, _, err := set.checkout(ctx, plan, alias); err == nil {
		t.Fatal("接受符号链接")
	}
	task := apigen.WorkTask{Id: uuid.New(), Number: 5}
	dir, lock, err := set.checkout(ctx, plan, task.Id)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	file := filepath.Join(dir, "report")
	if err := os.WriteFile(file, []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	p := programs{directory: dir, sandbox: "workspace-write"}
	tree, err := p.candidateTree(ctx, task)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("b"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.commitVerified(ctx, task, tree); err == nil {
		t.Fatal("提交了验收中修改的文件")
	}
	if head, err := git(ctx, dir, "rev-parse", "HEAD"); err != nil || head != base {
		t.Fatal("失败后任务版本发生变化")
	}
}
