package config

import (
	"cmp"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/wendaining/cloudlet/internal/webhook"
)

type Route struct {
	Host       string `json:"host"`
	PathPrefix string `json:"path_prefix,omitempty"`
	Target     string `json:"target"`
}

type Config struct {
	PreviewSocket          string            `json:"preview_socket,omitempty"`
	PreviewOrigin          string            `json:"preview_origin,omitempty"`
	Environment            string            `json:"environment,omitempty"`
	Instance               string            `json:"instance,omitempty"`
	PublicOrigin           string            `json:"public_origin,omitempty"`
	EvolutionGitHosts      []string          `json:"evolution_git_hosts,omitempty"`
	SecretKey              []byte            `json:"-"`
	WebhookEndpoints       string            `json:"-"`
	BrowserImage           string            `json:"-"`
	BrowserSeccomp         string            `json:"-"`
	BrowserSessionLifetime time.Duration     `json:"-"`
	DatabaseURL            string            `json:"-"`
	SiteStorageDirectory   string            `json:"site_storage_directory,omitempty"`
	APIAddress             string            `json:"api_address"`
	GatewayAddress         string            `json:"gateway_address"`
	Routes                 []Route           `json:"routes"`
	Workers                *WorkerRuntime    `json:"workers,omitempty"`
	Containers             *ContainerRuntime `json:"containers,omitempty"`
}

type ResourceBudget struct {
	CPUMillis   int64 `json:"cpu_millis"`
	MemoryBytes int64 `json:"memory_bytes"`
	Instances   int64 `json:"instances"`
}

// WorkerRuntime explicitly configures runtime storage and admission budgets.
type WorkerRuntime struct {
	Directory             string         `json:"directory"`
	HostID                string         `json:"host_id"`
	HostBudget            ResourceBudget `json:"host_budget"`
	ProjectQuota          ResourceBudget `json:"project_quota"`
	ServiceGatewayAddress string         `json:"service_gateway_address"`
}

func (w WorkerRuntime) Validate() error {
	if !filepath.IsAbs(w.Directory) || w.HostID == "" || len(w.HostID) > 64 || strings.TrimSpace(w.HostID) != w.HostID {
		return errors.New("Worker runtime requires an absolute directory and a host identifier of 1 to 64 bytes")
	}
	for _, budget := range []ResourceBudget{w.HostBudget, w.ProjectQuota} {
		if budget.CPUMillis < 1000 || budget.MemoryBytes < 256<<20 || budget.Instances < 1 {
			return errors.New("Worker budgets must provide at least 1000 CPU millicores, 256 MiB memory and one instance")
		}
	}
	host, port, err := net.SplitHostPort(w.ServiceGatewayAddress)
	if err != nil || host == "" || strings.TrimSpace(w.ServiceGatewayAddress) != w.ServiceGatewayAddress ||
		strings.ContainsAny(host, `/\`) || strings.ContainsAny(w.ServiceGatewayAddress, "\"'\\") ||
		strings.ContainsFunc(w.ServiceGatewayAddress, unicode.IsControl) {
		return fmt.Errorf("Worker runtime requires a container-reachable service gateway address in host:port form, got %q", w.ServiceGatewayAddress)
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 {
		return fmt.Errorf("Worker runtime service gateway address %q must use a port from 1 to 65535", w.ServiceGatewayAddress)
	}
	if host == "localhost" {
		return fmt.Errorf("Worker runtime service gateway address %q must not use a container loopback host", w.ServiceGatewayAddress)
	}
	if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsUnspecified()) {
		return fmt.Errorf("Worker runtime service gateway address %q must not use a container loopback or unspecified address", w.ServiceGatewayAddress)
	}
	return nil
}

// RestartBudget bounds the automatic recovery of a container whose execution
// exited abnormally. MaxRestarts counts the recoveries allowed inside one
// WindowSeconds window; zero disables automatic recovery. The window starts at
// the first recovery attempt and expires after WindowSeconds, so a container
// that stays healthy for a full window gets a fresh budget.
type RestartBudget struct {
	MaxRestarts   int64 `json:"max_restarts"`
	WindowSeconds int64 `json:"window_seconds"`
}

const (
	// MaxRestartAttempts is the largest accepted automatic recovery count.
	MaxRestartAttempts = 100
	// MaxRestartWindowSeconds is the longest accepted recovery window.
	MaxRestartWindowSeconds = 86400
)

func (b RestartBudget) Validate() error {
	if b.MaxRestarts < 0 || b.MaxRestarts > MaxRestartAttempts {
		return fmt.Errorf("containers.restart_budget.max_restarts must be between 0 and %d", MaxRestartAttempts)
	}
	if b.WindowSeconds < 0 || b.WindowSeconds > MaxRestartWindowSeconds {
		return fmt.Errorf("containers.restart_budget.window_seconds must be between 0 and %d", MaxRestartWindowSeconds)
	}
	if b.MaxRestarts > 0 && b.WindowSeconds == 0 {
		return errors.New("containers.restart_budget.window_seconds must be positive when max_restarts is positive")
	}
	return nil
}

// Window returns the configured total recovery window. A disabled budget has a
// zero window.
func (b RestartBudget) Window() time.Duration {
	return time.Duration(b.WindowSeconds) * time.Second
}

// ContainerRuntime configures the host budget and initial project quota used by
// the container controller. It shares the capacity tables with the Worker
// runtime, so both configurations must declare the same host and budgets.
type ContainerRuntime struct {
	HostID        string         `json:"host_id"`
	HostBudget    ResourceBudget `json:"host_budget"`
	ProjectQuota  ResourceBudget `json:"project_quota"`
	RestartBudget RestartBudget  `json:"restart_budget"`
}

func (c ContainerRuntime) Validate() error {
	if c.HostID == "" || len(c.HostID) > 64 || strings.TrimSpace(c.HostID) != c.HostID {
		return errors.New("Container runtime requires a host identifier of 1 to 64 bytes")
	}
	for _, budget := range []ResourceBudget{c.HostBudget, c.ProjectQuota} {
		if budget.CPUMillis < 1000 || budget.MemoryBytes < 256<<20 || budget.Instances < 1 {
			return errors.New("Container budgets must provide at least 1000 CPU millicores, 256 MiB memory and one instance")
		}
	}
	return c.RestartBudget.Validate()
}

func Load(path string) (Config, error) {
	file, err := os.Open(path)
	if err != nil {
		return Config{}, fmt.Errorf("open configuration: %w", err)
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	var cfg Config
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("decode configuration: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return Config{}, errors.New("configuration must contain one JSON object")
	}
	cfg.DatabaseURL = os.Getenv("CLOUDLET_DATABASE_URL")
	cfg.WebhookEndpoints = os.Getenv("CLOUDLET_WEBHOOK_ENDPOINTS")
	cfg.BrowserImage = os.Getenv("CLOUDLET_BROWSER_IMAGE")
	cfg.BrowserSeccomp = os.Getenv("CLOUDLET_BROWSER_SECCOMP")
	if value := os.Getenv("CLOUDLET_BROWSER_SESSION_SECONDS"); value != "" {
		seconds, err := strconv.ParseUint(value, 10, 32)
		if err != nil || seconds < 5 || seconds > 300 {
			return Config{}, errors.New("CLOUDLET_BROWSER_SESSION_SECONDS must be an integer from 5 to 300")
		}
		cfg.BrowserSessionLifetime = time.Duration(seconds) * time.Second
	}
	if value := os.Getenv("CLOUDLET_SECRET_KEY"); value != "" {
		key, err := hex.DecodeString(value)
		if err != nil || len(key) != 32 {
			return Config{}, errors.New("CLOUDLET_SECRET_KEY must contain 64 hexadecimal characters")
		}
		cfg.SecretKey = key
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (cfg Config) Validate() error {
	if cfg.WebhookEndpoints != "" {
		if cfg.DatabaseURL == "" || len(cfg.SecretKey) != 32 {
			return errors.New("Webhook requires a management database and a 32-byte secret key")
		}
		for endpoint := range strings.SplitSeq(cfg.WebhookEndpoints, ",") {
			if !webhook.Allowed(strings.TrimSpace(endpoint), endpoint) {
				return errors.New("invalid HTTPS endpoint in CLOUDLET_WEBHOOK_ENDPOINTS")
			}
		}
	}
	if cfg.Workers != nil {
		if cfg.DatabaseURL == "" || cfg.Instance == "" {
			return errors.New("Worker runtime requires a management database and instance")
		}
		if err := cfg.Workers.Validate(); err != nil {
			return err
		}
		_, servicePort, err := net.SplitHostPort(cfg.Workers.ServiceGatewayAddress)
		if err != nil {
			return fmt.Errorf("parse Worker service gateway address: %w", err)
		}
		for _, address := range []string{cfg.APIAddress, cfg.GatewayAddress} {
			_, port, err := net.SplitHostPort(address)
			if err != nil {
				continue
			}
			if port == servicePort {
				return fmt.Errorf("Worker service gateway port %s must differ from the management API and public Gateway ports", servicePort)
			}
		}
	}
	if cfg.Containers != nil {
		if cfg.DatabaseURL == "" || cfg.Instance == "" {
			return errors.New("Container runtime requires a management database and instance")
		}
		if err := cfg.Containers.Validate(); err != nil {
			return err
		}
	}
	if cfg.Workers != nil && cfg.Containers != nil {
		if cfg.Workers.HostID != cfg.Containers.HostID {
			return errors.New("Worker and Container runtimes must use the same host identifier")
		}
		if cfg.Workers.HostBudget != cfg.Containers.HostBudget || cfg.Workers.ProjectQuota != cfg.Containers.ProjectQuota {
			return errors.New("Worker and Container runtimes must use the same host budget and project quota")
		}
	}
	if cfg.PreviewSocket != "" || cfg.PreviewOrigin != "" {
		origin, err := url.Parse(cfg.PreviewOrigin)
		if err != nil || !filepath.IsAbs(cfg.PreviewSocket) || origin.Scheme != "http" || origin.Port() == "" || origin.User != nil || origin.Path != "" || origin.RawQuery != "" || origin.Fragment != "" || !net.ParseIP(origin.Hostname()).IsPrivate() || cfg.BrowserImage == "" || cfg.Workers == nil {
			return errors.New("preview requires an absolute dedicated socket, private HTTP origin with port, Browser Run and Workers")
		}
	}
	if cfg.BrowserImage != "" || cfg.BrowserSeccomp != "" {
		if cfg.DatabaseURL == "" || cfg.Instance == "" || cfg.BrowserImage == "" || !filepath.IsAbs(cfg.BrowserSeccomp) {
			return errors.New("Browser Run requires a management database, instance, image ID and absolute seccomp profile path")
		}
	}
	if (cfg.DatabaseURL != "" || cfg.SiteStorageDirectory != "") && !filepath.IsAbs(cfg.SiteStorageDirectory) {
		return errors.New("management site storage requires an absolute site_storage_directory")
	}
	if cfg.Environment != "" && cfg.Environment != "development" && cfg.Environment != "production" {
		return errors.New("invalid environment")
	}
	if cfg.Environment != "" {
		if cfg.DatabaseURL == "" || cfg.Instance == "" {
			return errors.New("management environment requires database URL and instance")
		}
		if len(cfg.SecretKey) != 32 {
			return errors.New("management environment requires a 32-byte secret key")
		}
		origin, err := url.Parse(cfg.PublicOrigin)
		if err != nil || origin.Hostname() == "" || (origin.Scheme != "http" && origin.Scheme != "https") {
			return errors.New("invalid public origin")
		}
	}
	for _, address := range []string{cfg.APIAddress, cfg.GatewayAddress} {
		host, port, err := net.SplitHostPort(address)
		if err != nil || host == "" {
			return fmt.Errorf("invalid listen address: %q", address)
		}
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return fmt.Errorf("invalid listen port: %q", address)
		}
	}
	return ValidateRoutes(cfg.Routes)
}

// ValidateRoutes checks the host, path prefix and upstream rules shared by static and dynamic routes.
func ValidateRoutes(routes []Route) error {
	type routeKey struct{ host, prefix string }
	seen := make(map[routeKey]bool)
	for _, route := range routes {
		if err := ValidateRouteHost(route.Host); err != nil {
			return err
		}
		prefix := cmp.Or(route.PathPrefix, "/")
		if !strings.HasPrefix(prefix, "/") || path.Clean(prefix) != prefix || strings.ContainsAny(prefix, "%?#\\") || strings.ContainsFunc(prefix, unicode.IsControl) {
			return fmt.Errorf("route path prefix must be a clean absolute path: %q", route.PathPrefix)
		}
		key := routeKey{strings.ToLower(strings.TrimSuffix(route.Host, ".")), prefix}
		if seen[key] {
			return fmt.Errorf("duplicate route for host %q and path prefix %q", route.Host, prefix)
		}
		seen[key] = true
		target, err := url.Parse(route.Target)
		if err != nil || target.Hostname() == "" || (target.Scheme != "http" && target.Scheme != "https") || target.User != nil || target.RawQuery != "" || target.Fragment != "" {
			return fmt.Errorf("invalid HTTP route target: %q", route.Target)
		}
		if port := target.Port(); port != "" || strings.HasSuffix(target.Host, ":") {
			number, err := strconv.ParseUint(port, 10, 16)
			if err != nil {
				return fmt.Errorf("invalid HTTP route target port in %q: %w", route.Target, err)
			}
			if number == 0 {
				return fmt.Errorf("invalid HTTP route target port in %q: port must be between 1 and 65535", route.Target)
			}
		}
	}
	return nil
}

// ValidateRouteHost checks the hostname shared by proxy and in-process routes.
func ValidateRouteHost(name string) error {
	host, err := url.Parse("http://" + name)
	if err != nil || name == "" || host.Host != name || host.Hostname() != name || host.User != nil || host.Path != "" || host.RawQuery != "" || host.Fragment != "" {
		return fmt.Errorf("route host must be a hostname without port: %q", name)
	}
	return nil
}
