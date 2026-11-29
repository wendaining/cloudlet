package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const maxImageBytes = 5 << 20
const maxImageSide = 4096

var errImageSize = errors.New("图片不能超过 5 MiB")
var errImageFormat = errors.New("请选择可解码且边长不超过 4096 像素的 PNG 或 JPEG")

type gallery struct {
	db     *pgxpool.Pool
	s3     *s3.Client
	bucket string
	origin string
}

type imageRecord struct {
	ID          uuid.UUID `json:"id"`
	ContentType string    `json:"content_type"`
	Size        int       `json:"size"`
	CreatedAt   time.Time `json:"created_at"`
}

func (g *gallery) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /images", g.list)
	mux.HandleFunc("POST /images", g.upload)
	mux.HandleFunc("GET /images/{id}", g.download)
	mux.HandleFunc("OPTIONS /images", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.WriteHeader(http.StatusNoContent)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Vary", "Origin")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if origin := r.Header.Get("Origin"); origin != "" {
			if origin != g.origin {
				http.Error(w, "来源未获允许", http.StatusForbidden)
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", origin)
		}
		mux.ServeHTTP(w, r)
	})
}

func readImage(reader io.Reader) ([]byte, string, error) {
	data, err := io.ReadAll(io.LimitReader(reader, maxImageBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("read image: %w", err)
	}
	if len(data) > maxImageBytes {
		return nil, "", errImageSize
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg") || config.Width > maxImageSide || config.Height > maxImageSide {
		return nil, "", errImageFormat
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return nil, "", errImageFormat
	}
	return data, "image/" + format, nil
}

func objectKey(id uuid.UUID) string { return "cloudlet-image-example/" + id.String() }

func (g *gallery) upload(w http.ResponseWriter, r *http.Request) {
	data, kind, err := readImage(r.Body)
	switch {
	case errors.Is(err, errImageSize):
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
		return
	case errors.Is(err, errImageFormat):
		http.Error(w, err.Error(), http.StatusUnsupportedMediaType)
		return
	case err != nil:
		slog.WarnContext(r.Context(), "read upload", "error", err)
		http.Error(w, "无法读取图片", http.StatusBadRequest)
		return
	}

	record := imageRecord{ID: uuid.New(), ContentType: kind, Size: len(data)}
	ctx := r.Context()
	tx, err := g.db.Begin(ctx)
	if err != nil {
		failure(w, r, fmt.Errorf("begin metadata transaction: %w", err))
		return
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := tx.Rollback(cleanup); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			slog.ErrorContext(cleanup, "roll back image metadata", "image", record.ID, "error", err)
		}
	}()
	err = tx.QueryRow(ctx, `INSERT INTO image_upload_example (id, content_type, byte_size)
		VALUES ($1, $2, $3) RETURNING created_at`, record.ID, record.ContentType, record.Size).Scan(&record.CreatedAt)
	if err != nil {
		failure(w, r, fmt.Errorf("insert metadata for %s: %w", record.ID, err))
		return
	}
	putCtx, stopPut := context.WithTimeout(ctx, 10*time.Second)
	object, err := g.s3.PutObject(putCtx, &s3.PutObjectInput{
		Bucket: &g.bucket, Key: aws.String(objectKey(record.ID)), ContentType: &record.ContentType, Body: bytes.NewReader(data),
	})
	stopPut()
	if err != nil {
		failure(w, r, fmt.Errorf("write object for %s: %w", record.ID, err))
		return
	}
	if err := tx.Commit(ctx); err != nil {
		key := objectKey(record.ID)
		commitErr := fmt.Errorf("commit metadata for object %s: %w", key, err)
		if commitRolledBack(err) {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if _, cleanupErr := g.s3.DeleteObject(cleanup, &s3.DeleteObjectInput{Bucket: &g.bucket, Key: &key, VersionId: object.VersionId}); cleanupErr != nil {
				commitErr = errors.Join(commitErr, fmt.Errorf("remove object after rollback %s: %w", key, cleanupErr))
			}
		}
		failure(w, r, commitErr)
		return
	}
	writeJSON(w, r, http.StatusCreated, record)
}

// Only server-confirmed rollback outcomes permit deleting a written object.
// Connection failures can occur after PostgreSQL has committed the metadata.
func commitRolledBack(err error) bool {
	if errors.Is(err, pgx.ErrTxCommitRollback) {
		return true
	}
	var postgres *pgconn.PgError
	if !errors.As(err, &postgres) {
		return false
	}
	severity := postgres.SeverityUnlocalized
	if severity == "" {
		severity = postgres.Severity
	}
	// An ordinary ErrorResponse rejects the COMMIT statement. A fatal error,
	// a connection exception or statement_completion_unknown gives no such guarantee.
	return severity == "ERROR" && !strings.HasPrefix(postgres.Code, "08") && postgres.Code != "40003"
}

func (g *gallery) list(w http.ResponseWriter, r *http.Request) {
	rows, err := g.db.Query(r.Context(), `SELECT id, content_type, byte_size, created_at
		FROM image_upload_example ORDER BY created_at DESC, id DESC LIMIT 50`)
	if err != nil {
		failure(w, r, fmt.Errorf("query image catalog: %w", err))
		return
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (imageRecord, error) {
		var item imageRecord
		err := row.Scan(&item.ID, &item.ContentType, &item.Size, &item.CreatedAt)
		return item, err
	})
	if err != nil {
		failure(w, r, fmt.Errorf("read image catalog: %w", err))
		return
	}
	writeJSON(w, r, http.StatusOK, items)
}

func (g *gallery) download(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var kind string
	err = g.db.QueryRow(r.Context(), "SELECT content_type FROM image_upload_example WHERE id = $1", id).Scan(&kind)
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		failure(w, r, fmt.Errorf("read metadata for %s: %w", id, err))
		return
	}
	object, err := g.s3.GetObject(r.Context(), &s3.GetObjectInput{Bucket: &g.bucket, Key: aws.String(objectKey(id))})
	if err != nil {
		failure(w, r, fmt.Errorf("read object for %s: %w", id, err))
		return
	}
	defer object.Body.Close()
	w.Header().Set("Content-Type", kind)
	if _, err := io.Copy(w, object.Body); err != nil {
		slog.ErrorContext(r.Context(), "send image", "image", id, "error", err)
	}
}

func failure(w http.ResponseWriter, r *http.Request, err error) {
	slog.ErrorContext(r.Context(), "image storage operation failed", "error", err)
	http.Error(w, "图片服务暂时不可用", http.StatusServiceUnavailable)
}

func writeJSON(w http.ResponseWriter, r *http.Request, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		slog.ErrorContext(r.Context(), "send JSON response", "error", err)
	}
}
