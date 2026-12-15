package containers

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestParseEngineTime(t *testing.T) {
	when, err := parseEngineTime("2026-12-15T20:30:10.987654321+08:00")
	want := time.Date(2026, 12, 15, 12, 30, 10, 987654321, time.UTC)
	if err != nil || !when.Equal(want) || when.Location() != time.UTC {
		t.Fatalf("Docker clock = %v (%v), want %v UTC", when, err, want)
	}
	for _, value := range []string{"", "2026-12-15", "0001-01-01T00:00:00Z", "invalid"} {
		if got, err := parseEngineTime(value); err == nil || !got.IsZero() {
			t.Fatalf("invalid Docker clock %q accepted as %v", value, got)
		}
	}
}

func validLogOptions() LogOptions {
	return LogOptions{
		Since:    time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC),
		Until:    time.Date(2026, 11, 29, 10, 15, 0, 0, time.UTC),
		Tail:     200,
		MaxBytes: 4096,
	}
}

func logFrame(stream byte, payload string) []byte {
	frame := make([]byte, 8+len(payload))
	frame[0] = stream
	binary.BigEndian.PutUint32(frame[4:8], uint32(len(payload)))
	copy(frame[8:], payload)
	return frame
}

func TestLogOptionsValidate(t *testing.T) {
	if err := validLogOptions().validate(); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		change func(*LogOptions)
	}{
		{"missing since", func(o *LogOptions) { o.Since = time.Time{} }},
		{"missing until", func(o *LogOptions) { o.Until = time.Time{} }},
		{"until before since", func(o *LogOptions) { o.Until = o.Since.Add(-time.Second) }},
		{"window too wide", func(o *LogOptions) { o.Since = o.Until.Add(-MaxLogWindow - time.Second) }},
		{"zero tail", func(o *LogOptions) { o.Tail = 0 }},
		{"negative tail", func(o *LogOptions) { o.Tail = -1 }},
		{"tail too large", func(o *LogOptions) { o.Tail = MaxLogTail + 1 }},
		{"zero byte limit", func(o *LogOptions) { o.MaxBytes = 0 }},
		{"negative byte limit", func(o *LogOptions) { o.MaxBytes = -1 }},
		{"byte limit too large", func(o *LogOptions) { o.MaxBytes = MaxLogBytes + 1 }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			options := validLogOptions()
			test.change(&options)
			if err := options.validate(); err == nil || !errors.Is(err, fs.ErrInvalid) {
				t.Fatalf("validate() = %v, want fs.ErrInvalid", err)
			}
		})
	}
}

func TestLogOptionsValidateAcceptsBoundaries(t *testing.T) {
	options := validLogOptions()
	options.Since = options.Until.Add(-MaxLogWindow)
	options.Tail = MaxLogTail
	options.MaxBytes = MaxLogBytes
	if err := options.validate(); err != nil {
		t.Fatal(err)
	}
	options.Tail = 1
	options.MaxBytes = 1
	options.Since = options.Until
	if err := options.validate(); err != nil {
		t.Fatal(err)
	}
}

func TestReadLogStreamDemultiplexesStdoutAndStderr(t *testing.T) {
	var stream bytes.Buffer
	stream.Write(logFrame(1, "first\n"))
	stream.Write(logFrame(2, "problem\n"))
	stream.Write(logFrame(1, "last\n"))

	result, err := readLogStream(&stream, false, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if result.Truncated {
		t.Fatal("result is truncated, want all frames")
	}
	if result.Bytes != len("first\nproblem\nlast\n") {
		t.Fatalf("bytes = %d", result.Bytes)
	}
	want := []LogEntry{
		{Stream: LogStreamStdout, Message: "first\n"},
		{Stream: LogStreamStderr, Message: "problem\n"},
		{Stream: LogStreamStdout, Message: "last\n"},
	}
	if len(result.Entries) != len(want) {
		t.Fatalf("entries = %+v, want %d entries", result.Entries, len(want))
	}
	for index := range want {
		if result.Entries[index] != want[index] {
			t.Fatalf("entry %d = %+v, want %+v", index, result.Entries[index], want[index])
		}
	}
}

func TestReadLogStreamSkipsEmptyFrames(t *testing.T) {
	var stream bytes.Buffer
	stream.Write(logFrame(1, ""))
	stream.Write(logFrame(2, "only\n"))

	result, err := readLogStream(&stream, false, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 1 || result.Entries[0].Stream != LogStreamStderr || result.Entries[0].Message != "only\n" {
		t.Fatalf("entries = %+v", result.Entries)
	}
	if result.Bytes != len("only\n") {
		t.Fatalf("bytes = %d", result.Bytes)
	}
}

func TestReadLogStreamTruncatesAtByteLimit(t *testing.T) {
	var stream bytes.Buffer
	stream.Write(logFrame(1, strings.Repeat("a", 100)))
	stream.Write(logFrame(2, "never\n"))

	result, err := readLogStream(&stream, false, 32)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Truncated {
		t.Fatal("result is not truncated")
	}
	if result.Bytes != 32 {
		t.Fatalf("bytes = %d, want 32", result.Bytes)
	}
	if len(result.Entries) != 1 || result.Entries[0].Stream != LogStreamStdout || result.Entries[0].Message != strings.Repeat("a", 32) {
		t.Fatalf("entries = %+v", result.Entries)
	}
}

func TestReadLogStreamBoundsRecordCount(t *testing.T) {
	var stream bytes.Buffer
	for index := 0; index < MaxLogEntries+1; index++ {
		stream.Write(logFrame(1, "x"))
	}

	result, err := readLogStream(&stream, false, MaxLogBytes)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Truncated {
		t.Fatal("result is not truncated at the record limit")
	}
	if len(result.Entries) != MaxLogEntries || result.Bytes != MaxLogEntries {
		t.Fatalf("entries = %d, bytes = %d, want %d", len(result.Entries), result.Bytes, MaxLogEntries)
	}

	stream.Reset()
	for index := 0; index < MaxLogEntries; index++ {
		stream.Write(logFrame(1, "x"))
	}
	result, err = readLogStream(&stream, false, MaxLogBytes)
	if err != nil {
		t.Fatal(err)
	}
	if result.Truncated || len(result.Entries) != MaxLogEntries {
		t.Fatalf("exact record limit = %+v, want no truncation", result)
	}
}

func TestReadLogStreamReportsNoTruncationAtExactLimit(t *testing.T) {
	var stream bytes.Buffer
	stream.Write(logFrame(1, strings.Repeat("b", 32)))

	result, err := readLogStream(&stream, false, 32)
	if err != nil {
		t.Fatal(err)
	}
	if result.Truncated {
		t.Fatal("result is truncated at an exact fit")
	}
	if result.Bytes != 32 || len(result.Entries) != 1 {
		t.Fatalf("result = %+v", result)
	}
}

func TestReadLogStreamKeepsValidUTF8WhenCut(t *testing.T) {
	payload := "你好世界"
	if len(payload) != 12 {
		t.Fatalf("payload bytes = %d", len(payload))
	}
	var stream bytes.Buffer
	stream.Write(logFrame(1, payload))

	result, err := readLogStream(&stream, false, 7)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Truncated || result.Bytes != 6 {
		t.Fatalf("result = %+v, want truncated at 6 encoded bytes", result)
	}
	if len(result.Entries) != 1 || !utf8.ValidString(result.Entries[0].Message) {
		t.Fatalf("message %q is not valid UTF-8", result.Entries[0].Message)
	}
	if message := result.Entries[0].Message; message != "你好" || len(message) > 7 || len(message) != result.Bytes {
		t.Fatalf("message = %q (%d bytes), bytes = %d, want %q", message, len(message), result.Bytes, "你好")
	}
}

func TestReadLogStreamBoundsEncodedBytes(t *testing.T) {
	tests := []struct {
		name     string
		tty      bool
		payload  []byte
		maxBytes int
		wantSize int
		wantCut  bool
	}{
		{
			name:     "multiplexed partial rune at limit",
			payload:  append(bytes.Repeat([]byte("a"), 1022), []byte("你")...),
			maxBytes: 1024,
			wantSize: 1022,
			wantCut:  true,
		},
		{
			name:     "multiplexed replacement fits at limit",
			payload:  append(append(bytes.Repeat([]byte("a"), 1021), 0xff), 'z'),
			maxBytes: 1024,
			wantSize: 1024,
			wantCut:  true,
		},
		{
			name:     "tty partial rune at limit",
			tty:      true,
			payload:  append(bytes.Repeat([]byte("a"), 1022), []byte("你")...),
			maxBytes: 1024,
			wantSize: 1022,
			wantCut:  true,
		},
		{
			name:     "tty replacement fits under limit",
			tty:      true,
			payload:  append(bytes.Repeat([]byte("a"), 1021), 0xff),
			maxBytes: 1024,
			wantSize: 1024,
			wantCut:  false,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var reader *bytes.Reader
			if test.tty {
				reader = bytes.NewReader(test.payload)
			} else {
				reader = bytes.NewReader(logFrame(1, string(test.payload)))
			}
			result, err := readLogStream(reader, test.tty, test.maxBytes)
			if err != nil {
				t.Fatal(err)
			}
			if result.Bytes != test.wantSize {
				t.Fatalf("bytes = %d, want %d", result.Bytes, test.wantSize)
			}
			if result.Truncated != test.wantCut {
				t.Fatalf("truncated = %t, want %t", result.Truncated, test.wantCut)
			}
			if len(result.Entries) != 1 {
				t.Fatalf("entries = %d, want 1", len(result.Entries))
			}
			message := result.Entries[0].Message
			if len(message) != result.Bytes || len(message) > test.maxBytes {
				t.Fatalf("message bytes = %d, result bytes = %d, limit = %d", len(message), result.Bytes, test.maxBytes)
			}
			if !utf8.ValidString(message) {
				t.Fatalf("message %q is not valid UTF-8", message)
			}
		})
	}
}

func TestReadLogStreamRejectsMalformedFrames(t *testing.T) {
	tests := []struct {
		name   string
		stream []byte
	}{
		{"short header", []byte{1, 0, 0, 0}},
		{"unknown stream", logFrame(3, "data")},
		{"reserved byte", func() []byte {
			frame := logFrame(1, "data")
			frame[1] = 1
			return frame
		}()},
		{"short payload", func() []byte {
			frame := logFrame(1, "data")
			return frame[:len(frame)-1]
		}()},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := readLogStream(bytes.NewReader(test.stream), false, 4096); err == nil || !errors.Is(err, fs.ErrInvalid) {
				t.Fatalf("readLogStream() = %v, want fs.ErrInvalid", err)
			}
		})
	}
}

func TestReadLogStreamTTY(t *testing.T) {
	result, err := readLogStream(strings.NewReader("tty-output\n"), true, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if result.Truncated || result.Bytes != len("tty-output\n") || len(result.Entries) != 1 {
		t.Fatalf("result = %+v", result)
	}
	if result.Entries[0].Stream != LogStreamStdout || result.Entries[0].Message != "tty-output\n" {
		t.Fatalf("entry = %+v", result.Entries[0])
	}

	result, err = readLogStream(strings.NewReader("abcdef"), true, 3)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Truncated || result.Bytes != 3 || result.Entries[0].Message != "abc" {
		t.Fatalf("bounded TTY result = %+v", result)
	}
}

func TestLogsValidatesBeforeDocker(t *testing.T) {
	// A nil Docker client proves invalid ownership, container identity and
	// options are rejected before any Engine call.
	adapter := &Adapter{}
	ctx := context.Background()

	if _, err := adapter.Logs(ctx, validOwnership(), "0123456789ab", LogOptions{}); err == nil || !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("Logs() with invalid options = %v, want fs.ErrInvalid", err)
	}
	if _, err := adapter.Logs(ctx, Ownership{}, "0123456789ab", validLogOptions()); err == nil || !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("Logs() with invalid ownership = %v, want fs.ErrInvalid", err)
	}
	if _, err := adapter.Logs(ctx, validOwnership(), "not-a-container-id", validLogOptions()); err == nil || !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("Logs() with invalid container ID = %v, want fs.ErrInvalid", err)
	}
}

func validFollowLogOptions() FollowLogOptions {
	return FollowLogOptions{
		Since: time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC),
		Tail:  200,
	}
}

func TestFollowLogOptionsValidate(t *testing.T) {
	if err := validFollowLogOptions().validate(); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		change func(*FollowLogOptions)
	}{
		{"missing since", func(o *FollowLogOptions) { o.Since = time.Time{} }},
		{"zero tail", func(o *FollowLogOptions) { o.Tail = 0 }},
		{"negative tail", func(o *FollowLogOptions) { o.Tail = -1 }},
		{"tail too large", func(o *FollowLogOptions) { o.Tail = MaxLogTail + 1 }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			options := validFollowLogOptions()
			test.change(&options)
			if err := options.validate(); err == nil || !errors.Is(err, fs.ErrInvalid) {
				t.Fatalf("validate() = %v, want fs.ErrInvalid", err)
			}
		})
	}
	options := validFollowLogOptions()
	options.Tail = MaxLogTail
	if err := options.validate(); err != nil {
		t.Fatal(err)
	}
	options.Tail = 1
	if err := options.validate(); err != nil {
		t.Fatal(err)
	}
}

func TestFollowLogsValidatesBeforeDocker(t *testing.T) {
	// A nil Docker client proves invalid ownership, container identity and
	// options are rejected before any Engine call.
	adapter := &Adapter{}
	ctx := context.Background()

	if _, err := adapter.FollowLogs(ctx, validOwnership(), "0123456789ab", FollowLogOptions{}); err == nil || !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("FollowLogs() with invalid options = %v, want fs.ErrInvalid", err)
	}
	if _, err := adapter.FollowLogs(ctx, Ownership{}, "0123456789ab", validFollowLogOptions()); err == nil || !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("FollowLogs() with invalid ownership = %v, want fs.ErrInvalid", err)
	}
	if _, err := adapter.FollowLogs(ctx, validOwnership(), "not-a-container-id", validFollowLogOptions()); err == nil || !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("FollowLogs() with invalid container ID = %v, want fs.ErrInvalid", err)
	}
}

func TestLogFrameReaderDecodesMultiplexedRecords(t *testing.T) {
	var stream bytes.Buffer
	stream.Write(logFrame(1, "first\n"))
	stream.Write(logFrame(2, "problem\n"))
	stream.Write(logFrame(1, ""))
	stream.Write(logFrame(1, "last\n"))

	reader := newLogFrameReader(&stream, false, MaxFollowFrameBytes)
	want := []LogEntry{
		{Stream: LogStreamStdout, Message: "first\n"},
		{Stream: LogStreamStderr, Message: "problem\n"},
		{Stream: LogStreamStdout, Message: "last\n"},
	}
	for index, expected := range want {
		record, err := reader.next()
		if err != nil {
			t.Fatalf("record %d: %v", index, err)
		}
		if record.Truncated || record.Entry != expected {
			t.Fatalf("record %d = %+v, want %+v", index, record, expected)
		}
	}
	if record, err := reader.next(); !errors.Is(err, io.EOF) {
		t.Fatalf("next() after the last record = %+v, %v, want io.EOF", record, err)
	}
}

func TestLogFrameReaderTruncatesOversizedRecord(t *testing.T) {
	var stream bytes.Buffer
	stream.Write(logFrame(1, strings.Repeat("a", 40)))
	stream.Write(logFrame(2, "after\n"))

	reader := newLogFrameReader(&stream, false, 16)
	record, err := reader.next()
	if err != nil {
		t.Fatal(err)
	}
	if !record.Truncated || record.Entry.Stream != LogStreamStdout || record.Entry.Message != strings.Repeat("a", 16) {
		t.Fatalf("oversized record = %+v", record)
	}
	next, err := reader.next()
	if err != nil {
		t.Fatal(err)
	}
	if next.Truncated || next.Entry.Stream != LogStreamStderr || next.Entry.Message != "after\n" {
		t.Fatalf("record after an oversized record = %+v", next)
	}
}

func TestLogFrameReaderBoundsInvalidUTF8(t *testing.T) {
	var stream bytes.Buffer
	stream.Write(logFrame(1, string([]byte{0xff, 0xfe, 'a'})))

	reader := newLogFrameReader(&stream, false, 4)
	record, err := reader.next()
	if err != nil {
		t.Fatal(err)
	}
	// Two invalid bytes collapse into one replacement rune, which fits with
	// the following ASCII byte.
	if record.Truncated || record.Entry.Message != "\uFFFD"+"a" {
		t.Fatalf("record = %+v", record)
	}

	stream.Reset()
	stream.Write(logFrame(1, string([]byte{0xff, 0xff, 0xff, 0xff})))
	reader = newLogFrameReader(&stream, false, 4)
	record, err = reader.next()
	if err != nil {
		t.Fatal(err)
	}
	if record.Truncated || record.Entry.Message != "\uFFFD" {
		t.Fatalf("collapsed invalid UTF-8 record = %+v", record)
	}
}

func TestLogFrameReaderRejectsMalformedRecords(t *testing.T) {
	tests := []struct {
		name   string
		stream []byte
	}{
		{"short header", []byte{1, 0, 0, 0}},
		{"unknown stream", logFrame(3, "data")},
		{"reserved byte", func() []byte {
			frame := logFrame(1, "data")
			frame[1] = 1
			return frame
		}()},
		{"short payload", func() []byte {
			frame := logFrame(1, "data")
			return frame[:len(frame)-1]
		}()},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reader := newLogFrameReader(bytes.NewReader(test.stream), false, MaxFollowFrameBytes)
			if _, err := reader.next(); err == nil || !errors.Is(err, fs.ErrInvalid) {
				t.Fatalf("next() = %v, want fs.ErrInvalid", err)
			}
		})
	}
}

func TestLogFrameReaderTTYChunks(t *testing.T) {
	reader := newLogFrameReader(strings.NewReader("abcdefgh"), true, 4)
	var messages []string
	for {
		record, err := reader.next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if record.Truncated || record.Entry.Stream != LogStreamStdout {
			t.Fatalf("TTY record = %+v", record)
		}
		messages = append(messages, record.Entry.Message)
	}
	if strings.Join(messages, "") != "abcdefgh" {
		t.Fatalf("TTY messages = %q", messages)
	}
	if len(messages) < 2 {
		t.Fatalf("TTY reader returned %d chunks, want bounded chunks", len(messages))
	}
}

func TestLogStreamCloseIsIdempotent(t *testing.T) {
	var closed bool
	stream := &LogStream{
		body:   closeFunc(func() error { closed = true; return nil }),
		cancel: func() {},
		reader: newLogFrameReader(strings.NewReader(""), false, 16),
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	if !closed {
		t.Fatal("Close() did not close the Docker stream")
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("Next() after Close() = %v, want io.EOF", err)
	}
	if reason := stream.EndReason(context.Background()); reason != LogEndClosed {
		t.Fatalf("EndReason() without an adapter = %q, want %q", reason, LogEndClosed)
	}
}

type closeFunc func() error

func (f closeFunc) Read([]byte) (int, error) { return 0, io.EOF }
func (f closeFunc) Close() error             { return f() }
