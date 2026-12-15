package agent

import (
	"bytes"
	"testing"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
)

func TestTrialPromptIncludesOnlyApprovedContext(t *testing.T) {
	actor := uuid.New()
	run := uuid.New()
	const secret = "仅供项目成员核对"
	d := apigen.WorkTaskDetail{
		Task:      apigen.WorkTask{Title: "评测 #1：加入纠正", Description: "共同要求\n补充要求\n给出复查命令", CreatedBy: actor},
		Check:     &apigen.WorkCheck{ExpectedText: secret},
		Checklist: []apigen.WorkChecklistItem{{Title: secret}},
		Requests:  []apigen.WorkRequest{{Answer: secret}},
		Activity: []apigen.WorkTaskEvent{
			{Kind: "comment", Summary: secret, ActorEmail: new(secret)},
			{Kind: "checkpoint", Summary: "已读取源文件", RunId: &run},
		},
	}
	data, err := prompt(d, "", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{d.Task.Title, actor.String(), run.String(), secret} {
		if bytes.Contains(data, []byte(forbidden)) {
			t.Errorf("评测提示中包含非评测信息 %s", forbidden)
		}
	}
	for _, required := range []string{"共同要求", "给出复查命令", "已读取源文件"} {
		if !bytes.Contains(data, []byte(required)) {
			t.Errorf("评测提示缺少 %s", required)
		}
	}
	normal, err := prompt(d, "", false)
	if err != nil || !bytes.Contains(normal, []byte(secret)) || !bytes.Contains(normal, []byte(d.Task.Title)) {
		t.Fatal("普通任务没有读取任务上下文", err)
	}
}

func TestResumeComparison(t *testing.T) {
	id := uuid.New()
	e := apigen.WorkEvaluation{Id: id}
	for _, variant := range []string{"baseline", "corrected"} {
		e.Trials = append(e.Trials, apigen.WorkTrial{
			TaskId: uuid.New(), Variant: variant, Agent: "evaluation-" + id.String() + "-" + variant, State: "queued",
		})
	}
	if pending, err := pendingTrials(e); err != nil || len(pending) != 2 {
		t.Fatal("新评测未保留两项任务", err)
	}
	for _, state := range []string{"cancelled", "interrupted", "succeeded", "failed"} {
		e.Trials[0].State = state
		pending, err := pendingTrials(e)
		if err != nil || len(pending) != 1 || pending[0].TaskId != e.Trials[1].TaskId {
			t.Fatalf("首组 %s 后未保留待执行组: %v", state, err)
		}
	}
	e.Trials[1].State = "succeeded"
	if pending, err := pendingTrials(e); err != nil || len(pending) != 0 {
		t.Fatal("已结束的记录再次执行", err)
	}
	e.Trials[0].State = "running"
	if _, err := pendingTrials(e); err == nil {
		t.Fatal("允许并发执行同一案例")
	}
	e.Trials[0].State = "queued"
	e.Trials[0].Agent = "codex"
	if _, err := pendingTrials(e); err == nil {
		t.Fatal("混入普通任务队列")
	}
}
