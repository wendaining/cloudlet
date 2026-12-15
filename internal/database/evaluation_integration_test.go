//go:build integration

package database_test

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/controlplane"
	"github.com/wendaining/cloudlet/internal/staticdeploy"
	"github.com/wendaining/cloudlet/pkg/client"
)

func TestWorkEvaluation(t *testing.T) {
	ctx := t.Context()
	db, _, _ := openIntegrationDatabase(t, ctx)
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	const pw = "work-evaluation-integration"
	users := []string{"case-owner@cloudlet.local", "case-other@cloudlet.local"}
	p, other := makeProjectOwners(t, db, users, pw)
	sites, err := staticdeploy.New(db, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer sites.Close()
	server := httptest.NewUnstartedServer(nil)
	defer server.Close()
	handler, cleanup, err := controlplane.NewHandlerWithMCP(db, sites, nil, config.Config{Instance: "cases", PublicOrigin: "http://localhost"}, slog.Default(), "http://"+server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	server.Config.Handler = handler
	server.Start()
	api, err := client.New(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Login(ctx, users[0], pw); err != nil {
		t.Fatal(err)
	}
	task, err := api.CreateWorkTask(ctx, p.ID, apigen.CreateWorkTaskRequest{Title: "生成交付页面"})
	if err != nil {
		t.Fatal(err)
	}
	entry, err := api.CreateWorkKnowledge(ctx, p.ID, apigen.CreateWorkKnowledgeRequest{Title: "交付指南", Body: "写明命令 git rev-parse HEAD"})
	if err != nil {
		t.Fatal(err)
	}
	pin := apigen.PinWorkKnowledgeRequest{EntryId: entry.Id, EntryVersion: entry.Version, ExpectedVersion: task.Version}
	ref, err := api.PinWorkKnowledge(ctx, p.ID, task.Id.String(), pin)
	if err != nil {
		t.Fatal(err)
	}
	source, err := api.GetWorkTask(ctx, p.ID, task.Id.String())
	if err != nil {
		t.Fatal(err)
	}
	_, err = api.QueueWorkRun(ctx, p.ID, task.Id.String(), apigen.QueueWorkRunRequest{Agent: "local", ExpectedVersion: source.Task.Version})
	if err != nil {
		t.Fatal(err)
	}
	claim := func(agent string) apigen.WorkClaim {
		t.Helper()
		c, err := api.ClaimWorkRun(ctx, p.ID, apigen.ClaimWorkRunRequest{Agent: agent})
		if err != nil || c.Run == nil {
			t.Fatal(agent, err)
		}
		return c
	}
	attach := func(task uuid.UUID, site, html string) apigen.WorkResource {
		t.Helper()
		version, err := api.UploadPreview(ctx, p.ID, site, siteZIP(t, html))
		if err != nil {
			t.Fatal(err)
		}
		res, err := api.AttachWorkResource(ctx, p.ID, task.String(), apigen.AttachWorkResourceRequest{Kind: "file", Reference: version.Id.String(), Reason: "核实交付物"})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	proof := func(content string) *apigen.WorkVerification {
		t.Helper()
		name := filepath.Join(t.TempDir(), "index.html")
		if err := os.WriteFile(name, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(ctx, "cat", name)
		data, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return &apigen.WorkVerification{Name: "cat", ExitCode: new(cmd.ProcessState.ExitCode()), Sha256: fmt.Sprintf("%x", sha256.Sum256(data))}
	}
	c := claim("local")
	if len(c.Detail.Knowledge) != 1 || c.Detail.Knowledge[0].Id != ref.Id {
		t.Fatal("来源任务缺少已确认的知识")
	}
	const page = "<h1>构建报告</h1>"
	file := attach(task.Id, "build", page)
	_, err = api.ReportWorkRun(ctx, p.ID, c.Run.Id.String(), apigen.ReportWorkRunRequest{Kind: "complete", Summary: "已输出静态页面", LeaseToken: c.LeaseToken, ReplayKey: uuid.New(), Verification: proof(page)})
	if err != nil {
		t.Fatal(err)
	}
	correction, err := api.AddWorkTaskActivity(ctx, p.ID, task.Id.String(), apigen.AddWorkTaskActivityRequest{Summary: "写明核对提交编号的命令 git rev-parse HEAD"})
	if err != nil {
		t.Fatal(err)
	}
	setup := apigen.CreateWorkEvaluationRequest{ResourceId: file.Id, Instruction: "补充复验方法", ExpectedText: "git rev-parse HEAD", CorrectionEventId: correction.Id}
	ev, err := api.CreateWorkEvaluation(ctx, p.ID, task.Id.String(), setup)
	if err != nil || len(ev.Trials) != 2 {
		t.Fatal(err, ev)
	}
	data, err := api.EvaluationInput(ctx, ev)
	if err != nil || string(data) != page {
		t.Fatal("起始文件错误", err)
	}
	if _, err := api.GetWorkEvaluation(ctx, other.ID, ev.Id.String()); err == nil {
		t.Fatal("跨项目读取了评测")
	}
	projectOnly, err := api.ListWorkTasks(ctx, p.ID, &apigen.ListWorkTasksParams{Trial: new(false)})
	if err != nil || len(projectOnly.Tasks) != 1 || projectOnly.Tasks[0].Id != task.Id {
		t.Fatal("对照评测挤占普通任务列表", err)
	}
	trialsOnly, err := api.ListWorkTasks(ctx, p.ID, &apigen.ListWorkTasksParams{Trial: new(true)})
	if err != nil || len(trialsOnly.Tasks) != 2 || trialsOnly.Tasks[0].Id != ev.Trials[1].TaskId {
		t.Fatal("评测列表缺失执行组", err)
	}
	for idx, tr := range ev.Trials {
		run := claim(tr.Agent)
		if len(run.Detail.Knowledge) != 0 {
			t.Fatal("领取评测任务时包含了来源任务的知识")
		}
		if run.Run.TaskId != tr.TaskId || bytes.Contains([]byte(run.Detail.Task.Description), []byte(setup.ExpectedText)) != (idx == 1) {
			t.Fatal("两组要求未隔离")
		}
		// The two approved transformations operate on separate copies of the same archive.
		folder := t.TempDir()
		path := filepath.Join(folder, "index.html")
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		input, err := os.ReadFile(path)
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(input)) != ev.InitialDigest {
			t.Fatal(err)
		}
		note := "<p>核对当前提交</p>"
		if tr.Variant == "corrected" {
			note = "<p>运行 git rev-parse HEAD</p>"
		}
		if err := os.WriteFile(path, append(input, []byte(note)...), 0600); err != nil {
			t.Fatal(err)
		}
		output, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		resource := attach(tr.TaskId, tr.Variant, string(output))
		v := proof(string(output))
		v.InitialDigest = &ev.InitialDigest
		v.OutputResourceId = &file.Id
		report := apigen.ReportWorkRunRequest{Kind: "complete", Summary: "已补充说明", LeaseToken: run.LeaseToken, ReplayKey: uuid.New(), Verification: v}
		if _, err := api.ReportWorkRun(ctx, p.ID, run.Run.Id.String(), report); err == nil {
			t.Fatal("接受了另一任务的文件")
		}
		v.OutputResourceId = &resource.Id
		v.InitialDigest = &v.Sha256
		if _, err := api.ReportWorkRun(ctx, p.ID, run.Run.Id.String(), report); err == nil {
			t.Fatal("接受了不同起始文件")
		}
		v.InitialDigest = &ev.InitialDigest
		result, err := api.ReportWorkRun(ctx, p.ID, run.Run.Id.String(), report)
		if err != nil {
			t.Fatal(err)
		}
		if (result.Kind == "complete") != (idx == 1) {
			t.Fatal(result)
		}
		detail, err := api.GetWorkTask(ctx, p.ID, tr.TaskId.String())
		if err != nil {
			t.Fatal(err)
		}
		if idx == 0 && detail.Task.Status != "closed" || idx == 1 && detail.Task.Status != "done" {
			t.Fatalf("已评测任务状态为 %s", detail.Task.Status)
		}
		if _, err := api.TransitionWorkTask(ctx, p.ID, tr.TaskId.String(), apigen.TransitionWorkTaskRequest{ExpectedVersion: detail.Task.Version, Action: "reopen"}); err == nil {
			t.Fatal("允许覆盖历史评测任务")
		}
		replay, err := api.ReportWorkRun(ctx, p.ID, run.Run.Id.String(), report)
		if err != nil || replay.Id != result.Id {
			t.Fatal("重复登记评测结果", err)
		}
	}
	loaded, err := api.GetWorkEvaluation(ctx, p.ID, ev.Id.String())
	if err != nil {
		t.Fatal(err)
	}
	if loaded.CorrectionEventId != correction.Id || loaded.Trials[0].Passed == nil || *loaded.Trials[0].Passed || loaded.Trials[1].Passed == nil || !*loaded.Trials[1].Passed || *loaded.Trials[0].OutputDigest == *loaded.Trials[1].OutputDigest {
		t.Fatal(loaded)
	}
	if _, err := api.ManageWorkResource(ctx, p.ID, file.Id.String(), apigen.ManageWorkResourceRequest{Action: "release", Reason: "检查引用保护", ExpectedVersion: file.Version + 1}); err == nil {
		t.Fatal("解除评测依赖的文件")
	}
	repeat, err := api.CreateWorkEvaluation(ctx, p.ID, task.Id.String(), setup)
	if err != nil || repeat.Id == ev.Id || repeat.InitialDigest != ev.InitialDigest || len(repeat.Trials) != 2 {
		t.Fatal("重新评测未沿用原始输入", repeat, err)
	}
	first, second := repeat.Trials[0], repeat.Trials[1]
	id := first.TaskId.String()
	queued, err := api.GetWorkTask(ctx, p.ID, id)
	if err != nil || queued.EvaluationSourceId == nil || *queued.EvaluationSourceId != task.Id || len(queued.Runs) != 1 {
		t.Fatal("无法追溯评测来源", err)
	}
	if len(queued.Knowledge) != 0 {
		t.Fatal("评测详情包含了来源任务的知识")
	}
	pin.ExpectedVersion = queued.Task.Version
	if _, err := api.PinWorkKnowledge(ctx, p.ID, id, pin); err == nil || !strings.Contains(err.Error(), "HTTP 409") {
		t.Fatal("评测任务必须拒绝额外的知识引用", err)
	}
	source, err = api.GetWorkTask(ctx, p.ID, task.Id.String())
	if err != nil || len(source.Knowledge) != 1 || source.Knowledge[0].Id != ref.Id || source.Knowledge[0].Body != entry.Body {
		t.Fatal("评测改变了来源任务的知识", err)
	}
	if _, err := api.AddWorkChecklistItem(ctx, p.ID, id, apigen.AddWorkChecklistItemRequest{Title: "另加条件"}); err == nil {
		t.Error("允许改变评测检查项")
	}
	if _, err := api.AddWorkTaskActivity(ctx, p.ID, id, apigen.AddWorkTaskActivityRequest{Summary: "向原始组追加纠正"}); err == nil {
		t.Error("允许向单组追加提示")
	}
	if _, err := api.AddWorkTaskDependency(ctx, p.ID, id, apigen.AddWorkDependencyRequest{BlockerId: task.Id}); err == nil {
		t.Error("允许改变评测依赖")
	}
	if _, err := api.CreateWorkTaskRequest(ctx, p.ID, id, apigen.CreateWorkRequestRequest{
		Kind: "question", RecipientId: task.CreatedBy, Title: "改变条件", Body: "增加额外提示", Blocking: new(true),
	}); err == nil {
		t.Error("允许在评测中插入人工答复")
	}
	if _, err := api.CancelWorkRun(ctx, p.ID, queued.Runs[0].Id.String(), apigen.CancelWorkRunRequest{Reason: "终止尚未开始的对照"}); err != nil {
		t.Fatal(err)
	}
	active := claim(second.Agent)
	if _, err := api.ReportWorkRun(ctx, p.ID, active.Run.Id.String(), apigen.ReportWorkRunRequest{
		Kind: "fail", Summary: "无法提供独立交付物", ReplayKey: uuid.New(), LeaseToken: active.LeaseToken,
	}); err != nil {
		t.Fatal(err)
	}
	aborted, err := api.GetWorkEvaluation(ctx, p.ID, repeat.Id.String())
	if err != nil || aborted.Trials[0].State != "cancelled" || aborted.Trials[1].State != "failed" {
		t.Fatal("中止原因错误", aborted, err)
	}
	for _, tr := range aborted.Trials {
		detail, err := api.GetWorkTask(ctx, p.ID, tr.TaskId.String())
		if err != nil || detail.Task.Status != "closed" || detail.Task.ClosedReason == "" || tr.Passed != nil || tr.OutputDigest != nil {
			t.Errorf("中止的评测应关闭且不计分: %s %s %v", tr.State, detail.Task.Status, err)
		}
	}
}
