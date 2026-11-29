package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jackc/pgx/v5/pgxpool"
)

type objectConfig struct {
	Endpoint        string `json:"endpoint"`
	Region          string `json:"region"`
	Bucket          string `json:"bucket"`
	AccessKeyID     string `json:"access_key_id"`
	SecretAccessKey string `json:"secret_access_key"`
	SessionToken    string `json:"session_token"`
}

func bindingFile(name string) ([]byte, error) {
	file := os.Getenv(name)
	if file == "" {
		return nil, fmt.Errorf("%s is required", name)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("read binding from %s: %w", name, err)
	}
	return data, nil
}

func webOrigin(value string) bool {
	u, err := url.Parse(value)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && value == u.Scheme+"://"+u.Host
}

func setup(ctx context.Context) (*gallery, error) {
	origin := os.Getenv("IMAGE_UPLOAD_ORIGIN")
	if !webOrigin(origin) {
		return nil, errors.New("IMAGE_UPLOAD_ORIGIN must be an HTTP or HTTPS origin")
	}
	dsn, err := bindingFile("CLOUDLET_POSTGRES_URL_FILE")
	if err != nil {
		return nil, err
	}
	raw, err := bindingFile("CLOUDLET_S3_CONFIG_FILE")
	if err != nil {
		return nil, err
	}
	var object objectConfig
	if err := json.Unmarshal(raw, &object); err != nil {
		return nil, fmt.Errorf("decode S3 binding: %w", err)
	}
	if !webOrigin(object.Endpoint) || !strings.HasPrefix(object.Endpoint, "https://") ||
		object.Bucket == "" || object.Region == "" || object.AccessKeyID == "" || object.SecretAccessKey == "" {
		return nil, errors.New("S3 binding requires an HTTPS endpoint, region, bucket and credentials")
	}
	client := s3.New(s3.Options{
		BaseEndpoint: aws.String(object.Endpoint), Region: object.Region, UsePathStyle: true,
		Credentials: credentials.NewStaticCredentialsProvider(object.AccessKeyID, object.SecretAccessKey, object.SessionToken),
	})
	if _, err := client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: &object.Bucket}); err != nil {
		return nil, fmt.Errorf("check image bucket %q: %w", object.Bucket, err)
	}
	db, err := pgxpool.New(ctx, strings.TrimSpace(string(dsn)))
	if err != nil {
		return nil, fmt.Errorf("configure image database: %w", err)
	}
	_, err = db.Exec(ctx, `CREATE TABLE IF NOT EXISTS image_upload_example (
		id uuid PRIMARY KEY,
		content_type text NOT NULL,
		byte_size integer NOT NULL,
		created_at timestamptz NOT NULL DEFAULT now()
	)`)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("initialize image metadata table: %w", err)
	}
	return &gallery{db: db, s3: client, bucket: object.Bucket, origin: origin}, nil
}

func run() error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	app, err := setup(ctx)
	cancel()
	if err != nil {
		return err
	}
	defer app.db.Close()
	address := os.Getenv("IMAGE_UPLOAD_ADDRESS")
	if address == "" {
		address = ":8080"
	}
	server := http.Server{
		Addr: address, Handler: app.routes(), ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 30 * time.Second, WriteTimeout: 45 * time.Second, IdleTimeout: 60 * time.Second,
	}
	return server.ListenAndServe()
}

func main() {
	if err := run(); err != nil {
		slog.Error("run image upload example", "error", err)
		os.Exit(1)
	}
}
