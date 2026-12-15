package agent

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
)

func TestVerifierMeasuresRealOutput(t *testing.T) {
	path, err := exec.LookPath("cat")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	source := bytes.Repeat([]byte("版本号\n"), 2048)
	if err := os.WriteFile(filepath.Join(dir, "release"), source, 0600); err != nil {
		t.Fatal(err)
	}
	p := programs{verify: []string{path, "release"}, directory: dir}
	proof, text, err := p.verifyResult(t.Context())
	if err != nil || *proof.ExitCode != 0 || proof.Sha256 != fmt.Sprintf("%x", sha256.Sum256(source)) || text == "" || len(text) > 8192 {
		t.Fatalf("检查输出 %v %d %v", proof, len(text), err)
	}
	p.verify[1] = "not-found"
	bad, _, err := p.verifyResult(t.Context())
	if err != nil || *bad.ExitCode == 0 {
		t.Fatalf("未检测到程序错误 %+v %v", bad, err)
	}
}

func TestVerifierStopsAtDeadline(t *testing.T) {
	path, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	p := programs{verify: []string{path, "30"}, directory: t.TempDir()}
	start := time.Now()
	if _, _, err := p.verifyResult(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("超时后进程未终止")
	}
}

func TestLocalProcessBoundary(t *testing.T) {
	dir := t.TempDir()
	lock, err := lockWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if duplicate, err := lockWorkspace(dir); err == nil {
		duplicate.Close()
		t.Fatal("同一目录被重复占用")
	}
	if !inWorkspace(dir, filepath.Join(dir, "cloudlet.lock")) {
		t.Fatal("允许工作目录内的验收程序")
	}
	config := Config{Directory: dir, Sandbox: "danger-full-access", Verify: []string{"go", "test"}}
	if _, err := resolve(config); err == nil {
		t.Fatal("执行环境权限未受限")
	}
	config.Sandbox = "read-only"
	config.Verify = []string{filepath.Join(dir, "missing")}
	if _, err := resolve(config); err == nil {
		t.Fatal("未检测到缺失的验收程序")
	}
	path, err := exec.LookPath("env")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLOUDLET_COOKIE", "local-only")
	out, err := command(t.Context(), dir, []string{path}).Output()
	if err != nil || strings.Contains(string(out), "CLOUDLET_COOKIE=") {
		t.Fatalf("子进程环境未隔离: %v", err)
	}
}
