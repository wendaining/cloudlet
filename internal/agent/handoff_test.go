package agent

import (
	"bytes"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
)

func TestPromptRetainsCheckpoint(t *testing.T) {
	event := apigen.WorkTaskEvent{Id: 1, Kind: "checkpoint", Summary: "核对验收版本", Detail: "读到提交版本 62c4ae", RunId: new(uuid.New())}
	var recent []apigen.WorkTaskEvent
	for i := range 50 {
		recent = append(recent, apigen.WorkTaskEvent{Id: int64(i + 2), Kind: "comment", Summary: "检查记录"})
	}
	for _, trial := range []bool{false, true} {
		for _, activity := range [][]apigen.WorkTaskEvent{recent, {event}, nil} {
			detail := apigen.WorkTaskDetail{LastCheckpoint: &event, Activity: activity}
			content, err := prompt(detail, "", trial)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Count(content, []byte(event.Detail)) != 1 || bytes.Contains(content, []byte(event.RunId.String())) {
				t.Errorf("上次检查点没有单独且完整地交给执行端 trial=%t events=%d", trial, len(activity))
			}
		}
	}
}

func TestPromptIncludesCompletedDependencies(t *testing.T) {
	owner := uuid.New()
	detail := apigen.WorkTaskDetail{Dependencies: []apigen.WorkDependency{
		{BlockerNumber: 8, BlockerOwner: &owner, BlockerTitle: "商品目录", BlockerStatus: "done", BlockerOutcome: "目录版本 v18"},
		{BlockerNumber: 9, BlockerTitle: "静态资源", BlockerStatus: "done", BlockerOutcome: "资源版本 v31"},
		{BlockerNumber: 10, BlockerStatus: "closed", BlockerOutcome: "过期版本"},
	}}
	detail.Plan = &apigen.WorkTaskPlan{Id: uuid.New(), Title: "发布版本", Key: "combine", Instructions: "使用完整构建编号", Agents: []string{"private-agent"}}
	for _, trial := range []bool{false, true} {
		content, err := prompt(detail, "", trial)
		if err != nil {
			t.Fatal(err)
		}
		for _, value := range []string{"商品目录", "目录版本 v18", "静态资源", "资源版本 v31", "发布版本", "combine", "使用完整构建编号"} {
			if bytes.Contains(content, []byte(value)) == trial {
				t.Fatalf("前置结果 %q 传递不符，trial=%t", value, trial)
			}
		}
		if bytes.Contains(content, []byte(owner.String())) || bytes.Contains(content, []byte("过期版本")) || bytes.Contains(content, []byte("private-agent")) {
			t.Fatal("前置结果包含账号或已关闭的任务")
		}
	}
}

func TestIncompleteChecks(t *testing.T) {
	done := apigen.WorkChecklistItem{Title: "核对发布版本", CompletedAt: new(time.Now())}
	waiting := apigen.WorkChecklistItem{Title: "等待人工确认"}
	checks := []apigen.WorkChecklistItem{waiting, done, waiting}
	if incompleteChecks(nil) != 0 || incompleteChecks([]apigen.WorkChecklistItem{done}) != 0 ||
		incompleteChecks(checks) != 2 {
		t.Fatal("未准确统计仍需确认的检查项")
	}
	if checks[1].CompletedAt == nil || checks[0].CompletedAt != nil || checks[2].CompletedAt != nil {
		t.Fatal("改变了人工确认状态")
	}
}
