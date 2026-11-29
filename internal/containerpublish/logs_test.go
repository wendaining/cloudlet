package containerpublish

import (
	"context"
	"errors"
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
