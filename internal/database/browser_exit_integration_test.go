//go:build integration

package database_test

import (
	"context"
	"net/http"
	"os/exec"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/browser"
)

func verifyUnexpectedBrowserExit(t *testing.T, ctx context.Context, docker *client.Client, api *apigen.ClientWithResponses, project string, session apigen.BrowserSession, id string) {
	t.Helper()
	target := chromiumPage(t, ctx, docker)
	visit := func() *apigen.NavigateBrowserSessionResponse {
		t.Helper()
		page, err := api.NavigateBrowserSessionWithResponse(ctx, project, session.Id, apigen.NavigateBrowserSessionJSONRequestBody{Url: target})
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	if page := visit(); page.JSON200 == nil || page.JSON200.Title != "Cloudlet Browser Run" {
		t.Fatalf("浏览器退出前应能打开页面: %d %s", page.StatusCode(), page.Body)
	}

	// Kill only Chromium in this session, leaving Playwright to handle the disconnect.
	// Register the wait before the signal because Docker auto-removes this container.
	waitCtx, cancel := context.WithDeadline(ctx, session.ExpiresAt)
	defer cancel()
	wait := docker.ContainerWait(waitCtx, id, client.ContainerWaitOptions{Condition: container.WaitConditionRemoved})
	cmd := exec.CommandContext(waitCtx, "docker", "exec", id, "pkill", "-KILL", "-o", "-f", "^/ms-playwright/chromium[^ ]+ .*--remote-debugging-pipe")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("终止测试会话中的 Chromium: %v %s", err, output)
	}
	select {
	case result := <-wait.Result:
		if result.Error != nil || result.StatusCode != 1 {
			t.Fatalf("浏览器断开后运行时应以 1 退出: %+v", result)
		}
	case err := <-wait.Error:
		t.Fatal(err)
	case <-waitCtx.Done():
		t.Fatal(waitCtx.Err())
	}
	detail, err := api.GetBrowserSessionWithResponse(ctx, project, session.Id)
	if err != nil {
		t.Fatal(err)
	}
	view := detail.JSON200
	if view == nil || view.DesiredStatus != "ready" || view.ActualStatus != "failed" || view.LastError == nil || *view.LastError != "浏览器运行时不可用" {
		t.Fatalf("浏览器意外退出后未报告实际故障: %d %s", detail.StatusCode(), detail.Body)
	}
	if page := visit(); page.StatusCode() != http.StatusConflict || page.JSONDefault == nil || page.JSONDefault.Message != browser.ErrSessionUnavailable.Error() {
		t.Fatalf("浏览器意外退出后应拒绝导航: %d %s", page.StatusCode(), page.Body)
	}
	if !time.Now().Before(session.ExpiresAt) {
		t.Fatal("验证意外退出时会话已过期")
	}
}
