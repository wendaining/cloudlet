//go:build integration

package controlplane_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/capacity"
	"github.com/wendaining/cloudlet/internal/config"
	"github.com/wendaining/cloudlet/internal/controlplane"
	"github.com/wendaining/cloudlet/internal/operations"
	"github.com/wendaining/cloudlet/internal/webhook"
)

func TestWebhook(t *testing.T) {
	ctx := t.Context()
	store := newProjectTestStore(t, ctx)
	const owner = "owner@cloudlet.local"
	const viewer = "viewer@cloudlet.local"
	const password = "webhook-test-password"
	for _, email := range []string{owner, viewer} {
		if err := store.SeedUser(ctx, email, password); err != nil {
			t.Fatal(err)
		}
	}
	user, err := store.Authenticate(ctx, owner, password)
	if err != nil {
		t.Fatal(err)
	}
	project := createProject(t, ctx, store, user.ID, "Webhook")
	member, err := store.Authenticate(ctx, viewer, password)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertProjectMember(ctx, project.String(), member.ID, "viewer"); err != nil {
		t.Fatal(err)
	}

	type delivery struct {
		body      []byte
		signature string
	}
	received := make(chan delivery, 3)
	receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		received <- delivery{body, r.Header.Get("X-Cloudlet-Signature")}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer receiver.Close()
	cfg := config.Config{Instance: "integration", PublicOrigin: "http://localhost", SecretKey: make([]byte, 32), WebhookEndpoints: receiver.URL}
	handler, cleanup := controlplane.NewHandler(store, cfg, slog.Default())
	defer cleanup()
	server := httptest.NewServer(handler)
	defer server.Close()
	url := server.URL + "/api/v1/projects/" + project.String() + "/webhook"
	admin := login(t, server, owner, password)
	reader := login(t, server, viewer, password)
	subscription := map[string]string{"endpoint": receiver.URL}
	requestJSON(t, reader, "PUT", url, subscription, 403, nil)
	requestJSON(t, admin, "PUT", url, map[string]string{"endpoint": receiver.URL + "/other"}, 400, nil)
	var result struct{ Key string }
	requestJSON(t, admin, "PUT", url, subscription, 200, &result)
	if len(result.Key) != 64 {
		t.Fatal("missing key")
	}

	ops, err := operations.NewStore(store.DB)
	if err != nil {
		t.Fatal(err)
	}

	op, _, err := ops.Register(ctx, operations.Registration{ProjectID: project, Action: "worker.deploy:demo", IdempotencyKey: uuid.NewString(), RequestFingerprint: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ops.Advance(ctx, project, op.ID, operations.Received, operations.Progress{Phase: operations.Received, Outcome: operations.Failed}); err != nil {
		t.Fatal(err)
	}
	containerID, executionID := uuid.New(), uuid.New()
	for range 2 {
		if err := store.NotifyContainerExit(ctx, project, containerID, executionID, 1, false); err != nil {
			t.Fatal(err)
		}
	}
	budget, err := capacity.NewStore(store.DB)
	if err != nil {
		t.Fatal(err)
	}
	limit := capacity.Resources{CPUMillis: 1000, MemoryBytes: 1 << 30, Instances: 1}
	if _, err := budget.SetHostCapacity(ctx, "host", limit); err != nil {
		t.Fatal(err)
	}
	if _, err := budget.SetProjectQuota(ctx, project, limit); err != nil {
		t.Fatal(err)
	}
	limit.Instances++
	if _, _, err := budget.Reserve(ctx, capacity.Request{ExecutionID: uuid.New(), HostID: "host", ProjectID: project, Resources: limit}); !errors.Is(err, capacity.ErrInsufficientCapacity) {
		t.Fatal(err)
	}

	d := webhook.Dispatcher{DB: store.SQL, Master: cfg.SecretKey, Allowlist: receiver.URL}
	// The system roots do not trust the test receiver yet.
	if sent, err := d.Deliver(ctx); err != nil || !sent {
		t.Fatalf("first delivery %v %v", sent, err)
	}
	if err := store.DB.Exec("UPDATE webhook_events SET next_attempt=now() WHERE attempts=ARRAY[0]").Error; err != nil {
		t.Fatal(err)
	}
	d.Transport = receiver.Client().Transport
	ids := map[string]string{}
	for range 3 {
		if sent, err := d.Deliver(ctx); err != nil || !sent {
			t.Fatalf("delivery %v %v", sent, err)
		}
		select {
		case msg := <-received:
			mac := hmac.New(sha256.New, []byte(result.Key))
			mac.Write(msg.body)
			if msg.signature != "sha256="+hex.EncodeToString(mac.Sum(nil)) {
				t.Fatal("signature mismatch")
			}
			var e webhook.Event
			if err := json.Unmarshal(msg.body, &e); err != nil {
				t.Fatal(err)
			}
			if e.ID == "" || e.ProjectID != project.String() || e.Resource == "" || e.CreatedAt.IsZero() || e.Summary == "" {
				t.Fatal(e)
			}
			ids[e.Kind] = e.ID
		default:
			t.Fatal("missing delivery")
		}
	}
	var history []struct {
		webhook.Event
		Attempts []int
		Next     *string `json:"next_attempt"`
	}
	requestJSON(t, reader, "GET", url, nil, 200, &history)
	if len(history) != 3 || !slices.Equal(history[2].Attempts, []int{0, 204}) {
		t.Fatal(history)
	}
	for i, kind := range []string{"capacity.exhausted", "container.exited", "deployment.failed"} {
		if history[i].Kind != kind || history[i].ID != ids[kind] || history[i].Next != nil {
			t.Fatal(history)
		}
	}
	// Exhaust retries against an untrusted certificate, including the terminal state.
	d.Transport = nil
	if err := store.NotifyContainerExit(ctx, project, containerID, uuid.New(), 2, false); err != nil {
		t.Fatal(err)
	}
	for attempt := range 3 {
		if sent, err := d.Deliver(ctx); err != nil || !sent {
			t.Fatalf("retry %d: %v %v", attempt, sent, err)
		}
		requestJSON(t, reader, "GET", url, nil, 200, &history)
		if len(history) != 4 || len(history[0].Attempts) != attempt+1 || (history[0].Next == nil) != (attempt == 2) {
			t.Fatal(history)
		}
		if err := store.DB.Exec("UPDATE webhook_events SET next_attempt=now() WHERE next_attempt IS NOT NULL").Error; err != nil {
			t.Fatal(err)
		}
	}
	if sent, err := d.Deliver(ctx); err != nil || sent {
		t.Fatalf("unexpected redelivery %v %v", sent, err)
	}
	requestJSON(t, reader, "DELETE", url, nil, 403, nil)
	requestJSON(t, admin, "DELETE", url, nil, 204, nil)
	requestJSON(t, reader, "GET", url, nil, 200, &history)
	if len(history) != 0 {
		t.Fatal(history)
	}
}
