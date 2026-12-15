//go:build integration

package controlplane_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/workboard"
)

func TestExecutorClients(t *testing.T) {
	b := newBoardTest(t)
	command := boardCommand(t, b)
	b.claim(t, false)
	b.queue(t, b.create(t, "等待同名执行端领取"), 0)
	out, err := command("agent", "status").Output()
	if err != nil {
		t.Fatal(err)
	}
	var cli, mcp apigen.WorkExecutors
	if err := json.Unmarshal(out, &cli); err != nil {
		t.Fatal(err)
	}
	if len(cli.Executors) != 1 || cli.Executors[0].Agent != "lab" || !cli.Executors[0].Recent || cli.Executors[0].Queued != 1 {
		t.Fatal(cli)
	}
	args := map[string]any{"project_id": b.project}
	boardMCP(t, b, b.owner)("list_work_executors", args, &mcp)
	if !reflect.DeepEqual(cli, mcp) {
		t.Fatalf("CLI and MCP disagree: %+v, %+v", cli, mcp)
	}
	boardMCP(t, b, b.viewer)("list_work_executors", args, nil)
}

func TestExecutorRequiresCurrentWriteAccess(t *testing.T) {
	b := newBoardTest(t)
	board, err := workboard.NewStore(b.store.DB, "integration")
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, err := board.Claim(ctx, b.project, b.viewerID, "private"); !errors.Is(err, workboard.ErrForbidden) {
		t.Fatalf("领取时重新检查写入权限: %v", err)
	}
	if err := b.store.UpsertProjectMember(ctx, b.project.String(), b.viewerID.String(), "developer"); err != nil {
		t.Fatal(err)
	}
	var task apigen.WorkTask
	requestJSON(t, b.viewer, "POST", b.base+"/tasks", map[string]any{"title": "执行端变更前重新确认角色", "owner_id": b.viewerID}, 201, &task)
	run, err := board.Queue(ctx, b.project, task.Id, b.viewerID, workboard.QueueInput{Agent: "private", ExpectedVersion: task.Version})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := board.Claim(ctx, b.project, b.viewerID, "private")
	if err != nil || claim.Run.ID != run.ID {
		t.Fatalf("开发者领取任务: %v", err)
	}
	if err := b.store.UpsertProjectMember(ctx, b.project.String(), b.viewerID.String(), "viewer"); err != nil {
		t.Fatal(err)
	}
	if _, err := board.Renew(ctx, b.project, run.ID, b.viewerID, claim.Token); !errors.Is(err, workboard.ErrForbidden) {
		t.Fatalf("续约时重新检查写入权限: %v", err)
	}
}

func TestPersonalExecutorContact(t *testing.T) {
	b := newBoardTest(t)
	path := b.base + "/executors"
	read := func(client *http.Client) []apigen.WorkExecutor {
		t.Helper()
		var list apigen.WorkExecutors
		requestJSON(t, client, "GET", path, nil, 200, &list)
		if list.Executors == nil {
			t.Fatal("null list")
		}
		return list.Executors
	}
	only := func() apigen.WorkExecutor {
		t.Helper()
		entries := read(b.owner)
		if len(entries) != 1 || entries[0].Agent != "lab" {
			t.Fatalf("unexpected list: %+v", entries)
		}
		return entries[0]
	}
	requestJSON(t, b.viewer, "GET", path, nil, 403, nil)
	requestJSON(t, b.outsider, "GET", path, nil, 404, nil)
	if items := read(b.owner); len(items) != 0 {
		t.Fatal(items)
	}
	task := b.create(t, "核对运行环境")
	run := b.queue(t, task, 0)
	if q := only(); q.LastSeenAt != nil || q.Queued != 1 || q.Running != 0 || q.Recent {
		t.Fatal(q)
	}
	claim := b.claim(t, true)
	busy := only()
	if !busy.Recent || busy.LastSeenAt == nil || busy.Queued != 0 || busy.Running != 1 {
		t.Fatal(busy)
	}
	other := createProject(t, t.Context(), b.store, b.ownerID.String(), "独立项目")
	var isolated apigen.WorkExecutors
	requestJSON(t, b.owner, "GET", b.server.URL+"/api/v1/projects/"+other.String()+"/executors", nil, 200, &isolated)
	if len(isolated.Executors) != 0 {
		t.Fatal("another project saw a private executor")
	}
	if err := b.store.UpsertProjectMember(t.Context(), b.project.String(), b.viewerID.String(), "developer"); err != nil {
		t.Fatal(err)
	}
	if len(read(b.viewer)) != 0 {
		t.Fatal("another account saw a private executor")
	}
	requestJSON(t, b.viewer, "POST", b.base+"/runs/claim", map[string]string{"agent": "viewer-lab"}, 200, nil)
	if q := read(b.viewer); len(q) != 1 || q[0].Agent != "viewer-lab" || !q[0].Recent {
		t.Fatal(q)
	}
	requestJSON(t, b.owner, "POST", b.base+"/runs/"+run.Id.String()+"/heartbeat", map[string]string{"lease_token": *claim.LeaseToken}, 200, nil)
	next := only()
	if next.LastSeenAt == nil || !next.LastSeenAt.After(*busy.LastSeenAt) {
		t.Fatal("renewal missing")
	}
	requestJSON(t, b.owner, "POST", b.base+"/runs/"+run.Id.String()+"/cancel", map[string]string{"reason": "停止本次执行"}, 200, nil)
	b.claim(t, false)
	if q := only(); !q.Recent || q.Running != 0 || q.Queued != 0 {
		t.Fatal(q)
	}
	requestJSON(t, b.owner, "POST", b.base+"/runs/claim", map[string]string{"agent": "evaluation-isolated"}, 200, nil)
	last := only()
	if err := b.store.RemoveProjectMember(t.Context(), b.project.String(), b.viewerID.String()); err != nil {
		t.Fatal(err)
	}
	if err := b.store.UpsertProjectMember(t.Context(), b.project.String(), b.viewerID.String(), "developer"); err != nil {
		t.Fatal(err)
	}
	if len(read(b.viewer)) != 0 {
		t.Fatal("rejoining exposed prior contacts")
	}
	// Wait against the real lease interval, without editing timestamps.
	select {
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	case <-time.After(workboard.LeaseDuration):
	}
	if q := only(); q.Recent || q.LastSeenAt == nil || !q.LastSeenAt.Equal(*last.LastSeenAt) {
		t.Fatal(q)
	}
}
