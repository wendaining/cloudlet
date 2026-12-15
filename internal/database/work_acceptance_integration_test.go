//go:build integration

package database_test

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/controlplane"
	"github.com/wendaining/cloudlet/internal/gateway"
	"github.com/wendaining/cloudlet/internal/routes"
	"github.com/wendaining/cloudlet/internal/staticdeploy"
	"github.com/wendaining/cloudlet/migrations"
	"github.com/wendaining/cloudlet/pkg/client"
)

func TestWorkAcceptance(t *testing.T) {
	ctx := t.Context()
	store, _, _ := openIntegrationDatabase(t, ctx)
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	const password = "acceptance-integration-password"
	emails := []string{"owner@accept.local", "guest@accept.local"}
	project, _ := makeProjectOwners(t, store, emails, password)
	pid := uuid.MustParse(project.ID)
	sites, err := staticdeploy.New(store, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer sites.Close()
	cfg := config.Config{Instance: "acceptance", PublicOrigin: "http://localhost", APIAddress: "127.0.0.1:0", GatewayAddress: "127.0.0.1:0"}
	gatewayHandler, err := gateway.NewHandler(cfg, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	publisher, err := routes.NewPublisherWithSites(store, gatewayHandler, sites.Handler)
	if err != nil {
		t.Fatal(err)
	}
	front := httptest.NewServer(gatewayHandler)
	defer front.Close()
	cfg.GatewayAddress = front.Listener.Addr().String()
	server := httptest.NewUnstartedServer(nil)
	defer server.Close()
	h, cleanup, err := controlplane.NewHandlerWithMCPAndWorkers(store, sites, nil, cfg, slog.Default(), "http://"+server.Listener.Addr().String(), nil, publisher)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	server.Config.Handler = h
	server.Start()
	api := authenticatedAPI(t, server.URL, newSessionClient(t), emails[0], password)
	outside := authenticatedAPI(t, server.URL, newSessionClient(t), emails[1], password)
	upload := func(name, content string) uuid.UUID {
		t.Helper()
		uploaded, err := api.UploadStaticSiteVersionWithBodyWithResponse(ctx, project.ID, name, nil, "application/zip", bytes.NewReader(siteZIP(t, content)))
		if err != nil || uploaded.JSON201 == nil {
			t.Fatalf("上传站点 %s: %v %v", name, err, uploaded)
		}
		return uploaded.JSON201.Id
	}
	setup := func(name, text string) uuid.UUID {
		t.Helper()
		id := upload(name, text)
		p, err := api.PublishStaticSiteVersionWithResponse(ctx, project.ID, name, id.String(), apigen.StaticSitePublicationRequest{Hostname: name + ".localhost"})
		if err != nil || p.JSON200 == nil {
			t.Fatalf("发布站点 %s: %v %v", name, err, p)
		}
		task, err := api.CreateWorkTaskWithResponse(ctx, pid, apigen.CreateWorkTaskRequest{Title: "验收 " + name})
		if err != nil || task.JSON201 == nil {
			t.Fatalf("创建验收任务: %v %v", err, task)
		}
		start, err := api.TransitionWorkTaskWithResponse(ctx, pid, task.JSON201.Id, apigen.TransitionWorkTaskRequest{Action: "start", ExpectedVersion: 1})
		if err != nil || start.JSON200 == nil {
			t.Fatalf("开始验收: %v %v", err, start)
		}
		return task.JSON201.Id
	}
	task := func(id uuid.UUID) apigen.WorkTaskDetail {
		t.Helper()
		res, err := api.GetWorkTaskWithResponse(ctx, pid, id)
		if err != nil || res.JSON200 == nil {
			t.Fatalf("读取验收任务: %v %v", err, res)
		}
		return *res.JSON200
	}
	check := func(id uuid.UUID, name, expected string) apigen.WorkCheck {
		t.Helper()
		d := task(id)
		res, err := api.CheckWorkSiteWithResponse(ctx, pid, id, apigen.CheckWorkSiteRequest{SiteName: name, ExpectedText: expected, ExpectedVersion: d.Task.Version})
		if err != nil || res.JSON201 == nil {
			t.Fatalf("验收 %s: %v %v", name, err, res)
		}
		return *res.JSON201
	}
	activate := func(name, content string) {
		t.Helper()
		p, err := api.GetStaticSitePublicationWithResponse(ctx, project.ID, name)
		if err != nil || p.JSON200 == nil {
			t.Fatalf("查询站点: %v %v", err, p)
		}
		updated, err := api.ActivateStaticSiteVersionWithResponse(ctx, project.ID, name, upload(name, content).String(), apigen.StaticSiteActivationRequest{ExpectedRevision: p.JSON200.Revision})
		if err != nil || updated.JSON200 == nil {
			t.Fatalf("切换版本: %v %v", err, updated)
		}
	}
	complete := func(id uuid.UUID, status int) {
		t.Helper()
		d := task(id)
		res, err := api.TransitionWorkTaskWithResponse(ctx, pid, id, apigen.TransitionWorkTaskRequest{ExpectedVersion: d.Task.Version, Action: "complete", Outcome: new("验收通过")})
		if err != nil || res.StatusCode() != status {
			t.Fatalf("提交结果: %v %v", err, res)
		}
	}
	const first = "<h1>课程目录</h1>"
	a := setup("courses", first)
	b := setup("documents", "<h1>查询文档</h1>")
	one := check(a, "courses", "课程目录")
	two := check(b, "documents", "查询文档")
	if !one.Passed || !two.Passed || one.ResponseDigest != fmt.Sprintf("%x", sha256.Sum256([]byte(first))) || one.Instance != cfg.Instance || one.SchemaVersion != migrations.Version || one.Verifier == "" || one.VersionId == uuid.Nil || one.ArtifactDigest == "" {
		t.Fatalf("初次验收依据 %+v %+v", one, two)
	}
	denied, err := outside.ListWorkChecksWithResponse(ctx, pid, nil)
	if err != nil || denied.StatusCode() != 404 {
		t.Fatalf("跨项目访问: %v %v", err, denied)
	}
	activate("courses", "<h1>课程维护中</h1>")
	changed, unchanged := task(a), task(b)
	if !slices.Equal(changed.Check.Changes, []string{"发布版本已变更"}) || len(unchanged.Check.Changes) != 0 || slices.Contains(changed.AvailableActions, "complete") {
		t.Fatalf("需要重验的范围 %+v %+v", changed.Check, unchanged.Check)
	}
	complete(a, 409)
	complete(b, 200)
	projectChecks, err := api.ListWorkChecksWithResponse(ctx, pid, nil)
	if err != nil || projectChecks.JSON200 == nil || len(projectChecks.JSON200.Checks) != 2 {
		t.Fatalf("查询验收记录: %v %v", err, projectChecks)
	}
	for _, c := range projectChecks.JSON200.Checks {
		if (c.TaskId == a) != (len(c.Changes) > 0) {
			t.Fatal("错误的验收范围", c)
		}
	}
	failed := check(a, "courses", "课程目录")
	if failed.Passed || failed.StatusCode != 200 || failed.VersionId == one.VersionId {
		t.Fatalf("页面正文错误未检出 %+v", failed)
	}
	complete(a, 409)
	activate("courses", "<h1>课程目录</h1><p>更新</p>")
	ok := check(a, "courses", "课程目录")
	if !ok.Passed || len(ok.Changes) > 0 || ok.ResponseDigest == one.ResponseDigest {
		t.Fatal(ok)
	}
	complete(a, 200)
	keep, err := api.AttachWorkResourceWithResponse(ctx, pid, a, apigen.AttachWorkResourceRequest{Kind: "file", Reference: ok.VersionId.String(), Reason: "保留验收版本"})
	if err != nil || keep.JSON201 == nil || keep.JSON201.Identity != ok.ArtifactDigest {
		t.Fatal("不能保留原验收版本", err, keep)
	}
	unrelated, err := api.AttachWorkResourceWithResponse(ctx, pid, a, apigen.AttachWorkResourceRequest{Kind: "file", Reference: two.VersionId.String(), Reason: "核对其他任务的发布版本"})
	if err != nil || unrelated.StatusCode() != 409 {
		t.Fatal("已结束任务登记了无关文件", err)
	}
	history, err := api.ListWorkChecksWithResponse(ctx, pid, &apigen.ListWorkChecksParams{TaskId: &a, Limit: new(2)})
	if err != nil || history.JSON200 == nil || len(history.JSON200.Checks) != 2 || history.JSON200.Checks[1].Id != failed.Id || history.JSON200.NextBefore == nil {
		t.Fatalf("历史记录: %v %v", err, history)
	}
	earlier, err := api.ListWorkChecksWithResponse(ctx, pid, &apigen.ListWorkChecksParams{TaskId: &a, Before: history.JSON200.NextBefore})
	if err != nil || earlier.JSON200 == nil || len(earlier.JSON200.Checks) != 1 || earlier.JSON200.Checks[0].Id != one.Id {
		t.Fatalf("初次验收记录: %v %v", err, earlier)
	}
	t.Run("keep accepted criteria during a run", func(t *testing.T) {
		cli, err := client.New(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		if err := cli.Login(ctx, emails[0], password); err != nil {
			t.Fatal(err)
		}
		next, err := cli.CreateWorkTask(ctx, project.ID, apigen.CreateWorkTaskRequest{Title: "复验课程目录"})
		if err != nil {
			t.Fatal(err)
		}
		initial := check(next.Id, "courses", "课程目录")
		if !initial.Passed {
			t.Fatal("原始验收失败")
		}
		_, err = cli.QueueWorkRun(ctx, project.ID, next.Id.String(), apigen.QueueWorkRunRequest{Agent: "inspect", ExpectedVersion: task(next.Id).Task.Version})
		if err != nil {
			t.Fatal(err)
		}
		claim, err := cli.ClaimWorkRun(ctx, project.ID, apigen.ClaimWorkRunRequest{Agent: "inspect"})
		if err != nil || claim.Run == nil || claim.Detail == nil {
			t.Fatal("未领取复验任务", err)
		}
		override := apigen.CheckWorkSiteRequest{ExpectedVersion: claim.Detail.Task.Version, SiteName: "documents", ExpectedText: "查询文档"}
		confirm := func(payload apigen.CheckWorkSiteRequest, status int) *apigen.WorkCheck {
			t.Helper()
			result, err := api.CheckWorkSiteWithResponse(ctx, pid, next.Id, payload)
			if err != nil {
				t.Fatal(err)
			}
			if result.StatusCode() != status {
				t.Fatalf("验收响应为 HTTP %d，预期 HTTP %d", result.StatusCode(), status)
			}
			if bytes.Contains(result.Body, []byte(*claim.LeaseToken)) {
				t.Fatal("验收响应泄露执行凭据")
			}
			return result.JSON201
		}
		confirm(override, 409)
		override.RunId = &claim.Run.Id
		confirm(override, 400)
		override.LeaseToken = new(uuid.NewString())
		confirm(override, 403)
		override.LeaseToken = claim.LeaseToken
		confirm(override, 409)
		if latest := task(next.Id); latest.Check.Id != initial.Id || latest.Task.Version != claim.Detail.Task.Version {
			t.Fatal("未授权提交覆盖了之前的验收条件")
		}
		verify := override
		verify.SiteName, verify.ExpectedText = initial.SiteName, initial.ExpectedText
		verified := confirm(verify, 201)
		if verified == nil || !verified.Passed || verified.Id == initial.Id {
			t.Fatal("执行端复验没有产生独立记录")
		}
		if _, err := cli.CancelWorkRun(ctx, project.ID, claim.Run.Id.String(), apigen.CancelWorkRunRequest{Reason: "改为人工验收"}); err != nil {
			t.Fatal(err)
		}
		verify.ExpectedVersion = task(next.Id).Task.Version
		confirm(verify, 409)
		override.ExpectedVersion = verify.ExpectedVersion
		override.LeaseToken = nil
		override.RunId = nil
		if manual := confirm(override, 201); manual == nil || manual.SiteName != "documents" || !manual.Passed {
			t.Fatal("取消执行后不能修改验收条件")
		}
	})
	unpublish, err := api.UnpublishStaticSiteWithResponse(ctx, project.ID, "courses")
	if err != nil || unpublish.StatusCode() != 204 {
		t.Fatalf("停止发布: %v %v", err, unpublish)
	}
	if after := task(a); !slices.Equal(after.Check.Changes, []string{"站点已停止发布"}) || after.Task.Status != "done" {
		t.Fatal("历史结果和当前有效性未分开")
	}
	t.Logf("两站点通过，替换其中一项后重验失败，切换版本后通过。原始发布 %s，未通过 %s，通过 %s", one.VersionId, failed.VersionId, ok.VersionId)
	t.Run("preview publication", func(t *testing.T) {
		cli, err := client.New(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		if err := cli.Login(ctx, emails[0], password); err != nil {
			t.Fatal(err)
		}
		const name = "deliverable"
		previous, err := cli.SitePublication(ctx, project.ID, name)
		if err != nil || previous != nil {
			t.Fatalf("初次发布前查询 %v %v", previous, err)
		}
		create := func(name, content string) apigen.StaticSiteVersion {
			t.Helper()
			v, err := cli.UploadPreview(ctx, project.ID, name, siteZIP(t, content))
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
		first := create(name, "版本 1")
		if _, err := cli.ActivatePreview(ctx, project.ID, name, first, previous); err != nil {
			t.Fatal(err)
		}
		baseline, err := cli.SitePublication(ctx, project.ID, name)
		if err != nil || baseline == nil || baseline.VersionId != first.Id {
			t.Fatal(baseline, err)
		}
		second := create(name, "版本 2")
		if _, err := cli.ActivatePreview(ctx, project.ID, name, second, baseline); err != nil {
			t.Fatal(err)
		}
		if _, err := cli.ActivatePreview(ctx, project.ID, name, first, baseline); err == nil {
			t.Fatal("接受了过期发布修订值")
		}
		active, err := cli.SitePublication(ctx, project.ID, name)
		if err != nil || active == nil || active.VersionId != second.Id {
			t.Fatal("活动版本被覆盖")
		}
		t.Run("reject aliases added after preflight", func(t *testing.T) {
			added, err := api.AddStaticSiteDomainWithResponse(ctx, project.ID, name, apigen.StaticSitePublicationRequest{Hostname: "shared.example.org"})
			if err != nil || added.JSON200 == nil {
				t.Fatal("绑定额外域名失败", err)
			}
			if _, err := cli.ActivatePreview(ctx, project.ID, name, first, active); err == nil {
				t.Fatal("预览覆盖了额外域名的页面")
			}
			if _, err := cli.PreviewPublication(ctx, project.ID, name, active.Hostname); err == nil {
				t.Fatal("执行前允许站点绑定额外域名")
			}
			current, err := cli.SitePublication(ctx, project.ID, name)
			if err != nil || current == nil || current.VersionId != second.Id || !current.Revision.Equal(active.Revision) {
				t.Fatal("拒绝预览后已发布版本或修订值发生变化", err)
			}
		})
		conflicting := create("different", "其他站点")
		if _, err := cli.ActivatePreviewAt(ctx, project.ID, "different", active.Hostname, conflicting, nil); err == nil {
			t.Fatal("已使用域名没有被拒绝")
		}
		if _, err := cli.ActivatePreviewAt(ctx, project.ID, "different", "review.example.org", conflicting, nil); err == nil {
			t.Fatal("允许在外网域名发布预览")
		}
		if current, err := cli.SitePublication(ctx, project.ID, "different"); err != nil || current != nil {
			t.Fatal("拒绝预览后站点已经发布", err)
		}
		const host = "separate.localhost"
		_, port, err := net.SplitHostPort(cfg.GatewayAddress)
		if err != nil {
			t.Fatal(err)
		}
		wantURL := "http://" + net.JoinHostPort(host, port) + "/"
		link, err := cli.ActivatePreviewAt(ctx, project.ID, "different", "SEPARATE.localhost.", conflicting, nil)
		if err != nil || link != wantURL {
			t.Fatal("预览域名未生效", link, err)
		}
		if _, err := cli.PreviewPublication(ctx, project.ID, "different", "different.localhost"); err == nil {
			t.Fatal("执行前没有检测到站点当前域名冲突")
		}
		other, err := cli.PreviewPublication(ctx, project.ID, "different", host)
		if err != nil || other == nil || other.Hostname != host || other.VersionId != conflicting.Id {
			t.Fatal("读取预览失败", other, err)
		}
		next := create("different", "变更")
		if _, err := cli.ActivatePreview(ctx, project.ID, "different", next, other); err == nil {
			t.Fatal("不允许更改其他域名的站点")
		}
		mismatch, err := api.ActivateStaticSiteVersionWithResponse(ctx, project.ID, "different", next.Id.String(), apigen.StaticSiteActivationRequest{
			ExpectedRevision: other.Revision, ExpectedSingleHostname: new("different.localhost"),
		})
		if err != nil || mismatch.StatusCode() != http.StatusConflict {
			t.Fatal("切换版本时没有拒绝域名冲突", err)
		}
		link, err = cli.ActivatePreviewAt(ctx, project.ID, "different", host, next, other)
		if err != nil || link != wantURL {
			t.Fatal("切换预览版本失败", link, err)
		}
		if _, err := cli.ActivatePreviewAt(ctx, project.ID, "different", host, conflicting, other); err == nil {
			t.Fatal("使用过期修订值覆盖了新版本")
		}
		review, err := cli.CreateWorkTask(ctx, project.ID, apigen.CreateWorkTaskRequest{Title: "核对预览域名"})
		if err != nil {
			t.Fatal(err)
		}
		verified := check(review.Id, "different", "变更")
		if !verified.Passed || verified.Host != host || verified.SiteId != next.SiteId || verified.VersionId != next.Id ||
			verified.StatusCode != http.StatusOK || verified.ArtifactDigest != next.ArtifactDigest {
			t.Fatalf("站点验收结果不符 %+v", verified)
		}
	})
}
