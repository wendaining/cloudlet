//go:build integration

package workers_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/wendaining/cloudlet/internal/workers"
)

func TestWorkerdServiceBindingForcesTargetHost(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	listener, err := net.Listen("tcp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			data, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(r.Host + " " + r.Method + " " + r.URL.RequestURI() + " " + string(data)))
		}),
	}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutdownCancel()
		_ = server.Shutdown(shutdownCtx)
	})
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	const token = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	const module = `export default {
  async fetch(request, env) {
    const response = await env.BACKEND.fetch(new Request("https://forged.example/path?x=1", {
      method: "POST",
      body: "cloudlet"
    }));
    return new Response(await response.text());
  }
};`
	prepared, err := workers.PrepareModuleWithBindings([]byte(module), compatibilityDate, nil, nil, nil, []workers.ServiceBinding{{
		Name:           "BACKEND",
		TargetHost:     "backend.localhost",
		GatewayAddress: "host.docker.internal:" + port,
		GatewayToken:   token,
	}})
	if err != nil {
		t.Fatal(err)
	}
	workerPort := strconv.Itoa(workers.HTTPPort) + "/tcp"
	workerd := runWorkerd(t, ctx, prepared,
		testcontainers.WithExposedPorts(workerPort),
		testcontainers.WithWaitStrategy(wait.ForHTTP("/ready").WithPort(workerPort)),
		testcontainers.WithHostConfigModifier(func(hostConfig *container.HostConfig) {
			hostConfig.ExtraHosts = []string{"host.docker.internal:host-gateway"}
		}),
	)
	endpoint, err := workerd.PortEndpoint(ctx, workerPort, "http")
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.Get(endpoint + "/ready")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.TrimSpace(string(body)), "backend.localhost POST /path?x=1 cloudlet"; got != want {
		t.Fatalf("service binding response = %q, want %q", got, want)
	}
}
