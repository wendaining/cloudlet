//go:build integration

package containers_test

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"
	"github.com/wendaining/cloudlet/internal/containers"
)

// The daemon timestamps log frames. On macOS it runs in a separate VM, so
// the client wall clock cannot bound the last frame read from a stream.
func engineLogTime(t *testing.T, ctx context.Context, docker *client.Client) time.Time {
	t.Helper()
	result, err := docker.Info(ctx, client.InfoOptions{})
	if err != nil {
		t.Fatalf("read Docker clock: %v", err)
	}
	now, err := time.Parse(time.RFC3339Nano, result.Info.SystemTime)
	if err != nil {
		t.Fatalf("Docker system time %q: %v", result.Info.SystemTime, err)
	}
	return now.UTC()
}

func TestAdapterEngineTime(t *testing.T) {
	ctx := t.Context()
	docker, adapter := readinessAdapter(t, ctx)
	before := engineLogTime(t, ctx, docker)
	observed, err := adapter.EngineTime(ctx)
	if err != nil {
		t.Fatal(err)
	}
	after := engineLogTime(t, ctx, docker)
	if observed.Before(before) || observed.After(after) || observed.Location() != time.UTC {
		t.Fatalf("Docker clock = %v, want UTC between %v and %v", observed, before, after)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if got, err := adapter.EngineTime(canceled); !errors.Is(err, context.Canceled) || !got.IsZero() {
		t.Fatalf("canceled Docker clock request = %v %v", got, err)
	}
}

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

	now := engineLogTime(t, ctx, docker)
	options := containers.LogOptions{
		Since:    now.Add(-time.Minute),
		Until:    now.Add(time.Minute),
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
	future.Since = now.Add(time.Minute)
	future.Until = now.Add(2 * time.Minute)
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

	now := engineLogTime(t, ctx, docker)
	options := containers.LogOptions{
		Since:    now.Add(-time.Minute),
		Until:    now.Add(time.Minute),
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

func TestAdapterFollowLogs(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	docker, adapter := readinessAdapter(t, ctx)
	image := httpImage(t)
	ensureImage(ctx, t, docker, image)
	ownership := readinessOwnership("follow-logs")
	spec := readinessSpec(ownership, image, []string{"sh", "-c", `i=0; while [ $i -lt 3 ]; do echo "follow-stdout-$i"; echo "follow-stderr-$i" >&2; i=$((i+1)); sleep 1; done; sleep 120`})

	created, err := adapter.Create(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	cleanupReadinessContainer(t, docker, adapter, ownership, created.ID)
	if _, err := adapter.Start(ctx, ownership, created.ID); err != nil {
		t.Fatal(err)
	}

	since := engineLogTime(t, ctx, docker).Add(-time.Minute)
	options := containers.FollowLogOptions{Since: since, Tail: 100}
	other := ownership
	other.Project = "project-other"
	if _, err := adapter.FollowLogs(ctx, other, created.ID, options); !errors.Is(err, containers.ErrNotOwned) {
		t.Fatalf("FollowLogs() with mismatched ownership = %v, want ErrNotOwned", err)
	}
	if _, err := adapter.FollowLogs(ctx, ownership, strings.Repeat("a", 12), options); !errors.Is(err, containers.ErrNotFound) {
		t.Fatalf("FollowLogs() for a missing container = %v, want ErrNotFound", err)
	}

	streamCtx, streamCancel := context.WithCancel(ctx)
	defer streamCancel()
	stream, err := adapter.FollowLogs(streamCtx, ownership, created.ID, options)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()

	markers := map[string]bool{}
	streams := map[string]bool{}
	deadline := time.Now().Add(30 * time.Second)
	for len(markers) < 6 {
		if time.Now().After(deadline) {
			t.Fatalf("followed stream produced %v before the deadline", markers)
		}
		record, err := nextLogRecord(t, stream, 30*time.Second)
		if err != nil {
			t.Fatalf("Next() = %v, want six records", err)
		}
		if record.Truncated {
			t.Fatalf("followed record is truncated: %+v", record)
		}
		streams[record.Entry.Stream] = true
		if strings.Contains(record.Entry.Message, "follow-") {
			markers[strings.TrimSpace(record.Entry.Message)] = true
		}
	}
	if !streams[containers.LogStreamStdout] || !streams[containers.LogStreamStderr] {
		t.Fatalf("followed streams = %v, want stdout and stderr", streams)
	}
	for index := 0; index < 3; index++ {
		for _, streamName := range []string{"stdout", "stderr"} {
			marker := "follow-" + streamName + "-" + strconv.Itoa(index)
			if !markers[marker] {
				t.Fatalf("followed stream did not produce %q: %v", marker, markers)
			}
		}
	}

	// The replayed part of a followed stream must match the bounded snapshot
	// of the same window, so both entry points keep Docker write order.
	snapshot, err := adapter.Logs(ctx, ownership, created.ID, containers.LogOptions{
		Since: since, Until: engineLogTime(t, ctx, docker), Tail: 100, MaxBytes: containers.MaxLogBytes,
	})
	if err != nil {
		t.Fatal(err)
	}
	replay, err := adapter.FollowLogs(ctx, ownership, created.ID, options)
	if err != nil {
		t.Fatal(err)
	}
	defer replay.Close()
	if len(snapshot.Entries) != len(markers) || snapshot.Truncated {
		t.Fatalf("snapshot should contain all %d emitted records: %+v", len(markers), snapshot)
	}
	for index, want := range snapshot.Entries {
		record, err := nextLogRecord(t, replay, 15*time.Second)
		if err != nil {
			t.Fatalf("replay record %d: %v", index, err)
		}
		if record.Truncated || record.Entry != want {
			t.Fatalf("replay record %d = %+v, want %+v", index, record, want)
		}
	}

	// Canceling the stream context must unblock Next and release the Docker
	// connection instead of leaving the read waiting for output.
	streamCancel()
	_, err = nextLogRecord(t, stream, 10*time.Second)
	if err == nil {
		t.Fatal("Next() after cancel returned a record, want an error")
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("Close() after cancel = %v", err)
	}

	// A stream opened with tail=1 replays only the last record, then follows.
	lastStream, err := adapter.FollowLogs(ctx, ownership, created.ID, containers.FollowLogOptions{
		Since: since, Tail: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer lastStream.Close()
	last, err := nextLogRecord(t, lastStream, 15*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if want := snapshot.Entries[len(snapshot.Entries)-1]; last.Entry != want {
		t.Fatalf("tail=1 followed record = %+v, want the last snapshot record %+v", last.Entry, want)
	}

	// Stopping the container ends the followed stream with a defined reason.
	if err := adapter.Stop(ctx, ownership, created.ID); err != nil {
		t.Fatal(err)
	}
	_, err = nextLogRecord(t, lastStream, 15*time.Second)
	if !errors.Is(err, io.EOF) {
		t.Fatalf("Next() after the container stopped = %v, want io.EOF", err)
	}
	if reason := lastStream.EndReason(ctx); reason != containers.LogEndStopped {
		t.Fatalf("EndReason() = %q, want %q", reason, containers.LogEndStopped)
	}
}

// nextLogRecord reads one followed record and fails the test when it does not
// arrive before the deadline.
func nextLogRecord(t *testing.T, stream *containers.LogStream, timeout time.Duration) (containers.LogRecord, error) {
	t.Helper()
	type result struct {
		record containers.LogRecord
		err    error
	}
	done := make(chan result, 1)
	go func() {
		record, err := stream.Next()
		done <- result{record: record, err: err}
	}()
	select {
	case value := <-done:
		return value.record, value.err
	case <-time.After(timeout):
		t.Fatalf("followed stream did not produce a record within %s", timeout)
		return containers.LogRecord{}, nil
	}
}
