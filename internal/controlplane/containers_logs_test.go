package controlplane

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/wendaining/cloudlet/internal/containers"
)

func TestWriteSSEEventKeepsOneDataLine(t *testing.T) {
	var frame bytes.Buffer
	event := containerLogEvent{Stream: "stdout", Message: "first\nsecond\r\n\x00"}
	if err := writeSSEEvent(&frame, "log", event); err != nil {
		t.Fatal(err)
	}
	output := frame.String()
	if !strings.HasPrefix(output, "event: log\n") || !strings.HasSuffix(output, "\n\n") {
		t.Fatalf("frame = %q", output)
	}
	dataLines := 0
	var data string
	for _, line := range strings.Split(strings.TrimSuffix(output, "\n\n"), "\n") {
		if strings.HasPrefix(line, "data: ") {
			dataLines++
			data = strings.TrimPrefix(line, "data: ")
		}
	}
	if dataLines != 1 {
		t.Fatalf("frame has %d data lines: %q", dataLines, output)
	}
	var decoded containerLogEvent
	if err := json.Unmarshal([]byte(data), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded != event {
		t.Fatalf("decoded event = %+v, want %+v", decoded, event)
	}
	if strings.Contains(output, "\r") {
		t.Fatalf("frame contains a raw carriage return: %q", output)
	}
}

func TestWriteSSEEventOmitsEmptyTruncation(t *testing.T) {
	var frame bytes.Buffer
	if err := writeSSEEvent(&frame, "log", containerLogEvent{Stream: "stderr", Message: "problem\n"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(frame.String(), "truncated") {
		t.Fatalf("frame declares truncation: %q", frame.String())
	}
	frame.Reset()
	if err := writeSSEEvent(&frame, "log", containerLogEvent{Stream: "stderr", Message: "cut", Truncated: true}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(frame.String(), `"truncated":true`) {
		t.Fatalf("frame does not declare truncation: %q", frame.String())
	}
}

func TestWriteSSEEventReplacesInvalidUTF8(t *testing.T) {
	var frame bytes.Buffer
	if err := writeSSEEvent(&frame, "log", containerLogEvent{Stream: "stdout", Message: string([]byte{0xff, 'a'})}); err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(frame.String()) {
		t.Fatalf("frame is not valid UTF-8: %q", frame.String())
	}
	if !strings.Contains(frame.String(), "\uFFFD") {
		t.Fatalf("frame does not contain a replacement rune: %q", frame.String())
	}
}

func TestWriteSSEEventReportsEncodingFailure(t *testing.T) {
	var frame bytes.Buffer
	if err := writeSSEEvent(&frame, "log", map[string]any{"bad": func() {}}); err == nil {
		t.Fatal("writeSSEEvent() accepted an unencodable payload")
	}
	if frame.Len() != 0 {
		t.Fatalf("writeSSEEvent() wrote %q before failing", frame.String())
	}
}

func TestReadContainerLogUpdatesKeepsFinalRecordBeforeEOF(t *testing.T) {
	reads := 0
	next := func() (containers.LogRecord, error) {
		reads++
		if reads == 1 {
			return containers.LogRecord{Entry: containers.LogEntry{Stream: "stdout", Message: "final\n"}}, nil
		}
		return containers.LogRecord{}, io.EOF
	}
	updates := readContainerLogUpdates(context.Background(), next)
	first, ok := <-updates
	if !ok || first.err != nil {
		t.Fatalf("first update = %+v, %t, want a record", first, ok)
	}
	if first.record.Entry.Stream != "stdout" || first.record.Entry.Message != "final\n" {
		t.Fatalf("first update = %+v, want the final record", first)
	}
	second, ok := <-updates
	if !ok || !errors.Is(second.err, io.EOF) {
		t.Fatalf("second update = %+v, %t, want io.EOF", second, ok)
	}
	if _, ok := <-updates; ok {
		t.Fatal("update channel is not closed after the terminal error")
	}
}

func TestReadContainerLogUpdatesStopsWhenCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	updates := readContainerLogUpdates(ctx, func() (containers.LogRecord, error) {
		return containers.LogRecord{Entry: containers.LogEntry{Stream: "stdout", Message: "pending\n"}}, nil
	})
	cancel()
	drained := make(chan struct{})
	go func() {
		for range updates {
		}
		close(drained)
	}()
	select {
	case <-drained:
	case <-time.After(5 * time.Second):
		t.Fatal("draining the update channel did not finish after cancellation")
	}
}
