//go:build integration

package controlplane_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/workboard"
)

func (b *boardTest) plans(t *testing.T) *workboard.Store {
	t.Helper()
	store, err := workboard.NewStore(b.store.DB, "integration")
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func TestWorkPlanAdmission(t *testing.T) {
	b := newBoardTest(t)
	ctx := t.Context()
	board := b.plans(t)
	in := workboard.CreatePlanInput{
		RequestID: uuid.New(), Title: "并行检查", Agents: []string{"offline", "local"}, MaxParallel: 3, Paused: true,
		Tasks: []workboard.PlanTaskInput{{Key: "pin", Title: "独立验收", Agent: "offline", Priority: "high"}},
	}
	for i := range 16 {
		in.Tasks = append(in.Tasks, workboard.PlanTaskInput{Key: fmt.Sprintf("check%d", i), Title: fmt.Sprintf("核对目录 %d", i)})
	}
	type creation struct {
		plan workboard.Plan
		err  error
	}
	created := make(chan creation, 2)
	for range 2 {
		go func() { p, err := board.CreatePlan(ctx, b.project, b.ownerID, in); created <- creation{p, err} }()
	}
	first, second := <-created, <-created
	if first.err != nil || second.err != nil || first.plan.ID == uuid.Nil || first.plan.ID != second.plan.ID {
		t.Fatalf("并发创建结果 %v %v %s %s", first.err, second.err, first.plan.ID, second.plan.ID)
	}
	plan := first.plan
	in.Title = "另一组"
	if _, err := board.CreatePlan(ctx, b.project, b.ownerID, in); !errors.Is(err, workboard.ErrConflict) {
		t.Fatal(err)
	}
	claim := func(agent string) workboard.Claim {
		t.Helper()
		c, err := board.Claim(ctx, b.project, b.ownerID, agent)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	set := func(state string, limit *int) {
		t.Helper()
		next, err := board.UpdatePlan(ctx, b.project, plan.ID, b.ownerID, workboard.UpdatePlanInput{State: state, MaxParallel: limit, ExpectedVersion: plan.Version})
		if err != nil || next.Version != plan.Version+1 || next.State != state {
			t.Fatal(err, next)
		}
		plan = next
	}
	if claim("local").Run.ID != uuid.Nil {
		t.Fatal("暂停期间仍可领取")
	}
	set(workboard.PlanRunning, nil)
	if claim("other").Run.ID != uuid.Nil {
		t.Fatal("组外执行端领取了任务")
	}
	type result struct {
		claim workboard.Claim
		err   error
	}
	answers := make(chan result, 16)
	for i := range 16 {
		store := board
		if i%2 == 0 {
			store = b.plans(t)
		}
		go func() { c, err := store.Claim(ctx, b.project, b.ownerID, "local"); answers <- result{c, err} }()
	}
	active := make(map[uuid.UUID]workboard.Claim)
	for range 16 {
		a := <-answers
		if a.err != nil {
			t.Fatal(a.err)
		}
		c := a.claim
		if c.Run.ID == uuid.Nil {
			continue
		}
		if _, ok := active[c.Run.TaskID]; ok || c.Run.Agent != "local" || c.Detail.Task.Title == "独立验收" {
			t.Fatalf("任务领取错误 %+v", c.Run)
		}
		active[c.Run.TaskID] = c
	}
	if len(active) != 3 {
		t.Fatalf("并发执行数量 %d", len(active))
	}
	snapshot, err := board.GetPlan(ctx, b.project, plan.ID)
	if err != nil || snapshot.Plan.RunningCount != 3 || len(snapshot.Nodes) != len(in.Tasks) || snapshot.Nodes[0].Agent != "offline" || snapshot.Nodes[0].Run == nil {
		t.Fatalf("任务组快照 %+v: %v", snapshot.Plan, err)
	}
	list, cursor, err := board.ListPlans(ctx, b.project, nil, 1)
	if err != nil || cursor != nil || len(list) != 1 || list[0].TaskCount != len(in.Tasks) || list[0].ID != plan.ID {
		t.Fatalf("任务组列表 %+v: %v", list, err)
	}
	set(workboard.PlanPaused, nil)
	for _, c := range active {
		if _, err := board.Renew(ctx, b.project, c.Run.ID, b.ownerID, c.Token); err != nil {
			t.Fatal(err)
		}
	}
	if claim("offline").Run.ID != uuid.Nil {
		t.Fatal("暂停期间仍可领取指定任务")
	}
	set(workboard.PlanStopped, nil)
	board = b.plans(t)
	if claim("local").Run.ID != uuid.Nil {
		t.Fatal("停止后重建服务可以领取")
	}
	for _, c := range active {
		if _, err := board.Renew(ctx, b.project, c.Run.ID, b.ownerID, c.Token); !errors.Is(err, workboard.ErrConflict) {
			t.Fatalf("停止后仍可续约 %v", err)
		}
		d := b.detail(t, c.Run.TaskID)
		if len(d.Runs) != 2 || d.Runs[0].State != "queued" || d.Runs[1].State != "cancelled" || d.Task.Status != "ready" {
			t.Fatal(d.Runs)
		}
	}
	set(workboard.PlanRunning, new(1))
	if c := claim("offline"); c.Run.ID == uuid.Nil || c.Detail.Task.Title != "独立验收" {
		t.Fatal("没有按优先级领取指定任务")
	}
	if claim("local").Run.ID != uuid.Nil {
		t.Fatal("超过新并发上限")
	}
	runs, _, err := board.ListRuns(ctx, b.project, workboard.RunFilter{ActiveOnly: true})
	if err != nil || len(runs) != len(in.Tasks) {
		t.Fatalf("重排后执行总数 %d: %v", len(runs), err)
	}
	ordinary := b.create(t, "独立的普通任务")
	b.queue(t, ordinary, 0)
	if c, err := board.ClaimNext(ctx, b.project, b.ownerID, workboard.ClaimInput{Agent: "lab", PlanID: &plan.ID}); err != nil || c.Run.ID != uuid.Nil {
		t.Fatalf("限定任务组的领取取得组外任务: %v", err)
	}
	if c := claim("lab"); c.Run.TaskID != ordinary.Id || c.Detail.Plan != nil {
		t.Fatal("任务组阻止普通任务领取")
	}
	another, err := board.CreatePlan(ctx, b.project, b.ownerID, workboard.CreatePlanInput{
		RequestID: uuid.New(), Title: "另一组核对", Agents: []string{"local"}, MaxParallel: 1,
		Tasks: []workboard.PlanTaskInput{{Key: "next", Title: "核对其他文件"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if c := claim("local"); c.Detail.Plan == nil || c.Detail.Plan.ID != another.ID {
		t.Fatal("已达到上限的任务组阻止了其他组领取")
	}
	if c := claim("local"); c.Run.ID != uuid.Nil {
		t.Fatal("任一任务组超过并发上限")
	}
}

func TestWorkPlanRollback(t *testing.T) {
	b := newBoardTest(t)
	ctx := t.Context()
	board := b.plans(t)
	a, bNext := b.create(t, "构建"), b.create(t, "核对")
	if _, err := board.AddTaskDependency(ctx, b.project, bNext.Id, a.Id, b.ownerID); err != nil {
		t.Fatal(err)
	}
	current := b.detail(t, bNext.Id).Task
	in := workboard.CreatePlanInput{RequestID: uuid.New(), Title: "发布", Agents: []string{"test"}, MaxParallel: 2,
		Tasks: []workboard.PlanTaskInput{
			{Key: "new", Title: "准备材料"},
			{Key: "check", TaskID: &current.Id, ExpectedVersion: current.Version},
			{Key: "build", TaskID: &a.Id, ExpectedVersion: a.Version, DependsOn: []string{"check"}},
		},
	}
	if _, err := board.CreatePlan(ctx, b.project, b.ownerID, in); !errors.Is(err, workboard.ErrDependencyCycle) {
		t.Fatal(err)
	}
	if tasks, _, err := board.ListTasks(ctx, b.project, b.ownerID, workboard.ListTasksFilter{}); err != nil || len(tasks) != 2 {
		t.Fatalf("回滚后任务数量 %d: %v", len(tasks), err)
	}
	if d := b.detail(t, current.Id); d.Task.Version != current.Version || len(d.Runs) != 0 {
		t.Fatal("回滚后已有任务被改动")
	}
	in.Tasks[2].DependsOn = []string{"new"}
	in.Tasks[1].ExpectedVersion++
	if _, err := board.CreatePlan(ctx, b.project, b.ownerID, in); !errors.Is(err, workboard.ErrConflict) {
		t.Fatalf("过期版本 %v", err)
	}
	in.Tasks[1].ExpectedVersion = current.Version
	plan, err := board.CreatePlan(ctx, b.project, b.ownerID, in)
	if err != nil {
		t.Fatal(err)
	}
	view, err := board.GetPlan(ctx, b.project, plan.ID)
	if err != nil || len(view.Nodes) != 3 || len(view.Nodes[1].Blockers) != 1 || view.Nodes[1].Blockers[0].ID != a.Id {
		t.Fatalf("任务组缺少已有的前置关系: %v", err)
	}
	if d := b.detail(t, a.Id); d.Task.Status != "waiting" || len(d.Dependencies) != 1 || d.Dependencies[0].BlockerNumber != 3 {
		t.Fatal(d.Task, d.Dependencies)
	}
}

func TestWorkPlanRevocation(t *testing.T) {
	b := newBoardTest(t)
	ctx := t.Context()
	board := b.plans(t)
	role := func(name string) {
		t.Helper()
		if err := b.store.UpsertProjectMember(ctx, b.project.String(), b.viewerID.String(), name); err != nil {
			t.Fatal(err)
		}
	}
	role("developer")
	input := workboard.CreatePlanInput{
		RequestID: uuid.New(), Title: "检查目录", Agents: []string{"workspace"}, MaxParallel: 1,
		Tasks: []workboard.PlanTaskInput{{Key: "a", Title: "编译"}, {Key: "b", Title: "检查"}},
	}
	plan, err := board.CreatePlan(ctx, b.project, b.viewerID, input)
	if err != nil {
		t.Fatal(err)
	}
	claim, err := board.Claim(ctx, b.project, b.viewerID, "workspace")
	if err != nil || claim.Run.ID == uuid.Nil {
		t.Fatal("未领取任务", err)
	}
	role("viewer")
	role("developer")
	if _, err := board.Renew(ctx, b.project, claim.Run.ID, b.viewerID, claim.Token); !errors.Is(err, workboard.ErrConflict) {
		t.Fatalf("成员恢复权限后旧执行仍然有效 %v", err)
	}
	if c, err := board.Claim(ctx, b.project, b.viewerID, "workspace"); err != nil || c.Run.ID != uuid.Nil {
		t.Fatal("恢复权限后自动领取了原任务", err)
	}
	replayed, err := board.CreatePlan(ctx, b.project, b.viewerID, input)
	if err != nil || replayed.ID != plan.ID || replayed.State != workboard.PlanStopped {
		t.Fatal("重新读取任务组状态", replayed.State, err)
	}
}

func TestWorkPlanBatch(t *testing.T) {
	b := newBoardTest(t)
	board := b.plans(t)
	in := workboard.CreatePlanInput{RequestID: uuid.New(), Title: "批量核对", Agents: []string{"one", "two"}, MaxParallel: 8}
	for i := range 200 {
		item := workboard.PlanTaskInput{Key: fmt.Sprintf("t%d", i), Title: fmt.Sprintf("读取项目文件 %d", i)}
		if i >= 100 {
			for j := range 20 {
				item.DependsOn = append(item.DependsOn, fmt.Sprintf("t%d", j))
			}
		}
		in.Tasks = append(in.Tasks, item)
	}
	start := time.Now()
	plan, err := board.CreatePlan(t.Context(), b.project, b.ownerID, in)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("保存 200 个节点和 2000 条依赖用时 %s", time.Since(start))
	for table, want := range map[string]int64{"work_plan_tasks": 200, "work_task_dependencies": 2000, "work_runs": 200} {
		var count int64
		err := b.store.DB.Table(table).Where("project_id=?", plan.ProjectID).Count(&count).Error
		if err != nil || count != want {
			t.Fatalf("%s 共 %d 条: %v", table, count, err)
		}
	}
}
