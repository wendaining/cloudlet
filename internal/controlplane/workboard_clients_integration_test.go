//go:build integration

package controlplane_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/mcpserver"
)

func boardCommand(t *testing.T, b *boardTest) func(...string) *exec.Cmd {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "cloudlet")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "../../cmd/cloudlet").CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v %s", err, out)
	}
	origin, err := url.Parse(b.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	cookies := b.owner.Jar.Cookies(origin)
	if len(cookies) != 1 {
		t.Fatal("缺少登录会话")
	}
	return func(args ...string) *exec.Cmd {
		t.Helper()
		params := []string{args[0], "--project", b.project.String(), "--endpoint", b.server.URL}
		cmd := exec.CommandContext(t.Context(), binary, append(params, args[1:]...)...)
		cmd.Env = append(os.Environ(), "CLOUDLET_COOKIE="+cookies[0].String())
		return cmd
	}
}
func boardCLI(t *testing.T, b *boardTest) func(any, ...string) {
	t.Helper()
	build := boardCommand(t, b)
	return func(dest any, args ...string) {
		t.Helper()
		cmd := build(append(args, "--output", "json")...)
		data, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("cloudlet %v: %v %s", args, err, data)
		}
		if err := json.Unmarshal(data, dest); err != nil {
			t.Fatalf("解析 cloudlet %v: %v %s", args, err, data)
		}
	}
}

func boardMCP(t *testing.T, b *boardTest, caller *http.Client) func(string, map[string]any, any) {
	t.Helper()
	handler, err := mcpserver.NewHandler(b.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := mcp.NewClient(&mcp.Implementation{Name: "cloudlet-workboard-test", Version: "1.0.0"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: server.URL, HTTPClient: caller, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := session.Close(); err != nil {
			t.Error(err)
		}
	})
	return func(name string, args map[string]any, dest any) {
		t.Helper()
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("MCP %s: %v", name, err)
		}
		if dest == nil {
			if !result.IsError {
				t.Fatalf("未授权的 MCP %s 操作成功", name)
			}
			return
		}
		if result.IsError {
			t.Fatalf("MCP %s: %v", name, result.Content)
		}
		data, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, dest); err != nil {
			t.Fatalf("解码 %s: %s %v", name, data, err)
		}
	}
}

func TestWorkboardClients(t *testing.T) {
	b := newBoardTest(t)
	cli := boardCLI(t, b)
	owner := boardMCP(t, b, b.owner)
	viewer := boardMCP(t, b, b.viewer)
	var task apigen.WorkTask
	owner("create_task", map[string]any{"project_id": b.project, "owner_id": b.ownerID, "title": "检查首页", "next_step": "核对页面标题"}, &task)
	if task.OwnerId == nil || *task.OwnerId != b.ownerID || task.Version != 1 {
		t.Fatalf("MCP task %+v", task)
	}
	viewer("create_task", map[string]any{"project_id": b.project, "title": "只读用户"}, nil)
	var item apigen.WorkChecklistItem
	cli(&item, "tasks", "checklist", "add", task.Id.String(), "核对页面标题")
	cli(&item, "tasks", "checklist", "set", task.Id.String(), item.Id.String(), "--completed")
	if item.CompletedAt == nil {
		t.Fatal("CLI 未完成检查")
	}
	owner("transition_task", map[string]any{"project_id": b.project, "task_id": task.Id, "action": "start", "expected_version": task.Version}, &task)
	var request apigen.WorkRequest
	owner("request_decision", map[string]any{"project_id": b.project, "task_id": task.Id, "title": "核对结果", "body": "是否发布", "recipient_id": b.viewerID, "kind": "decision", "blocking": true}, &request)
	var inbox apigen.WorkInbox
	viewer("list_inbox", map[string]any{}, &inbox)
	if len(inbox.Requests) != 1 || inbox.Requests[0].Request.Id != request.Id {
		t.Fatal(inbox)
	}
	viewer("answer_request", map[string]any{"project_id": b.project, "request_id": request.Id, "answer": "发布预览"}, &request)
	var detail apigen.WorkTaskDetail
	cli(&detail, "tasks", "get", task.Id.String())
	if detail.Task.Status != "ready" || detail.Requests[0].Answer != "发布预览" {
		t.Fatalf("未读取决策 %+v", detail)
	}
	var goal apigen.WorkGoal
	cli(&goal, "goals", "create", "--title", "检查首页")
	var receipt struct {
		Updated bool `json:"updated"`
	}
	owner("link_goal_task", map[string]any{"project_id": b.project, "goal_id": goal.Id, "task_id": task.Id}, &receipt)
	if !receipt.Updated {
		t.Fatal("未关联目标")
	}
	var entry apigen.WorkKnowledgeEntry
	owner("create_knowledge", map[string]any{"project_id": b.project, "title": "首页检查", "body": "使用浏览器读取标题", "source_task_id": task.Id}, &entry)
	var knowledge apigen.WorkKnowledgePage
	cli(&knowledge, "knowledge", "list")
	if len(knowledge.Entries) != 1 || knowledge.Entries[0].Id != entry.Id {
		t.Fatal("知识条目不可见")
	}
}
