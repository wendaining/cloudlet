package containerpublish

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/containers"
)

// ErrLogsUnavailable reports that the logical container exists but its Docker
// execution has no readable log stream.
var ErrLogsUnavailable = errors.New("容器日志不可用")

// ErrLogRead reports that Docker Engine failed while reading the log stream.
var ErrLogRead = errors.New("读取容器日志失败")

const logReadTimeout = 10 * time.Second

// LogRequest asks for one bounded container log snapshot. A nil Since uses the
// default window before Until, a nil Until uses the current time, and a nil
// Tail uses DefaultLogTail.
type LogRequest struct {
	Since *time.Time
	Until *time.Time
	Tail  *int
}

// LogResult is the bounded log snapshot returned by Logs.
type LogResult struct {
	Entries   []containers.LogEntry
	Truncated bool
	Bytes     int
	Since     time.Time
	Until     time.Time
	Tail      int
}

// Resolve the project-scoped execution before contacting Docker. Both log
// endpoints validate timestamps against the same clock as the log writer.
func (s *Service) logTarget(ctx context.Context, projectID, containerID uuid.UUID) (Result, time.Time, error) {
	if projectID == uuid.Nil || containerID == uuid.Nil {
		return Result{}, time.Time{}, fmt.Errorf("读取容器日志需要项目与容器标识: %w", fs.ErrInvalid)
	}
	if s.store == nil || s.containers == nil {
		return Result{}, time.Time{}, fmt.Errorf("读取容器日志需要数据库与容器执行环境: %w", fs.ErrInvalid)
	}
	container, execution, err := s.store.ContainerResult(ctx, projectID, containerID)
	if err != nil {
		return Result{}, time.Time{}, err
	}
	if execution.ProjectID != projectID || execution.ContainerID != containerID {
		return Result{}, time.Time{}, fmt.Errorf("%w: 执行 %s 不属于容器 %s", ErrLogsUnavailable, execution.ID, containerID)
	}
	if execution.DockerContainerID == "" {
		return Result{}, time.Time{}, fmt.Errorf("%w: 容器执行尚未启动", ErrLogsUnavailable)
	}
	now, err := s.containers.EngineTime(ctx)
	if err != nil {
		return Result{}, time.Time{}, fmt.Errorf("%w: 读取容器 %s 的 Docker 时钟: %w", ErrLogRead, containerID, err)
	}
	return Result{Container: container, Execution: execution}, now, nil
}

// Logs returns the recent standard output and standard error after checking
// the project, container and Docker ownership labels.
func (s *Service) Logs(ctx context.Context, projectID, containerID uuid.UUID, request LogRequest) (LogResult, error) {
	ctx, cancel := context.WithTimeout(ctx, logReadTimeout)
	defer cancel()
	target, now, err := s.logTarget(ctx, projectID, containerID)
	if err != nil {
		return LogResult{}, err
	}
	normalized, err := normalizeLogRequest(request, now)
	if err != nil {
		return LogResult{}, err
	}
	logs, err := s.containers.Logs(ctx, s.ownership(target), target.Execution.DockerContainerID, containers.LogOptions{
		Since:    *normalized.Since,
		Until:    *normalized.Until,
		Tail:     *normalized.Tail,
		MaxBytes: containers.MaxLogBytes,
	})
	if err != nil {
		switch {
		case errors.Is(err, containers.ErrNotFound):
			return LogResult{}, fmt.Errorf("%w: Docker 容器不存在", ErrLogsUnavailable)
		case errors.Is(err, containers.ErrNotOwned):
			return LogResult{}, err
		default:
			return LogResult{}, fmt.Errorf("%w: %w", ErrLogRead, err)
		}
	}
	return LogResult{
		Entries:   logs.Entries,
		Truncated: logs.Truncated,
		Bytes:     logs.Bytes,
		Since:     *normalized.Since,
		Until:     *normalized.Until,
		Tail:      *normalized.Tail,
	}, nil
}

func normalizeLogRequest(request LogRequest, now time.Time) (LogRequest, error) {
	now = now.UTC()
	tail := containers.DefaultLogTail
	if request.Tail != nil {
		tail = *request.Tail
	}
	if tail < 1 || tail > containers.MaxLogTail {
		return LogRequest{}, fmt.Errorf("容器日志行数必须在 1 到 %d 之间: %w", containers.MaxLogTail, fs.ErrInvalid)
	}
	var until time.Time
	if request.Until == nil {
		until = now
	} else {
		until = request.Until.UTC()
	}
	if until.IsZero() {
		return LogRequest{}, fmt.Errorf("容器日志截止时间无效: %w", fs.ErrInvalid)
	}
	if until.After(now) {
		return LogRequest{}, fmt.Errorf("容器日志截止时间不能晚于当前时间: %w", fs.ErrInvalid)
	}
	var since time.Time
	if request.Since == nil {
		since = until.Add(-containers.DefaultLogWindow)
	} else {
		since = request.Since.UTC()
	}
	if since.IsZero() {
		return LogRequest{}, fmt.Errorf("容器日志起始时间无效: %w", fs.ErrInvalid)
	}
	if since.After(until) {
		return LogRequest{}, fmt.Errorf("容器日志起始时间不能晚于截止时间: %w", fs.ErrInvalid)
	}
	if until.Sub(since) > containers.MaxLogWindow {
		return LogRequest{}, fmt.Errorf("容器日志时间范围不能超过 %s: %w", containers.MaxLogWindow, fs.ErrInvalid)
	}
	return LogRequest{Since: &since, Until: &until, Tail: &tail}, nil
}

// FollowLogRequest asks for one followed container log stream. A nil Since
// replays the records of the default window before the request, and a nil Tail
// replays DefaultLogTail trailing records. Until is not accepted because a
// followed stream has no upper bound.
type FollowLogRequest struct {
	Since *time.Time
	Tail  *int
}

// LogStream is one open followed container log stream. Since and Tail are the
// normalized values used for the Docker request.
type LogStream struct {
	stream *containers.LogStream
	Since  time.Time
	Tail   int
}

// Next returns the next record of the followed stream. io.EOF reports that the
// Docker stream ended because the container exited, was removed or Docker
// closed the connection.
func (s *LogStream) Next() (containers.LogRecord, error) {
	if s == nil || s.stream == nil {
		return containers.LogRecord{}, io.EOF
	}
	return s.stream.Next()
}

// EndReason classifies how the followed stream ended. It inspects the Docker
// container and reports containers.LogEndStopped or containers.LogEndClosed.
func (s *LogStream) EndReason(ctx context.Context) string {
	if s == nil || s.stream == nil {
		return containers.LogEndClosed
	}
	return s.stream.EndReason(ctx)
}

// Close releases the Docker log connection. It is safe to call more than once.
func (s *LogStream) Close() error {
	if s == nil || s.stream == nil {
		return nil
	}
	return s.stream.Close()
}

// FollowLogs opens a followed log stream for one container. The project and
// container identity are read from PostgreSQL first, and the Docker container
// is inspected for its ownership labels before any log content is read. Docker
// replays at most Tail records written at or after Since and then keeps the
// response open for new output. A container from another project is not found,
// and a container without a Docker execution returns ErrLogsUnavailable.
//
// The returned stream owns a Docker connection. The caller must call Close. A
// canceled context closes the Docker response, so Next returns and the
// connection is released.
func (s *Service) FollowLogs(ctx context.Context, projectID, containerID uuid.UUID, request FollowLogRequest) (*LogStream, error) {
	readCtx, cancel := context.WithTimeout(ctx, logReadTimeout)
	target, now, err := s.logTarget(readCtx, projectID, containerID)
	cancel()
	if err != nil {
		return nil, err
	}
	normalized, err := normalizeFollowLogRequest(request, now)
	if err != nil {
		return nil, err
	}
	stream, err := s.containers.FollowLogs(ctx, s.ownership(target), target.Execution.DockerContainerID, containers.FollowLogOptions{
		Since: *normalized.Since,
		Tail:  *normalized.Tail,
	})
	if err != nil {
		switch {
		case errors.Is(err, containers.ErrNotFound):
			return nil, fmt.Errorf("%w: Docker 容器不存在", ErrLogsUnavailable)
		case errors.Is(err, containers.ErrNotOwned):
			return nil, err
		default:
			return nil, fmt.Errorf("%w: %w", ErrLogRead, err)
		}
	}
	return &LogStream{stream: stream, Since: *normalized.Since, Tail: *normalized.Tail}, nil
}

// normalizeFollowLogRequest applies the follow defaults and rejects a start
// time in the future. Tail bounds the replayed history, so Since may be older
// than the bounded snapshot window.
func normalizeFollowLogRequest(request FollowLogRequest, now time.Time) (FollowLogRequest, error) {
	now = now.UTC()
	tail := containers.DefaultLogTail
	if request.Tail != nil {
		tail = *request.Tail
	}
	if tail < 1 || tail > containers.MaxLogTail {
		return FollowLogRequest{}, fmt.Errorf("容器日志行数必须在 1 到 %d 之间: %w", containers.MaxLogTail, fs.ErrInvalid)
	}
	since := now.Add(-containers.DefaultLogWindow)
	if request.Since != nil {
		since = request.Since.UTC()
	}
	if since.IsZero() {
		return FollowLogRequest{}, fmt.Errorf("容器日志起始时间无效: %w", fs.ErrInvalid)
	}
	if since.After(now) {
		return FollowLogRequest{}, fmt.Errorf("容器日志起始时间不能晚于当前时间: %w", fs.ErrInvalid)
	}
	return FollowLogRequest{Since: &since, Tail: &tail}, nil
}
