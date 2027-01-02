//go:build integration

package controlplane_test

import (
	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"testing"
)

func TestMemberCards(t *testing.T) {
	b := newBoardTest(t)
	if err := b.store.UpsertProjectMember(t.Context(), b.project.String(), b.viewerID.String(), "developer"); err != nil {
		t.Fatal(err)
	}
	task := map[string]any{"key": "b", "title": "制作投票页", "assignee_id": b.viewerID}
	body := map[string]any{"request_id": uuid.New(), "title": "双机协作", "agents": []string{"lab"}, "max_parallel": 1, "tasks": []any{map[string]any{"key": "a", "title": "投票接口"}, task}}
	var plan apigen.WorkPlanDetail
	requestJSON(t, b.owner, "POST", b.base+"/plans", body, 201, &plan)
	card := plan.Nodes[1]
	if card.Task.OwnerId == nil || *card.Task.OwnerId != b.viewerID || card.Run != nil {
		t.Fatalf("成员没有接受前不应入队 %+v", card)
	}
	path := b.base + "/tasks/" + card.Task.Id.String()
	queue := map[string]any{"agent": "lab", "expected_version": card.Task.Version}
	requestJSON(t, b.viewer, "POST", path+"/runs", queue, 409, nil)
	requestJSON(t, b.owner, "POST", path+"/runs", queue, 403, nil)
	accept := map[string]any{"action": "accept_card", "expected_version": card.Task.Version}
	requestJSON(t, b.owner, "POST", path+"/transitions", accept, 403, nil)
	var accepted apigen.WorkTask
	requestJSON(t, b.viewer, "POST", path+"/transitions", accept, 200, &accepted)
	requestJSON(t, b.viewer, "POST", path+"/transitions", accept, 409, nil)
	queue["expected_version"] = accepted.Version
	requestJSON(t, b.viewer, "POST", path+"/runs", queue, 201, nil)
	first := b.claimPlan(t, plan.Plan.Id, "lab", true)
	if first.Run.TaskId != plan.Nodes[0].Task.Id {
		t.Fatal("其他成员的执行端领取了卡片")
	}
	claim := map[string]any{"agent": "lab", "plan_id": plan.Plan.Id}
	var second apigen.WorkClaim
	requestJSON(t, b.viewer, "POST", b.base+"/runs/claim", claim, 200, &second)
	if second.Run != nil {
		t.Fatal("超过整组并发上限")
	}
	b.completeRevision(t, first)
	requestJSON(t, b.viewer, "POST", b.base+"/runs/claim", claim, 200, &second)
	if second.Run == nil || second.Run.TaskId != card.Task.Id || second.Run.RequestedBy != b.viewerID {
		t.Fatalf("未由指定成员领取 %+v", second.Run)
	}
	if err := b.store.RemoveProjectMember(t.Context(), b.project.String(), b.viewerID.String()); err != nil {
		t.Fatal(err)
	}
	var d apigen.WorkTaskDetail
	requestJSON(t, b.owner, "GET", path, nil, 200, &d)
	if len(d.Activity) == 0 || d.Activity[0].Kind != "run_cancelled" || d.Activity[0].ActorId != nil || d.Plan.AcceptedAt != nil {
		t.Fatalf("撤权后应记录系统取消并清除认领 %+v", d.Activity)
	}
	if d.Runs[0].State != "cancelled" {
		t.Fatalf("撤销权限后执行状态 %s", d.Runs[0].State)
	}
}
