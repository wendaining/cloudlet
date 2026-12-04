package main

import (
	"strings"
	"testing"
)

func TestStaticSiteCleanupRejectsInvalidCutoff(t *testing.T) {
	for _, cutoff := range []string{"", "tomorrow", "9999-01-01T00:00:00Z"} {
		t.Run(cutoff, func(t *testing.T) {
			cmd := staticSiteCleanupCommand()
			cmd.SilenceUsage = true
			cmd.SilenceErrors = true
			cmd.SetArgs([]string{"--before", cutoff})
			if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "无效的清理截止时间") {
				t.Fatalf("unexpected cutoff error: %v", err)
			}
		})
	}
}
