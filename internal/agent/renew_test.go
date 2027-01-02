package agent

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestRenewalDeadline(t *testing.T) {
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	<-ctx.Done()
	if err := leaseError(ctx, fmt.Errorf("heartbeat: %w", ctx.Err())); err != nil {
		t.Fatalf("本轮时限应由执行器登记: %v", err)
	}
	if err := leaseError(t.Context(), ctx.Err()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("未返回独立的请求超时")
	}
}
