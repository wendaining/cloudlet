//go:build integration

package controlplane_test

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
)

func TestWorkspacePermissionsAndVersions(t *testing.T) {
	b := newBoardTest(t)
	var plan apigen.WorkPlanDetail
	requestJSON(t, b.owner, "POST", b.base+"/plans", map[string]any{
		"request_id": uuid.New(), "title": "检查版本", "agents": []string{"lab"}, "max_parallel": 2,
		"tasks": []map[string]string{{"key": "a", "title": "页面甲"}, {"key": "b", "title": "页面乙"}}}, 201, &plan)
	claim := b.claimPlan(t, plan.Plan.Id, "lab", true)
	root := t.TempDir()
	git := func(args ...string) string {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = root
		data, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %s", err, data)
		}
		return strings.TrimSpace(string(data))
	}
	git("init", "-q")
	commit := func(html string) string {
		if err := os.WriteFile(root+"/index.html", []byte(html), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", "index.html")
		git("-c", "user.name=Cloudlet", "-c", "user.email=test@cloudlet.local", "-c", "commit.gpgsign=false", "commit", "-qm", "feat: publish page")
		return git("rev-parse", "HEAD")
	}
	base := commit("<p>投票</p>")
	path := b.base + "/tasks/" + claim.Run.TaskId.String() + "/workspace"
	entry := apigen.WorkspaceSubmission{Id: uuid.New(), RunId: claim.Run.Id, LeaseToken: claim.LeaseToken, Commit: &base,
		Event: apigen.WorkspaceEvent{Kind: "base", Summary: "起点"}, Archive: &apigen.WorkspaceFiles{Files: map[string]string{"index.html": git("show", "HEAD:index.html")}}}
	var record apigen.WorkspaceRecord
	requestJSON(t, b.owner, "POST", path, entry, 200, &record)
	requestJSON(t, b.owner, "POST", path, entry, 200, &record)
	firstURL := path + "/" + record.Id.String()
	requestJSON(t, b.viewer, "GET", firstURL, nil, 404, nil)
	requestJSON(t, b.outsider, "GET", firstURL, nil, 404, nil)
	var files apigen.WorkspaceFiles
	requestJSON(t, b.owner, "GET", firstURL, nil, 200, &files)
	if files.Files["index.html"] != "<p>投票</p>" {
		t.Fatal("归档版本不符")
	}
	head := commit("<p>第二版投票</p>")
	entry.Id = uuid.New()
	entry.ExpectedHead = &base
	entry.Commit = &head
	entry.Parents = &[]string{base}
	entry.Readers = []uuid.UUID{b.viewerID}
	entry.Event.Kind = "version"
	entry.Archive.Files["index.html"] = git("show", "HEAD:index.html")
	entry.Archive.Diff = git("diff", base, head)
	requestJSON(t, b.owner, "POST", path, entry, 200, &record)
	entry.Id = uuid.New()
	requestJSON(t, b.owner, "POST", path, entry, 409, nil)
	requestJSON(t, b.viewer, "GET", firstURL, nil, 200, &files)
	if files.Files["index.html"] != "<p>投票</p>" {
		t.Fatal("新提交改写了历史页面")
	}
	var history apigen.TaskWorkspace
	requestJSON(t, b.viewer, "GET", path, nil, 200, &history)
	if len(history.Records) != 2 || *history.Records[0].Commit != head {
		t.Fatal("交付记录不符")
	}
	other := b.claimPlan(t, plan.Plan.Id, "lab", true)
	entry.RunId = other.Run.Id
	entry.LeaseToken = other.LeaseToken
	entry.ExpectedHead = nil
	entry.Event.Kind = "base"
	requestJSON(t, b.owner, "POST", path, entry, 404, nil)
	requestJSON(t, b.owner, "POST", b.base+"/tasks/"+other.Run.TaskId.String()+"/workspace", entry, 409, nil)
}
