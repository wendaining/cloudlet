//go:build integration

package controlplane_test

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"
)

// Hold the user lookup open after SCS loads the session, then log out
// through a second connection before the first request writes its response.
func TestLogoutDuringProjectRead(t *testing.T) {
	b := newBoardTest(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	origin, err := url.Parse(b.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	original := b.owner.Jar.Cookies(origin)
	if len(original) != 1 {
		t.Fatal("登录会话不存在")
	}
	tx, err := b.store.SQL.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "LOCK TABLE users IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	started, err := http.NewRequestWithContext(ctx, "GET", b.base, nil)
	if err != nil {
		t.Fatal(err)
	}
	read := make(chan error, 1)
	go func() {
		resp, err := b.owner.Do(started)
		if err == nil {
			err = resp.Body.Close()
		}
		read <- err
	}()
	for {
		var waiting bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_locks
   WHERE relation='users'::regclass AND NOT granted AND mode='AccessShareLock')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case err := <-read:
			t.Fatalf("项目查询提前结束 %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	requestJSON(t, b.owner, "POST", b.server.URL+"/api/v1/auth/logout", nil, http.StatusNoContent, nil)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-read; err != nil {
		t.Fatal(err)
	}
	checkOriginal := func() {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "GET", b.server.URL+"/api/v1/auth/session", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(original[0])
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("已注销会话仍可读取项目，HTTP %d", resp.StatusCode)
		}
	}
	checkOriginal()
	requestJSON(t, b.owner, "GET", b.base, nil, 401, nil)
	again := login(t, b.server, "owner@board.local", "workboard-integration-password")
	requestJSON(t, again, "GET", b.base, nil, 200, nil)
	checkOriginal()
}
