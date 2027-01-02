package controlplane

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/internal/browser"
	"github.com/wendaining/cloudlet/internal/workboard"
)

// Only the project's own voting Worker is reachable from a delivery.
func (h *handler) vote(ctx context.Context, r workboard.Record, write bool) (int, error) {
	if h.workers == nil {
		return 0, fmt.Errorf("投票服务未配置: %w", workboard.ErrConflict)
	}
	host := "vote-" + r.ProjectID.String() + ".localhost"
	var plan uuid.UUID
	err := h.store.DB.WithContext(ctx).Raw(`SELECT n.plan_id FROM work_plan_tasks n
 WHERE n.project_id=? AND n.task_id=? AND EXISTS (SELECT 1 FROM project_routes p WHERE p.project_id=n.project_id AND p.host=? AND p.path_prefix='/')`, r.ProjectID, r.TaskID, host).Row().Scan(&plan)
	if err != nil {
		return 0, fmt.Errorf("查找项目投票服务 %s: %w", host, err)
	}
	method := http.MethodGet
	if write {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+h.config.GatewayAddress+"/"+plan.String(), nil)
	if err != nil {
		return 0, err
	}
	req.Host = host
	client := http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	result, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("请求投票服务: %w", err)
	}
	defer result.Body.Close()
	if result.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("投票服务返回 HTTP %d", result.StatusCode)
	}
	var value struct {
		Value *int `json:"value"`
	}
	if err := json.NewDecoder(io.LimitReader(result.Body, 4096)).Decode(&value); err != nil {
		return 0, fmt.Errorf("读取票数: %w", err)
	}
	if value.Value == nil || *value.Value < 0 {
		return 0, errors.New("投票响应缺少有效票数")
	}
	return *value.Value, nil
}

func (h *handler) GetWorkspaceVotes(c *gin.Context, project, task, id uuid.UUID) {
	h.workspaceVotes(c, project, task, id, false)
}
func (h *handler) CastWorkspaceVote(c *gin.Context, project, task, id uuid.UUID) {
	h.workspaceVotes(c, project, task, id, true)
}
func (h *handler) workspaceVotes(c *gin.Context, project, task, id uuid.UUID, write bool) {
	r, ok := h.readWorkspaceRecord(c, project, task, id)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if err := h.workboard.CheckRecordHead(ctx, r); err != nil {
		h.workError(c, err)
		return
	}
	value, err := h.vote(ctx, r, write)
	if err != nil {
		h.workError(c, err)
		return
	}
	c.JSON(http.StatusOK, apigen.WorkspaceVote{Value: value})
}

// The private bridge exposes exactly one immutable document during a check.
// Its random path has no access to management credentials, files or other hosts.
func (h *handler) captureWorkspacePage(ctx context.Context, r workboard.Record, html string, vote bool) (png []byte, err error) {
	if h.browser == nil || h.config.PreviewSocket == "" {
		return nil, fmt.Errorf("未启用浏览器预览: %w", workboard.ErrConflict)
	}
	if !h.capturing.TryLock() {
		return nil, fmt.Errorf("已有浏览器验收正在执行: %w", workboard.ErrConflict)
	}
	defer h.capturing.Unlock()
	session, err := h.browser.Create(ctx, r.ProjectID, 90*time.Second)
	if err != nil {
		return nil, fmt.Errorf("启动验收浏览器: %w", err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		_, e := h.browser.CloseSession(cleanup, r.ProjectID, session.ID)
		err = errors.Join(err, e)
	}()
	ln, err := net.Listen("unix", h.config.PreviewSocket)
	if err != nil {
		return nil, fmt.Errorf("打开受限预览套接字: %w", err)
	}
	path := "/" + rand.Text() + "/"
	nonce := rand.Text()
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+path+"{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:; script-src 'nonce-"+nonce+"'; base-uri 'none'; connect-src 'self'; form-action 'none'; frame-ancestors 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		fmt.Fprintf(w, `<!doctype html><script nonce="%s">
    document.addEventListener('DOMContentLoaded',async()=>{
      const count=document.querySelector('#count'),button=document.querySelector('#vote');
      if(!count||!button)return;
      const update=async method=>{
        const res=await fetch('./votes',{method});
        if(!res.ok)throw new Error(String(res.status));
        count.textContent=String((await res.json()).value);
      };
      button.disabled=true;
      await update('GET');
      button.disabled=false;
      button.addEventListener('click',async()=>{button.disabled=true;await update('POST')});
    });
    </script>%s`, nonce, html)
	})
	var posted atomic.Bool
	mux.HandleFunc(path+"votes", func(w http.ResponseWriter, req *http.Request) {
		write := req.Method == http.MethodPost
		if req.Method != http.MethodGet && (!write || !vote || !posted.CompareAndSwap(false, true)) {
			http.Error(w, "unsupported", 405)
			return
		}
		if write {
			if e := h.workboard.CheckRecordHead(req.Context(), r); e != nil {
				http.Error(w, "stale", 409)
				return
			}
		}
		n, e := h.vote(req.Context(), r, write)
		if e != nil {
			h.logger.Error("读取验收票数", "error", e)
			http.Error(w, "vote failed", 502)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		fmt.Fprintf(w, `{"value":%d}`, n)
	})
	server := http.Server{Handler: mux, ReadHeaderTimeout: 4 * time.Second}
	done := make(chan error, 1)
	go func() { done <- server.Serve(ln) }()
	defer func() {
		err = errors.Join(err, server.Close())
		if serveErr := <-done; !errors.Is(serveErr, http.ErrServerClosed) {
			err = errors.Join(err, serveErr)
		}
	}()
	url := h.config.PreviewOrigin + path
	open := func() error {
		nav, e := h.browser.Navigate(ctx, r.ProjectID, session.ID, url, nil)
		if e != nil {
			return fmt.Errorf("浏览器访问交付页面: %w", e)
		}
		if nav.URL != url {
			return errors.New("交付页面发生跳转")
		}
		return nil
	}
	if err := open(); err != nil {
		return nil, err
	}
	if vote {
		before, e := h.vote(ctx, r, false)
		if e != nil {
			return nil, e
		}
		selector := "#count"
		expect := func(n int) error {
			target := strconv.Itoa(n)
			if e := h.browser.Wait(ctx, r.ProjectID, session.ID, browser.PageWait{Condition: "text", Text: &target, Timeout: 5000}); e != nil {
				return fmt.Errorf("等待读取票数: %w", e)
			}
			for {
				value, e := h.browser.Text(ctx, r.ProjectID, session.ID, &selector)
				if e != nil {
					return e
				}
				if value.Text == target {
					return nil
				}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(70 * time.Millisecond):
				}
			}
		}
		limit, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		ctx = limit
		if err := expect(before); err != nil {
			return nil, err
		}
		if err := h.browser.Click(ctx, r.ProjectID, session.ID, "#vote", 5000); err != nil {
			return nil, fmt.Errorf("点击投票: %w", err)
		}
		if err := expect(before + 1); err != nil {
			return nil, err
		}
		if !posted.Load() {
			return nil, errors.New("没有收到投票请求")
		}
		if err := open(); err != nil {
			return nil, err
		}
		if err := expect(before + 1); err != nil {
			return nil, err
		}
	}
	return h.browser.WorkspacePNG(ctx, r.ProjectID, session.ID, false)
}
