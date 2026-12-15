package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/wendaining/cloudlet/internal/apigen"
)

func TestChecklistFlags(t *testing.T) {
	tasks := newTasksCommand()
	for _, command := range []string{"set", "remove", "add"} {
		child, _, err := tasks.Find([]string{"checklist", command})
		if err != nil {
			t.Fatal(err)
		}
		for _, flag := range []string{"completed", "title"} {
			if (child.Flags().Lookup(flag) != nil) != (command == "set") {
				t.Errorf("checklist %s flag %s", command, flag)
			}
		}
	}
}

func TestTaskDetailFormats(t *testing.T) {
	detail := apigen.WorkTaskDetail{Task: apigen.WorkTask{Number: 8, Title: "核实版本", Status: "done", Outcome: "已验证", Version: 4}}
	var out bytes.Buffer
	if err := writeWorkTaskDetail(&out, detail, "table"); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"#8", "已验证", "核实版本", "done"} {
		if !strings.Contains(out.String(), s) {
			t.Fatalf("输出缺少 %s", s)
		}
	}
	out.Reset()
	if err := writeWorkTaskDetail(&out, detail, "json"); err != nil {
		t.Fatal(err)
	}
	var decoded apigen.WorkTaskDetail
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil || decoded.Task.Outcome != detail.Task.Outcome {
		t.Fatalf("任务输出 %s: %v", out.String(), err)
	}
	if err := writeWorkTaskDetail(&out, detail, "csv"); err == nil {
		t.Fatal("接受了不支持的格式")
	}
}
