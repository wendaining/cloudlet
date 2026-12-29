//go:build integration

package controlplane_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/workboard"
)

func (b *boardTest) queue(t *testing.T, task apigen.WorkTask, retries int) apigen.WorkRun {
	t.Helper()
	var run apigen.WorkRun
	requestJSON(t, b.owner, "POST", b.base+"/tasks/"+task.Id.String()+"/runs", map[string]any{"agent": "lab", "expected_version": task.Version, "retries": retries}, 201, &run)
	if run.TaskId != task.Id || run.State != "queued" || run.RetriesLeft != retries {
		t.Fatal(run)
	}
	return run
}

func (b *boardTest) claim(t *testing.T, expectWork bool) apigen.WorkClaim {
	t.Helper()
	var c apigen.WorkClaim
	requestJSON(t, b.owner, "POST", b.base+"/runs/claim", map[string]any{"agent": "lab"}, 200, &c)
	if expectWork != (c.Run != nil) || expectWork != (c.LeaseToken != nil) || expectWork != (c.Detail != nil) {
		t.Fatalf("领取任务与预期不符，预期有任务 %t", expectWork)
	}
	return c
}

// PostgreSQL owns the lease clock, including when it runs in a separate VM.
func (b *boardTest) waitUntil(t *testing.T, at time.Time) {
	t.Helper()
	if err := b.store.DB.WithContext(t.Context()).Exec("SELECT pg_sleep_until(?)", at).Error; err != nil {
		t.Fatalf("等待数据库时间 %s: %v", at, err)
	}
}

func TestWorkRunHandoff(t *testing.T) {
	b := newBoardTest(t)
	task := b.create(t, "核对项目版本")
	target := b.base + "/tasks/" + task.Id.String() + "/runs"
	body := map[string]any{"agent": "lab", "expected_version": task.Version}
	requestJSON(t, b.viewer, "POST", target, body, 403, nil)
	requestJSON(t, b.outsider, "POST", target, body, 404, nil)
	requestJSON(t, b.owner, "POST", target, map[string]any{"agent": "lab", "expected_version": 1, "retries": 6}, 400, nil)
	run := b.queue(t, task, 1)
	requestJSON(t, b.owner, "POST", target, body, 409, nil)
	board, err := workboard.NewStore(b.store.DB, "integration")
	if err != nil {
		t.Fatal(err)
	}
	type answer struct {
		claim workboard.Claim
		err   error
	}
	claims := make(chan answer, 2)
	for range 2 {
		go func() { c, err := board.Claim(t.Context(), b.project, b.ownerID, "lab"); claims <- answer{c, err} }()
	}
	var winner workboard.Claim
	for range 2 {
		a := <-claims
		if a.err != nil {
			t.Fatal(a.err)
		}
		if a.claim.Run.ID != uuid.Nil {
			if winner.Run.ID != uuid.Nil {
				t.Fatal("同一执行被领取两次")
			}
			winner = a.claim
		}
	}
	if winner.Run.ID != run.Id || winner.Detail.Task.Status != "in_progress" || len(winner.Token) < 32 {
		t.Fatalf("任务领取与预期不符，执行 %s，预期 %s，状态 %s，凭据长度 %d", winner.Run.ID, run.Id, winner.Detail.Task.Status, len(winner.Token))
	}
	b.transition(t, b.detail(t, task.Id).Task, "complete", map[string]any{"outcome": "跳过验收"}, 409)
	runPath := b.base + "/runs/" + run.Id.String()
	requestJSON(t, b.owner, "POST", runPath+"/heartbeat", map[string]string{"lease_token": uuid.NewString()}, 403, nil)
	var renewed apigen.WorkRun
	requestJSON(t, b.owner, "POST", runPath+"/heartbeat", map[string]string{"lease_token": winner.Token}, 200, &renewed)
	if !renewed.LeaseUntil.After(*winner.Run.LeaseUntil) {
		t.Fatal("无法续约")
	}
	k := uuid.New()
	checkpoint := map[string]any{"kind": "checkpoint", "lease_token": winner.Token, "replay_key": k, "summary": "确认源版本", "next_step": "读取构建信息"}
	var event, replay apigen.WorkTaskEvent
	requestJSON(t, b.owner, "POST", runPath+"/events", checkpoint, 200, &event)
	requestJSON(t, b.owner, "POST", runPath+"/events", checkpoint, 200, &replay)
	if event.Id != replay.Id || event.RunId == nil || *event.RunId != run.Id {
		t.Fatal("重复提交产生新事件")
	}
	checkpoint["summary"] = "不同内容"
	requestJSON(t, b.owner, "POST", runPath+"/events", checkpoint, 409, nil)
	history := b.detail(t, task.Id)
	data, err := json.Marshal(history)
	if err != nil || strings.Contains(string(data), winner.Token) || strings.Contains(string(data), "lease_hash") {
		t.Fatal("执行凭据泄露")
	}
	// Leave the first client offline for a real lease, then start two schedulers
	// against the persisted state and check that only one new attempt is issued.
	b.waitUntil(t, *renewed.LeaseUntil)
	requestJSON(t, b.owner, "POST", runPath+"/heartbeat", map[string]string{"lease_token": winner.Token}, 409, nil)
	fresh, err := workboard.NewStore(b.store.DB, "integration")
	if err != nil {
		t.Fatal(err)
	}
	reconciled := make(chan error, 2)
	for _, controller := range []*workboard.Store{board, fresh} {
		go func() { reconciled <- controller.Reconcile(t.Context()) }()
	}
	for range 2 {
		if err := <-reconciled; err != nil {
			t.Fatal(err)
		}
	}
	takeover := b.claim(t, true)
	if takeover.Run.Attempt != 2 || takeover.Run.RetriesLeft != 0 || takeover.Detail.Task.NextStep != "读取构建信息" || takeover.Detail.Runs[1].State != "interrupted" {
		t.Fatalf("接手记录不符 %+v", takeover.Detail.Runs)
	}
	b.claim(t, false)
	checkpoint["replay_key"] = uuid.New()
	requestJSON(t, b.owner, "POST", runPath+"/events", checkpoint, 409, nil)
	second := b.base + "/runs/" + takeover.Run.Id.String()
	decision := map[string]any{"kind": "decision", "summary": "选择验证范围", "detail": "核对哪个版本", "options": []string{"当前版本", "上个版本"}, "recipient_id": b.viewerID, "replay_key": uuid.New(), "lease_token": *takeover.LeaseToken}
	requestJSON(t, b.owner, "POST", second+"/events", decision, 200, &event)
	b.claim(t, false)
	var inbox apigen.WorkInbox
	requestJSON(t, b.viewer, "GET", b.server.URL+"/api/v1/inbox", nil, 200, &inbox)
	if len(inbox.Requests) != 1 {
		t.Fatalf("决策数量 %d", len(inbox.Requests))
	}
	requestJSON(t, b.viewer, "POST", b.base+"/requests/"+inbox.Requests[0].Request.Id.String()+"/answer", map[string]string{"answer": "当前版本"}, 200, nil)
	last := b.claim(t, true)
	if last.Run.Attempt != 3 || last.Detail.Requests[0].Answer != "当前版本" {
		t.Fatal("未带入决策")
	}
	complete := map[string]any{"kind": "complete", "summary": "核对版本通过", "replay_key": uuid.New(), "lease_token": *last.LeaseToken}
	path := b.base + "/runs/" + last.Run.Id.String() + "/events"
	requestJSON(t, b.owner, "POST", path, complete, 400, nil)
	ensure := exec.CommandContext(t.Context(), "go", "version")
	output, err := ensure.CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	complete["verification"] = map[string]any{"name": "go version", "sha256": fmt.Sprintf("%x", sha256.Sum256(output)), "exit_code": ensure.ProcessState.ExitCode()}
	requestJSON(t, b.owner, "POST", path, complete, 200, &event)
	requestJSON(t, b.owner, "POST", path, complete, 200, &replay)
	if event.Id != replay.Id || b.detail(t, task.Id).Task.Status != "done" {
		t.Fatal("任务完成状态不符")
	}
	var page apigen.WorkRuns
	requestJSON(t, b.viewer, "GET", b.base+"/runs?task_id="+task.Id.String()+"&limit=1", nil, 200, &page)
	if len(page.Runs) != 1 || page.NextBefore == nil || page.Runs[0].State != "succeeded" {
		t.Fatalf("分页 %+v", page)
	}
	requestJSON(t, b.outsider, "GET", b.base+"/runs", nil, 404, nil)
}

func TestWorkRunWakeCancel(t *testing.T) {
	b := newBoardTest(t)
	task := b.create(t, "到期验收")
	deadline := time.Now().Add(time.Second)
	parked := b.transition(t, task, "park", map[string]any{"parked_until": deadline}, 200)
	b.queue(t, parked, 0)
	b.claim(t, false)
	board, err := workboard.NewStore(b.store.DB, "integration")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- board.RunScheduler(ctx) }()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for b.detail(t, task.Id).Task.Status != "ready" {
		select {
		case <-ticker.C:
		case err := <-done:
			t.Fatalf("调度器提前退出 %v", err)
		case <-ctx.Done():
			t.Fatal("未按期恢复")
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	active := b.claim(t, true)
	path := b.base + "/runs/" + active.Run.Id.String()
	requestJSON(t, b.viewer, http.MethodPost, path+"/cancel", map[string]string{"reason": "暂停"}, 403, nil)
	requestJSON(t, b.owner, http.MethodPost, path+"/cancel", map[string]string{"reason": "用户取消"}, 200, nil)
	requestJSON(t, b.owner, http.MethodPost, path+"/heartbeat", map[string]string{"lease_token": *active.LeaseToken}, 409, nil)
	if d := b.detail(t, task.Id); d.Runs[0].State != "cancelled" || d.Task.Status != "ready" {
		t.Fatal("取消未生效")
	}
	b.claim(t, false)
}

func TestWorkRunEvidence(t *testing.T) {
	b := newBoardTest(t)
	t.Run("blocked dependency and verification", func(t *testing.T) {
		prereq := b.create(t, "确认工具版本")
		task := b.create(t, "核实运行环境")
		path := b.base + "/tasks/" + task.Id.String()
		requestJSON(t, b.owner, "POST", path+"/dependencies", map[string]any{"blocker_id": prereq.Id}, 201, nil)
		b.queue(t, b.detail(t, task.Id).Task, 0)
		b.claim(t, false)
		started := b.transition(t, prereq, "start", nil, 200)
		b.transition(t, started, "complete", map[string]any{"outcome": "已确认"}, 200)
		claim := b.claim(t, true)
		if deps := claim.Detail.Dependencies; len(deps) != 1 || deps[0].BlockerOutcome != "已确认" {
			t.Fatalf("执行端缺少前置任务的完成结果 %+v", deps)
		}
		proof, err := exec.CommandContext(t.Context(), "go", "version").CombinedOutput()
		if err != nil {
			t.Fatal(err)
		}
		verification := map[string]any{"name": "go version", "sha256": fmt.Sprintf("%x", sha256.Sum256(proof))}
		event := map[string]any{"kind": "complete", "replay_key": uuid.New(), "lease_token": *claim.LeaseToken, "summary": "检查通过", "verification": verification}
		events := b.base + "/runs/" + claim.Run.Id.String() + "/events"
		requestJSON(t, b.owner, "POST", events, event, 400, nil)
		failed := exec.CommandContext(t.Context(), "go", "version", t.TempDir()+"/missing")
		output, err := failed.CombinedOutput()
		if err == nil {
			t.Fatal("不存在的文件不应返回有效版本")
		}
		verification["exit_code"] = failed.ProcessState.ExitCode()
		verification["sha256"] = fmt.Sprintf("%x", sha256.Sum256(output))
		requestJSON(t, b.owner, "POST", events, event, 409, nil)
		if d := b.detail(t, task.Id); d.Runs[0].State != "running" || d.Task.Status != "in_progress" {
			t.Fatalf("验收未通过改变了任务状态 %+v", d.Runs)
		}
		requestJSON(t, b.owner, "POST", events, map[string]any{"kind": "fail", "lease_token": *claim.LeaseToken, "replay_key": uuid.New(), "summary": "未找到文件"}, 200, nil)
		b.claim(t, false)
		if d := b.detail(t, task.Id); d.Runs[0].State != "failed" || d.Task.Status != "ready" {
			t.Fatal("失败后未归还任务")
		}
	})
}

func TestClaimPreservesAcceptanceAndCheckpoint(t *testing.T) {
	b := newBoardTest(t)
	t.Run("checklist", func(t *testing.T) {
		item := b.create(t, "先核实批准，再执行")
		path := b.base + "/tasks/" + item.Id.String() + "/checklist"
		var checked apigen.WorkChecklistItem
		requestJSON(t, b.owner, "POST", path, map[string]string{"title": "已核实提交"}, 201, &checked)
		requestJSON(t, b.owner, "PATCH", path+"/"+checked.Id.String(), map[string]bool{"completed": true}, 200, &checked)
		b.queue(t, b.detail(t, item.Id).Task, 1)
		c := b.claim(t, true)
		if c.Run.TaskId != item.Id || len(c.Detail.Checklist) != 1 || c.Detail.Checklist[0].CompletedAt == nil {
			t.Fatal("领取时丢失人工确认")
		}
		defer requestJSON(t, b.owner, "POST", b.base+"/runs/"+c.Run.Id.String()+"/cancel", map[string]string{"reason": "结束领取检查"}, 200, nil)
		requestJSON(t, b.owner, "POST", path, map[string]string{"title": "临时补充要求"}, 409, nil)
		requestJSON(t, b.owner, "PATCH", path+"/"+checked.Id.String(), map[string]bool{"completed": false}, 409, nil)
		requestJSON(t, b.owner, "DELETE", path+"/"+checked.Id.String(), nil, 409, nil)
		after := b.detail(t, item.Id)
		if len(after.Checklist) != 1 || after.Checklist[0].Id != checked.Id || after.Checklist[0].CompletedBy == nil || *after.Checklist[0].CompletedBy != b.ownerID {
			t.Fatal("执行期间人工确认的检查项被改动")
		}
	})
	t.Run("checkpoint", func(t *testing.T) {
		item := b.create(t, "核对检查记录")
		first := b.queue(t, item, 1)
		c := b.claim(t, true)
		var saved apigen.WorkTaskEvent
		events := b.base + "/runs/" + first.Id.String() + "/events"
		proof, err := exec.CommandContext(t.Context(), "git", "rev-parse", "HEAD").Output()
		if err != nil {
			t.Fatal(err)
		}
		summary := "核对 Git 提交 " + strings.TrimSpace(string(proof))
		requestJSON(t, b.owner, "POST", events, map[string]any{"kind": "checkpoint", "lease_token": *c.LeaseToken, "replay_key": uuid.New(), "summary": summary}, 200, &saved)
		for i := 1; i <= 51; i++ {
			version, err := exec.CommandContext(t.Context(), "git", "version").Output()
			if err != nil {
				t.Fatal(err)
			}
			requestJSON(t, b.owner, "POST", events, map[string]any{"kind": "tool", "lease_token": *c.LeaseToken, "replay_key": uuid.New(), "summary": fmt.Sprintf("%d %s", i, strings.TrimSpace(string(version)))}, 200, nil)
		}
		requestJSON(t, b.owner, "POST", b.base+"/runs/"+first.Id.String()+"/cancel", map[string]string{"reason": "移交下一轮核实"}, 200, nil)
		b.queue(t, b.detail(t, item.Id).Task, 0)
		delivery := b.claim(t, true)
		last := delivery.Detail.LastCheckpoint
		if len(delivery.Detail.Activity) != 50 || last == nil || last.Id != saved.Id || last.RunId == nil || *last.RunId != first.Id || last.Summary != summary {
			t.Fatalf("接手未保留检查点，近期活动 %d 条，检查点 %+v", len(delivery.Detail.Activity), last)
		}
	})
}

func TestProjectRunSources(t *testing.T) {
	b := newBoardTest(t)
	cmd := boardCommand(t, b)
	alpha := b.create(t, "核对前一次发布")
	stopped := b.queue(t, alpha, 0)
	requestJSON(t, b.owner, "POST", b.base+"/runs/"+stopped.Id.String()+"/cancel", map[string]string{"reason": "等待下一版"}, 200, nil)
	beta := b.create(t, "核对后续发布")
	running := b.queue(t, beta, 0)
	b.claim(t, true)
	queued := b.queue(t, b.create(t, "等待处理"), 0)
	var page apigen.WorkRuns
	requestJSON(t, b.viewer, "GET", b.base+"/runs?active_only=true&limit=1", nil, 200, &page)
	if len(page.Runs) != 1 || page.Runs[0].Id != queued.Id || page.NextBefore == nil || len(page.Sources) != 1 || page.Sources[queued.TaskId.String()].Title != "等待处理" {
		t.Fatal(page)
	}
	var second apigen.WorkRuns
	requestJSON(t, b.owner, "GET", b.base+"/runs?active_only=true&before="+page.NextBefore.String(), nil, 200, &second)
	if len(second.Runs) != 1 || second.Runs[0].Id != running.Id || second.Runs[0].State != "running" || second.NextBefore != nil || second.Sources[beta.Id.String()].Number != beta.Number {
		t.Fatal(second)
	}
	var empty apigen.WorkRuns
	requestJSON(t, b.viewer, "GET", b.base+"/runs?requested_by="+b.viewerID.String(), nil, 200, &empty)
	if empty.Runs == nil || len(empty.Runs) != 0 || empty.Sources == nil || len(empty.Sources) != 0 {
		t.Fatal(empty)
	}
	requestJSON(t, b.viewer, "GET", b.base+"/runs?requested_by="+b.viewerID.String()+"&before="+queued.Id.String(), nil, 400, nil)
	requestJSON(t, b.viewer, "GET", b.base+"/runs?task_id="+alpha.Id.String()+"&before="+queued.Id.String(), nil, 400, nil)
	requestJSON(t, b.viewer, "GET", b.base+"/runs?requested_by=invalid", nil, 400, nil)
	requestJSON(t, b.outsider, "GET", b.base+"/runs?active_only=true", nil, 404, nil)
	out, err := cmd("agent", "list", "--requested-by", b.ownerID.String(), "--active", "--limit", "1", "--before", queued.Id.String()).Output()
	if err != nil {
		t.Fatal(err)
	}
	var cli, mcp apigen.WorkRuns
	if err := json.Unmarshal(out, &cli); err != nil {
		t.Fatal(err)
	}
	if len(cli.Runs) != 1 || cli.Runs[0].Id != running.Id || cli.Sources[beta.Id.String()].Title != beta.Title {
		t.Fatal(cli)
	}
	boardMCP(t, b, b.viewer)("list_runs", map[string]any{"project_id": b.project, "task_id": alpha.Id}, &mcp)
	if len(mcp.Runs) != 1 || mcp.Runs[0].Id != stopped.Id || len(mcp.Sources) != 1 || mcp.Sources[alpha.Id.String()].Title != alpha.Title {
		t.Fatal(mcp)
	}
}
