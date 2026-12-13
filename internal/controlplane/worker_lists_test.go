package controlplane

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/database"
)

func TestWorkerDeploymentCursorRoundTrip(t *testing.T) {
	deployment := database.WorkerDeployment{
		ID:        uuid.MustParse("6f1c1f0e-6f0a-4f6f-8f6f-0f6f0f6f0f6f"),
		CreatedAt: time.Date(2026, 12, 13, 10, 20, 30, 123456000, time.UTC),
	}
	cursor := encodeWorkerDeploymentCursor(deployment)
	if len(cursor) != 32 {
		t.Fatalf("cursor length = %d, want 32", len(cursor))
	}
	position, err := decodeWorkerDeploymentCursor(cursor)
	if err != nil {
		t.Fatalf("decode cursor: %v", err)
	}
	if position.ID != deployment.ID {
		t.Errorf("cursor ID = %s, want %s", position.ID, deployment.ID)
	}
	if !position.CreatedAt.Equal(deployment.CreatedAt) {
		t.Errorf("cursor created_at = %s, want %s", position.CreatedAt, deployment.CreatedAt)
	}
}

func TestDecodeWorkerDeploymentCursorRejectsInvalid(t *testing.T) {
	valid := encodeWorkerDeploymentCursor(database.WorkerDeployment{
		ID:        uuid.New(),
		CreatedAt: time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC),
	})
	badBase64 := valid[:10] + "!" + valid[11:]
	tooLong := valid + "A"

	nilID := make([]byte, workerDeploymentCursorBytes)
	binary.BigEndian.PutUint64(nilID[:8], uint64(time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC).UnixMicro()))

	invalidYear := make([]byte, workerDeploymentCursorBytes)
	minMicro := int64(math.MinInt64)
	binary.BigEndian.PutUint64(invalidYear[:8], uint64(minMicro))
	validID := uuid.New()
	copy(invalidYear[8:], validID[:])

	tests := map[string]string{
		"empty":        "",
		"short":        valid[:31],
		"long":         tooLong,
		"bad base64":   badBase64,
		"nil uuid":     base64.RawURLEncoding.EncodeToString(nilID),
		"invalid year": base64.RawURLEncoding.EncodeToString(invalidYear),
	}
	for name, cursor := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := decodeWorkerDeploymentCursor(cursor); !errors.Is(err, errInvalidWorkerDeploymentPagination) {
				t.Fatalf("decode cursor error = %v, want %v", err, errInvalidWorkerDeploymentPagination)
			}
		})
	}
}

func TestWorkerDeploymentPageSize(t *testing.T) {
	one, hundred := 1, 100
	if size, err := workerDeploymentPageSize(nil); err != nil || size != defaultWorkerDeploymentPageSize {
		t.Fatalf("default page size = %d, %v", size, err)
	}
	if size, err := workerDeploymentPageSize(&one); err != nil || size != 1 {
		t.Fatalf("page size 1 = %d, %v", size, err)
	}
	if size, err := workerDeploymentPageSize(&hundred); err != nil || size != 100 {
		t.Fatalf("page size 100 = %d, %v", size, err)
	}
	zero, tooLarge := 0, 101
	for _, limit := range []*int{&zero, &tooLarge} {
		if _, err := workerDeploymentPageSize(limit); !errors.Is(err, errInvalidWorkerDeploymentPagination) {
			t.Fatalf("page size %d error = %v, want %v", *limit, err, errInvalidWorkerDeploymentPagination)
		}
	}
}

func TestBuildWorkerDeploymentPage(t *testing.T) {
	deployments := []database.WorkerDeployment{
		{ID: uuid.New(), CreatedAt: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)},
		{ID: uuid.New(), CreatedAt: time.Date(2026, 12, 13, 11, 0, 0, 0, time.UTC)},
		{ID: uuid.New(), CreatedAt: time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)},
	}
	complete := buildWorkerDeploymentPage(deployments[:2], 2)
	if complete.NextCursor != nil || len(complete.Items) != 2 {
		t.Fatalf("complete page = %+v", complete)
	}

	page := buildWorkerDeploymentPage(deployments, 2)
	if page.NextCursor == nil {
		t.Fatal("expected next cursor")
	}
	if len(page.Items) != 2 || page.Items[1].ID != deployments[1].ID {
		t.Fatalf("page items = %+v", page.Items)
	}
	position, err := decodeWorkerDeploymentCursor(*page.NextCursor)
	if err != nil {
		t.Fatalf("decode next cursor: %v", err)
	}
	if position.ID != deployments[1].ID || !position.CreatedAt.Equal(deployments[1].CreatedAt) {
		t.Fatalf("next cursor position = %+v, want %s", position, deployments[1].ID)
	}
}

func TestWorkerDeploymentSummaryResponse(t *testing.T) {
	deployment := database.WorkerDeployment{
		ID:                 uuid.New(),
		ProjectID:          uuid.New(),
		WorkerID:           uuid.New(),
		OperationID:        uuid.New(),
		ArtifactDigest:     "artifact",
		ConfigDigest:       "config",
		Entry:              "index.js",
		CompatibilityDate:  "2026-12-13",
		CompatibilityFlags: nil,
		RuntimeVersion:     "1.2.3",
		RuntimeImage:       "image",
		Hostname:           "worker.example.com",
		CPUMillis:          100,
		MemoryBytes:        128 << 20,
		State:              "failed",
		Failure:            "boom",
		CreatedAt:          time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC),
	}
	response := workerDeploymentSummaryResponse(deployment)
	if response.Failure == nil || *response.Failure != "boom" {
		t.Errorf("failure = %v, want boom", response.Failure)
	}
	if response.CompatibilityFlags == nil {
		t.Error("compatibility flags must not be nil")
	}

	deployment.Failure = ""
	if response := workerDeploymentSummaryResponse(deployment); response.Failure != nil {
		t.Errorf("failure = %v, want nil", response.Failure)
	}
}
