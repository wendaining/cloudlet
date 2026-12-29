package agent

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/wendaining/cloudlet/internal/apigen"
)

func TestPlanPreviewSelection(t *testing.T) {
	nodes := []apigen.WorkPlanNode{{Key: "build", Agent: "builder"}, {Key: "report", Agent: "publisher"}, {Key: "shared"}}
	for _, test := range []struct {
		key     string
		allowed bool
	}{
		{"", true},
		{"report", true},
		{"shared", true},
		{"build", false},
		{"unknown", false},
	} {
		cfg := Config{Agent: "publisher", PreviewTask: test.key}
		if err := cfg.checkPreviewTask(nodes); (err == nil) != test.allowed {
			t.Fatalf("选择预览任务 %q: %v", test.key, err)
		}
	}
}

func TestPreviewMatchesCommit(t *testing.T) {
	ctx := t.Context()
	dir := checkoutRepo(t)
	p := Preview{Directory: "public", Site: "report", Contains: "版本"}
	if err := os.Mkdir(filepath.Join(dir, p.Directory), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(text string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, p.Directory, "index.html"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		_, hash, err := p.archive(dir)
		if err != nil {
			t.Fatal(err)
		}
		return hash
	}
	hash := write("<h1>版本一</h1>")
	if err := p.checkCommit(ctx, dir, "HEAD", hash); err == nil {
		t.Fatal("允许发布未提交的首页")
	}
	if _, err := git(ctx, dir, "add", "public/index.html"); err != nil {
		t.Fatal(err)
	}
	if _, err := git(ctx, dir, "commit", "-qm", "feat: publish report"); err != nil {
		t.Fatal(err)
	}
	if err := p.checkCommit(ctx, dir, "HEAD", hash); err != nil {
		t.Fatal(err)
	}
	if err := p.checkCommit(ctx, dir, "HEAD", write("<h1>版本二</h1>")); err == nil {
		t.Fatal("允许发布与提交不一致的首页")
	}
}

func TestPreviewBoundary(t *testing.T) {
	dir := t.TempDir()
	public := filepath.Join(dir, "public")
	if err := os.Mkdir(public, 0700); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(public, "index.html")
	const content = "<!doctype html><h1>版本档案</h1>"
	if err := os.WriteFile(index, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(public, ".env"), []byte("LOCAL_ONLY=1"), 0600); err != nil {
		t.Fatal(err)
	}
	p := Preview{Site: "revision", Directory: "public", Contains: "版本档案"}
	data, sum, err := p.archive(dir)
	if err != nil {
		t.Fatal(err)
	}
	if sum != fmt.Sprintf("%x", sha256.Sum256([]byte(content))) {
		t.Fatal("首页摘要不符")
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if len(archive.File) != 1 || archive.File[0].Name != "index.html" {
		t.Fatal("归档包含其他文件")
	}
	f, err := archive.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got, err := io.ReadAll(f)
	if err != nil || string(got) != content {
		t.Fatalf("预览内容 %q: %v", got, err)
	}
	p.Contains = "未发布版本"
	if _, _, err := p.archive(dir); err == nil {
		t.Fatal("未验证预期内容")
	}
	p.Contains = "版本档案"
	if err := os.Link(index, filepath.Join(dir, "another.html")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.archive(dir); err == nil {
		t.Fatal("允许上传硬链接")
	}
	if err := os.Symlink(public, filepath.Join(dir, "linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "dist"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(index, filepath.Join(dir, "dist", "index.html")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"dist", "linked", "../public", "/", "", ".", ".git", "x/../public"} {
		p.Directory = name
		if _, _, err := p.archive(dir); err == nil {
			t.Errorf("允许发布路径 %q", name)
		}
	}
}

func TestPreviewConfig(t *testing.T) {
	if p, err := (Preview{}).Resolve(); err != nil || p.enabled() {
		t.Fatal(err)
	}
	for input, want := range map[string]string{"": "site.localhost", "Test-1.LOCALHOST.": "test-1.localhost"} {
		p, err := (Preview{Directory: "dist", Site: "site", Host: input, Contains: "text"}).Resolve()
		if err != nil || p.Host != want {
			t.Errorf("preview host %q = %q, %v, want %q", input, p.Host, err, want)
		}
	}
	for _, p := range []Preview{
		{Directory: "dist"},
		{Host: "site.localhost"},
		{Directory: "dist", Site: "site", Host: "review.example.org", Contains: "text"},
		{Directory: "dist", Site: "www.example.org", Contains: "text"},
		{Directory: "dist", Site: "site", Contains: ""},
		{Directory: "dist", Site: "site", Contains: "    "},
	} {
		if _, err := p.Resolve(); err == nil {
			t.Fatal("允许不完整的预览配置")
		}
	}
}

func TestPreviewRejection(t *testing.T) {
	workspace := t.TempDir()
	p := Preview{Site: "report", Directory: "public", Contains: "完整提交编号"}
	check := func(want previewRejection) {
		t.Helper()
		data, hash, err := p.archive(workspace)
		if got, ok := errors.AsType[previewRejection](err); !ok || got != want || data != nil || hash != "" {
			t.Fatalf("应在打包前拒绝预览文件，预期 %q，返回 %v", want, err)
		}
	}
	check("未生成预览首页 index.html")
	dir := filepath.Join(workspace, p.Directory)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	check("未生成预览首页 index.html")
	index := filepath.Join(dir, "index.html")
	for _, tc := range []struct {
		body []byte
		want previewRejection
	}{
		{nil, "预览首页为空"},
		{[]byte{0xff, 0xfe}, "预览首页需要使用 UTF-8 编码"},
		{bytes.Repeat([]byte("a"), (2<<20)+1), "预览首页超过 2 MiB"},
		{[]byte("<h1>短编号</h1>"), "预览首页缺少要求的正文"},
	} {
		if err := os.WriteFile(index, tc.body, 0600); err != nil {
			t.Fatal(err)
		}
		check(tc.want)
	}
	if err := os.Link(index, filepath.Join(workspace, "other.html")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{workspace, filepath.Join(workspace, "missing-workspace")} {
		_, _, err := p.archive(path)
		if _, rejected := errors.AsType[previewRejection](err); err == nil || rejected {
			t.Fatal("文件链接或工作目录异常应终止执行端", err)
		}
	}
}
