package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/wendaining/cloudlet/internal/apigen"
)

// Each application server is local to one parent run. Only typed, public
// events are forwarded. Raw model events, shell output and tool arguments
// stay with Codex.
type rpcPacket struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int
		Message string
	} `json:"error"`
}
type itemUpdate struct {
	ThreadID string
	Item     struct {
		Type, ID, AgentThreadID, AgentPath, Kind, Tool, Status, Text, Prompt string
		ReceiverThreadIDs                                                    []string
		ExitCode                                                             *int
		Changes                                                              []struct{ Path string }
		CommandActions                                                       []struct{ Type string }
	}
}
type eventSink func(apigen.WorkspaceEvent) error
type object = map[string]any

var sensitiveText = regexp.MustCompile(`(?i)(bearer\s+\S+|sk-[[:alnum:]_-]{12,}|(token|password|authorization|api[_-]?key|secret)\s*[:=]\s*[^\s,]+|-----BEGIN [^-]*PRIVATE KEY-----)`)

func publicText(text string, limit int) string {
	text = sensitiveText.ReplaceAllString(text, "[已隐藏]")
	if len(text) <= limit {
		return text
	}
	for !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit] + "…"
}
func itemEvent(n itemUpdate, root, main string, names map[string]string, dir string) (apigen.WorkspaceEvent, bool) {
	item := n.Item
	who := names[n.ThreadID]
	if who == "" {
		return apigen.WorkspaceEvent{}, false
	}
	e := apigen.WorkspaceEvent{Thread: who, Parent: main}
	if who == main && main == "main" {
		e.Parent = ""
	}
	switch item.Type {
	case "subAgentActivity":
		if item.Kind == "started" {
			name := item.AgentPath
			if name == "" {
				name = item.AgentThreadID
			}
			names[item.AgentThreadID] = name
		}
		target := names[item.AgentThreadID]
		if target == "" {
			return e, false
		}
		e.Target = target
		switch item.Kind {
		case "started":
			e.Kind, e.Summary = "started", "委派子任务"
		case "interacted":
			e.Kind, e.Summary = "message", "交换消息"
		case "interrupted":
			e.Kind, e.Summary = "failed", "子任务中断"
		case "completed":
			e.Kind, e.Summary = "completed", "子任务结束"
		default:
			return e, false
		}
	case "collabAgentToolCall":
		e.Kind, e.Summary = "message", item.Tool+" · "+item.Status
		if item.Tool == "wait" {
			e.Kind = "waiting"
		}
		for _, id := range item.ReceiverThreadIDs {
			if target := names[id]; target != "" {
				e.Target += target + " "
			}
		}
		e.Target = strings.TrimSpace(e.Target)
		e.Detail = publicText(item.Prompt, 12000)
	case "agentMessage":
		if n.ThreadID == root && main == "main" {
			return e, false
		}
		e.Kind, e.Summary, e.Detail = "reply", "工作回复", publicText(item.Text, 18000)
	case "commandExecution":
		e.Kind = "tool"
		e.Summary = "执行命令"
		if item.ExitCode != nil {
			e.Summary += fmt.Sprintf("，退出码 %d", *item.ExitCode)
		}
		for _, a := range item.CommandActions {
			if a.Type != "" && a.Type != "unknown" {
				e.Detail += a.Type + " "
			}
		}
	case "fileChange":
		e.Kind, e.Summary = "changes", "文件修改 · "+item.Status
		for _, a := range item.Changes {
			name := a.Path
			if filepath.IsAbs(name) {
				rel, err := filepath.Rel(dir, name)
				if err != nil || !filepath.IsLocal(rel) {
					continue
				}
				name = rel
			}
			if filepath.IsLocal(name) {
				e.Detail += name + "\n"
			}
		}
	case "mcpToolCall", "dynamicToolCall", "webSearch":
		e.Kind, e.Summary = "tool", item.Type+" "+item.Tool+" "+item.Status
	default:
		return e, false
	}
	e.Summary = publicText(e.Summary, 450)
	e.Detail = publicText(strings.TrimSpace(e.Detail), 22000)
	return e, true
}

func (p programs) appCommand(ctx context.Context) (*exec.Cmd, error) {
	if p.container != "" {
		return p.sandboxCommand(ctx, []string{"codex", "app-server", "--stdio"})
	}
	return command(ctx, p.directory, []string{p.codex, "app-server", "--stdio"}), nil
}

func (p programs) appTurn(ctx context.Context, prompt []byte, name string, team *localTeam) (out result, err error) {
	cmd, err := p.appCommand(ctx)
	if err != nil {
		return out, err
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return out, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return out, err
	}
	var diagnostic excerpt
	cmd.Stderr = &diagnostic
	if err := cmd.Start(); err != nil {
		return out, err
	}
	defer func() {
		closeErr := in.Close()
		if err != nil {
			if killErr := cmd.Cancel(); killErr != nil && !errors.Is(killErr, os.ErrProcessDone) {
				err = errors.Join(err, killErr)
			}
		}
		waitErr := cmd.Wait()
		if err == nil {
			err = errors.Join(closeErr, waitErr)
		}
	}()
	encoder := json.NewEncoder(in)
	decoder := json.NewDecoder(stdout)
	send := func(id int, method string, params any) error {
		packet := object{"method": method, "params": params}
		if id != 0 {
			packet["id"] = id
		}
		return encoder.Encode(packet)
	}
	if err := send(1, "initialize", object{"clientInfo": object{"name": "cloudlet", "title": "Cloudlet", "version": "1.0.0"}, "capabilities": object{"experimentalApi": true}}); err != nil {
		return out, err
	}
	var root, final string
	names := map[string]string{}
	for {
		var packet rpcPacket
		if err := decoder.Decode(&packet); err != nil {
			if errors.Is(err, io.EOF) {
				return out, fmt.Errorf("Codex 在返回结果之前退出: %w", err)
			}
			return out, fmt.Errorf("读取 Codex 事件: %w", err)
		}
		if packet.Error != nil {
			return out, fmt.Errorf("Codex 请求 %s (%d): %s", packet.ID, packet.Error.Code, publicText(packet.Error.Message, 500))
		}
		if packet.Method == "" {
			switch string(packet.ID) {
			case "1":
				if err := send(0, "initialized", object{}); err != nil {
					return out, err
				}
				dir := p.directory
				if p.container != "" {
					dir = "/workspace"
				}
				options := object{"cwd": dir, "sandbox": p.sandbox, "approvalPolicy": "never", "ephemeral": true, "dynamicTools": team.tools(name), "developerInstructions": team.instructions(name), "allowProviderModelFallback": false}
				if err := send(2, "thread/start", options); err != nil {
					return out, err
				}
			case "2":
				var response struct{ Thread struct{ ID string } }
				if err := json.Unmarshal(packet.Result, &response); err != nil {
					return out, err
				}
				root = response.Thread.ID
				if root == "" {
					return out, errors.New("Codex 没有返回会话编号")
				}
				names[root] = name
				turn := object{"threadId": root, "input": []object{{"type": "text", "text": string(prompt)}}, "outputSchema": json.RawMessage(resultSchema)}
				// The outer runsc container owns the filesystem and network boundaries.
				if p.container != "" {
					turn["sandboxPolicy"] = object{"type": "externalSandbox", "networkAccess": "restricted"}
				}
				if err := send(3, "turn/start", turn); err != nil {
					return out, err
				}
			}
			continue
		}
		if len(packet.ID) > 0 {
			if packet.Method != "item/tool/call" {
				return out, fmt.Errorf("当前执行不允许 Codex 发起 %s", packet.Method)
			}
			var call struct {
				ThreadID, Tool string
				Arguments      json.RawMessage
			}
			if err := json.Unmarshal(packet.Params, &call); err != nil {
				return out, err
			}
			caller := names[call.ThreadID]
			if caller == "" || call.ThreadID != root {
				return out, errors.New("拒绝未授权的子会话调用")
			}
			answer, err := team.call(ctx, caller, call.Tool, call.Arguments)
			if err != nil {
				return out, err
			}
			reply := object{"success": true, "contentItems": []object{{"type": "inputText", "text": answer}}}
			if err := encoder.Encode(object{"id": packet.ID, "result": reply}); err != nil {
				return out, err
			}
			continue
		}
		switch packet.Method {
		case "item/completed":
			var n itemUpdate
			if err := json.Unmarshal(packet.Params, &n); err != nil {
				return out, err
			}
			if n.ThreadID == root && n.Item.Type == "agentMessage" {
				final = n.Item.Text
			}
			if evt, ok := itemEvent(n, root, name, names, p.directory); ok {
				if evt.Parent == name && name != "main" && evt.Thread == name {
					evt.Parent = "main"
				}
				if err := team.record(evt); err != nil {
					return out, err
				}
			}
		case "turn/completed":
			var n struct {
				ThreadID string
				Turn     struct {
					Status string
					Error  *struct{ Message string }
				}
			}
			if err := json.Unmarshal(packet.Params, &n); err != nil {
				return out, err
			}
			if n.ThreadID != root {
				continue
			}
			if n.Turn.Status != "completed" {
				msg := n.Turn.Status
				if n.Turn.Error != nil {
					msg = publicText(n.Turn.Error.Message, 500)
				}
				return out, fmt.Errorf("Codex 执行失败: %s", msg)
			}
			if err := json.Unmarshal([]byte(final), &out); err != nil {
				return result{}, fmt.Errorf("读取 Codex 交付结果: %w", err)
			}
			if l := utf8.RuneCountInString(out.Summary); l == 0 || l > 200 || utf8.RuneCountInString(out.Detail) > 4000 || utf8.RuneCountInString(out.NextStep) > 2000 {
				return result{}, errors.New("Codex 返回的交付说明长度无效")
			}
			return out, nil
		}
	}
}
