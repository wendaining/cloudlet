package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/spf13/cobra"
)

type magpieConfig struct {
	Model     string `toml:"model"`
	Provider  string `toml:"model_provider"`
	Providers map[string]struct {
		BaseURL string            `toml:"base_url"`
		Wire    string            `toml:"wire_api"`
		Token   string            `toml:"experimental_bearer_token"`
		Headers map[string]string `toml:"http_headers"`
	} `toml:"model_providers"`
}

// The gateway credentials stay in the trusted process. Only the configured
// local model and the Responses endpoint are reachable from this socket.
func modelBridge(cfg magpieConfig) (http.Handler, error) {
	provider := cfg.Providers["magpie"]
	origin, err := url.Parse(provider.BaseURL)
	if err != nil || cfg.Provider != "magpie" || cfg.Model == "" || provider.Wire != "responses" || origin.Scheme != "http" || origin.Hostname() != "127.0.0.1" || origin.Port() == "" || origin.User != nil || strings.TrimSuffix(origin.Path, "/") != "/v1" || origin.RawQuery != "" || origin.Fragment != "" {
		return nil, errors.New("需要本机 Magpie Responses 配置")
	}
	origin.Path = ""
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	proxy := httputil.ReverseProxy{Transport: transport, FlushInterval: -1, Rewrite: func(p *httputil.ProxyRequest) {
		p.SetURL(origin)
		p.Out.Header = make(http.Header)
		p.Out.Header.Set("Content-Type", "application/json")
		p.Out.Header.Set("Accept", "text/event-stream")
		if provider.Token != "" {
			p.Out.Header.Set("Authorization", "Bearer "+provider.Token)
		}
		for k, v := range provider.Headers {
			p.Out.Header.Set(k, v)
		}
	}}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/responses" || r.URL.RawQuery != "" || r.URL.RawPath != "" {
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<20))
		if err != nil {
			http.Error(w, "invalid input", 400)
			return
		}
		var input map[string]json.RawMessage
		var model string
		if json.Unmarshal(body, &input) != nil || json.Unmarshal(input["model"], &model) != nil || model != cfg.Model {
			http.Error(w, "model not allowed", 403)
			return
		}
		payload, err := json.Marshal(input)
		if err != nil {
			http.Error(w, "invalid request", 400)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(payload))
		r.ContentLength = int64(len(payload))
		proxy.ServeHTTP(w, r)
	}), nil
}
func newModelBridgeCommand() *cobra.Command {
	var socket string
	cmd := &cobra.Command{Use: "model-bridge", Short: "Serve a private workspace's Magpie endpoint on a Unix socket", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		if !filepath.IsAbs(socket) {
			return errors.New("需要工作空间专用套接字绝对路径")
		}
		parent, err := os.Stat(filepath.Dir(socket))
		if err != nil {
			return err
		}
		if parent.Mode().Perm()&0077 != 0 {
			return errors.New("套接字目录仅限本人访问")
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(filepath.Join(home, ".codex", "config.toml"))
		if err != nil {
			return err
		}
		var cfg magpieConfig
		if err := toml.Unmarshal(data, &cfg); err != nil {
			return fmt.Errorf("读取 Codex 配置: %w", err)
		}
		handler, err := modelBridge(cfg)
		if err != nil {
			return err
		}
		listener, err := net.Listen("unix", socket)
		if err != nil {
			return err
		}
		defer listener.Close()
		ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGTERM, os.Interrupt)
		defer stop()
		server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 5 * time.Minute}
		stopped := make(chan error, 1)
		go func() { stopped <- server.Serve(listener) }()
		select {
		case <-ctx.Done():
			timeout, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			return server.Shutdown(timeout)
		case e := <-stopped:
			return e
		}
	}}
	cmd.Flags().StringVar(&socket, "socket", "", "private Unix socket path")
	return cmd
}
