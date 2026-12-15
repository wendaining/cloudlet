package workboard

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/migrations"
)

func TestAcceptanceBasis(t *testing.T) {
	site := currentSite{SiteID: uuid.New(), VersionID: uuid.New(), ArtifactDigest: digest([]byte("index")), Revision: time.Now(), Host: "preview.localhost"}
	req := requirements("标题", "说明")
	check := Check{SiteID: site.SiteID, VersionID: site.VersionID, ArtifactDigest: site.ArtifactDigest, Revision: site.Revision, Host: site.Host, Instance: "lab", SchemaVersion: migrations.Version, Verifier: siteVerifier, RequirementDigest: req, Passed: true}
	if changes := check.changes(site, "lab", req); len(changes) > 0 {
		t.Fatal(changes)
	}
	if got := check.changes(site, "another", req); !slices.Equal(got, []string{"运行环境已变更"}) {
		t.Fatal(got)
	}
	if got := check.changes(site, "lab", requirements("说明", "标题")); !slices.Equal(got, []string{"任务要求已变更"}) {
		t.Fatal(got)
	}
	site.Host = "next.localhost"
	if got := check.changes(site, "lab", req); !slices.Equal(got, []string{"域名或发布配置已变更"}) {
		t.Fatal(got)
	}
	check.SchemaVersion--
	check.Verifier = "cloudlet/site-index/v0"
	check.Changes = check.changes(site, "lab", req)
	if len(check.Changes) != 3 {
		t.Fatal(check.Changes)
	}
	d := TaskDetail{Task: Task{Status: TaskStatusInProgress}, Check: &check}
	if slices.Contains(AvailableActions(d, "developer"), "complete") {
		t.Fatal("已失效的验收允许完成")
	}
	check.Changes = nil
	check.Passed = false
	if slices.Contains(AvailableActions(d, "owner"), "complete") {
		t.Fatal("未通过的验收允许完成")
	}
}
