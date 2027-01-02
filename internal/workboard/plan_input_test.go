package workboard

import (
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"
)

func TestPlanInput(t *testing.T) {
	id := uuid.New()
	valid := CreatePlanInput{
		RequestID: uuid.New(), Title: "发布检查", Agents: []string{"catalog", "release"}, MaxParallel: 2,
		Tasks: []PlanTaskInput{
			{Key: "join", Title: "汇总版本", Agent: "release", DependsOn: []string{"catalog", "assets"}},
			{Key: "catalog", Title: "核对目录版本"},
			{Key: "assets", TaskID: &id, ExpectedVersion: 1},
		},
	}
	if err := valid.validate(); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		change func(*CreatePlanInput)
	}{
		{"request", func(in *CreatePlanInput) { in.RequestID = uuid.Nil }},
		{"empty", func(in *CreatePlanInput) { in.Tasks = nil }},
		{"limit", func(in *CreatePlanInput) { in.MaxParallel = 0 }},
		{"too many slots", func(in *CreatePlanInput) { in.MaxParallel = 33 }},
		{"duplicate agent", func(in *CreatePlanInput) { in.Agents = []string{"release", "release"} }},
		{"reserved agent", func(in *CreatePlanInput) { in.Agents = []string{"evaluation-test"} }},
		{"指定成员不能同时指定执行端", func(in *CreatePlanInput) { in.Tasks[0].AssigneeID = &id; in.Tasks[0].Agent = in.Agents[0] }},
		{"unlisted agent", func(in *CreatePlanInput) { in.Tasks[0].Agent = "other" }},
		{"duplicate key", func(in *CreatePlanInput) { in.Tasks[1].Key = "assets" }},
		{"missing dependency", func(in *CreatePlanInput) { in.Tasks[1].DependsOn = []string{"missing"} }},
		{"self dependency", func(in *CreatePlanInput) { in.Tasks[1].DependsOn = []string{"catalog"} }},
		{"duplicate dependency", func(in *CreatePlanInput) { in.Tasks[0].DependsOn = []string{"assets", "assets"} }},
		{"empty title", func(in *CreatePlanInput) { in.Tasks[1].Title = " " }},
		{"priority", func(in *CreatePlanInput) { in.Tasks[1].Priority = "urgent" }},
		{"missing version", func(in *CreatePlanInput) { in.Tasks[2].ExpectedVersion = 0 }},
		{"duplicate task", func(in *CreatePlanInput) {
			in.Tasks[1] = PlanTaskInput{Key: "catalog", TaskID: &id, ExpectedVersion: 1}
		}},
		{"edit existing", func(in *CreatePlanInput) { in.Tasks[2].Title = "更新" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			in := valid
			in.Tasks = append([]PlanTaskInput{}, valid.Tasks...)
			test.change(&in)
			if err := in.validate(); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("输入校验结果 %v", err)
			}
		})
	}
	valid.Tasks[1].DependsOn = []string{"join"}
	if err := valid.validate(); !errors.Is(err, ErrDependencyCycle) {
		t.Fatal(err)
	}
}

func TestPlanGraphLimits(t *testing.T) {
	in := CreatePlanInput{RequestID: uuid.New(), Title: "分支汇合", Agents: []string{"team"}, MaxParallel: 32}
	var keys []string
	for i := range maxPlanTasks {
		key := fmt.Sprintf("t%d", i)
		item := PlanTaskInput{Key: key, Title: key}
		if i >= 100 {
			item.DependsOn = keys[:20]
		}
		in.Tasks = append(in.Tasks, item)
		keys = append(keys, key)
	}
	if err := in.validate(); err != nil {
		t.Fatal(err)
	}
	in.Tasks[100].DependsOn = keys[:21]
	if err := in.validate(); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("接受超过上限的依赖 %v", err)
	}
	in.Tasks[100].DependsOn = keys[:20]
	in.Tasks = append(in.Tasks, PlanTaskInput{Key: "extra", Title: "额外任务"})
	if err := in.validate(); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("接受超过上限的任务 %v", err)
	}
}
