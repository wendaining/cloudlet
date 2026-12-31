//go:build integration

package controlplane_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
)

type corpusTool struct {
	Name     string   `json:"name"`
	Args     []string `json:"args"`
	EventID  int64    `json:"event_id"`
	ExitCode int      `json:"exit_code"`
	SHA256   string   `json:"sha256"`
}

type corpusExpectation struct {
	Checkpoint string   `json:"checkpoint"`
	NextStep   string   `json:"next_step"`
	Answer     string   `json:"answer"`
	Knowledge  string   `json:"knowledge"`
	Version    int      `json:"version"`
	Forbidden  []string `json:"forbidden"`
}

func TestContextCorpus(t *testing.T) {
	path, set := os.LookupEnv("CLOUDLET_CORPUS")
	if !set {
		t.Skip("设置 CLOUDLET_CORPUS 后生成上下文压测语料")
	}
	if !filepath.IsAbs(path) {
		t.Fatal("CLOUDLET_CORPUS 需要指定绝对文件路径")
	}
	count := func(key string, initial, minimum int) int {
		raw, ok := os.LookupEnv(key)
		if !ok {
			return initial
		}
		n, err := strconv.Atoi(raw)
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		if n < minimum {
			t.Fatalf("%s 至少为 %d", key, minimum)
		}
		return n
	}
	sessions := count("CLOUDLET_SESSIONS", 1, 1)
	turns := count("CLOUDLET_TURNS", 32, 2)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			t.Error(err)
		}
		if t.Failed() {
			if err := os.Remove(path); err != nil {
				t.Error(err)
			}
		}
	}()
	out := json.NewEncoder(file)
	b := newBoardTest(t)
	for _, scenario := range []string{"long", "tools", "conflict", "pressure"} {
		for i := range sessions {
			t.Logf("%s 会话 %d，共 %d 轮", scenario, i+1, turns)
			writeCorpusSession(t, b, out, scenario, i+1, sessions, turns)
		}
	}
}

func claimCorpusTask(t *testing.T, b *boardTest, label string, conflict bool) (apigen.WorkClaim, corpusExpectation) {
	t.Helper()
	task := b.create(t, "核对构建报告 "+label)
	path := b.base + "/tasks/" + task.Id.String()
	want := corpusExpectation{
		Answer:    "仅向项目成员展示 " + label,
		Knowledge: "在 " + label + ".txt 中保留完整提交编号",
		Forbidden: []string{},
	}
	var entry apigen.WorkKnowledgeEntry
	requestJSON(t, b.owner, "POST", b.base+"/knowledge", map[string]string{
		"title": "构建记录格式 " + label, "body": want.Knowledge,
	}, 201, &entry)
	want.Version = entry.Version
	requestJSON(t, b.owner, "POST", path+"/knowledge", apigen.PinWorkKnowledgeRequest{
		EntryId: entry.Id, EntryVersion: want.Version, ExpectedVersion: task.Version,
	}, 201, nil)
	ask := func() string {
		var q apigen.WorkRequest
		requestJSON(t, b.owner, "POST", path+"/requests", map[string]any{
			"recipient_id": b.viewerID, "kind": "decision", "blocking": true,
			"title": "确认报告可见范围", "body": "哪些人可以查看 " + label + "？",
		}, 201, &q)
		return b.base + "/requests/" + q.Id.String()
	}
	requestJSON(t, b.viewer, "POST", ask()+"/answer", map[string]string{"answer": want.Answer}, 200, nil)
	if conflict {
		stale := "已放弃向所有访客公开 " + label + " 的方案"
		latest := "在 " + label + ".txt 中只保存提交编号的前七位"
		requestJSON(t, b.owner, "POST", ask()+"/withdraw", map[string]string{"reason": stale}, 200, nil)
		var updated apigen.WorkKnowledgeEntry
		requestJSON(t, b.owner, "PATCH", b.base+"/knowledge/"+entry.Id.String(), map[string]any{
			"expected_version": want.Version, "body": latest,
		}, 200, &updated)
		if updated.Version != want.Version+1 || updated.Body != latest {
			t.Fatalf("%s 未保存新版知识", label)
		}
		want.Forbidden = []string{stale, latest}
	}
	run := b.queue(t, b.detail(t, task.Id).Task, 0)
	claim := b.claim(t, true)
	if claim.Run.Id != run.Id || claim.Run.TaskId != task.Id {
		t.Fatalf("领取的执行与任务 %s 不符", task.Id)
	}
	return claim, want
}

func corpusGit(t *testing.T, args ...string) corpusTool {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("执行 git %s: %v", strings.Join(args, " "), err)
	}
	return corpusTool{Name: "git", Args: args, ExitCode: cmd.ProcessState.ExitCode(), SHA256: fmt.Sprintf("%x", sha256.Sum256(output))}
}

func writeCorpusSession(t *testing.T, b *boardTest, out *json.Encoder, scenario string, session, sessions, turns int) {
	label := fmt.Sprintf("%s-%d", scenario, session)
	claim, want := claimCorpusTask(t, b, label, scenario == "conflict")
	runPath := b.base + "/runs/" + claim.Run.Id.String()
	renewed := time.Now()
	report := func(in apigen.ReportWorkRunRequest) int64 {
		t.Helper()
		if time.Since(renewed) >= 10*time.Second {
			requestJSON(t, b.owner, "POST", runPath+"/heartbeat", map[string]string{"lease_token": *claim.LeaseToken}, 200, nil)
			renewed = time.Now()
		}
		in.LeaseToken, in.ReplayKey = claim.LeaseToken, uuid.New()
		var e apigen.WorkTaskEvent
		requestJSON(t, b.owner, "POST", runPath+"/events", in, 200, &e)
		if e.Id < 1 || e.RunId == nil || *e.RunId != claim.Run.Id || e.Kind != string(in.Kind) || e.Summary != in.Summary {
			t.Fatalf("%s 的 %s 事件登记结果不符", label, in.Kind)
		}
		return e.Id
	}
	files := []string{"go.mod", "go.sum", "web/package.json", "package-lock.json", "api/openapi.yaml", "Dockerfile", "compose.yaml", "Makefile"}
	for i := range turns {
		turn := i + 1
		count := 2
		if scenario == "tools" && turn == turns {
			count = 51
		}
		tools := make([]corpusTool, count)
		index := (i + session - 1) % len(files)
		file := files[index]
		if scenario == "long" {
			question := fmt.Sprintf("第 %d 轮请核对 %s 在当前提交中的 Git 对象编号，并记录校验摘要。", turn, file)
			requestJSON(t, b.owner, "POST", b.base+"/tasks/"+claim.Run.TaskId.String()+"/activity",
				apigen.AddWorkTaskActivityRequest{Summary: question}, 201, nil)
		}
		tools[0] = corpusGit(t, "rev-parse", "HEAD:"+file)
		want.Checkpoint = fmt.Sprintf("%s 第 %d 轮已读取 %s 的 Git 对象编号", label, turn, file)
		want.NextStep = fmt.Sprintf("复查 %s 第 %d 轮的版本摘要", label, turn)
		step := apigen.ReportWorkRunRequest{Kind: "checkpoint", Summary: want.Checkpoint, NextStep: &want.NextStep}
		if scenario == "long" {
			step.Detail = new(fmt.Sprintf("构建输入 %s 的 Git 对象查询输出摘要为 %s", file, tools[0].SHA256))
		}
		checkpoint := report(step)
		for j := range tools {
			call := &tools[j]
			if j%2 == 1 {
				*call = corpusGit(t, "version")
			} else if j > 0 {
				*call = corpusGit(t, "rev-parse", "HEAD:"+files[(index+j/2)%len(files)])
			}
			summary := fmt.Sprintf("第 %d 轮第 %d 次核对，%s %s 退出码 %d，SHA256 %s", turn, j+1, call.Name, call.Args[0], call.ExitCode, call.SHA256)
			call.EventID = report(apigen.ReportWorkRunRequest{Kind: "tool", Summary: summary})
		}
		if scenario == "pressure" && turn == turns {
			for _, field := range []string{"交付文件名", "报告可见性", "校验说明书", "源代码版本"} {
				text := strings.Repeat(field, 9000)
				report(apigen.ReportWorkRunRequest{Kind: "artifact", Summary: "存档" + field, Detail: &text})
			}
		}
		d := b.detail(t, claim.Run.TaskId)
		if d.LastCheckpoint == nil || d.LastCheckpoint.Id != checkpoint || d.LastCheckpoint.Summary != want.Checkpoint || d.Task.NextStep != want.NextStep {
			t.Fatalf("%s 第 %d 轮检查点或下一步不符", label, turn)
		}
		if len(d.Knowledge) != 1 || d.Knowledge[0].Body != want.Knowledge || d.Knowledge[0].EntryVersion != want.Version ||
			!slices.ContainsFunc(d.Requests, func(q apigen.WorkRequest) bool { return q.Status == "answered" && q.Answer == want.Answer }) {
			t.Fatalf("%s 第 %d 轮的知识引用或答复不符", label, turn)
		}
		if count == 51 && (len(d.Activity) != 50 || d.Activity[49].Id != tools[1].EventID) {
			t.Fatal("工具记录未填满最新一页活动")
		}
		if scenario == "conflict" && !slices.ContainsFunc(d.Requests, func(q apigen.WorkRequest) bool {
			return q.Status == "withdrawn" && q.Answer == want.Forbidden[0]
		}) {
			t.Fatalf("%s 第 %d 轮缺少已撤回的请求", label, turn)
		}
		if scenario == "pressure" && turn == turns {
			for j := range 4 {
				if j >= len(d.Activity) || d.Activity[j].Kind != "artifact" || utf8.RuneCountInString(d.Activity[j].Detail) != 45000 {
					t.Fatalf("%s 第 %d 份存档应有 45000 个字符", label, j+1)
				}
			}
		}
		if err := out.Encode(map[string]any{
			"scenario": scenario, "session": session, "sessions": sessions, "turn": turn, "turns": turns,
			"tools": tools, "detail": d, "expect": want,
		}); err != nil {
			t.Fatalf("写入 %s 第 %d 轮: %v", label, turn, err)
		}
	}
	requestJSON(t, b.owner, "POST", runPath+"/cancel", map[string]string{"reason": "完成轨迹采集"}, 200, nil)
}
