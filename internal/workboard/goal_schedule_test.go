package workboard

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestNextReview(t *testing.T) {
	due := time.Date(2026, 12, 15, 6, 30, 0, 0, time.UTC)
	for _, tc := range []struct{ elapsed, offset time.Duration }{
		{0, time.Hour}, {time.Hour - time.Nanosecond, time.Hour}, {time.Hour, 2 * time.Hour}, {24*time.Hour + 5*time.Minute, 25 * time.Hour},
	} {
		if got := nextReview(due, due.Add(tc.elapsed), 60); !got.Equal(due.Add(tc.offset)) {
			t.Fatal(tc, got)
		}
	}
}

func TestReviewPlanConditions(t *testing.T) {
	owner := uuid.New()
	goal := Goal{OwnerID: &owner, Status: GoalStatusActive, Outcome: "公开页面的提交编号正确"}
	in := UpdateGoalInput{ReviewPlan: &ReviewPlan{Agent: "codex", Minutes: 30}}
	if err := planChanges(goal, uuid.New(), in, map[string]any{}); !errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
	for _, interval := range []int{-1, 0, 525601} {
		in.ReviewPlan.Minutes = interval
		if err := planChanges(goal, owner, in, map[string]any{}); !errors.Is(err, ErrInvalidInput) {
			t.Fatal(err)
		}
	}
	in.ReviewPlan.Minutes = 5
	if err := planChanges(goal, owner, in, map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if err := planChanges(goal, owner, in, map[string]any{"outcome": ""}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal(err)
	}
	in.StopReviews = true
	if err := planChanges(goal, owner, in, map[string]any{}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal(err)
	}
}

func TestReviewPlanAfterRevocation(t *testing.T) {
	former, successor := uuid.New(), uuid.New()
	goal := Goal{Status: GoalStatusActive, Outcome: "核对交付物", ReviewCount: 1}
	plan := UpdateGoalInput{ReviewPlan: &ReviewPlan{Agent: "reviewer", Minutes: 30}}
	for _, user := range []uuid.UUID{former, successor} {
		updates := map[string]any{}
		if err := planChanges(goal, user, plan, updates); !errors.Is(err, ErrForbidden) || len(updates) != 0 {
			t.Fatalf("unassigned goal accepted a plan: %v, %v", err, updates)
		}
	}
	if err := planChanges(goal, successor, UpdateGoalInput{OwnerID: &successor}, map[string]any{}); err != nil {
		t.Fatal(err)
	}
	goal.OwnerID = &successor
	if err := planChanges(goal, former, plan, map[string]any{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("former owner resumed previous schedule: %v", err)
	}
	updates := map[string]any{}
	if err := planChanges(goal, successor, plan, updates); err != nil || updates["review_minutes"] != 30 {
		t.Fatalf("new schedule: %v %v", updates, err)
	}
}
