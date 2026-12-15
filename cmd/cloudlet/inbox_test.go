package main

import (
	"bytes"
	"github.com/wendaining/cloudlet/internal/apigen"
	"strings"
	"testing"
)

func TestInboxReportsUnreadWatchUpdates(t *testing.T) {
	cmd := newInboxCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	if err := writeWorkInbox(cmd, apigen.WorkInbox{UnreadUpdates: 3}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "3") || strings.Contains(out.String(), "收件箱为空") {
		t.Fatalf("已关注的任务有更新，收件箱却显示 %q", out.String())
	}
}
