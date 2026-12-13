package controlplane

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/database"
	"gorm.io/gorm"
)

const (
	defaultWorkerDeploymentPageSize = 50
	maxWorkerDeploymentPageSize     = 100
	workerDeploymentCursorBytes     = 8 + len(uuid.UUID{})
)

var errInvalidWorkerDeploymentPagination = errors.New("invalid Worker deployment pagination")

type workerDeploymentPage struct {
	ActiveDeploymentID *uuid.UUID
	Items              []database.WorkerDeployment
	NextCursor         *string
}

// ListWorkerDeployments returns one project Worker's immutable versions newest
// first together with the active deployment identifier. Every project member
// can read the history.
func (h *handler) ListWorkerDeployments(c *gin.Context, projectID, name string, params apigen.ListWorkerDeploymentsParams) {
	_, normalizedID, _, ok := h.projectAccess(c, projectID)
	if !ok {
		return
	}
	page, err := h.listWorkerDeployments(c.Request.Context(), uuid.MustParse(normalizedID), name, params)
	if err != nil {
		switch {
		case errors.Is(err, errInvalidWorkerDeploymentPagination):
			c.JSON(http.StatusBadRequest, apigen.Error{Message: "分页参数无效"})
		case errors.Is(err, gorm.ErrRecordNotFound):
			c.JSON(http.StatusNotFound, apigen.Error{Message: "Worker 不存在"})
		default:
			h.failure(c, err)
		}
		return
	}
	items := make([]apigen.WorkerDeploymentSummary, 0, len(page.Items))
	for _, deployment := range page.Items {
		items = append(items, workerDeploymentSummaryResponse(deployment))
	}
	response := apigen.WorkerDeploymentPage{Deployments: items, NextCursor: page.NextCursor}
	if page.ActiveDeploymentID != nil {
		active := *page.ActiveDeploymentID
		response.ActiveDeploymentId = &active
	}
	c.JSON(http.StatusOK, response)
}

func (h *handler) listWorkerDeployments(ctx context.Context, projectID uuid.UUID, name string, params apigen.ListWorkerDeploymentsParams) (workerDeploymentPage, error) {
	size, err := workerDeploymentPageSize(params.Limit)
	if err != nil {
		return workerDeploymentPage{}, err
	}
	var after *database.WorkerDeploymentCursor
	if params.Cursor != nil {
		position, err := decodeWorkerDeploymentCursor(*params.Cursor)
		if err != nil {
			return workerDeploymentPage{}, err
		}
		after = &position
	}
	worker, items, err := h.store.ListWorkerDeployments(ctx, projectID, name, after, size+1)
	if err != nil {
		return workerDeploymentPage{}, err
	}
	page := buildWorkerDeploymentPage(items, size)
	page.ActiveDeploymentID = worker.ActiveDeploymentID
	return page, nil
}

func workerDeploymentPageSize(limit *int) (int, error) {
	if limit == nil {
		return defaultWorkerDeploymentPageSize, nil
	}
	if *limit < 1 || *limit > maxWorkerDeploymentPageSize {
		return 0, fmt.Errorf("%w: limit must be between 1 and %d", errInvalidWorkerDeploymentPagination, maxWorkerDeploymentPageSize)
	}
	return *limit, nil
}

func buildWorkerDeploymentPage(items []database.WorkerDeployment, size int) workerDeploymentPage {
	if len(items) <= size {
		return workerDeploymentPage{Items: items}
	}
	cursor := encodeWorkerDeploymentCursor(items[size-1])
	return workerDeploymentPage{Items: items[:size], NextCursor: &cursor}
}

func encodeWorkerDeploymentCursor(deployment database.WorkerDeployment) string {
	var data [workerDeploymentCursorBytes]byte
	binary.BigEndian.PutUint64(data[:8], uint64(deployment.CreatedAt.UnixMicro()))
	copy(data[8:], deployment.ID[:])
	return base64.RawURLEncoding.EncodeToString(data[:])
}

func decodeWorkerDeploymentCursor(cursor string) (database.WorkerDeploymentCursor, error) {
	var result database.WorkerDeploymentCursor
	if len(cursor) != base64.RawURLEncoding.EncodedLen(workerDeploymentCursorBytes) {
		return result, fmt.Errorf("%w: invalid deployment cursor length", errInvalidWorkerDeploymentPagination)
	}
	var data [workerDeploymentCursorBytes]byte
	count, err := base64.RawURLEncoding.Strict().Decode(data[:], []byte(cursor))
	if err != nil {
		return result, fmt.Errorf("%w: decode deployment cursor: %w", errInvalidWorkerDeploymentPagination, err)
	}
	if count != len(data) {
		return result, fmt.Errorf("%w: incomplete deployment cursor", errInvalidWorkerDeploymentPagination)
	}
	result.CreatedAt = time.UnixMicro(int64(binary.BigEndian.Uint64(data[:8]))).UTC()
	copy(result.ID[:], data[8:])
	if result.ID == uuid.Nil || result.CreatedAt.Year() < 1 || result.CreatedAt.Year() > 9999 {
		return database.WorkerDeploymentCursor{}, fmt.Errorf("%w: invalid deployment cursor position", errInvalidWorkerDeploymentPagination)
	}
	return result, nil
}

func workerDeploymentSummaryResponse(deployment database.WorkerDeployment) apigen.WorkerDeploymentSummary {
	flags := deployment.CompatibilityFlags
	if flags == nil {
		flags = []string{}
	}
	response := apigen.WorkerDeploymentSummary{
		Id:                 deployment.ID,
		ProjectId:          deployment.ProjectID,
		WorkerId:           deployment.WorkerID,
		OperationId:        deployment.OperationID,
		ArtifactDigest:     deployment.ArtifactDigest,
		ConfigDigest:       deployment.ConfigDigest,
		Entry:              deployment.Entry,
		CompatibilityDate:  deployment.CompatibilityDate,
		CompatibilityFlags: flags,
		RuntimeVersion:     deployment.RuntimeVersion,
		RuntimeImage:       deployment.RuntimeImage,
		Hostname:           deployment.Hostname,
		State:              deployment.State,
		CpuMillis:          deployment.CPUMillis,
		MemoryBytes:        deployment.MemoryBytes,
		CreatedAt:          deployment.CreatedAt,
	}
	if deployment.Failure != "" {
		failure := deployment.Failure
		response.Failure = &failure
	}
	return response
}
