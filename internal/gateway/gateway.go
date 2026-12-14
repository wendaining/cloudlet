package gateway

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wendaining/cloudlet/internal/config"
)

type proxyTarget struct {
	target  string
	handler http.Handler
}

type pathRoute struct {
	segments []string
	targets  []proxyTarget
	handler  http.Handler
	next     atomic.Uint64
}

type routeSnapshot map[string][]*pathRoute

type proxyEndpoint struct {
	host   string
	target string
}

type proxyRequests struct {
	count int
	done  chan struct{}
}

// Handler serves requests using the current immutable route snapshot.
type Handler struct {
	staticRoutes []config.Route
	transport    *http.Transport
	logger       *slog.Logger
	mu           sync.Mutex
	snapshot     routeSnapshot
	inflight     map[proxyEndpoint]*proxyRequests
}

func NewHandler(cfg config.Config, logger *slog.Logger) (*Handler, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 30 * time.Second
	h := &Handler{staticRoutes: slices.Clone(cfg.Routes), transport: transport, logger: logger, inflight: make(map[proxyEndpoint]*proxyRequests)}
	if err := h.ReplaceRoutes(nil); err != nil {
		return nil, err
	}
	return h, nil
}

// ReplaceRoutes atomically replaces all dynamic routes and preserves startup routes.
// A dynamic route cannot use a host reserved by startup configuration.
func (h *Handler) ReplaceRoutes(routes []config.Route) error {
	return h.ReplaceRoutesWithSites(routes, nil)
}

// SiteRoute serves one published version from the root of its host.
type SiteRoute struct {
	Host    string
	Handler http.Handler
}

// ProxyRoute sends requests to one or more equivalent upstream targets.
type ProxyRoute struct {
	Host       string
	PathPrefix string
	Targets    []string
}

// ReplaceRoutesWithSites applies proxy routes and in-process sites together.
func (h *Handler) ReplaceRoutesWithSites(routes []config.Route, sites []SiteRoute) error {
	proxyRoutes := make([]ProxyRoute, 0, len(routes))
	for _, route := range routes {
		proxyRoutes = append(proxyRoutes, ProxyRoute{Host: route.Host, PathPrefix: route.PathPrefix, Targets: []string{route.Target}})
	}
	return h.ReplaceProxyRoutesWithSites(proxyRoutes, sites)
}

// ReplaceProxyRoutesWithSites atomically applies multi-target proxy routes and
// in-process sites. Every target receives requests in round-robin order, and
// each target retains independent in-flight request accounting for draining.
func (h *Handler) ReplaceProxyRoutesWithSites(routes []ProxyRoute, sites []SiteRoute) error {
	if err := config.ValidateRoutes(h.staticRoutes); err != nil {
		return err
	}
	staticHosts := make(map[string]bool, len(h.staticRoutes))
	for _, route := range h.staticRoutes {
		staticHosts[CanonicalHost(route.Host)] = true
	}
	type routeKey struct{ host, prefix string }
	seen := make(map[routeKey]bool, len(routes))
	snapshot := make(routeSnapshot, len(routes)+len(sites))
	for _, route := range h.staticRoutes {
		prefix := route.PathPrefix
		if prefix == "" {
			prefix = "/"
		}
		path, err := h.newProxyPath(route.Host, prefix, []string{route.Target})
		if err != nil {
			return err
		}
		snapshot[CanonicalHost(route.Host)] = append(snapshot[CanonicalHost(route.Host)], path)
	}
	for _, route := range routes {
		prefix := route.PathPrefix
		if prefix == "" {
			prefix = "/"
		}
		host := CanonicalHost(route.Host)
		key := routeKey{host: host, prefix: prefix}
		if seen[key] {
			return fmt.Errorf("duplicate route for host %q and path prefix %q", route.Host, prefix)
		}
		seen[key] = true
		if staticHosts[host] {
			return fmt.Errorf("route host %q is reserved by startup configuration", route.Host)
		}
		if len(route.Targets) == 0 {
			return fmt.Errorf("route for host %q has no upstream targets", route.Host)
		}
		path, err := h.newProxyPath(route.Host, prefix, route.Targets)
		if err != nil {
			return err
		}
		snapshot[host] = append(snapshot[host], path)
	}
	for _, site := range sites {
		if err := config.ValidateRouteHost(site.Host); err != nil {
			return err
		}
		host := CanonicalHost(site.Host)
		if site.Handler == nil || staticHosts[host] {
			return fmt.Errorf("invalid static site route for host %q", site.Host)
		}
		for _, route := range snapshot[host] {
			if len(route.segments) == 0 {
				return fmt.Errorf("duplicate route for host %q and path prefix /", site.Host)
			}
		}
		snapshot[host] = append(snapshot[host], &pathRoute{handler: site.Handler})
	}
	for _, routes := range snapshot {
		slices.SortFunc(routes, func(a, b *pathRoute) int {
			return cmp.Compare(len(b.segments), len(a.segments))
		})
	}
	h.mu.Lock()
	h.snapshot = snapshot
	h.mu.Unlock()
	return nil
}

func (h *Handler) newProxyPath(host, prefix string, targets []string) (*pathRoute, error) {
	seen := make(map[string]bool, len(targets))
	path := &pathRoute{}
	if prefix != "/" {
		path.segments = strings.Split(prefix[1:], "/")
	}
	for _, rawTarget := range targets {
		if seen[rawTarget] {
			return nil, fmt.Errorf("route for host %q contains duplicate upstream %q", host, rawTarget)
		}
		seen[rawTarget] = true
		if err := config.ValidateRoutes([]config.Route{{Host: host, PathPrefix: prefix, Target: rawTarget}}); err != nil {
			return nil, err
		}
		target, err := url.Parse(rawTarget)
		if err != nil {
			return nil, err
		}
		proxy := &httputil.ReverseProxy{
			Transport: h.transport,
			Rewrite: func(request *httputil.ProxyRequest) {
				request.SetURL(target)
				request.SetXForwarded()
			},
			ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
				h.logger.Error("proxy request failed", "host", host, "target", rawTarget, "error", err)
				http.Error(w, "upstream unavailable", http.StatusBadGateway)
			},
		}
		path.targets = append(path.targets, proxyTarget{target: rawTarget, handler: proxy})
	}
	return path, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host := CanonicalHost(r.Host)
	h.mu.Lock()
	route, status := selectRoute(h.snapshot[host], r.URL)
	var selected *proxyTarget
	endpoint := proxyEndpoint{host: host}
	if status == http.StatusOK && route != nil && len(route.targets) > 0 {
		index := (route.next.Add(1) - 1) % uint64(len(route.targets))
		selected = &route.targets[index]
		endpoint.target = selected.target
		requests := h.inflight[endpoint]
		if requests == nil {
			requests = &proxyRequests{done: make(chan struct{})}
			h.inflight[endpoint] = requests
		}
		requests.count++
	}
	h.mu.Unlock()

	if selected != nil {
		defer h.finishProxyRequest(endpoint)
	}
	switch status {
	case http.StatusBadRequest:
		http.Error(w, "invalid request path", status)
	case http.StatusNotFound:
		http.NotFound(w, r)
	default:
		if selected != nil {
			selected.handler.ServeHTTP(w, r)
		} else {
			route.handler.ServeHTTP(w, r)
		}
	}
}

func selectRoute(routes []*pathRoute, requestURL *url.URL) (*pathRoute, int) {
	if len(routes) == 0 {
		return nil, http.StatusNotFound
	}
	if len(routes[0].segments) == 0 {
		return routes[0], http.StatusOK
	}
	// Split before decoding so an escaped slash stays in its original segment.
	segments := strings.Split(strings.TrimPrefix(requestURL.EscapedPath(), "/"), "/")
	for i, segment := range segments {
		decoded, err := url.PathUnescape(segment)
		if err != nil || decoded == "." || decoded == ".." {
			return nil, http.StatusBadRequest
		}
		segments[i] = decoded
	}
	for _, route := range routes {
		if n := len(route.segments); n <= len(segments) && slices.Equal(route.segments, segments[:n]) {
			return route, http.StatusOK
		}
	}
	return nil, http.StatusNotFound
}

func (h *Handler) finishProxyRequest(endpoint proxyEndpoint) {
	h.mu.Lock()
	defer h.mu.Unlock()
	requests := h.inflight[endpoint]
	requests.count--
	if requests.count == 0 {
		close(requests.done)
		delete(h.inflight, endpoint)
	}
}

// DrainProxy waits for requests that selected the endpoint before its removal.
func (h *Handler) DrainProxy(ctx context.Context, host, target string) error {
	host = CanonicalHost(host)
	h.mu.Lock()
	for _, route := range h.snapshot[host] {
		for _, endpoint := range route.targets {
			if endpoint.target == target {
				h.mu.Unlock()
				return fmt.Errorf("cannot drain Gateway upstream %q for %q while it is routed", target, host)
			}
		}
	}
	requests := h.inflight[proxyEndpoint{host: host, target: target}]
	h.mu.Unlock()
	if requests == nil {
		return nil
	}
	select {
	case <-requests.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ReservedHost reports whether a startup route already uses the host.
func (h *Handler) ReservedHost(host string) bool {
	host = CanonicalHost(host)
	for _, route := range h.staticRoutes {
		if CanonicalHost(route.Host) == host {
			return true
		}
	}
	return false
}

// CanonicalHost normalizes a request or route host for matching.
func CanonicalHost(host string) string {
	if hostname, _, err := net.SplitHostPort(host); err == nil {
		host = hostname
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}
