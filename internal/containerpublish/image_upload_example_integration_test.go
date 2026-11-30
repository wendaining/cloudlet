//go:build integration

package containerpublish_test

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/uuid"
)

func TestImageUploadExample(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	root := filepath.Join("..", "..")
	directory := t.TempDir()
	binary := filepath.Join(directory, "image-upload-example")
	build := exec.CommandContext(ctx, "go", "build", "-p", "2", "-o", binary, "./cmd/image-upload-example")
	build.Dir = root
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build image upload example: %v\n%s", err, output)
	}
	config, err := os.ReadFile(filepath.Join(root, "configs", "images.json"))
	if err != nil {
		t.Fatal(err)
	}
	var images struct {
		Postgres string `json:"postgres"`
	}
	if err := json.Unmarshal(config, &images); err != nil {
		t.Fatal(err)
	}
	db, _, _ := businessPostgres(t, ctx, images.Postgres)
	_, ca, storage, instance := integrationS3Container(t, ctx)

	writeFile := func(name string, value []byte) string {
		t.Helper()
		path := filepath.Join(directory, name)
		if err := os.WriteFile(path, value, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	objectConfig, err := json.Marshal(map[string]string{
		"endpoint": aws.ToString(storage.Options().BaseEndpoint), "bucket": s3AllowedBucket, "region": "us-east-1",
		"access_key_id": s3AccessKey, "secret_access_key": s3SecretKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	origin := "http://gallery.localhost:18081"
	app := exec.CommandContext(ctx, binary)
	app.Env = append(os.Environ(),
		"IMAGE_UPLOAD_ADDRESS="+address,
		"IMAGE_UPLOAD_ORIGIN="+origin,
		"SSL_CERT_FILE="+writeFile("s3-ca.pem", []byte(ca)),
		"CLOUDLET_POSTGRES_URL_FILE="+writeFile("database-url", []byte(db.Config().ConnString())),
		"CLOUDLET_S3_CONFIG_FILE="+writeFile("s3-config.json", objectConfig),
	)
	logPath := filepath.Join(directory, "example.log")
	log, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	app.Stdout, app.Stderr = log, log
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		app.Process.Kill()
		app.Wait()
	}()
	base := "http://" + address
	client := &http.Client{Timeout: 15 * time.Second}
	defer client.CloseIdleConnections()
	ready, stop := context.WithTimeout(ctx, 25*time.Second)
	defer stop()
	for {
		response, err := client.Get(base + "/readyz")
		if err == nil {
			response.Body.Close()
			if response.StatusCode == http.StatusNoContent {
				break
			}
		}
		select {
		case <-ready.Done():
			output, err := os.ReadFile(logPath)
			t.Fatalf("example did not start (%v): %s", err, output)
		case <-time.After(150 * time.Millisecond):
		}
	}

	request := func(method, path, origin string, body io.Reader, status int) []byte {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, base+path, body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", origin)
		response, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != status {
			t.Fatalf("%s %s returned %d, want %d: %s (%v)", method, path, response.StatusCode, status, data, err)
		}
		if origin == "http://gallery.localhost:18081" && response.Header.Get("Access-Control-Allow-Origin") != origin {
			t.Fatal("authorized browser origin is missing from response")
		}
		return data
	}
	request(http.MethodOptions, "/images", origin, nil, http.StatusNoContent)
	request(http.MethodPost, "/images", "https://other.example", nil, http.StatusForbidden)
	request(http.MethodPost, "/images", origin, bytes.NewBufferString("invalid image"), http.StatusUnsupportedMediaType)
	if empty := request(http.MethodGet, "/images", origin, nil, http.StatusOK); string(empty) != "[]\n" {
		t.Fatalf("expected empty gallery, got %s", empty)
	}
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	type metadata struct {
		ID          uuid.UUID `json:"id"`
		ContentType string    `json:"content_type"`
		Size        int       `json:"size"`
	}
	var uploaded metadata
	body := request(http.MethodPost, "/images", origin, bytes.NewReader(picture.Bytes()), http.StatusCreated)
	if err := json.Unmarshal(body, &uploaded); err != nil || uploaded.ID == uuid.Nil ||
		uploaded.ContentType != "image/png" || uploaded.Size != picture.Len() {
		t.Fatalf("incorrect metadata: %s (%v)", body, err)
	}
	var listing []metadata
	body = request(http.MethodGet, "/images", origin, nil, http.StatusOK)
	if err := json.Unmarshal(body, &listing); err != nil || len(listing) != 1 || listing[0] != uploaded {
		t.Fatalf("incorrect refreshed listing: %s (%v)", body, err)
	}
	path := "/images/" + uploaded.ID.String()
	if data := request(http.MethodGet, path, origin, nil, http.StatusOK); !bytes.Equal(data, picture.Bytes()) {
		t.Fatal("download bytes differ from the upload")
	}
	request(http.MethodGet, "/images/"+uuid.NewString(), origin, nil, http.StatusNotFound)

	var kind string
	var size int
	if err := db.QueryRow(ctx, "SELECT content_type, byte_size FROM image_upload_example WHERE id=$1", uploaded.ID).Scan(&kind, &size); err != nil ||
		kind != uploaded.ContentType || size != picture.Len() {
		t.Fatalf("incorrect PostgreSQL row: %s, %d (%v)", kind, size, err)
	}
	object, err := storage.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s3AllowedBucket), Key: aws.String("cloudlet-image-example/" + uploaded.ID.String()),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer object.Body.Close()
	content, err := io.ReadAll(object.Body)
	if err != nil || !bytes.Equal(content, picture.Bytes()) {
		t.Fatalf("incorrect object contents: %v", err)
	}

	assertOneRow := func() {
		t.Helper()
		var count int
		if err := db.QueryRow(ctx, "SELECT count(*) FROM image_upload_example").Scan(&count); err != nil || count != 1 {
			t.Fatalf("failed upload changed metadata: %d (%v)", count, err)
		}
	}
	assertOneObject := func() {
		t.Helper()
		objects, err := storage.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String(s3AllowedBucket)})
		if err != nil {
			t.Fatal(err)
		}
		if len(objects.Contents) != 1 || aws.ToString(objects.Contents[0].Key) != "cloudlet-image-example/"+uploaded.ID.String() {
			t.Fatalf("commit rollback left an object or removed the successful upload: %+v", objects.Contents)
		}
	}

	// The deferred foreign key permits INSERT and fails only at COMMIT.
	if _, err := db.Exec(ctx, "CREATE TABLE image_upload_allowed_ids (id uuid PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `ALTER TABLE image_upload_example ADD CONSTRAINT allowed_id
		FOREIGN KEY (id) REFERENCES image_upload_allowed_ids (id) DEFERRABLE INITIALLY DEFERRED NOT VALID`); err != nil {
		t.Fatal(err)
	}
	request(http.MethodPost, "/images", origin, bytes.NewReader(picture.Bytes()), http.StatusServiceUnavailable)
	assertOneRow()
	assertOneObject()
	if _, err := db.Exec(ctx, "ALTER TABLE image_upload_example DROP CONSTRAINT allowed_id"); err != nil {
		t.Fatal(err)
	}

	// An application-defined deferred trigger reports P0001 at COMMIT.
	for _, statement := range []string{
		`CREATE FUNCTION reject_image_upload() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				RAISE EXCEPTION 'reject upload on commit';
			END
			$$`,
		`CREATE CONSTRAINT TRIGGER reject_image_upload AFTER INSERT ON image_upload_example
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_image_upload()`,
	} {
		if _, err := db.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	request(http.MethodPost, "/images", origin, bytes.NewReader(picture.Bytes()), http.StatusServiceUnavailable)
	assertOneRow()
	assertOneObject()
	if _, err := db.Exec(ctx, "DROP TRIGGER reject_image_upload ON image_upload_example"); err != nil {
		t.Fatal(err)
	}

	if err := instance.Stop(ctx, nil); err != nil {
		t.Fatal(err)
	}
	request(http.MethodPost, "/images", origin, bytes.NewReader(picture.Bytes()), http.StatusServiceUnavailable)
	assertOneRow()
	if err := instance.Start(ctx); err != nil {
		t.Fatal(err)
	}
	endpoint, err := instance.PortEndpoint(ctx, "8443/tcp", "https")
	if err != nil {
		t.Fatal(err)
	}
	options := storage.Options()
	options.BaseEndpoint = &endpoint
	storage = s3.New(options)
	recovery, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	for {
		objects, err := storage.ListObjectsV2(recovery, &s3.ListObjectsV2Input{Bucket: aws.String(s3AllowedBucket)})
		if err == nil {
			if len(objects.Contents) != 1 || aws.ToString(objects.Contents[0].Key) != "cloudlet-image-example/"+uploaded.ID.String() {
				t.Fatalf("failed object write changed the bucket: %+v", objects.Contents)
			}
			break
		}
		select {
		case <-recovery.Done():
			t.Fatalf("read bucket after restarting object storage: %v", err)
		case <-time.After(150 * time.Millisecond):
		}
	}
}
