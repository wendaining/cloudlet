//go:build integration

package containerpublish_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/containerpublish"
	"github.com/wendaining/cloudlet/internal/workboard"
)

func TestTaskResourceCleanup(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	p := newRecoveryPlatform(t, ctx, 0, 0)
	service, _, stop := p.startService(t)
	defer stop()
	ledger, err := workboard.NewStore(p.store.DB, p.instance)
	if err != nil {
		t.Fatal(err)
	}
	board := ledger.WithRuntime(workboard.Runtime{Containers: service})
	var user uuid.UUID
	if err := p.store.DB.Table("project_members").Where("project_id=? AND role='owner'", p.projectID).Select("user_id").Row().Scan(&user); err != nil {
		t.Fatal(err)
	}
	createTask := func(title string) workboard.Task {
		t.Helper()
		task, err := board.CreateTask(ctx, p.projectID, user, workboard.CreateTaskInput{Title: title})
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	finish := func(task workboard.Task) {
		t.Helper()
		next, err := board.TransitionTask(ctx, p.projectID, task.ID, user, workboard.TransitionInput{ExpectedVersion: task.Version, Action: "start"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := board.TransitionTask(ctx, p.projectID, task.ID, user, workboard.TransitionInput{ExpectedVersion: next.Version, Action: "complete", Outcome: "记录现场状态"}); err != nil {
			t.Fatal(err)
		}
	}
	a, b := createTask("准备环境"), createTask("复查交付")
	start := func(name string, task workboard.Task) (containerpublish.Result, workboard.Resource) {
		t.Helper()
		result, _, err := service.Create(ctx, p.projectID, "start-"+name, containerpublish.Request{
			Name: name, Image: p.images.ContainerHTTP, Port: 8080, Hostname: name + ".localhost", CPUMillis: 250, MemoryBytes: 128 << 20, User: "101:101",
		})
		if err != nil {
			t.Fatal(err)
		}
		resource, err := board.Attach(ctx, p.projectID, task.ID, user, workboard.AttachInput{Kind: "container", Reference: result.Container.ID.String(), Temporary: true, Reason: "提供项目预览"})
		if err != nil {
			t.Fatal(err)
		}
		return result, resource
	}
	manage := func(r workboard.Resource, action string, target *uuid.UUID) workboard.Resource {
		t.Helper()
		updated, err := board.ManageResource(ctx, p.projectID, r.ID, user, workboard.ResourceChange{Action: action, TaskID: target, ExpectedVersion: r.Version, Reason: "用于复查"})
		if err != nil {
			t.Fatal(err)
		}
		return updated
	}
	reconcile := func() {
		t.Helper()
		for range 2 {
			if err := board.Reconcile(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	state := func(id uuid.UUID, expected string) {
		t.Helper()
		resources, err := board.ListResources(ctx, p.projectID, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range resources {
			if r.ID == id {
				if r.State != expected {
					t.Fatalf("resource %s state %s, want %s", id, r.State, expected)
				}
				return
			}
		}
		t.Fatal("资源登记丢失")
	}
	temp, first := start("temporary", a)
	shared, loan := start("borrowed", a)
	transferred, transfer := start("transferred", a)
	retained, keep := start("retained", a)
	loan = manage(loan, "borrow", &b.ID)
	if len(loan.Loans) != 1 {
		t.Fatal("借用关系未保存")
	}
	transfer = manage(transfer, "transfer", &b.ID)
	if transfer.OwnerTaskID != b.ID || transfer.SourceTaskID != a.ID {
		t.Fatal("移交来源丢失")
	}
	keep = manage(keep, "retain", nil)
	if keep.Temporary {
		t.Fatal("保留操作未生效")
	}
	finish(a)
	reconcile()
	state(first.ID, "released")
	assertContainerCount(t, ctx, p.docker, temp.Container.ID, 0)
	for _, c := range []containerpublish.Result{shared, transferred, retained} {
		assertSameExecution(t, ctx, service, p.projectID, c)
	}
	if _, err := service.Stop(ctx, p.projectID, transferred.Container.ID, "stop-before-restart"); err != nil {
		t.Fatal(err)
	}
	replacement, err := service.Restart(ctx, p.projectID, transferred.Container.ID, "restart-before-cleanup")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.StopExecution(ctx, p.projectID, transferred.Container.ID, transferred.Execution.ID, "stop-old"); !errors.Is(err, containerpublish.ErrExecutionChanged) {
		t.Fatal("未拒绝旧执行", err)
	}
	finish(b)
	reconcile()
	state(transfer.ID, "changed")
	state(loan.ID, "released")
	state(keep.ID, "attached")
	assertContainerCount(t, ctx, p.docker, shared.Container.ID, 0)
	assertSameExecution(t, ctx, service, p.projectID, replacement)
	assertSameExecution(t, ctx, service, p.projectID, retained)
	c := createTask("失联后释放本次专用环境")
	killed, lost := start("interrupted", c)
	if _, err := board.Queue(ctx, p.projectID, c.ID, user, workboard.QueueInput{Agent: "offline", ExpectedVersion: c.Version, Retries: 0}); err != nil {
		t.Fatal(err)
	}
	claim, err := board.Claim(ctx, p.projectID, user, "offline")
	if err != nil || claim.Run.LeaseUntil == nil {
		t.Fatal("未领取工作", err)
	}
	timer := time.NewTimer(time.Until(*claim.Run.LeaseUntil) + 100*time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-timer.C:
	}
	reconcile()
	state(lost.ID, "released")
	assertContainerCount(t, ctx, p.docker, killed.Container.ID, 0)
	next, followup := start("fresh-after-interruption", c)
	reconcile()
	state(followup.ID, "attached")
	assertSameExecution(t, ctx, service, p.projectID, next)
}
