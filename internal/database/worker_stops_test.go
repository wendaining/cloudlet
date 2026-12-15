package database

import (
	"testing"

	"github.com/google/uuid"
)

func TestCanStopVersion(t *testing.T) {
	active, other := uuid.New(), uuid.New()
	for _, tc := range []struct {
		current *uuid.UUID
		id      uuid.UUID
		state   string
		allowed bool
	}{
		{&active, active, "active", true},
		{&active, other, "ready", true},
		{&active, active, "ready", false},
		{&active, other, "active", false},
		{&active, other, "pending", false},
		{nil, active, "active", false},
		{nil, other, "ready", false},
		{&active, other, "retired", false},
		{&active, active, "failed", false},
		{&active, uuid.Nil, "ready", false},
	} {
		if got := canStopVersion(tc.current, tc.id, tc.state); got != tc.allowed {
			t.Errorf("stop state %s active %v requested %v: got %t", tc.state, tc.current, tc.id, got)
		}
	}
}
