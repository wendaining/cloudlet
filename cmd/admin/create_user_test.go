package main

import (
	"strings"
	"testing"
)

func TestCreateUserValidatesBeforePasswordPrompt(t *testing.T) {
	t.Setenv("CLOUDLET_DATABASE_URL", "")
	for _, tc := range []struct {
		address string
		want    string
	}{
		{"invalid", "邮箱格式无效"},
		{"owner@cloudlet.local", "CLOUDLET_DATABASE_URL"},
	} {
		cmd := createUserCommand()
		cmd.SilenceErrors, cmd.SilenceUsage = true, true
		cmd.SetArgs([]string{"--email", tc.address})
		if err := cmd.ExecuteContext(t.Context()); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("创建账号 %s: %v", tc.address, err)
		}
	}
}
