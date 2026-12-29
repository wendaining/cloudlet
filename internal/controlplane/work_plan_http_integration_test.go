//go:build integration

package controlplane_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
)

func TestWorkPlanProjectQueue(t *testing.T) {
	b := newBoardTest(t)
	ordinary := b.create(t, "单独分派的任务")
	b.queue(t, ordinary, 0)
	requestJSON(t, b.owner, "POST", b.base+"/runs/claim", map[string]any{
		"agent": "lab", "plans_only": true, "plan_id": uuid.New(),
	}, 400, nil)
	claim := func() apigen.WorkClaim {
		t.Helper()
		var c apigen.WorkClaim
		requestJSON(t, b.owner, "POST", b.base+"/runs/claim", map[string]any{"agent": "lab", "plans_only": true}, 200, &c)
		return c
	}
	if claim().Run != nil {
		t.Fatal("首次轮询领取了组外任务")
	}
	eligible := map[uuid.UUID]bool{}
	for _, group := range []struct {
		title  string
		agent  string
		paused bool
	}{
		{"发布报告", "lab", false},
		{"复核文档", "lab", false},
		{"暂缓发布", "lab", true},
		{"其他执行端", "other", false},
	} {
		var plan apigen.WorkPlanDetail
		requestJSON(t, b.owner, "POST", b.base+"/plans", map[string]any{
			"request_id": uuid.New(), "title": group.title, "agents": []string{group.agent}, "paused": group.paused, "max_parallel": 1,
			"tasks": []map[string]string{{"key": "first", "title": "检查输入"}, {"key": "second", "title": "检查输出"}},
		}, 201, &plan)
		if !group.paused && group.agent == "lab" {
			eligible[plan.Plan.Id] = true
		}
	}
	for range 2 {
		c := claim()
		if c.Run == nil || c.Detail == nil || c.Detail.Plan == nil || !eligible[c.Detail.Plan.Id] {
			t.Fatalf("领取了不符合条件的任务组: %v", c.Run)
		}
		delete(eligible, c.Detail.Plan.Id)
	}
	if claim().Run != nil {
		t.Fatal("超过任务组并发上限或领取了其他队列的任务")
	}
	if single := b.claim(t, true); single.Run.TaskId != ordinary.Id {
		t.Fatal("原有执行端无法领取普通任务")
	}
}

func (b *boardTest) claimPlan(t *testing.T, planID uuid.UUID, agent string, want bool) apigen.WorkClaim {
	t.Helper()
	var c apigen.WorkClaim
	requestJSON(t, b.owner, "POST", b.base+"/runs/claim", map[string]any{"agent": agent, "plan_id": planID}, 200, &c)
	if want != (c.Run != nil) || want != (c.LeaseToken != nil) || want != (c.Detail != nil) {
		t.Fatalf("执行端 %s 领取结果与预期不符", agent)
	}
	if want && (c.Run.Agent != agent || c.Detail.Plan == nil || c.Detail.Plan.Id != planID) {
		t.Fatalf("执行端 %s 收到其他任务组的工作", agent)
	}
	return c
}

func (b *boardTest) completeRevision(t *testing.T, c apigen.WorkClaim) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", "rev-parse", "HEAD")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	summary := c.Detail.Task.Title + " " + strings.TrimSpace(string(output))
	event := map[string]any{"kind": "complete", "lease_token": *c.LeaseToken, "summary": summary, "replay_key": uuid.New(),
		"verification": map[string]any{
			"name": "git rev-parse HEAD", "exit_code": cmd.ProcessState.ExitCode(),
			"sha256": fmt.Sprintf("%x", sha256.Sum256(output)), "git_commit": strings.TrimSpace(string(output)),
		}}
	path := b.base + "/runs/" + c.Run.Id.String() + "/events"
	requestJSON(t, b.owner, "POST", path, event, 200, nil)
	requestJSON(t, b.owner, "POST", path, event, 200, nil)
	return summary
}

func TestWorkPlanHTTP(t *testing.T) {
	b := newBoardTest(t)
	path := b.base + "/plans"
	existing := b.create(t, "核对提交编号")
	body := map[string]any{
		"request_id": uuid.New(), "title": "汇总构建编号", "instructions": "写入完整编号", "max_parallel": 2, "agents": []string{"ci", "release"},
		"tasks": []map[string]any{
			{"key": "join", "title": "汇总版本", "agent": "release", "depends_on": []string{"a", "b"}},
			{"key": "a", "task_id": existing.Id, "expected_version": existing.Version},
			{"key": "b", "title": "核对依赖", "priority": "high"},
		},
	}
	requestJSON(t, b.viewer, "POST", path, body, 403, nil)
	requestJSON(t, b.outsider, "POST", path, body, 404, nil)
	var detail apigen.WorkPlanDetail
	requestJSON(t, b.owner, "POST", path, body, 201, &detail)
	p := detail.Plan
	if p.Id == uuid.Nil || p.MaxParallel != 2 || p.TaskCount != 3 || p.CreatedBy != b.ownerID || len(p.Agents) != 2 || len(detail.Nodes) != 3 || len(detail.Nodes[0].Blockers) != 2 || detail.Nodes[0].Task.Status != "waiting" {
		t.Fatalf("未构建依赖图 %+v", detail)
	}
	requestJSON(t, b.owner, "POST", path, body, 201, &detail)
	if detail.Plan.Id != p.Id {
		t.Fatal("重试创建了额外任务组")
	}
	url := path + "/" + p.Id.String()
	requestJSON(t, b.viewer, "GET", url, nil, 200, &detail)
	requestJSON(t, b.outsider, "GET", url, nil, 404, nil)
	requestJSON(t, b.owner, "GET", path+"/"+uuid.NewString(), nil, 404, nil)
	other := createProject(t, t.Context(), b.store, b.ownerID.String(), "独立项目")
	otherURL := b.server.URL + "/api/v1/projects/" + other.String() + "/plans"
	requestJSON(t, b.owner, "GET", otherURL+"/"+p.Id.String(), nil, 404, nil)
	requestJSON(t, b.owner, "GET", otherURL+"?before="+p.Id.String(), nil, 400, nil)
	state := map[string]any{"expected_version": p.Version, "state": "paused"}
	requestJSON(t, b.viewer, "PATCH", url, state, 403, nil)
	requestJSON(t, b.owner, "PATCH", url, state, 200, &detail)
	requestJSON(t, b.owner, "PATCH", url, state, 409, nil)
	b.claimPlan(t, p.Id, "ci", false)
	requestJSON(t, b.owner, "PATCH", url, map[string]any{"expected_version": detail.Plan.Version, "state": "running"}, 200, &detail)
	first := b.claimPlan(t, p.Id, "ci", true)
	second := b.claimPlan(t, p.Id, "ci", true)
	if first.Detail.Plan.Key != "b" || first.Detail.Plan.Instructions != "写入完整编号" || second.Run.TaskId != existing.Id {
		t.Fatal("领取顺序或共同要求不符")
	}
	requestJSON(t, b.owner, "GET", url, nil, 200, &detail)
	if detail.Plan.RunningCount != 2 || detail.Nodes[1].Run.Agent != "ci" {
		t.Fatal(detail.Plan)
	}
	b.completeRevision(t, first)
	b.claimPlan(t, p.Id, "release", false)
	b.completeRevision(t, second)
	b.claimPlan(t, p.Id, "ci", false)
	last := b.claimPlan(t, p.Id, "release", true)
	if len(last.Detail.Dependencies) != 2 || last.Detail.Dependencies[0].BlockerOutcome == "" || last.Detail.Dependencies[1].BlockerOutcome == "" {
		t.Fatal("缺少前置结果")
	}
	b.completeRevision(t, last)
	requestJSON(t, b.owner, "GET", url, nil, 200, &detail)
	if detail.Plan.DoneCount != 3 || detail.Plan.RunningCount != 0 || detail.Nodes[0].Run.State != "succeeded" {
		t.Fatal(detail.Plan)
	}
	body["request_id"] = uuid.New()
	body["tasks"] = []map[string]any{{"key": "only", "title": "独立检查"}}
	requestJSON(t, b.owner, "POST", path, body, 201, &detail)
	var page apigen.WorkPlanPage
	requestJSON(t, b.owner, "GET", path+"?limit=1", nil, 200, &page)
	if len(page.Plans) != 1 || page.NextBefore == nil || page.Plans[0].Id != detail.Plan.Id {
		t.Fatal(page)
	}
	var next apigen.WorkPlanPage
	requestJSON(t, b.owner, "GET", path+"?limit=1&before="+page.NextBefore.String(), nil, 200, &next)
	if len(next.Plans) != 1 || next.NextBefore != nil || next.Plans[0].Id != p.Id {
		t.Fatal(next)
	}
}

func TestWorkPlanClients(t *testing.T) {
	b := newBoardTest(t)
	cli := boardCLI(t, b)
	owner := boardMCP(t, b, b.owner)
	viewer := boardMCP(t, b, b.viewer)
	body := map[string]any{
		"title": "验收同一版本", "agents": []string{"local"}, "request_id": uuid.NewString(),
		"max_parallel": 2, "paused": true,
		"tasks": []map[string]any{
			{"key": "build", "title": "构建"},
			{"key": "verify", "title": "验收", "depends_on": []string{"build"}},
		},
	}
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	var created, other apigen.WorkPlanDetail
	cli(&created, "tasks", "plans", "create", path)
	if len(created.Nodes) != 2 || created.Plan.State != "paused" {
		t.Fatal(created)
	}
	id := created.Plan.Id.String()
	body["project_id"] = b.project.String()
	owner("create_work_plan", body, &other)
	if other.Plan.Id != created.Plan.Id {
		t.Fatal("跨客户端重试产生重复任务")
	}
	viewer("create_work_plan", body, nil)
	ref := map[string]any{"project_id": b.project.String(), "plan_id": id}
	viewer("get_work_plan", ref, &other)
	if other.Nodes[1].Blockers[0].Id != created.Nodes[0].Task.Id {
		t.Fatal("前置关系不一致")
	}
	var page apigen.WorkPlanPage
	owner("list_work_plans", map[string]any{"project_id": b.project.String(), "limit": 1}, &page)
	if len(page.Plans) != 1 || page.Plans[0].TaskCount != 2 {
		t.Fatal(page)
	}
	ref["state"] = "running"
	ref["expected_version"] = created.Plan.Version
	viewer("update_work_plan", ref, nil)
	owner("update_work_plan", ref, &other)
	cli(&other, "tasks", "plans", "get", id)
	if other.Plan.State != "running" || other.Plan.Version != 2 {
		t.Fatal(other.Plan)
	}
	cli(&other, "tasks", "plans", "update", id, "--expected-version", "2", "--max-parallel", "1")
	if other.Plan.MaxParallel != 1 {
		t.Fatal(other.Plan)
	}
	cli(&page, "tasks", "plans", "list")
	if len(page.Plans) != 1 || page.Plans[0].Version != 3 {
		t.Fatal(page)
	}
}

func TestWorkPlanCandidates(t *testing.T) {
	b := newBoardTest(t)
	available := b.create(t, "可以分派")
	queued := b.create(t, "已排队")
	b.queue(t, queued, 1)
	held := b.create(t, "等待人工处理")
	b.transition(t, held, "wait", map[string]any{"waiting_reason": "等待负责人核对"}, 200)
	requestJSON(t, b.owner, "POST", b.base+"/plans", map[string]any{
		"request_id": uuid.New(), "title": "核对分派", "agents": []string{"one"}, "max_parallel": 1,
		"tasks": []map[string]string{{"key": "a", "title": "已加入任务组"}},
	}, 201, nil)
	var page apigen.WorkTaskPage
	requestJSON(t, b.owner, "GET", b.base+"/tasks?plan_candidate=true&limit=1", nil, 200, &page)
	if len(page.Tasks) != 1 || page.Tasks[0].Id != available.Id || page.NextBefore != nil {
		t.Fatalf("可分派任务筛选结果 %+v", page)
	}
	requestJSON(t, b.viewer, "GET", b.base+"/tasks?plan_candidate=true", nil, 403, nil)
}

func TestWorkPlanDependencyHandoff(t *testing.T) {
	b := newBoardTest(t)
	var view apigen.WorkPlanDetail
	requestJSON(t, b.owner, "POST", b.base+"/plans", map[string]any{
		"request_id": uuid.New(), "title": "交接提交", "agents": []string{"lab"}, "max_parallel": 2,
		"tasks": []map[string]any{
			{"key": "before", "title": "构建版本"},
			{"key": "independent", "title": "独立检查"},
			{"key": "check", "title": "验收构建版本", "depends_on": []string{"before"}, "review": true},
		},
	}, 201, &view)
	first := b.claimPlan(t, view.Plan.Id, "lab", true)
	other := b.claimPlan(t, view.Plan.Id, "lab", true)
	b.completeRevision(t, first)
	b.completeRevision(t, other)
	check := b.claimPlan(t, view.Plan.Id, "lab", true)
	if check.Detail.Plan.Key != "check" {
		t.Fatal("领取的任务不符")
	}
	deps := b.base + "/tasks/" + check.Run.TaskId.String() + "/dependencies"
	t.Run("claimed inputs", func(t *testing.T) {
		requestJSON(t, b.owner, "POST", deps, map[string]any{"blocker_id": other.Run.TaskId}, 409, nil)
	})
	t.Run("claimed dependency", func(t *testing.T) {
		requestJSON(t, b.owner, "DELETE", deps+"/"+first.Run.TaskId.String(), nil, 409, nil)
	})
	b.completeRevision(t, check)
	pending := b.detail(t, check.Run.TaskId)
	before := b.detail(t, first.Run.TaskId)
	reopened := b.transition(t, before.Task, "reopen", nil, 200)
	start := b.transition(t, reopened, "start", nil, 200)
	b.transition(t, start, "complete", map[string]any{"outcome": "已换用新的构建版本"}, 200)
	path := b.base + "/requests/" + pending.Requests[0].Id.String() + "/answer"
	requestJSON(t, b.owner, "POST", path, map[string]any{"verdict": "approve", "answer": "核对旧版本"}, 409, nil)
	requestJSON(t, b.owner, "POST", path, map[string]any{"verdict": "revise", "answer": "核对新版本"}, 200, nil)
	retry := b.claimPlan(t, view.Plan.Id, "lab", true)
	if len(retry.Detail.Dependencies) != 1 || retry.Detail.Dependencies[0].BlockerOutcome != "已换用新的构建版本" {
		t.Fatal("退回后缺少新的前置结果")
	}
}

func TestWorkPlanReview(t *testing.T) {
	b := newBoardTest(t)
	var detail apigen.WorkPlanDetail
	requestJSON(t, b.owner, "POST", b.base+"/plans", map[string]any{
		"request_id": uuid.New(), "title": "发布前核对", "agents": []string{"build"}, "max_parallel": 1,
		"tasks": []map[string]any{
			{"key": "a", "title": "核对发布版本", "review": true},
			{"key": "join", "title": "整理清单", "depends_on": []string{"a"}},
			{"key": "other", "title": "独立核对"},
		},
	}, 201, &detail)
	plan := detail.Plan.Id
	claim := func() apigen.WorkClaim { return b.claimPlan(t, plan, "build", true) }
	requestFor := func(c apigen.WorkClaim) apigen.WorkRequest {
		t.Helper()
		var view apigen.WorkPlanDetail
		requestJSON(t, b.owner, "GET", b.base+"/plans/"+plan.String(), nil, 200, &view)
		a := view.Nodes[0]
		if a.Task.Status != "human_review" || !a.Review || a.Run.State != "waiting" || a.Run.GitCommit == nil || a.Task.GitCommit != nil || len(a.Requests) != 1 || a.Requests[0].ReviewRunId == nil || *a.Requests[0].ReviewRunId != c.Run.Id {
			t.Fatalf("缺少待验收执行 %+v", a)
		}
		if view.Nodes[1].Task.Status != "waiting" || view.Plan.RunningCount != 0 {
			t.Fatal("验收放行了下游或占用并发名额")
		}
		return a.Requests[0]
	}
	first := claim()
	b.completeRevision(t, first)
	review := requestFor(first)
	other := claim()
	if other.Detail.Plan.Key != "other" {
		t.Fatal("独立任务未继续")
	}
	b.completeRevision(t, other)
	b.claimPlan(t, plan, "build", false)
	var inbox apigen.WorkInbox
	requestJSON(t, b.owner, "GET", b.server.URL+"/api/v1/inbox", nil, 200, &inbox)
	if len(inbox.Requests) != 1 || inbox.Requests[0].Request.ReviewRunId == nil || *inbox.Requests[0].Request.ReviewRunId != first.Run.Id {
		t.Fatal("收件箱缺少验收请求")
	}
	path := b.base + "/requests/" + review.Id.String() + "/answer"
	approve := map[string]any{"verdict": "approve", "answer": "已核实提交"}
	requestJSON(t, b.viewer, "POST", path, approve, 403, nil)
	requestJSON(t, b.owner, "POST", path, map[string]any{"answer": "已核实提交"}, 400, nil)
	task := b.detail(t, first.Run.TaskId).Task
	taskURL := b.base + "/tasks/" + task.Id.String()
	requestJSON(t, b.owner, "POST", taskURL+"/runs", map[string]any{"agent": "build", "expected_version": task.Version}, 409, nil)
	requestJSON(t, b.owner, "PATCH", taskURL, map[string]any{"description": "需要保留完整编号", "expected_version": task.Version}, 200, nil)
	requestJSON(t, b.owner, "POST", path, approve, 409, nil)
	revision := map[string]any{"verdict": "revise", "answer": "请核对完整编号"}
	requestJSON(t, b.owner, "POST", path, revision, 200, nil)
	requestJSON(t, b.owner, "POST", path, revision, 200, nil)
	requestJSON(t, b.owner, "POST", path, approve, 409, nil)
	second := claim()
	if second.Run.Attempt != 2 || second.Run.TaskId != first.Run.TaskId || second.Detail.Requests[0].Answer != "请核对完整编号" || *second.Detail.Requests[0].Verdict != "revise" {
		t.Fatal("缺少修改要求")
	}
	summary := b.completeRevision(t, second)
	approval := requestFor(second)
	path = b.base + "/requests/" + approval.Id.String() + "/answer"
	requestJSON(t, b.owner, "POST", path, approve, 200, nil)
	requestJSON(t, b.owner, "POST", path, approve, 200, nil)
	final := claim()
	if final.Detail.Plan.Key != "join" || len(final.Detail.Dependencies) != 1 || final.Detail.Dependencies[0].BlockerOutcome != summary {
		t.Fatal("下游没有收到已验收结果")
	}
	if commit := final.Detail.Dependencies[0].BlockerCommit; commit == nil || !strings.HasSuffix(summary, *commit) {
		t.Fatal("缺少已验收的前置提交编号")
	}
	b.completeRevision(t, final)
	done := b.detail(t, first.Run.TaskId)
	if done.Task.Status != "done" || done.Runs[0].State != "succeeded" || len(done.Runs) != 2 {
		t.Fatal("验收完成记录不符")
	}
	reopened := b.transition(t, done.Task, "reopen", nil, 200)
	if reopened.GitCommit != nil || b.detail(t, final.Run.TaskId).Dependencies[0].BlockerCommit != nil {
		t.Fatal("重新打开后仍交接上一次的提交")
	}
}
