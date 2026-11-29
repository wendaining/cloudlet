package containerpublish

import (
	"context"
	"errors"
	"fmt"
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

// Logs returns the recent standard output and standard error of one container.
// The project and container identity are read from PostgreSQL first, and the
// Docker container is inspected for its ownership labels before any log
// content is read. A container from another project is not found, and a
// container without a Docker execution returns ErrLogsUnavailable.
func (s *Service) Logs(ctx context.Context, projectID, containerID uuid.UUID, request LogRequest) (LogResult, error) {
	if projectID == uuid.Nil || containerID == uuid.Nil {
		return LogResult{}, fmt.Errorf("读取容器日志需要项目与容器标识: %w", fs.ErrInvalid)
	}
	if s.store == nil || s.containers == nil {
		return LogResult{}, fmt.Errorf("读取容器日志需要数据库与容器执行环境: %w", fs.ErrInvalid)
	}
	normalized, err := normalizeLogRequest(request, time.Now())
	if err != nil {
		return LogResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, logReadTimeout)
	defer cancel()
	container, execution, err := s.store.ContainerResult(ctx, projectID, containerID)
	if err != nil {
		return LogResult{}, err
	}
	if execution.ProjectID != projectID || execution.ContainerID != containerID {
		return LogResult{}, fmt.Errorf("%w: 执行 %s 不属于容器 %s", ErrLogsUnavailable, execution.ID, containerID)
	}
	if execution.DockerContainerID == "" {
		return LogResult{}, fmt.Errorf("%w: 容器执行尚未启动", ErrLogsUnavailable)
	}
	logs, err := s.containers.Logs(ctx, s.ownership(Result{Container: container, Execution: execution}), execution.DockerContainerID, containers.LogOptions{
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
	if until.After(now) {
		return LogRequest{}, fmt.Errorf("容器日志截止时间不能晚于当前时间: %w", fs.ErrInvalid)
	}
	var since time.Time
	if request.Since == nil {
		since = until.Add(-containers.DefaultLogWindow)
	} else {
		since = request.Since.UTC()
	}
	if since.After(until) {
		return LogRequest{}, fmt.Errorf("容器日志起始时间不能晚于截止时间: %w", fs.ErrInvalid)
	}
	if until.Sub(since) > containers.MaxLogWindow {
		return LogRequest{}, fmt.Errorf("容器日志时间范围不能超过 %s: %w", containers.MaxLogWindow, fs.ErrInvalid)
	}
	return LogRequest{Since: &since, Until: &until, Tail: &tail}, nil
}
