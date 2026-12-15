package agent

import (
	"bytes"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
)

func TestPromptUsesOnlyPinnedKnowledge(t *testing.T) {
	ref := apigen.WorkKnowledgeReference{
		Id: uuid.New(), EntryId: uuid.New(), EntryVersion: 7, Title: "版本复验", Body: "核对完整版本编号", CreatedBy: uuid.New(), SourceTaskId: new(uuid.New()),
	}
	d := apigen.WorkTaskDetail{Knowledge: []apigen.WorkKnowledgeReference{ref}}
	normal, err := prompt(d, "", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{ref.Title, ref.Body, `"Version":7`} {
		if bytes.Count(normal, []byte(value)) != 1 {
			t.Errorf("执行提示缺少已确认的知识内容 %s", value)
		}
	}
	for _, value := range []string{ref.Id.String(), ref.EntryId.String(), ref.CreatedBy.String(), ref.SourceTaskId.String()} {
		if bytes.Contains(normal, []byte(value)) {
			t.Error("执行提示包含引用的内部标识")
		}
	}
	trial, err := prompt(d, "", true)
	if err != nil || bytes.Contains(trial, []byte(ref.Title)) || bytes.Contains(trial, []byte(ref.Body)) {
		t.Error("评测读取了知识", err)
	}
	d.Knowledge = nil
	d.Activity = []apigen.WorkTaskEvent{
		{Kind: "knowledge_unpinned", Summary: ref.Title, Detail: ref.EntryId.String()},
		{Kind: "knowledge_pinned", Summary: ref.Title, Detail: ref.EntryId.String()},
	}
	removed, err := prompt(d, "", false)
	if err != nil || bytes.Contains(removed, []byte(ref.Title)) || bytes.Contains(removed, []byte(ref.EntryId.String())) {
		t.Error("移除后仍从活动记录发送知识", err)
	}
	d.Task.Description = strings.Repeat("a", 512<<10)
	if _, err := prompt(d, "", false); err == nil {
		t.Fatal("执行提示超过总预算时仍然传给模型")
	}
}
