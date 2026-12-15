//go:build integration

package controlplane_test

import (
	"testing"
	"time"

	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/workboard"
)

func TestWorkReviewPlan(t *testing.T) {
	b := newBoardTest(t)
	goal := apigen.WorkGoal{}
	requestJSON(t, b.owner, "POST", b.base+"/goals", map[string]string{"title": "验证前端版本", "outcome": "公开页面包含当前提交编号"}, 201, &goal)
	url := b.base + "/goals/" + goal.Id.String()
	// PostgreSQL owns the schedule. The host and Docker VM can disagree on
	// which side of a cadence boundary they are on.
	var databaseNow time.Time
	if err := b.store.DB.Raw("SELECT clock_timestamp()").Row().Scan(&databaseNow); err != nil {
		t.Fatal(err)
	}
	due := databaseNow.Add(-65 * time.Minute)
	plan := map[string]any{"agent": "lab", "minutes": 15, "next_at": due}
	body := map[string]any{"review_plan": plan, "expected_version": 1}
	requestJSON(t, b.viewer, "PATCH", url, body, 403, nil)
	requestJSON(t, b.outsider, "PATCH", url, body, 404, nil)
	requestJSON(t, b.owner, "PATCH", url, body, 200, &goal)
	if goal.ReviewPlan == nil || goal.Version != 2 {
		t.Fatalf("未保存计划 %+v", goal)
	}
	requestJSON(t, b.owner, "PATCH", url, body, 409, nil)
	reconcile := func() {
		t.Helper()
		results := make(chan error, 2)
		for range 2 {
			board, err := workboard.NewStore(b.store.DB, "integration")
			if err != nil {
				t.Fatal(err)
			}
			go func() { results <- board.Reconcile(t.Context()) }()
		}
		for range 2 {
			if err := <-results; err != nil {
				t.Fatal(err)
			}
		}
	}
	detail := func() apigen.WorkGoalDetail {
		t.Helper()
		var d apigen.WorkGoalDetail
		requestJSON(t, b.owner, "GET", url, nil, 200, &d)
		return d
	}
	reconcile()
	d := detail()
	if len(d.Tasks) != 1 || d.Goal.ReviewCount != 1 || d.Goal.ReviewLastTaskId == nil || *d.Goal.ReviewLastTaskId != d.Tasks[0].Id || d.Goal.ReviewPlan == nil || d.Goal.ReviewPlan.NextAt == nil {
		t.Fatalf("复查未按期创建 %+v", d)
	}
	if want := databaseNow.Add(10 * time.Minute); !d.Goal.ReviewPlan.NextAt.Equal(want) {
		t.Fatalf("复查应保持原来的十五分钟间隔，下一次时间为 %v，预期 %v", *d.Goal.ReviewPlan.NextAt, want)
	}
	var recorded time.Time
	if err := b.store.DB.Raw("SELECT scheduled_for FROM work_goal_cycles WHERE goal_id = ? AND cycle = 1", goal.Id).Row().Scan(&recorded); err != nil {
		t.Fatal(err)
	}
	if !recorded.Equal(due) {
		t.Fatalf("登记的复查时间为 %v，预期 %v", recorded, due)
	}
	task := d.Tasks[0]
	requestJSON(t, b.owner, "DELETE", url+"/tasks/"+task.Id.String(), nil, 409, nil)
	claim := b.claim(t, true)
	if claim.Run.TaskId != task.Id {
		t.Fatal("领取了其他任务")
	}
	requestJSON(t, b.owner, "POST", b.base+"/runs/"+claim.Run.Id.String()+"/events", map[string]any{"lease_token": *claim.LeaseToken, "kind": "decision", "recipient_id": b.viewerID, "summary": "版本要求", "detail": "采用哪个版本", "replay_key": claim.Run.Id}, 200, nil)
	body["expected_version"] = d.Goal.Version
	requestJSON(t, b.owner, "PATCH", url, body, 200, nil)
	reconcile()
	if len(detail().Tasks) != 1 {
		t.Fatal("等待决策期间产生重复任务")
	}
	b.claim(t, false)
	waiting := b.detail(t, task.Id)
	requestJSON(t, b.viewer, "POST", b.base+"/requests/"+waiting.Requests[0].Id.String()+"/answer", map[string]string{"answer": "已发布版本"}, 200, nil)
	resumed := b.claim(t, true)
	requestJSON(t, b.owner, "POST", b.base+"/runs/"+resumed.Run.Id.String()+"/cancel", map[string]string{"reason": "改为手动验收"}, 200, nil)
	started := b.transition(t, b.detail(t, task.Id).Task, "start", nil, 200)
	b.transition(t, started, "complete", map[string]any{"outcome": "已复查当前版本"}, 200)
	reconcile()
	d = detail()
	if d.Goal.Status != "active" || d.Goal.ReviewCount != 2 || d.Goal.CompletedTaskCount != 1 || len(d.Tasks) != 2 {
		t.Fatal(d)
	}
	requestJSON(t, b.owner, "PATCH", url, map[string]any{"expected_version": d.Goal.Version, "status": "paused"}, 200, nil)
	if detail().Goal.ReviewPlan != nil {
		t.Fatal("暂停目标后计划仍然有效")
	}
	reconcile()
	if detail().Goal.ReviewCount != 2 {
		t.Fatal("停用后创建了新任务")
	}
}

func TestWorkReviewFailureAndAchievement(t *testing.T) {
	b := newBoardTest(t)
	board, err := workboard.NewStore(b.store.DB, "integration")
	if err != nil {
		t.Fatal(err)
	}
	reconcile := func() {
		t.Helper()
		if err := board.Reconcile(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	var goal apigen.WorkGoal
	requestJSON(t, b.owner, "POST", b.base+"/goals", map[string]string{"title": "复查发布渠道", "outcome": "预览站点有可供验收的版本"}, 201, &goal)
	url := b.base + "/goals/" + goal.Id.String()
	schedule := func(version int) {
		t.Helper()
		requestJSON(t, b.owner, "PATCH", url, map[string]any{
			"expected_version": version,
			"review_plan":      map[string]any{"agent": "lab", "minutes": 15},
		}, 200, nil)
	}
	schedule(goal.Version)
	reconcile()
	claim := b.claim(t, true)
	reason := "预览站点没有可供验收的版本"
	requestJSON(t, b.owner, "POST", b.base+"/runs/"+claim.Run.Id.String()+"/events", map[string]any{
		"kind": "fail", "summary": reason, "lease_token": *claim.LeaseToken, "replay_key": claim.Run.Id,
	}, 200, nil)
	task := b.detail(t, claim.Run.TaskId)
	if task.Task.Status != "ready" || len(task.Runs) != 1 || task.Runs[0].State != "failed" || task.Runs[0].Summary != reason {
		t.Fatalf("复查失败后未保留原因及后续处理入口 %+v", task.Runs)
	}
	var current apigen.WorkGoalDetail
	requestJSON(t, b.owner, "GET", url, nil, 200, &current)
	schedule(current.Goal.Version)
	reconcile()
	b.claim(t, false)
	// Release the failed cycle before reconciling the achieved goal. An open
	// task would block the next cycle even if stopping the plan were broken.
	b.transition(t, task.Task, "close", map[string]any{"closed_reason": "已改用独立验收渠道"}, 200)
	var due apigen.WorkGoalDetail
	requestJSON(t, b.owner, "GET", url, nil, 200, &due)
	if due.Goal.ReviewPlan == nil || due.Goal.ReviewCount != 1 {
		t.Fatalf("未处理的失败复查应阻止新一轮分派 %+v", due.Goal)
	}
	requestJSON(t, b.owner, "PATCH", url, map[string]any{"expected_version": due.Goal.Version, "status": "achieved"}, 200, nil)
	reconcile()
	b.claim(t, false)
	var done apigen.WorkGoalDetail
	requestJSON(t, b.owner, "GET", url, nil, 200, &done)
	if done.Goal.Status != "achieved" || done.Goal.ReviewPlan != nil || done.Goal.ReviewCount != 1 || len(done.Tasks) != 1 || done.Tasks[0].Id != claim.Run.TaskId {
		t.Fatalf("达成目标后应停止复查并保留来源任务 %+v", done)
	}
}
