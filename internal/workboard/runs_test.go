package workboard

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestRunLease(t *testing.T) {
	now := time.Now().UTC()
	expires := now.Add(LeaseDuration)
	user := uuid.New()
	token := uuid.NewString()
	digest := sha256.Sum256([]byte(token))
	run := Run{State: RunRunning, RequestedBy: user, LeaseHash: digest[:], LeaseUntil: &expires}
	if err := run.authenticate(user, token); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(run.authenticate(uuid.New(), token), ErrForbidden) || !errors.Is(run.authenticate(user, ""), ErrForbidden) {
		t.Fatal("执行凭据校验失败")
	}
	if err := run.active(expires.Add(-time.Nanosecond)); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(run.active(expires), ErrConflict) {
		t.Fatal("到期后执行权仍有效")
	}
	run.State = RunCancelled
	if !errors.Is(run.active(now), ErrConflict) {
		t.Fatal("取消后执行权仍有效")
	}
}

func TestRunValidation(t *testing.T) {
	in := ReportInput{Kind: "complete", Summary: "编译通过", ReplayKey: uuid.New()}
	if !errors.Is(in.validate(), ErrInvalidInput) {
		t.Fatal("缺失验收记录")
	}
	in.Verification = &Verification{Name: "build", SHA256: fmt.Sprintf("%x", sha256.Sum256(nil)), ExitCode: 1}
	if !errors.Is(in.validate(), ErrConflict) {
		t.Fatal("失败验收未阻止完成")
	}
	in.Verification.ExitCode = 0
	in.Verification.GitCommit = new("HEAD")
	if !errors.Is(in.validate(), ErrInvalidInput) {
		t.Fatal("接受非固定版本")
	}
	in.Verification.GitCommit = nil
	if err := in.validate(); err != nil {
		t.Fatal(err)
	}
	in.Verification.SHA256 = "abc"
	if !errors.Is(in.validate(), ErrInvalidInput) {
		t.Fatal("不完整摘要")
	}
	in.Kind = "decision"
	in.Verification = nil
	if !errors.Is(in.validate(), ErrInvalidInput) {
		t.Fatal("没有指定决策接收人")
	}
	for _, name := range []string{"", "../test", "a/b", "test x", "a\nb"} {
		if agentName.MatchString(name) {
			t.Errorf("允许了无效执行端名称 %q", name)
		}
	}
	d := TaskDetail{Task: Task{Status: TaskStatusReady}, Runs: []Run{{State: RunQueued}}}
	if len(AvailableActions(d, "owner")) != 0 {
		t.Fatal("排队任务可以手动启动")
	}
	d.Runs[0].State = RunFailed
	if !slices.Contains(AvailableActions(d, "owner"), "start") {
		t.Fatal("失败后不能手动启动")
	}
}
