//go:build integration

package evolution

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVerificationIsolation(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "src")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("local Git metadata"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "run.mjs"), []byte(`import fs from "node:fs";
import os from "node:os";
import assert from "node:assert/strict";
assert.equal(process.cwd(), "/workspace");
assert.notEqual(process.getuid(),0);
assert.equal(process.env.CLOUDLET_SECRET_KEY,undefined);
assert.equal(process.env.HOME,"/tmp");
assert.equal(fs.existsSync(".git"),false);
assert.equal(fs.existsSync("/var/run/docker.sock"),false);
assert.equal(Object.values(os.networkInterfaces()).flat().some(x=>!x.internal), false);
assert.throws(()=>fs.writeFileSync("change","must not write"), e=>e.code==="EROFS" || e.code==="EACCES");
fs.writeFileSync("/tmp/result","in-container");
console.log(fs.readFileSync("/tmp/result","utf8"));`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLOUDLET_SECRET_KEY", "local-secret")
	res, err := RunVerification(t.Context(), dir, filepath.Join(root, "scratch"), []string{"node", "run.mjs"}, 20)
	if err != nil || res.ExitCode != 0 || res.Status != VerificationPassed || !strings.Contains(res.Output, "in-container") {
		t.Fatalf("isolated verification: %+v, %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "change")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("checkout mutated: %v", err)
	}
}

func TestVerificationGoResults(t *testing.T) {
	ctx := t.Context()
	repoURL, commits := setupHTTPGitRepo(t)
	root := t.TempDir()
	mirrorDir := filepath.Join(root, "mirror.git")
	if err := CloneMirror(ctx, repoURL, mirrorDir); err != nil {
		t.Fatal(err)
	}
	wt1 := filepath.Join(root, "checkouts", commits[0])
	wt2 := filepath.Join(root, "checkouts", commits[2])
	if err := CheckoutWorktree(ctx, mirrorDir, wt1, commits[0]); err != nil {
		t.Fatal(err)
	}
	if err := CheckoutWorktree(ctx, mirrorDir, wt2, commits[2]); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLOUDLET_SECRET_KEY", "should-not-leak")
	passRes, err := RunVerification(ctx, wt1, filepath.Join(root, "tmp"), []string{"go", "run", "router.go"}, 30)
	if err != nil {
		t.Fatalf("RunVerification pass: %v", err)
	}
	if passRes.Status != VerificationPassed || passRes.ExitCode != 0 || !strings.Contains(passRes.Output, "minimal") {
		t.Fatalf("unexpected pass verify result: %+v", passRes)
	}
	if strings.Contains(passRes.Output, "should-not-leak") {
		t.Fatalf("expected CLOUDLET_SECRET_KEY not to leak to verification subprocess, output: %q", passRes.Output)
	}

	failRes, err := RunVerification(ctx, wt2, filepath.Join(root, "tmp"), []string{"go", "run", "fail.go"}, 30)
	if err != nil {
		t.Fatalf("RunVerification fail: %v", err)
	}
	if failRes.Status != VerificationFailed || failRes.ExitCode != 1 || !strings.Contains(failRes.Output, "boom") {
		t.Fatalf("unexpected fail verify result: %+v", failRes)
	}

}

func TestVerificationTimeoutAndOutput(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "src")
	tmp := filepath.Join(root, "tmp")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		script, status string
		exit           int
		truncated      bool
	}{
		{"console.log('a'.repeat(128*1024))", VerificationPassed, 0, true},
		{"console.log('started'); setTimeout(()=>{}, 30000)", VerificationTimedOut, -1, false},
	} {
		result, err := RunVerification(t.Context(), dir, tmp, []string{"node", "-e", tc.script}, 5)
		if err != nil || result.Status != tc.status || result.ExitCode != tc.exit || len(result.Output) > maxVerifyBytes || result.Truncated != tc.truncated {
			t.Fatalf("status %s code %d length %d truncated %t: %v", result.Status, result.ExitCode, len(result.Output), result.Truncated, err)
		}
		if result.Status == VerificationTimedOut && !strings.Contains(result.Output, "started") {
			t.Fatal("missing output before timeout")
		}
		if files, err := os.ReadDir(tmp); err != nil || len(files) != 0 {
			t.Fatalf("scratch files remain: %v %v", files, err)
		}
	}
}
