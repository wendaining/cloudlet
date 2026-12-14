// Package webhook delivers project failure events from the PostgreSQL outbox.
package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Event struct {
	ID        string    `json:"id"`
	ProjectID string    `json:"project_id"`
	Kind      string    `json:"kind"`
	Resource  string    `json:"resource"`
	Summary   string    `json:"summary"`
	CreatedAt time.Time `json:"created_at"`
}

func Allowed(endpoint, allowlist string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || len(endpoint) > 2048 {
		return false
	}
	for item := range strings.SplitSeq(allowlist, ",") {
		if strings.TrimSpace(item) == endpoint {
			return true
		}
	}
	return false
}

func digest(key, body []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// Key derives a separate signing key for each subscription without storing it.
func Key(master []byte, subscription string) string {
	return digest(master, []byte("cloudlet/webhook/v1/"+subscription))
}

type Dispatcher struct {
	DB        *sql.DB
	Master    []byte
	Allowlist string
	Transport http.RoundTripper
}

func (d Dispatcher) Run(ctx context.Context, logger *slog.Logger) {
	for ctx.Err() == nil {
		sent, err := d.Deliver(ctx)
		if err != nil && ctx.Err() == nil {
			logger.Error("Webhook 投递队列异常", "error", err)
		}
		if sent && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

// Deliver leases one event. A crashed sender leaves it eligible for redelivery.
func (d Dispatcher) Deliver(ctx context.Context) (bool, error) {
	var event Event
	var subscription, endpoint string
	var lease time.Time
	err := d.DB.QueryRowContext(ctx, `WITH due AS (
 SELECT id FROM webhook_events WHERE next_attempt <= now()
 ORDER BY next_attempt LIMIT 1 FOR UPDATE SKIP LOCKED
 )
 UPDATE webhook_events e SET next_attempt=now()+interval '30 seconds'
 FROM due, webhook_subscriptions s WHERE e.id=due.id AND s.id=e.subscription_id
 RETURNING e.id,s.project_id,e.kind,e.resource,e.summary,e.created_at,s.id,s.endpoint,e.next_attempt`).Scan(
		&event.ID, &event.ProjectID, &event.Kind, &event.Resource, &event.Summary, &event.CreatedAt, &subscription, &endpoint, &lease)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	status := 0
	if Allowed(endpoint, d.Allowlist) && len(d.Master) == 32 {
		body, err := json.Marshal(event)
		if err != nil {
			return false, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return false, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Cloudlet-Signature", "sha256="+digest([]byte(Key(d.Master, subscription)), body))
		client := http.Client{Timeout: 5 * time.Second, Transport: d.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		if res, err := client.Do(req); err == nil {
			status = res.StatusCode
			res.Body.Close()
		}
	}
	_, err = d.DB.ExecContext(ctx, `UPDATE webhook_events SET attempts=array_append(attempts,$1::integer),
 next_attempt=CASE WHEN $1 BETWEEN 200 AND 299 OR cardinality(attempts)>=2 THEN NULL
 WHEN cardinality(attempts)=0 THEN now()+interval '5 seconds' ELSE now()+interval '30 seconds' END
 WHERE id=$2 AND next_attempt=$3`, status, event.ID, lease)
	return true, err
}
