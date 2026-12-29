package main

import (
	"io"
	"strings"
	"testing"
)

func TestWatchPreviewConfiguration(t *testing.T) {
	t.Setenv("CLOUDLET_COOKIE", "")
	preview := []string{"--preview-dir", "public", "--preview-site", "revision", "--preview-contains", "expected"}
	const credentials = "provide --email or set CLOUDLET_COOKIE"
	for _, test := range []struct {
		name  string
		flags []string
		want  string
	}{
		{"disabled", nil, credentials},
		{"default", preview, credentials},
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
