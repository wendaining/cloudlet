package controlplane

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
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
