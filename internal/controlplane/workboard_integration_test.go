//go:build integration

package controlplane_test

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/controlplane"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/workboard"
)

type boardTest struct {
	store                   *database.Store
	project                 uuid.UUID
	ownerID, viewerID       uuid.UUID
	owner, viewer, outsider *http.Client
	server                  *httptest.Server
	base                    string
}

func newBoardTest(t *testing.T) *boardTest {
	t.Helper()
	ctx := t.Context()
	store := newProjectTestStore(t, ctx)
	const password = "workboard-integration-password"
	user := func(email string) uuid.UUID {
		t.Helper()
		if err := store.SeedUser(ctx, email, password); err != nil {
			t.Fatal(err)
		}
		u, err := store.Authenticate(ctx, email, password)
		if err != nil {
			t.Fatal(err)
		}
		return uuid.MustParse(u.ID)
	}
	const owner = "owner@board.local"
	const viewer = "viewer@board.local"
	const outsider = "outsider@board.local"
	uid, vid := user(owner), user(viewer)
	user(outsider)
	project := createProject(t, ctx, store, uid.String(), "验收项目")
	if err := store.UpsertProjectMember(ctx, project.String(), vid.String(), "viewer"); err != nil {
		t.Fatal(err)
	}
	handler, cleanup := controlplane.NewHandler(store, config.Config{Instance: "integration", PublicOrigin: "http://localhost", SiteStorageDirectory: t.TempDir()}, slog.Default())
	t.Cleanup(cleanup)
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return &boardTest{store: store, project: project, ownerID: uid, viewerID: vid, owner: login(t, server, owner, password), viewer: login(t, server, viewer, password), outsider: login(t, server, outsider, password), server: server, base: server.URL + "/api/v1/projects/" + project.String()}
}

func (b *boardTest) create(t *testing.T, title string) apigen.WorkTask {
	t.Helper()
	var task apigen.WorkTask
	requestJSON(t, b.owner, "POST", b.base+"/tasks", map[string]any{"title": title, "owner_id": b.ownerID, "tags": []string{"部署", "部署", "HTTP"}}, 201, &task)
	if task.Id == uuid.Nil || task.Version != 1 || !slices.Equal(task.Tags, []string{"部署", "HTTP"}) {
		t.Fatalf("创建任务 %+v", task)
	}
	return task
}

func (b *boardTest) detail(t *testing.T, id uuid.UUID) apigen.WorkTaskDetail {
	t.Helper()
	var detail apigen.WorkTaskDetail
	requestJSON(t, b.owner, "GET", b.base+"/tasks/"+id.String(), nil, 200, &detail)
	if detail.Task.Id != id || len(detail.Activity) == 0 {
		t.Fatalf("缺少活动记录或操作者 %+v", detail)
	}
	for _, event := range detail.Activity {
		if event.ActorId != nil && event.ActorEmail == nil {
			t.Fatalf("活动 %d 缺少操作者邮箱", event.Id)
		}
		if event.ActorId == nil && event.Kind != "wake" && event.Kind != "run_interrupted" {
			t.Fatalf("活动 %d 缺少操作者", event.Id)
		}
	}
	return detail
}

func (b *boardTest) transition(t *testing.T, task apigen.WorkTask, action string, fields map[string]any, status int) apigen.WorkTask {
	t.Helper()
	body := map[string]any{"action": action, "expected_version": task.Version}
	for k, v := range fields {
		body[k] = v
	}
	var result apigen.WorkTask
	requestJSON(t, b.owner, "POST", b.base+"/tasks/"+task.Id.String()+"/transitions", body, status, &result)
	return result
}

func TestWorkboard(t *testing.T) {
	b := newBoardTest(t)
	t.Run("access", func(t *testing.T) {
		path := b.base + "/tasks"
		requestJSON(t, http.DefaultClient, "GET", path, nil, 401, nil)
		requestJSON(t, b.outsider, "GET", path, nil, 404, nil)
		requestJSON(t, b.viewer, "POST", path, map[string]string{"title": "验收"}, 403, nil)
		requestJSON(t, b.owner, "POST", path, map[string]string{"title": "  "}, 400, nil)
		requestJSON(t, b.owner, "POST", path, map[string]string{"title": "检查", "unknown": "x"}, 400, nil)
		requestJSON(t, b.owner, "GET", path+"?limit=101", nil, 400, nil)
		task := b.create(t, "检查 100% 完整性")
		var page apigen.WorkTaskPage
		requestJSON(t, b.owner, "GET", path+"?tag=HTTP&q=100%25&mine=true", nil, 200, &page)
		if len(page.Tasks) != 1 || page.Tasks[0].Id != task.Id {
			t.Fatalf("任务筛选 %+v", page)
		}
		other := createProject(t, t.Context(), b.store, b.ownerID.String(), "隔离项目")
		requestJSON(t, b.owner, "GET", b.server.URL+"/api/v1/projects/"+other.String()+"/tasks/"+task.Id.String(), nil, 404, nil)
		var viewer apigen.WorkTaskDetail
		requestJSON(t, b.viewer, "GET", path+"/"+task.Id.String(), nil, 200, &viewer)
		if len(viewer.AvailableActions) != 0 {
			t.Fatal(viewer.AvailableActions)
		}
		var updated apigen.WorkTask
		requestJSON(t, b.owner, "PATCH", path+"/"+task.Id.String(), map[string]any{"tags": []string{}, "expected_version": 1}, 200, &updated)
		if updated.Version != 2 || updated.Tags == nil || len(updated.Tags) > 0 {
			t.Fatalf("标签 %+v", updated)
		}
		b.transition(t, task, "start", nil, 409)
		if b.detail(t, task.Id).Task.Status != "ready" {
			t.Fatal("旧版本修改了任务")
		}
	})
	t.Run("concurrent numbers", func(t *testing.T) {
		board, err := workboard.NewStore(b.store.DB, "integration")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		project := createProject(t, ctx, b.store, b.ownerID.String(), "并发编号")
		const n = 12
		type outcome struct {
			task workboard.Task
			err  error
		}
		results := make(chan outcome, n)
		for i := range n {
			go func() {
				task, err := board.CreateTask(ctx, project, b.ownerID, workboard.CreateTaskInput{Title: fmt.Sprint("编译 ", i)})
				results <- outcome{task, err}
			}()
		}
		seen := map[int64]bool{}
		for range n {
			r := <-results
			if r.err != nil {
				t.Error(r.err)
				continue
			}
			if r.task.Number < 1 || r.task.Number > n || seen[r.task.Number] {
				t.Errorf("任务编号 %d", r.task.Number)
			}
			seen[r.task.Number] = true
		}
	})
	t.Run("dependencies and checklist", func(t *testing.T) {
		first := b.create(t, "核对原始版本")
		second := b.create(t, "验证变更")
		path := b.base + "/tasks/" + second.Id.String()
		requestJSON(t, b.owner, "POST", path+"/dependencies", map[string]any{"blocker_id": first.Id}, 201, nil)
		requestJSON(t, b.owner, "POST", b.base+"/tasks/"+first.Id.String()+"/dependencies", map[string]any{"blocker_id": second.Id}, 409, nil)
		blocked := b.detail(t, second.Id)
		if blocked.Task.Status != "waiting" || len(blocked.Dependencies) != 1 || slices.Contains(blocked.AvailableActions, "resume") {
			t.Fatalf("依赖未生效 %+v", blocked)
		}
		b.transition(t, blocked.Task, "resume", nil, 409)
		started := b.transition(t, first, "start", nil, 200)
		var item apigen.WorkChecklistItem
		checks := b.base + "/tasks/" + first.Id.String() + "/checklist"
		requestJSON(t, b.owner, "POST", checks, map[string]string{"title": "读取版本"}, 201, &item)
		done := map[string]any{"outcome": "确认版本"}
		b.transition(t, started, "complete", done, 409)
		requestJSON(t, b.owner, "PATCH", checks+"/"+item.Id.String(), map[string]bool{"completed": true}, 200, &item)
		if item.CompletedAt == nil || item.CompletedBy == nil || *item.CompletedBy != b.ownerID {
			t.Fatal(item)
		}
		b.transition(t, b.detail(t, first.Id).Task, "complete", done, 200)
		ready := b.detail(t, second.Id)
		if ready.Task.Status != "ready" || ready.Activity[0].Kind != "unblocked" {
			t.Fatalf("未恢复下游任务 %+v", ready)
		}
	})
	t.Run("inbox decisions", func(t *testing.T) {
		task := b.create(t, "决定交付范围")
		req := func() string {
			var r apigen.WorkRequest
			requestJSON(t, b.owner, "POST", b.base+"/tasks/"+task.Id.String()+"/requests", map[string]any{"recipient_id": b.viewerID, "blocking": true, "kind": "decision", "title": "发布范围", "body": "选择环境", "options": []string{"预览", "公开"}}, 201, &r)
			return b.base + "/requests/" + r.Id.String() + "/answer"
		}
		a, c := req(), req()
		var inbox apigen.WorkInbox
		requestJSON(t, b.viewer, "GET", b.server.URL+"/api/v1/inbox", nil, 200, &inbox)
		if len(inbox.Requests) != 2 || inbox.Requests[0].Request.Options[0] != "预览" {
			t.Fatalf("收件箱 %+v", inbox)
		}
		answer := map[string]string{"answer": "预览"}
		requestJSON(t, b.owner, "POST", a, answer, 403, nil)
		requestJSON(t, b.viewer, "POST", a, answer, 200, nil)
		requestJSON(t, b.viewer, "POST", a, answer, 200, nil)
		requestJSON(t, b.viewer, "POST", a, map[string]string{"answer": "公开"}, 409, nil)
		if b.detail(t, task.Id).Task.Status != "human_review" {
			t.Fatal("仍有未答复的请求")
		}
		requestJSON(t, b.viewer, "POST", c, answer, 200, nil)
		if b.detail(t, task.Id).Task.Status != "ready" {
			t.Fatal("决策完成后未恢复任务")
		}
	})
	t.Run("goals and knowledge", func(t *testing.T) {
		var goal apigen.WorkGoal
		requestJSON(t, b.owner, "POST", b.base+"/goals", map[string]any{"title": "发布页面", "tags": []string{"交付"}}, 201, &goal)
		task := b.create(t, "验证发布")
		path := b.base + "/goals/" + goal.Id.String()
		requestJSON(t, b.owner, "POST", path+"/tasks", map[string]any{"task_id": task.Id}, 204, nil)
		started := b.transition(t, task, "start", nil, 200)
		b.transition(t, started, "complete", map[string]any{"outcome": "浏览器验证通过"}, 200)
		requestJSON(t, b.owner, "POST", path+"/reviews", map[string]string{"summary": "检查网页", "assessment": "on_track"}, 201, nil)
		var detail apigen.WorkGoalDetail
		requestJSON(t, b.owner, "GET", path, nil, 200, &detail)
		if detail.Goal.CompletedTaskCount != 1 || len(detail.Tasks) != 1 || len(detail.Reviews) != 1 {
			t.Fatalf("目标 %+v", detail)
		}
		var inbox apigen.WorkInbox
		requestJSON(t, b.owner, "GET", b.server.URL+"/api/v1/inbox", nil, 200, &inbox)
		if len(inbox.Goals) != 1 || inbox.Goals[0].TaskCount != 1 || inbox.Goals[0].Tags[0] != "交付" {
			t.Fatalf("目标进度 %+v", inbox.Goals)
		}
		var entry apigen.WorkKnowledgeEntry
		requestJSON(t, b.owner, "POST", b.base+"/knowledge", map[string]any{"title": "验收方法", "body": "打开网页核实版本", "tags": []string{"方法"}, "source_task_id": task.Id}, 201, &entry)
		var page apigen.WorkKnowledgePage
		requestJSON(t, b.viewer, "GET", b.base+"/knowledge?tag=方法", nil, 200, &page)
		if len(page.Entries) != 1 || page.Entries[0].SourceTaskId == nil || *page.Entries[0].SourceTaskId != task.Id {
			t.Fatal(page)
		}
		changes := map[string]any{"expected_version": entry.Version, "archived": true}
		requestJSON(t, b.owner, "PATCH", b.base+"/knowledge/"+entry.Id.String(), changes, 200, nil)
		requestJSON(t, b.owner, "PATCH", b.base+"/knowledge/"+entry.Id.String(), changes, 409, nil)
		requestJSON(t, b.owner, "GET", b.base+"/knowledge", nil, 200, &page)
		if len(page.Entries) != 0 {
			t.Fatal("已归档知识仍然出现在搜索结果中")
		}
	})
}

func TestWorkReviewAndWait(t *testing.T) {
	b := newBoardTest(t)
	task := b.create(t, "复查交付")
	inProgress := b.transition(t, task, "start", nil, 200)
	b.transition(t, inProgress, "submit_review", map[string]any{"reviewer_id": b.viewerID, "note": "核实交付版本"}, 200)
	d := b.detail(t, task.Id)
	if d.Task.Status != "human_review" || len(d.Requests) != 1 || d.Requests[0].Kind != "review" || d.Requests[0].RecipientId != b.viewerID {
		t.Fatalf("评审未送达 %+v", d.Requests)
	}
	b.transition(t, d.Task, "park", map[string]any{"waiting_reason": "稍后检查"}, 409)
	requestJSON(t, b.viewer, "POST", b.base+"/requests/"+d.Requests[0].Id.String()+"/answer", map[string]string{"answer": "需要重新验收"}, 200, nil)
	ready := b.detail(t, task.Id).Task
	if ready.Status != "ready" {
		t.Fatal(ready)
	}
	waiting := b.transition(t, ready, "wait", map[string]any{"waiting_reason": "等待设备"}, 200)
	var ask apigen.WorkRequest
	requestJSON(t, b.owner, "POST", b.base+"/tasks/"+task.Id.String()+"/requests", map[string]any{"recipient_id": b.viewerID, "blocking": true, "kind": "question", "title": "确认设备", "body": "型号是什么"}, 201, &ask)
	requestJSON(t, b.viewer, "POST", b.base+"/requests/"+ask.Id.String()+"/answer", map[string]string{"answer": "需借用"}, 200, nil)
	after := b.detail(t, task.Id).Task
	if after.Status != "waiting" || after.WaitingReason != waiting.WaitingReason {
		t.Fatal("人工等待被清除", after)
	}
}
