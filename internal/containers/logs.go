package containers

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/moby/moby/client"
)

// EngineTime returns the clock used to timestamp container logs. A Docker
// virtual machine and its management API may have different wall clocks.
func (a *Adapter) EngineTime(ctx context.Context) (time.Time, error) {
	info, err := a.docker.Info(ctx, client.InfoOptions{})
	if err != nil {
		return time.Time{}, fmt.Errorf("read Docker Engine clock: %w", err)
	}
	return parseEngineTime(info.Info.SystemTime)
}

func parseEngineTime(value string) (time.Time, error) {
	now, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse Docker Engine clock %q: %w", value, err)
	}
	if now.IsZero() {
		return time.Time{}, errors.New("Docker Engine returned a zero timestamp")
	}
	return now.UTC(), nil
}

const (
	// DefaultLogWindow is the default lower bound for one bounded log read.
	DefaultLogWindow = 15 * time.Minute
	// MaxLogWindow is the longest accepted log time range.
	MaxLogWindow = time.Hour
	// DefaultLogTail is the default number of trailing log lines.
	DefaultLogTail = 200
	// MaxLogTail is the largest accepted number of trailing log lines.
	MaxLogTail = 1000
	// MaxLogBytes is the largest accepted encoded log payload.
	MaxLogBytes = 64 << 10
	// MaxLogEntries bounds the number of decoded Docker log records so a
	// stream of tiny writes cannot inflate the JSON response.
	MaxLogEntries = 2000
	// MaxFollowFrameBytes is the largest payload decoded from one Docker log
	// record of a followed stream. Docker log drivers split records at 16 KiB;
	// the larger bound keeps a malformed stream from allocating an unbounded
	// buffer. A larger record is truncated to this size and reported as such.
	MaxFollowFrameBytes = 64 << 10
)

const (
	// LogEndStopped reports that the followed Docker container stopped, exited
	// or was removed.
	LogEndStopped = "container_stopped"
	// LogEndClosed reports that Docker ended the stream while the container
	// still reported running.
	LogEndClosed = "stream_closed"
)

const (
	// LogStreamStdout marks a standard output entry.
	LogStreamStdout = "stdout"
	// LogStreamStderr marks a standard error entry.
	LogStreamStderr = "stderr"
)

// LogOptions bounds one Docker log read. Since and Until are required and
// describe a closed time range of at most MaxLogWindow. Tail limits the number
// of trailing lines Docker returns, and MaxBytes limits the decoded payload.
type LogOptions struct {
	Since    time.Time
	Until    time.Time
	Tail     int
	MaxBytes int
}

// LogEntry is one stdout or stderr payload returned by Docker. Docker frames
// follow the order of writes in the container, so a message may contain
// multiple lines or a partial line.
type LogEntry struct {
	Stream  string
	Message string
}

// LogResult is a bounded log snapshot. Truncated reports that more payload or
// records were available than MaxBytes or MaxLogEntries allowed. Bytes is the
// encoded byte length of Entries after UTF-8 validation.
type LogResult struct {
	Entries   []LogEntry
	Truncated bool
	Bytes     int
}

// LogRecord is one entry of a followed log stream. Truncated reports that the
// Docker record exceeded MaxFollowFrameBytes and its payload was cut. The
// remainder of that record is discarded so later records keep their boundaries.
type LogRecord struct {
	Entry     LogEntry
	Truncated bool
}

// FollowLogOptions selects the historical part of a followed log stream. Since
// is required and Tail must be between 1 and MaxLogTail. Docker replays at most
// Tail trailing records written at or after Since and then continues with new
// output until the stream ends or the context is canceled.
type FollowLogOptions struct {
	Since time.Time
	Tail  int
}

// LogStream is one open followed Docker log stream. Next returns records in
// Docker write order. io.EOF reports that Docker ended the stream, which
// happens when the container exits or is removed. Close releases the Docker
// connection and must be called by the owner. Close may be called concurrently
// with Next to unblock a waiting read.
type LogStream struct {
	adapter   *Adapter
	ownership Ownership
	id        string
	body      io.ReadCloser
	cancel    context.CancelFunc
	reader    *logFrameReader
	closeOnce sync.Once
	closeErr  error
}

// FollowLogs opens a followed log stream for a container that belongs to the
// requested ownership. It inspects the container ownership before reading any
// log content, then asks Docker for the last Tail records written at or after
// Since and keeps the response open for new output. Containers created without
// a TTY keep stdout and stderr identity; a TTY container produces a single
// stdout stream. A container that no longer exists returns ErrNotFound, and a
// container with different ownership labels returns ErrNotOwned.
//
// The stream owns a Docker connection. The caller must call Close, which also
// cancels the stream when the context is canceled. Docker closes the response
// when the context is canceled, so a blocked Next returns and the connection is
// released without leaving a goroutine behind.
func (a *Adapter) FollowLogs(ctx context.Context, ownership Ownership, id string, options FollowLogOptions) (*LogStream, error) {
	if err := options.validate(); err != nil {
		return nil, err
	}
	info, err := a.inspectOwned(ctx, ownership, id)
	if err != nil {
		return nil, err
	}
	streamCtx, cancel := context.WithCancel(ctx)
	logs, err := a.docker.ContainerLogs(streamCtx, id, client.ContainerLogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Since:      options.Since.UTC().Format(time.RFC3339Nano),
		Tail:       strconv.Itoa(options.Tail),
		Follow:     true,
	})
	if err != nil {
		cancel()
		return nil, dockerOperationError("follow logs from", id, err)
	}
	tty := info.Config != nil && info.Config.Tty
	return &LogStream{
		adapter:   a,
		ownership: ownership,
		id:        id,
		body:      logs,
		cancel:    cancel,
		reader:    newLogFrameReader(logs, tty, MaxFollowFrameBytes),
	}, nil
}

func (o FollowLogOptions) validate() error {
	if o.Since.IsZero() {
		return fmt.Errorf("validate container follow log options: since is required: %w", fs.ErrInvalid)
	}
	if o.Tail < 1 || o.Tail > MaxLogTail {
		return fmt.Errorf("validate container follow log options: tail must be between 1 and %d: %w", MaxLogTail, fs.ErrInvalid)
	}
	return nil
}

// Next returns the next record of the followed stream. It blocks until Docker
// produces a record, the stream ends with io.EOF or the stream context is
// canceled.
func (s *LogStream) Next() (LogRecord, error) {
	if s == nil || s.reader == nil {
		return LogRecord{}, io.EOF
	}
	return s.reader.next()
}

// Close releases the Docker log connection. It is safe to call more than once
// and from another goroutine than Next. A close error caused by an already
// canceled stream context is not reported.
func (s *LogStream) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		if s.cancel != nil {
			s.cancel()
		}
		if s.body != nil {
			if err := s.body.Close(); err != nil && !errors.Is(err, context.Canceled) {
				s.closeErr = fmt.Errorf("close Docker log stream for container %s: %w", s.id, err)
			}
		}
	})
	return s.closeErr
}

// EndReason classifies why Next returned io.EOF or an error. It inspects the
// Docker container with a short timeout. A container that no longer exists or
// is not running is LogEndStopped, and a stream that ended while the container
// still runs is LogEndClosed. The reason is LogEndClosed when Docker cannot be
// inspected.
func (s *LogStream) EndReason(ctx context.Context) string {
	if s == nil || s.adapter == nil {
		return LogEndClosed
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	info, err := s.adapter.inspectOwned(ctx, s.ownership, s.id)
	switch {
	case errors.Is(err, ErrNotFound):
		return LogEndStopped
	case err != nil:
		return LogEndClosed
	case info.State == nil || !info.State.Running:
		return LogEndStopped
	default:
		return LogEndClosed
	}
}

// Logs reads a bounded snapshot of the standard output and standard error of a
// container that belongs to the requested ownership. It inspects the container
// ownership before reading any log content. Containers created without a TTY
// use Docker's multiplexed stream format, so stdout and stderr keep their
// identity. A container that no longer exists returns ErrNotFound, and a
// container with different ownership labels returns ErrNotOwned.
func (a *Adapter) Logs(ctx context.Context, ownership Ownership, id string, options LogOptions) (LogResult, error) {
	if err := options.validate(); err != nil {
		return LogResult{}, err
	}
	info, err := a.inspectOwned(ctx, ownership, id)
	if err != nil {
		return LogResult{}, err
	}
	logs, err := a.docker.ContainerLogs(ctx, id, client.ContainerLogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Since:      options.Since.UTC().Format(time.RFC3339Nano),
		Until:      options.Until.UTC().Format(time.RFC3339Nano),
		Tail:       strconv.Itoa(options.Tail),
	})
	if err != nil {
		return LogResult{}, dockerOperationError("read logs from", id, err)
	}
	defer logs.Close()
	tty := info.Config != nil && info.Config.Tty
	result, err := readLogStream(logs, tty, options.MaxBytes)
	if err != nil {
		return LogResult{}, fmt.Errorf("read logs from container %s: %w", id, err)
	}
	return result, nil
}

func (o LogOptions) validate() error {
	if o.Since.IsZero() {
		return fmt.Errorf("validate container log options: since is required: %w", fs.ErrInvalid)
	}
	if o.Until.IsZero() {
		return fmt.Errorf("validate container log options: until is required: %w", fs.ErrInvalid)
	}
	if o.Until.Before(o.Since) {
		return fmt.Errorf("validate container log options: until must not be before since: %w", fs.ErrInvalid)
	}
	if o.Until.Sub(o.Since) > MaxLogWindow {
		return fmt.Errorf("validate container log options: time range must not exceed %s: %w", MaxLogWindow, fs.ErrInvalid)
	}
	if o.Tail < 1 || o.Tail > MaxLogTail {
		return fmt.Errorf("validate container log options: tail must be between 1 and %d: %w", MaxLogTail, fs.ErrInvalid)
	}
	if o.MaxBytes < 1 || o.MaxBytes > MaxLogBytes {
		return fmt.Errorf("validate container log options: byte limit must be between 1 and %d: %w", MaxLogBytes, fs.ErrInvalid)
	}
	return nil
}

// readLogStream decodes either Docker's multiplexed log format or the raw
// stream of a TTY container. The returned payload never exceeds maxBytes.
func readLogStream(reader io.Reader, tty bool, maxBytes int) (LogResult, error) {
	if tty {
		return readTTYLogs(reader, maxBytes)
	}
	return readMultiplexedLogs(reader, maxBytes)
}

func readMultiplexedLogs(reader io.Reader, maxBytes int) (LogResult, error) {
	buffered := bufio.NewReader(reader)
	result := LogResult{Entries: []LogEntry{}}
	for {
		if result.Bytes >= maxBytes || len(result.Entries) >= MaxLogEntries {
			// Docker closes the response after the existing log records when
			// follow is disabled. Peek distinguishes an exact fit from a
			// response that was cut at a limit.
			if _, err := buffered.Peek(1); err == nil {
				result.Truncated = true
			} else if !errors.Is(err, io.EOF) {
				return LogResult{}, fmt.Errorf("check for additional Docker log records: %w", err)
			}
			return result, nil
		}
		header := make([]byte, 8)
		if _, err := io.ReadFull(buffered, header); err != nil {
			if errors.Is(err, io.EOF) {
				return result, nil
			}
			if errors.Is(err, io.ErrUnexpectedEOF) {
				return LogResult{}, fmt.Errorf("read Docker log record header: %w: %w", fs.ErrInvalid, err)
			}
			return LogResult{}, fmt.Errorf("read Docker log record header: %w", err)
		}
		stream, size, err := decodeLogFrameHeader(header)
		if err != nil {
			return LogResult{}, err
		}
		remaining := maxBytes - result.Bytes
		if int64(size) > int64(remaining) {
			payload := make([]byte, remaining)
			if _, err := io.ReadFull(buffered, payload); err != nil {
				if errors.Is(err, io.ErrUnexpectedEOF) {
					return LogResult{}, fmt.Errorf("read Docker log payload: %w: %w", fs.ErrInvalid, err)
				}
				return LogResult{}, fmt.Errorf("read Docker log payload: %w", err)
			}
			message, _ := boundedLogMessage(payload, remaining)
			if message != "" {
				result.Entries = append(result.Entries, LogEntry{Stream: stream, Message: message})
				result.Bytes += len(message)
			}
			result.Truncated = true
			return result, nil
		}
		payload := make([]byte, int(size))
		if _, err := io.ReadFull(buffered, payload); err != nil {
			if errors.Is(err, io.ErrUnexpectedEOF) {
				return LogResult{}, fmt.Errorf("read Docker log payload: %w: %w", fs.ErrInvalid, err)
			}
			return LogResult{}, fmt.Errorf("read Docker log payload: %w", err)
		}
		message, complete := boundedLogMessage(payload, remaining)
		if message != "" {
			result.Entries = append(result.Entries, LogEntry{Stream: stream, Message: message})
			result.Bytes += len(message)
		}
		if !complete {
			result.Truncated = true
			return result, nil
		}
	}
}

func readTTYLogs(reader io.Reader, maxBytes int) (LogResult, error) {
	payload, err := io.ReadAll(io.LimitReader(reader, int64(maxBytes)+1))
	if err != nil {
		return LogResult{}, fmt.Errorf("read TTY log stream: %w", err)
	}
	result := LogResult{Entries: []LogEntry{}}
	truncated := len(payload) > maxBytes
	if truncated {
		payload = payload[:maxBytes]
	}
	message, complete := boundedLogMessage(payload, maxBytes)
	if !complete {
		truncated = true
	}
	result.Truncated = truncated
	result.Bytes = len(message)
	if message != "" {
		result.Entries = append(result.Entries, LogEntry{Stream: LogStreamStdout, Message: message})
	}
	return result, nil
}

// boundedLogMessage returns a valid UTF-8 message whose encoded byte length
// does not exceed maxBytes. complete reports whether all payload bytes were
// represented. A byte-limited cut that would need a replacement character
// stops before the cut instead of growing the message beyond the limit.
func boundedLogMessage(payload []byte, maxBytes int) (string, bool) {
	if maxBytes <= 0 {
		return "", len(payload) == 0
	}
	var message strings.Builder
	message.Grow(min(len(payload), maxBytes))
	for len(payload) > 0 {
		runeValue, size := utf8.DecodeRune(payload)
		if runeValue == utf8.RuneError && size == 1 {
			// Collapse a run of invalid bytes into one replacement rune,
			// matching strings.ToValidUTF8.
			invalid := 1
			for invalid < len(payload) {
				nextRune, nextSize := utf8.DecodeRune(payload[invalid:])
				if nextRune != utf8.RuneError || nextSize != 1 {
					break
				}
				invalid++
			}
			if message.Len()+utf8.RuneLen(utf8.RuneError) > maxBytes {
				return message.String(), false
			}
			message.WriteRune(utf8.RuneError)
			payload = payload[invalid:]
			continue
		}
		if message.Len()+size > maxBytes {
			return message.String(), false
		}
		message.Write(payload[:size])
		payload = payload[size:]
	}
	return message.String(), true
}

// decodeLogFrameHeader reads the stream identity and payload size of one
// Docker multiplexed log record. The reserved bytes must be zero and the stream
// type must be stdout or stderr.
func decodeLogFrameHeader(header []byte) (string, uint32, error) {
	if len(header) != 8 {
		return "", 0, fmt.Errorf("read Docker log record: header must contain 8 bytes: %w", fs.ErrInvalid)
	}
	if header[1] != 0 || header[2] != 0 || header[3] != 0 {
		return "", 0, fmt.Errorf("read Docker log record: reserved header bytes must be zero: %w", fs.ErrInvalid)
	}
	var stream string
	switch header[0] {
	case 1:
		stream = LogStreamStdout
	case 2:
		stream = LogStreamStderr
	default:
		return "", 0, fmt.Errorf("read Docker log record: stream type %d is not stdout or stderr: %w", header[0], fs.ErrInvalid)
	}
	return stream, binary.BigEndian.Uint32(header[4:8]), nil
}

// logFrameReader decodes one followed Docker log stream record at a time. It
// keeps a single payload buffer so a high-volume stream does not allocate for
// every record, and it reads the full payload of an oversized record so later
// records keep their boundaries.
type logFrameReader struct {
	buffered *bufio.Reader
	tty      bool
	maxFrame int
	payload  []byte
}

func newLogFrameReader(reader io.Reader, tty bool, maxFrame int) *logFrameReader {
	return &logFrameReader{buffered: bufio.NewReader(reader), tty: tty, maxFrame: maxFrame}
}

func (r *logFrameReader) next() (LogRecord, error) {
	for {
		record, empty, err := r.read()
		if err != nil {
			return LogRecord{}, err
		}
		if !empty {
			return record, nil
		}
	}
}

func (r *logFrameReader) read() (LogRecord, bool, error) {
	if r.tty {
		return r.readTTY()
	}
	return r.readMultiplexed()
}

func (r *logFrameReader) readMultiplexed() (LogRecord, bool, error) {
	header := make([]byte, 8)
	if _, err := io.ReadFull(r.buffered, header); err != nil {
		if errors.Is(err, io.EOF) {
			return LogRecord{}, false, io.EOF
		}
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return LogRecord{}, false, fmt.Errorf("read Docker log record header: %w: %w", fs.ErrInvalid, err)
		}
		return LogRecord{}, false, fmt.Errorf("read Docker log record header: %w", err)
	}
	stream, size, err := decodeLogFrameHeader(header)
	if err != nil {
		return LogRecord{}, false, err
	}
	truncated := int64(size) > int64(r.maxFrame)
	limit := int(size)
	if truncated {
		limit = r.maxFrame
	}
	payload := r.payloadBuffer(limit)
	if _, err := io.ReadFull(r.buffered, payload); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return LogRecord{}, false, fmt.Errorf("read Docker log payload: %w: %w", fs.ErrInvalid, err)
		}
		return LogRecord{}, false, fmt.Errorf("read Docker log payload: %w", err)
	}
	if truncated {
		if _, err := io.CopyN(io.Discard, r.buffered, int64(size)-int64(limit)); err != nil {
			return LogRecord{}, false, fmt.Errorf("discard oversized Docker log payload: %w", err)
		}
	}
	message, complete := boundedLogMessage(payload, r.maxFrame)
	if !complete {
		truncated = true
	}
	if message == "" {
		return LogRecord{}, true, nil
	}
	return LogRecord{Entry: LogEntry{Stream: stream, Message: message}, Truncated: truncated}, false, nil
}

func (r *logFrameReader) readTTY() (LogRecord, bool, error) {
	payload := r.payloadBuffer(r.maxFrame)
	n, err := r.buffered.Read(payload)
	if n == 0 {
		if err == nil {
			return LogRecord{}, true, nil
		}
		if errors.Is(err, io.EOF) {
			return LogRecord{}, false, io.EOF
		}
		return LogRecord{}, false, fmt.Errorf("read Docker log stream: %w", err)
	}
	message, complete := boundedLogMessage(payload[:n], r.maxFrame)
	if message == "" {
		return LogRecord{}, true, nil
	}
	return LogRecord{Entry: LogEntry{Stream: LogStreamStdout, Message: message}, Truncated: !complete}, false, nil
}

// payloadBuffer returns a reusable payload slice of exactly size bytes.
func (r *logFrameReader) payloadBuffer(size int) []byte {
	if cap(r.payload) < size {
		r.payload = make([]byte, size)
	}
	return r.payload[:size]
}
