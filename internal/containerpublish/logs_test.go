package containerpublish

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/containers"
)

func TestNormalizeLogRequestDefaults(t *testing.T) {
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	request, err := normalizeLogRequest(LogRequest{}, now)
	if err != nil {
		t.Fatal(err)
	}
	if request.Tail == nil || *request.Tail != containers.DefaultLogTail {
		t.Fatalf("tail = %v, want %d", request.Tail, containers.DefaultLogTail)
	}
	if request.Until == nil || !request.Until.Equal(now) {
		t.Fatalf("until = %v, want %s", request.Until, now)
	}
	if request.Since == nil || !request.Since.Equal(now.Add(-containers.DefaultLogWindow)) {
		t.Fatalf("since = %v, want %s", request.Since, now.Add(-containers.DefaultLogWindow))
	}
}

func TestNormalizeLogRequestUsesUntilForDefaultWindow(t *testing.T) {
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	until := now.Add(-time.Hour)
	request, err := normalizeLogRequest(LogRequest{Until: timePointer(until)}, now)
	if err != nil {
		t.Fatal(err)
	}
	if request.Until == nil || !request.Until.Equal(until) {
		t.Fatalf("until = %v, want %s", request.Until, until)
	}
	if request.Since == nil || !request.Since.Equal(until.Add(-containers.DefaultLogWindow)) {
		t.Fatalf("since = %v, want %s", request.Since, until.Add(-containers.DefaultLogWindow))
	}
}

func TestNormalizeLogRequestConvertsToUTC(t *testing.T) {
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	location := time.FixedZone("UTC+8", 8*60*60)
	since := time.Date(2026, 11, 29, 17, 30, 0, 0, location)
	until := time.Date(2026, 11, 29, 17, 45, 0, 0, location)
	request, err := normalizeLogRequest(LogRequest{Since: timePointer(since), Until: timePointer(until)}, now)
	if err != nil {
		t.Fatal(err)
	}
	if request.Since.Location() != time.UTC || request.Until.Location() != time.UTC {
		t.Fatalf("locations = %s, %s, want UTC", request.Since.Location(), request.Until.Location())
	}
}

func TestNormalizeLogRequestAcceptsBoundaries(t *testing.T) {
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	request, err := normalizeLogRequest(LogRequest{
		Since: timePointer(now.Add(-containers.MaxLogWindow)),
		Until: timePointer(now),
		Tail:  intPointer(containers.MaxLogTail),
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if !request.Since.Equal(now.Add(-containers.MaxLogWindow)) {
		t.Fatalf("since = %s", request.Since)
	}
	if _, err := normalizeLogRequest(LogRequest{Since: timePointer(now), Until: timePointer(now), Tail: intPointer(1)}, now); err != nil {
		t.Fatal(err)
	}
}

func TestNormalizeLogRequestRejectsInvalidRanges(t *testing.T) {
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		request LogRequest
	}{
		{"until in future", LogRequest{Until: timePointer(now.Add(time.Second))}},
		{"nanosecond in future", LogRequest{Until: timePointer(now.Add(time.Nanosecond))}},
		{"zero end", LogRequest{Until: timePointer(time.Time{})}},
		{"since after until", LogRequest{Since: timePointer(now), Until: timePointer(now.Add(-time.Minute))}},
		{"window too wide", LogRequest{Since: timePointer(now.Add(-containers.MaxLogWindow - time.Second)), Until: timePointer(now)}},
		{"zero tail", LogRequest{Tail: intPointer(0)}},
		{"negative tail", LogRequest{Tail: intPointer(-1)}},
		{"tail too large", LogRequest{Tail: intPointer(containers.MaxLogTail + 1)}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := normalizeLogRequest(test.request, now); err == nil || !errors.Is(err, fs.ErrInvalid) {
				t.Fatalf("normalizeLogRequest() = %v, want fs.ErrInvalid", err)
			}
		})
	}
}

func TestLogsValidatesIdentifiersBeforeStore(t *testing.T) {
	service := &Service{}
	ctx := context.Background()
	if _, err := service.Logs(ctx, uuid.Nil, uuid.New(), LogRequest{}); err == nil || !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("Logs() with nil project = %v, want fs.ErrInvalid", err)
	}
	if _, err := service.Logs(ctx, uuid.New(), uuid.Nil, LogRequest{}); err == nil || !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("Logs() with nil container = %v, want fs.ErrInvalid", err)
	}
	if _, err := service.Logs(ctx, uuid.New(), uuid.New(), LogRequest{}); err == nil || !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("Logs() without dependencies = %v, want fs.ErrInvalid", err)
	}
}

func timePointer(value time.Time) *time.Time {
	return &value
}

func intPointer(value int) *int {
	return &value
}

func TestNormalizeFollowLogRequestDefaults(t *testing.T) {
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	request, err := normalizeFollowLogRequest(FollowLogRequest{}, now)
	if err != nil {
		t.Fatal(err)
	}
	if request.Tail == nil || *request.Tail != containers.DefaultLogTail {
		t.Fatalf("tail = %v, want %d", request.Tail, containers.DefaultLogTail)
	}
	if request.Since == nil || !request.Since.Equal(now.Add(-containers.DefaultLogWindow)) {
		t.Fatalf("since = %v, want %s", request.Since, now.Add(-containers.DefaultLogWindow))
	}
}

func TestNormalizeFollowLogRequestAcceptsOlderHistoryAndBoundaries(t *testing.T) {
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	// Tail bounds the replayed history, so a start time older than the bounded
	// snapshot window is accepted.
	old := now.Add(-24 * time.Hour)
	request, err := normalizeFollowLogRequest(FollowLogRequest{Since: timePointer(old), Tail: intPointer(1)}, now)
	if err != nil {
		t.Fatal(err)
	}
	if !request.Since.Equal(old) || *request.Tail != 1 {
		t.Fatalf("request = %+v", request)
	}
	request, err = normalizeFollowLogRequest(FollowLogRequest{Since: timePointer(now), Tail: intPointer(containers.MaxLogTail)}, now)
	if err != nil {
		t.Fatal(err)
	}
	if !request.Since.Equal(now) || *request.Tail != containers.MaxLogTail {
		t.Fatalf("boundary request = %+v", request)
	}
	location := time.FixedZone("UTC+8", 8*60*60)
	local := time.Date(2026, 11, 29, 17, 30, 0, 0, location)
	request, err = normalizeFollowLogRequest(FollowLogRequest{Since: timePointer(local)}, now)
	if err != nil {
		t.Fatal(err)
	}
	if request.Since.Location() != time.UTC {
		t.Fatalf("since location = %s, want UTC", request.Since.Location())
	}
}

func TestNormalizeFollowLogRequestRejectsInvalidRanges(t *testing.T) {
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		request FollowLogRequest
	}{
		{"since in future", FollowLogRequest{Since: timePointer(now.Add(time.Second))}},
		{"nanosecond in future", FollowLogRequest{Since: timePointer(now.Add(time.Nanosecond))}},
		{"zero start", FollowLogRequest{Since: timePointer(time.Time{})}},
		{"zero tail", FollowLogRequest{Tail: intPointer(0)}},
		{"negative tail", FollowLogRequest{Tail: intPointer(-1)}},
		{"tail too large", FollowLogRequest{Tail: intPointer(containers.MaxLogTail + 1)}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := normalizeFollowLogRequest(test.request, now); err == nil || !errors.Is(err, fs.ErrInvalid) {
				t.Fatalf("normalizeFollowLogRequest() = %v, want fs.ErrInvalid", err)
			}
		})
	}
}

func TestFollowLogsValidatesIdentifiersBeforeStore(t *testing.T) {
	service := &Service{}
	ctx := context.Background()
	if _, err := service.FollowLogs(ctx, uuid.Nil, uuid.New(), FollowLogRequest{}); err == nil || !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("FollowLogs() with nil project = %v, want fs.ErrInvalid", err)
	}
	if _, err := service.FollowLogs(ctx, uuid.New(), uuid.Nil, FollowLogRequest{}); err == nil || !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("FollowLogs() with nil container = %v, want fs.ErrInvalid", err)
	}
	if _, err := service.FollowLogs(ctx, uuid.New(), uuid.New(), FollowLogRequest{}); err == nil || !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("FollowLogs() without dependencies = %v, want fs.ErrInvalid", err)
	}
}

func TestLogStreamWithoutDockerStream(t *testing.T) {
	var stream *LogStream
	if _, err := stream.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("Next() = %v, want io.EOF", err)
	}
	if reason := stream.EndReason(context.Background()); reason != containers.LogEndClosed {
		t.Fatalf("EndReason() = %q, want %q", reason, containers.LogEndClosed)
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("Close() = %v", err)
	}
	empty := &LogStream{}
	if _, err := empty.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("Next() of an empty stream = %v, want io.EOF", err)
	}
	if err := empty.Close(); err != nil {
		t.Fatalf("Close() of an empty stream = %v", err)
	}
}
