package controlplane

import (
	"testing"
	"time"
)

func TestIdleExpiry(t *testing.T) {
	start := time.Now()
	for _, remaining := range []time.Duration{0, time.Minute, time.Hour, 24 * time.Hour} {
		deadline := start.Add(remaining)
		want := start.Add(min(time.Hour, remaining))
		if got := idleExpiry(start, deadline); !got.Equal(want) {
			t.Fatalf("expiry %v, want %v", got, want)
		}
	}
}
