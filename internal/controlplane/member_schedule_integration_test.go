//go:build integration

package controlplane_test

import (
	"net/http"
	"testing"

	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/workboard"
)

// Exercise revocation and re-admission through the same API as the workbench.
func TestReviewOwnerAccessChange(t *testing.T) {
	for _, mode := range []string{"remove", "demote"} {
		t.Run(mode, func(t *testing.T) {
			b := newBoardTest(t)
			board, err := workboard.NewStore(b.store.DB, "integration")
			if err != nil {
				t.Fatal(err)
			}
			grant := func(role string) {
				t.Helper()
				requestJSON(t, b.owner, "POST", b.base+"/members", map[string]string{"email": "viewer@board.local", "role": role}, 200, nil)
			}
			grant("developer")
			var goal apigen.WorkGoal
			requestJSON(t, b.viewer, "POST", b.base+"/goals", map[string]string{"title": "定期检查构建", "outcome": "核实当前发布编号"}, 201, &goal)
			url := b.base + "/goals/" + goal.Id.String()
			plan := map[string]any{"minutes": 60, "agent": "reviewer"}
			schedule := func(as *http.Client, version int) {
				t.Helper()
				requestJSON(t, as, "PATCH", url, map[string]any{"review_plan": plan, "expected_version": version}, 200, nil)
				if err := board.Reconcile(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			detail := func() apigen.WorkGoalDetail {
				t.Helper()
				var d apigen.WorkGoalDetail
				requestJSON(t, b.owner, "GET", url, nil, 200, &d)
				return d
			}
			claim := func(as *http.Client) apigen.WorkClaim {
				t.Helper()
				var c apigen.WorkClaim
				requestJSON(t, as, "POST", b.base+"/runs/claim", map[string]string{"agent": "reviewer"}, 200, &c)
				return c
			}
			schedule(b.viewer, goal.Version)
			before := detail()
			if len(before.Tasks) != 1 || before.Goal.ReviewPlan == nil {
				t.Fatal(before)
			}
			var active apigen.WorkClaim
			if mode == "demote" {
				active = claim(b.viewer)
				if active.Run == nil {
					t.Fatal("review not picked up")
				}
				grant("viewer")
				requestJSON(t, b.viewer, "PATCH", url, map[string]any{"expected_version": before.Goal.Version, "stop_reviews": true}, 403, nil)
			} else {
				requestJSON(t, b.owner, "DELETE", b.base+"/members/"+b.viewerID.String(), nil, 204, nil)
				requestJSON(t, b.viewer, "GET", url, nil, 404, nil)
			}
			now := detail()
			if now.Goal.ReviewPlan != nil || now.Goal.Version <= before.Goal.Version || len(now.Tasks) != 1 || now.Tasks[0].Id != before.Tasks[0].Id {
				t.Fatalf("must stop the schedule and keep the prior task: %+v", now.Goal)
			}
			grant("developer")
			if pending := claim(b.viewer); pending.Run != nil {
				t.Fatal("restoring access revived the old queue")
			}
			if active.Run != nil {
				requestJSON(t, b.viewer, "POST", b.base+"/runs/"+active.Run.Id.String()+"/heartbeat", map[string]string{"lease_token": *active.LeaseToken}, 409, nil)
			}
			var history apigen.WorkTaskDetail
			requestJSON(t, b.owner, "GET", b.base+"/tasks/"+now.Tasks[0].Id.String(), nil, 200, &history)
			if len(history.Runs) != 1 || history.Runs[0].State != "cancelled" || history.Task.Status != "ready" || history.Task.OwnerId != nil {
				t.Fatalf("invalid handoff: %+v %+v", history.Task, history.Runs)
			}
			if history.Activity[0].Kind != "run_cancelled" || history.Activity[0].RunId == nil || *history.Activity[0].RunId != history.Runs[0].Id {
				t.Fatalf("history not preserved: %+v", history.Activity)
			}
			requestJSON(t, b.owner, "PATCH", url, map[string]any{"expected_version": before.Goal.Version, "owner_id": b.ownerID}, 409, nil)
			var changed apigen.WorkGoal
			requestJSON(t, b.owner, "PATCH", url, map[string]any{"expected_version": now.Goal.Version, "owner_id": b.ownerID}, 200, &changed)
			schedule(b.owner, changed.Version)
			if len(detail().Tasks) != 1 {
				t.Fatal("overlapped unfinished cycles")
			}
			b.transition(t, history.Task, "close", map[string]any{"closed_reason": "由新负责人重新复查"}, 200)
			if err := board.Reconcile(t.Context()); err != nil {
				t.Fatal(err)
			}
			next := claim(b.owner)
			updated := detail()
			if next.Run == nil || next.Run.TaskId == history.Task.Id || len(updated.Tasks) != 2 || updated.Goal.ReviewCount != 2 {
				t.Fatalf("handoff incomplete: %+v", updated.Goal)
			}
			if len(updated.ReviewTaskIds) != 2 || updated.ReviewTaskIds[0] != history.Task.Id || updated.ReviewTaskIds[1] != next.Run.TaskId {
				t.Fatalf("cannot trace both review cycles: %v", updated.ReviewTaskIds)
			}
			requestJSON(t, b.owner, "DELETE", url+"/tasks/"+history.Task.Id.String(), nil, 409, nil)
			if candidate := claim(b.viewer); candidate.Run != nil {
				t.Fatal("former owner took new work")
			}
		})
	}
}
