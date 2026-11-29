//go:build integration

package containers_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/wendaining/cloudlet/internal/containers"
)

func TestAdapterLogs(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	docker, adapter := readinessAdapter(t, ctx)
	image := httpImage(t)
	ensureImage(ctx, t, docker, image)
	ownership := readinessOwnership("logs")
	spec := readinessSpec(ownership, image, []string{"sh", "-c", `(echo stdout-one; echo stderr-one >&2; echo stdout-two); sleep 120`})

	created, err := adapter.Create(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	cleanupReadinessContainer(t, docker, adapter, ownership, created.ID)
	if _, err := adapter.Start(ctx, ownership, created.ID); err != nil {
		t.Fatal(err)
	}

	options := containers.LogOptions{
		Since:    time.Now().Add(-time.Minute),
		Until:    time.Now().Add(time.Minute),
		Tail:     100,
		MaxBytes: containers.MaxLogBytes,
	}
	result := waitForLogs(t, ctx, adapter, ownership, created.ID, options, func(result containers.LogResult) bool {
		return strings.Contains(joinLogMessages(result), "stdout-one") &&
			strings.Contains(joinLogMessages(result), "stderr-one") &&
			strings.Contains(joinLogMessages(result), "stdout-two")
	})
	if result.Truncated {
		t.Fatalf("result is truncated: %+v", result)
	}
	if result.Bytes <= 0 {
		t.Fatalf("bytes = %d, want positive", result.Bytes)
	}
	streams := map[string]bool{}
	for _, entry := range result.Entries {
		streams[entry.Stream] = true
	}
	if !streams[containers.LogStreamStdout] || !streams[containers.LogStreamStderr] {
		t.Fatalf("streams = %v, want stdout and stderr", streams)
	}

	tail := options
	tail.Tail = 1
	tailResult := waitForLogs(t, ctx, adapter, ownership, created.ID, tail, func(result containers.LogResult) bool {
		return len(result.Entries) == 1 && result.Bytes > 0
	})
	if tailResult.Bytes >= result.Bytes {
		t.Fatalf("tail=1 returned %d bytes, want fewer than the full %d", tailResult.Bytes, result.Bytes)
	}
	if tailResult.Bytes > len("stdout-one\n") {
		t.Fatalf("tail=1 returned more than one line: %+v", tailResult)
	}

	future := options
	future.Since = time.Now().Add(time.Minute)
	future.Until = time.Now().Add(2 * time.Minute)
	futureResult, err := adapter.Logs(ctx, ownership, created.ID, future)
	if err != nil {
		t.Fatal(err)
	}
	if len(futureResult.Entries) != 0 || futureResult.Bytes != 0 || futureResult.Truncated {
		t.Fatalf("future window returned logs: %+v", futureResult)
	}

	other := ownership
	other.Project = "project-other"
	if _, err := adapter.Logs(ctx, other, created.ID, options); !errors.Is(err, containers.ErrNotOwned) {
		t.Fatalf("Logs() with mismatched ownership = %v, want ErrNotOwned", err)
	}
	if _, err := adapter.Logs(ctx, ownership, strings.Repeat("a", 12), options); !errors.Is(err, containers.ErrNotFound) {
		t.Fatalf("Logs() for a missing container = %v, want ErrNotFound", err)
	}
}

func TestAdapterLogsByteLimit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	docker, adapter := readinessAdapter(t, ctx)
	image := httpImage(t)
	ensureImage(ctx, t, docker, image)
	ownership := readinessOwnership("logs-limit")
	spec := readinessSpec(ownership, image, []string{"sh", "-c", `head -c 200000 /dev/zero | tr '\0' 'a'; sleep 120`})

	created, err := adapter.Create(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	cleanupReadinessContainer(t, docker, adapter, ownership, created.ID)
	if _, err := adapter.Start(ctx, ownership, created.ID); err != nil {
		t.Fatal(err)
	}

	options := containers.LogOptions{
		Since:    time.Now().Add(-time.Minute),
		Until:    time.Now().Add(time.Minute),
		Tail:     100,
		MaxBytes: 1024,
	}
	result := waitForLogs(t, ctx, adapter, ownership, created.ID, options, func(result containers.LogResult) bool {
		return result.Truncated && result.Bytes == options.MaxBytes
	})
	if len(result.Entries) != 1 {
		t.Fatalf("entries = %d, want one bounded payload", len(result.Entries))
	}
	if result.Entries[0].Stream != containers.LogStreamStdout || len(result.Entries[0].Message) != options.MaxBytes {
		t.Fatalf("entry = %+v, want %d stdout bytes", result.Entries[0], options.MaxBytes)
	}
	if strings.Trim(result.Entries[0].Message, "a") != "" {
		t.Fatalf("bounded payload contains unexpected content: %q", result.Entries[0].Message)
	}
}

func waitForLogs(t *testing.T, ctx context.Context, adapter *containers.Adapter, ownership containers.Ownership, id string, options containers.LogOptions, ready func(containers.LogResult) bool) containers.LogResult {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	var last containers.LogResult
	for {
		result, err := adapter.Logs(ctx, ownership, id, options)
		if err != nil {
			t.Fatal(err)
		}
		last = result
		if ready(result) {
			return result
		}
		if time.Now().After(deadline) {
			t.Fatalf("logs did not become available: %+v", last)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func joinLogMessages(result containers.LogResult) string {
	var messages strings.Builder
	for _, entry := range result.Entries {
		messages.WriteString(entry.Message)
	}
	return messages.String()
}
