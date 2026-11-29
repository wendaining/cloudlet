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
	"time"
	"unicode/utf8"

	"github.com/moby/moby/client"
)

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
		if header[1] != 0 || header[2] != 0 || header[3] != 0 {
			return LogResult{}, fmt.Errorf("read Docker log record: reserved header bytes must be zero: %w", fs.ErrInvalid)
		}
		var stream string
		switch header[0] {
		case 1:
			stream = LogStreamStdout
		case 2:
			stream = LogStreamStderr
		default:
			return LogResult{}, fmt.Errorf("read Docker log record: stream type %d is not stdout or stderr: %w", header[0], fs.ErrInvalid)
		}
		size := binary.BigEndian.Uint32(header[4:8])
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
