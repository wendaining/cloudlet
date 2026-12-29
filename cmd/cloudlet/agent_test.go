package main

import (
	"io"
	"slices"
	"strings"
	"testing"
)

func TestWatchPreviewConfiguration(t *testing.T) {
	t.Setenv("CLOUDLET_COOKIE", "")
	preview := []string{"--preview-dir", "public", "--preview-site", "revision", "--preview-contains", "expected"}
	plan := []string{"--plan", "ecc50896-a539-4811-a6c0-837b61f3ddd0", "--worktrees", t.TempDir()}
	planPreview := slices.Clip(slices.Concat(plan, preview))
	const credentials = "provide --email or set CLOUDLET_COOKIE"
	for _, test := range []struct {
		name  string
		flags []string
		want  string
	}{
		{"disabled", nil, credentials},
		{"default", preview, credentials},
		{"selected plan task", append(planPreview, "--preview-task", "report"), credentials},
		{"missing task", planPreview, "--preview-task"},
		{"missing plan", append(preview, "--preview-task", "report"), "requires --plan"},
		{"missing preview", append(plan, "--preview-task", "report"), "--preview-dir"},
		{"empty task", append(preview, "--preview-task="), "nonempty --preview-task"},
		{"repeated task", append(planPreview, "--preview-task=a", "--preview-task=b"), "one nonempty --preview-task"},
		{"custom", append(preview, "--preview-host", "review.localhost"), credentials},
		{"host alone", []string{"--preview-host", "review.localhost"}, "--preview-host requires"},
		{"empty host", append(preview, "--preview-host="), "one nonempty --preview-host"},
		{"repeated host", append(preview, "--preview-host=a.localhost", "--preview-host=b.localhost"), "one nonempty --preview-host"},
		{"external host", append(preview, "--preview-host", "review.example.org"), "NAME.localhost"},
		{"URL", append(preview, "--preview-host", "https://review.localhost"), "NAME.localhost"},
		{"port", append(preview, "--preview-host", "review.localhost:8081"), "NAME.localhost"},
		{"incomplete", []string{"--preview-site", "revision", "--preview-host", "review.localhost"}, "preview-dir"},
		{"empty site", []string{"--preview-dir=", "--preview-site=", "--preview-contains="}, "--preview-site requires"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cmd := newAgentCommand()
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			args := []string{"watch", "--project", "project", "--workspace", t.TempDir()}
			args = append(args, test.flags...)
			cmd.SetArgs(append(args, "--", "git", "status"))
			if err := cmd.ExecuteContext(t.Context()); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("watch error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestWatchParallelOptions(t *testing.T) {
	t.Setenv("CLOUDLET_COOKIE", "")
	for _, test := range []struct {
		flags []string
		want  string
	}{
		{[]string{"--parallel", "0"}, "between 1 and 32"},
		{[]string{"--parallel", "33"}, "between 1 and 32"},
		{[]string{"--parallel", "2"}, "requires --worktrees"},
		{[]string{"--worktrees", t.TempDir()}, "requires --plan"},
		{[]string{"--all-plans"}, "requires --worktrees"},
		{[]string{"--all-plans", "--worktrees", t.TempDir(), "--parallel", "4"}, "provide --email"},
		{[]string{"--all-plans", "--worktrees", t.TempDir(), "--plan", "ecc50896-a539-4811-a6c0-837b61f3ddd0"}, "choose --plan or --all-plans"},
		{[]string{"--all-plans", "--worktrees", t.TempDir(), "--preview-site", "report", "--preview-dir", "public", "--preview-contains", "release"}, "requires --plan"},
		{[]string{"--plan", "unknown"}, "plan ID"},
	} {
		cmd := newAgentCommand()
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		args := append([]string{"watch", "--project", "project", "--workspace", t.TempDir()}, test.flags...)
		cmd.SetArgs(append(args, "--", "git", "status"))
		if err := cmd.ExecuteContext(t.Context()); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("%v: %v", test.flags, err)
		}
	}
}
