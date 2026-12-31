package agent

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
)

func TestPromptCollectsOldestActivity(t *testing.T) {
	checkpoint := apigen.WorkTaskEvent{Id: 1, Kind: "checkpoint", Summary: "核对了发布版本", RunId: new(uuid.New())}
	d := apigen.WorkTaskDetail{
		Task:           apigen.WorkTask{Title: "复验构建", NextStep: "检查交付文件"},
		LastCheckpoint: &checkpoint,
		Dependencies:   []apigen.WorkDependency{{BlockerStatus: "done", BlockerOutcome: "依赖版本 12"}},
		Requests:       []apigen.WorkRequest{{Status: apigen.Answered, Answer: "确认版本 12"}},
		Knowledge:      []apigen.WorkKnowledgeReference{{EntryVersion: 3, Body: "使用完整编号"}},
	}
	const feedback = "验收未通过，请补充提交号"
	for _, text := range []string{strings.Repeat("验", 45000), strings.Repeat("<&>", 7500)} {
		d.Activity = []apigen.WorkTaskEvent{
			{Id: 6, Kind: "tool", Summary: "工具记录"},
			{Id: 5, Kind: "artifact", Summary: "第四版", Detail: text},
			{Id: 4, Kind: "artifact", Summary: "第三版", Detail: text},
			{Id: 3, Kind: "comment", Summary: "第二版", Detail: text},
			{Id: 2, Kind: "comment", Summary: "第一版", Detail: text},
			checkpoint,
		}
		before := slices.Clone(d.Activity)
		data, err := prompt(d, feedback, false)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(d.Activity, before) {
			t.Fatal("执行端修改了活动记录")
		}
		body := bytes.TrimPrefix(data, []byte(instructions))
		var got struct {
			Activity []struct{ Summary, Detail string }
		}
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatal(err)
		}
		if len(body) > 512<<10 || len(got.Activity) != 3 {
			t.Fatalf("上下文 %d 字节，保留 %d 条活动", len(body), len(got.Activity))
		}
		for i, note := range got.Activity {
			if note.Summary != before[i+1].Summary || note.Detail != text {
				t.Fatalf("第 %d 条活动顺序或内容错误", i+1)
			}
		}
		for _, value := range []string{checkpoint.Summary, d.Task.NextStep, "依赖版本 12", "确认版本 12", "使用完整编号", feedback} {
			if bytes.Count(body, []byte(value)) != 1 {
				t.Fatalf("交接信息缺失或重复 %q", value)
			}
		}
	}
}

func TestPromptExactByteBudget(t *testing.T) {
	const limit = 512 << 10
	d := apigen.WorkTaskDetail{Task: apigen.WorkTask{Description: strings.Repeat("测", 42000)}}
	for i := range 8 {
		d.Dependencies = append(d.Dependencies, apigen.WorkDependency{
			BlockerStatus: "done", BlockerNumber: int64(i + 1), BlockerOutcome: strings.Repeat("文", 16300),
		})
	}
	event := apigen.WorkTaskEvent{Kind: "comment", Summary: "保留整条活动"}
	d.Activity = []apigen.WorkTaskEvent{event}
	size := func() int {
		t.Helper()
		data, err := prompt(d, "", false)
		if err != nil {
			t.Fatal(err)
		}
		return len(data) - len(instructions)
	}
	d.Activity[0].Detail = strings.Repeat("a", limit-size())
	if size() != limit {
		t.Fatal("刚好符合预算的活动被移除")
	}
	d.Activity[0].Detail += "a"
	data, err := prompt(d, "", false)
	if err != nil || bytes.Contains(data, []byte(event.Summary)) {
		t.Fatalf("超出一个字节时仍应保留任务，移除整条活动: %v", err)
	}
	d.Activity = nil
	d.Task.NextStep = "继续复查"
	d.Task.Description += strings.Repeat("b", limit-size())
	if size() != limit {
		t.Fatal("必需信息未使用完整预算")
	}
	d.Task.Description += "c"
	d.Activity = []apigen.WorkTaskEvent{event}
	if data, err := prompt(d, "", false); err == nil || len(data) != 0 {
		t.Fatalf("必需信息超出一个字节，得到 %d 字节提示，错误 %v", len(data), err)
	}
}

func TestPromptReleasesExcessBufferAfterEscaping(t *testing.T) {
	d := apigen.WorkTaskDetail{}
	text := strings.Repeat("&", 24000)
	for i := range 20 {
		d.Activity = append(d.Activity, apigen.WorkTaskEvent{Id: int64(20 - i), Kind: "comment", Summary: "转义内容", Detail: text})
	}
	data, err := prompt(d, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(data, []byte("转义内容")) != 3 {
		t.Fatal("没有按转义后的字节数选择最近三条活动")
	}
	if cap(data) > 2*len(data) {
		t.Fatalf("提示占用 %d 字节，保留了 %d 字节缓冲区", len(data), cap(data))
	}
}
