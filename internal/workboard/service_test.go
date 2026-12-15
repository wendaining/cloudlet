package workboard

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAvailableActions(t *testing.T) {
	d := TaskDetail{Task: Task{Status: TaskStatusInProgress}, Checklist: []ChecklistItem{{Title: "验证版本"}}}
	if got := AvailableActions(d, "viewer"); len(got) != 0 {
		t.Fatalf("查看者可修改任务 %v", got)
	}
	if got := AvailableActions(d, "developer"); slices.Contains(got, "complete") || !slices.Contains(got, "progress") {
		t.Fatal(got)
	}
	now := time.Now()
	d.Checklist[0].CompletedAt = &now
	if got := AvailableActions(d, "owner"); !slices.Contains(got, "complete") {
		t.Fatal(got)
	}
	d.Task.Status = TaskStatusHumanReview
	if got := AvailableActions(d, "owner"); len(got) > 0 {
		t.Fatal(got)
	}
	d.Task.Status = TaskStatusWaiting
	d.Dependencies = []Dependency{{BlockerStatus: TaskStatusClosed}}
	if got := AvailableActions(d, "owner"); slices.Contains(got, "resume") {
		t.Fatal(got)
	}
	d.Dependencies[0].BlockerStatus = TaskStatusDone
	if got := AvailableActions(d, "owner"); !slices.Contains(got, "resume") {
		t.Fatal(got)
	}
}
func TestTaskInputs(t *testing.T) {
	if _, err := NewStore(nil, "integration"); err == nil {
		t.Fatal("缺失数据库")
	}
	for _, v := range []string{" ", strings.Repeat("验", 201), "x\x00"} {
		if _, err := normalizeText(v, "标题", 1, 200); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("无效标题 %q: %v", v, err)
		}
	}
	if _, err := normalizeText(strings.Repeat("验", 200), "标题", 1, 200); err != nil {
		t.Fatal(err)
	}
	tags, err := normalizeTags([]string{" Go ", "go", "发布"})
	if err != nil || !slices.Equal(tags, []string{"Go", "发布"}) {
		t.Fatal(tags, err)
	}
	for _, bad := range [][]string{{" "}, {strings.Repeat("界", 41)}, make([]string, 21)} {
		if _, err := normalizeTags(bad); !errors.Is(err, ErrInvalidInput) {
			t.Fatal(bad, err)
		}
	}
	for _, limit := range []int{-1, 101} {
		if _, err := normalizePageLimit(limit); !errors.Is(err, ErrInvalidInput) {
			t.Fatal(limit, err)
		}
	}
	if limit, err := normalizePageLimit(0); err != nil || limit != 50 {
		t.Fatal(limit, err)
	}
}
