package workboard

import (
	"testing"
	"time"
)

func TestRecentContact(t *testing.T) {
	now := time.Now().UTC()
	if recentContact(nil, now) {
		t.Fatal("a queued task does not prove a connection")
	}
	for _, test := range []struct {
		age    time.Duration
		recent bool
	}{
		{0, true}, {LeaseDuration - time.Nanosecond, true}, {LeaseDuration, false}, {2 * LeaseDuration, false}, {-time.Second, false},
	} {
		at := now.Add(-test.age)
		if got := recentContact(&at, now); got != test.recent {
			t.Fatalf("contact age %s: %t", test.age, got)
		}
	}
}
