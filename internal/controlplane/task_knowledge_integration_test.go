//go:build integration

package controlplane_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
)

func TestTaskKnowledgeReferences(t *testing.T) {
	b := newBoardTest(t)
	source := b.create(t, "发布报告")
	task := b.create(t, "继续检查报告")
	other := b.create(t, "独立任务")
	pinURL := b.base + "/tasks/" + task.Id.String() + "/knowledge"
	entryURL := b.base + "/knowledge"
	create := func(url, title, body string) apigen.WorkKnowledgeEntry {
		t.Helper()
		var entry apigen.WorkKnowledgeEntry
		input := map[string]any{"title": title, "body": body}
		if url == entryURL {
			input["source_task_id"] = source.Id
		}
		requestJSON(t, b.owner, http.MethodPost, url, input, 201, &entry)
		return entry
	}
	entry := create(entryURL, "复验办法", "核对完整 Git 提交编号")
	foreign := createProject(t, t.Context(), b.store, b.ownerID.String(), "独立项目")
	cross := create(b.server.URL+"/api/v1/projects/"+foreign.String()+"/knowledge", "另一项目", "项目私有记录")
	params := func(id uuid.UUID, version, expected int) map[string]any {
		return map[string]any{"entry_id": id, "entry_version": version, "expected_version": expected}
	}
	requestJSON(t, b.owner, "POST", pinURL, params(cross.Id, cross.Version, task.Version), 404, nil)
	requestJSON(t, b.viewer, "POST", pinURL, params(entry.Id, 1, task.Version), 403, nil)
	requestJSON(t, b.outsider, "POST", pinURL, params(entry.Id, 1, task.Version), 404, nil)
	requestJSON(t, b.owner, "POST", pinURL, params(entry.Id, 1, task.Version+1), 409, nil)
	requestJSON(t, b.owner, "POST", pinURL, params(entry.Id, 2, task.Version), 409, nil)
	if got := b.detail(t, task.Id); got.Task.Version != task.Version || len(got.Activity) != 1 {
		t.Fatal("被拒绝的请求改变了任务")
	}
	var pinned apigen.WorkKnowledgeReference
	requestJSON(t, b.owner, "POST", pinURL, params(entry.Id, 1, task.Version), 201, &pinned)
	if pinned.Id == uuid.Nil || pinned.EntryId != entry.Id || pinned.EntryVersion != entry.Version || pinned.Body != entry.Body || pinned.SourceTaskId == nil || *pinned.SourceTaskId != source.Id {
		t.Fatal("引用内容或来源不符")
	}
	current := b.detail(t, task.Id)
	if current.Task.Version != task.Version+1 || len(current.Knowledge) != 1 || current.Knowledge[0].Id != pinned.Id {
		t.Fatal("引用后未更新任务")
	}
	removeURL := func(version int) string { return fmt.Sprintf("%s/%s?expected_version=%d", pinURL, pinned.Id, version) }
	requestJSON(t, b.owner, "DELETE", fmt.Sprintf("%s/tasks/%s/knowledge/%s?expected_version=%d", b.base, other.Id, pinned.Id, other.Version), nil, 404, nil)
	requestJSON(t, b.owner, "POST", pinURL, params(entry.Id, 1, current.Task.Version), 409, nil)
	var changed apigen.WorkKnowledgeEntry
	requestJSON(t, b.owner, "PATCH", entryURL+"/"+entry.Id.String(), map[string]any{"expected_version": 1, "body": "使用其他验收方法", "title": "新版说明", "archived": true}, 200, &changed)
	requestJSON(t, b.owner, "POST", b.base+"/tasks/"+other.Id.String()+"/knowledge", params(entry.Id, changed.Version, other.Version), 409, nil)
	var view apigen.WorkTaskDetail
	requestJSON(t, b.viewer, "GET", b.base+"/tasks/"+task.Id.String(), nil, 200, &view)
	if len(view.Knowledge) != 1 || view.Knowledge[0].Title != entry.Title || view.Knowledge[0].Body != entry.Body || view.Knowledge[0].EntryVersion != 1 {
		t.Fatal("归档改变了已保存的引用")
	}
	b.queue(t, current.Task, 0)
	requestJSON(t, b.owner, "DELETE", removeURL(b.detail(t, task.Id).Task.Version), nil, 409, nil)
	c := b.claim(t, true)
	if c.Run.TaskId != task.Id || len(c.Detail.Knowledge) != 1 || c.Detail.Knowledge[0].Body != entry.Body || c.Detail.Knowledge[0].EntryVersion != 1 {
		t.Fatal("领取的任务或知识版本不符")
	}
	requestJSON(t, b.owner, "DELETE", removeURL(c.Detail.Task.Version), nil, 409, nil)
	requestJSON(t, b.owner, "POST", b.base+"/runs/"+c.Run.Id.String()+"/cancel", map[string]string{"reason": "检查撤回"}, 200, nil)
	current = b.detail(t, task.Id)
	requestJSON(t, b.viewer, "DELETE", removeURL(current.Task.Version), nil, 403, nil)
	requestJSON(t, b.owner, "DELETE", removeURL(current.Task.Version-1), nil, 409, nil)
	requestJSON(t, b.owner, "DELETE", removeURL(current.Task.Version), nil, 204, nil)
	if got := b.detail(t, task.Id); got.Task.Version != current.Task.Version+1 || len(got.Knowledge) != 0 || !strings.Contains(got.Activity[0].Summary, entry.Title) {
		t.Fatal("没有登记移除操作")
	}
	b.queue(t, b.detail(t, task.Id).Task, 0)
	if latest := b.claim(t, true); len(latest.Detail.Knowledge) != 0 {
		t.Fatal("移除后仍向下一轮发送知识")
	}
	oversized := create(entryURL, "长记录", strings.Repeat("校", 16000))
	requestJSON(t, b.owner, "POST", b.base+"/tasks/"+other.Id.String()+"/knowledge", params(oversized.Id, oversized.Version, other.Version), 400, nil)
	if got := b.detail(t, other.Id); len(got.Knowledge) != 0 || got.Task.Version != other.Version {
		t.Fatal("提交超出预算时更改了任务")
	}
}

func TestTaskKnowledgeClients(t *testing.T) {
	b := newBoardTest(t)
	cli := boardCLI(t, b)
	owner := boardMCP(t, b, b.owner)
	viewer := boardMCP(t, b, b.viewer)
	task := b.create(t, "检查知识来源")
	var entry apigen.WorkKnowledgeEntry
	cli(&entry, "knowledge", "create", "--title", "检查清单", "--body", "核对提交标题")
	pin := map[string]any{"project_id": b.project, "task_id": task.Id, "entry_id": entry.Id, "expected_version": 1, "entry_version": 1}
	viewer("pin_task_knowledge", pin, nil)
	var ref apigen.WorkKnowledgeReference
	owner("pin_task_knowledge", pin, &ref)
	var detail apigen.WorkTaskDetail
	cli(&detail, "tasks", "get", task.Id.String())
	if len(detail.Knowledge) != 1 || detail.Knowledge[0].Id != ref.Id || ref.Body != entry.Body {
		t.Fatal("MCP 引用不能在 CLI 读取")
	}
	var removed map[string]string
	cli(&removed, "tasks", "knowledge", "unpin", task.Id.String(), ref.Id.String(), "--expected-version", "2")
	if removed["removed"] != ref.Id.String() {
		t.Fatal("错误的撤回编号")
	}
	var second apigen.WorkKnowledgeReference
	cli(&second, "tasks", "knowledge", "pin", task.Id.String(), entry.Id.String(), "--expected-version", "3", "--entry-version", "1")
	if second.Id == ref.Id || second.Body != entry.Body {
		t.Fatal("重新引用未建立独立编号")
	}
	unpin := map[string]any{"project_id": b.project, "task_id": task.Id, "reference_id": second.Id, "expected_version": 4}
	viewer("unpin_task_knowledge", unpin, nil)
	var receipt struct {
		Updated bool `json:"updated"`
	}
	owner("unpin_task_knowledge", unpin, &receipt)
	if !receipt.Updated || len(b.detail(t, task.Id).Knowledge) != 0 {
		t.Fatal("MCP 未移除引用")
	}
}

func TestTaskKnowledgeConcurrentWriters(t *testing.T) {
	b := newBoardTest(t)
	ctx := t.Context()
	if err := b.store.UpsertProjectMember(ctx, b.project.String(), b.viewerID.String(), "developer"); err != nil {
		t.Fatal(err)
	}
	task := b.create(t, "确认发布规则")
	type result struct {
		response *apigen.PinWorkKnowledgeResponse
		err      error
	}
	pending := make(chan result, 2)
	start := make(chan struct{})
	for idx, session := range []*http.Client{b.owner, b.viewer} {
		api, err := apigen.NewClientWithResponses(b.server.URL, apigen.WithHTTPClient(session))
		if err != nil {
			t.Fatal(err)
		}
		var entry apigen.WorkKnowledgeEntry
		requestJSON(t, session, "POST", b.base+"/knowledge", map[string]string{"title": "发布规则", "body": []string{"输出完整提交编号", "使用短编号"}[idx]}, 201, &entry)
		go func() {
			select {
			case <-start:
			case <-ctx.Done():
				return
			}
			response, err := api.PinWorkKnowledgeWithResponse(ctx, b.project, task.Id, apigen.PinWorkKnowledgeRequest{EntryId: entry.Id, EntryVersion: entry.Version, ExpectedVersion: task.Version})
			pending <- result{response, err}
		}()
	}
	close(start)
	var created *apigen.WorkKnowledgeReference
	conflicts := 0
	for range 2 {
		r := <-pending
		if r.err != nil {
			t.Fatal(r.err)
		}
		switch r.response.StatusCode() {
		case http.StatusCreated:
			created = r.response.JSON201
		case http.StatusConflict:
			conflicts++
		default:
			t.Fatalf("提交引用收到 HTTP %d", r.response.StatusCode())
		}
	}
	d := b.detail(t, task.Id)
	if conflicts != 1 || created == nil || len(d.Knowledge) != 1 || d.Knowledge[0].Id != created.Id || d.Task.Version != task.Version+1 || len(d.Activity) != 2 {
		t.Fatal("同一个任务版本应当只允许一个写入成功")
	}
	closed := b.transition(t, d.Task, "close", map[string]any{"closed_reason": "交付取消"}, 200)
	remove := fmt.Sprintf("%s/tasks/%s/knowledge/%s?expected_version=%d", b.base, task.Id, created.Id, closed.Version)
	requestJSON(t, b.viewer, "DELETE", remove, nil, 409, nil)
	if got := b.detail(t, task.Id); len(got.Knowledge) != 1 || got.Task.Version != closed.Version {
		t.Fatal("已关闭的任务应保留引用")
	}
}
