package config_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wendaining/cloudlet/internal/config"
)

func TestLoadRejectsInvalidConfiguration(t *testing.T) {
	for name, source := range map[string]string{
		"unknown field":  `{"api_address":"127.0.0.1:8080","gateway_address":"127.0.0.1:8081","typo":true}`,
		"extra object":   `{"api_address":"127.0.0.1:8080","gateway_address":"127.0.0.1:8081"} {}`,
		"invalid port":   `{"api_address":"127.0.0.1:99999","gateway_address":"127.0.0.1:8081"}`,
		"duplicate":      `{"api_address":"127.0.0.1:8080","gateway_address":"127.0.0.1:8081","routes":[{"host":"app.localhost","target":"http://127.0.0.1:9000"},{"host":"APP.localhost.","target":"http://127.0.0.1:9001"}]}`,
		"invalid target": `{"api_address":"127.0.0.1:8080","gateway_address":"127.0.0.1:8081","routes":[{"host":"app.localhost","target":"file:///etc/passwd"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "cloudlet.json")
			if err := os.WriteFile(file, []byte(source), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := config.Load(file); err == nil {
				t.Fatal("invalid configuration was accepted")
			}
		})
	}
}

func TestRepositoryConfigurations(t *testing.T) {
	for _, file := range []string{"cloudlet.json", "container.json"} {
		if _, err := config.Load(filepath.Join("..", "..", "configs", file)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLoadSecretKey(t *testing.T) {
	file := filepath.Join(t.TempDir(), "cloudlet.json")
	source := fmt.Sprintf(`{"environment":"development","instance":"default","public_origin":"http://localhost","api_address":"127.0.0.1:8080","gateway_address":"127.0.0.1:8081","site_storage_directory":%q}`, t.TempDir())
	if err := os.WriteFile(file, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLOUDLET_DATABASE_URL", "postgres://cloudlet:password@127.0.0.1:5432/cloudlet")
	t.Setenv("CLOUDLET_SECRET_KEY", strings.Repeat("ab", 32))
	cfg, err := config.Load(file)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SecretKey) != 32 || cfg.SecretKey[0] != 0xab {
		t.Fatalf("secret key = %x", cfg.SecretKey)
	}
	t.Setenv("CLOUDLET_SECRET_KEY", "not-a-key")
	if _, err := config.Load(file); err == nil {
		t.Fatal("invalid secret key was accepted")
	}
}

func TestLoadBrowserSessionLifetime(t *testing.T) {
	file := filepath.Join("..", "..", "configs", "cloudlet.json")
	t.Setenv("CLOUDLET_DATABASE_URL", "")
	t.Setenv("CLOUDLET_BROWSER_IMAGE", "")
	t.Setenv("CLOUDLET_BROWSER_SECCOMP", "")
	for _, test := range []struct {
		value string
		want  time.Duration
		valid bool
	}{
		{"", 0, true},
		{"5", 5 * time.Second, true},
		{"300", 300 * time.Second, true},
		{"0", 0, false},
		{"4", 0, false},
		{"301", 0, false},
		{"1.5", 0, false},
		{"99999999999", 0, false},
	} {
		t.Setenv("CLOUDLET_BROWSER_SESSION_SECONDS", test.value)
		cfg, err := config.Load(file)
		if (err == nil) != test.valid || cfg.BrowserSessionLifetime != test.want {
			t.Errorf("lifetime %q = %s (%v), want %s, valid=%v", test.value, cfg.BrowserSessionLifetime, err, test.want, test.valid)
		}
	}
}

func TestValidateRoutePathPrefixes(t *testing.T) {
	defaultRoute := config.Route{Host: "app.localhost", Target: "http://localhost"}
	for _, test := range []struct {
		prefix string
		valid  bool
	}{
		{prefix: "/api", valid: true},
		{prefix: "/api/中文", valid: true},
		{prefix: "/"}, // Same route as the default prefix.
		{prefix: "api"},
		{prefix: "/api/"},
		{prefix: "/api//v1"},
		{prefix: "/api/../v1"},
		{prefix: "/api?mode=1"},
		{prefix: "/api#fragment"},
		{prefix: "/api%2Fv1"},
	} {
		t.Run(test.prefix, func(t *testing.T) {
			route := defaultRoute
			route.Host = "APP.localhost."
			route.PathPrefix = test.prefix
			err := config.ValidateRoutes([]config.Route{defaultRoute, route})
			if (err == nil) != test.valid {
				t.Fatalf("valid = %v, validation returned %v", test.valid, err)
			}
		})
	}
}

func TestValidateRoutesUpstreamPort(t *testing.T) {
	for _, test := range []struct {
		target string
		valid  bool
	}{
		{target: "http://localhost", valid: true},
		{target: "http://localhost:1", valid: true},
		{target: "https://[::1]:65535", valid: true},
		{target: "http://[::1]", valid: true},
		{target: "http://localhost:0"},
		{target: "http://localhost:65536"},
		{target: "http://[::1]:"},
	} {
		t.Run(test.target, func(t *testing.T) {
			err := config.ValidateRoutes([]config.Route{{Host: "app.localhost", Target: test.target}})
			if (err == nil) != test.valid {
				t.Fatalf("valid = %v, validation returned %v", test.valid, err)
			}
		})
	}
}

func TestWorkerRuntimeConfiguration(t *testing.T) {
	valid := config.WorkerRuntime{Directory: t.TempDir(), HostID: "host-1", HostBudget: config.ResourceBudget{CPUMillis: 4000, MemoryBytes: 4 << 30, Instances: 4}, ProjectQuota: config.ResourceBudget{CPUMillis: 1000, MemoryBytes: 256 << 20, Instances: 1}, ServiceGatewayAddress: "host.docker.internal:8082"}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*config.WorkerRuntime){
		func(w *config.WorkerRuntime) { w.Directory = "relative" },
		func(w *config.WorkerRuntime) { w.HostID = "" },
		func(w *config.WorkerRuntime) { w.HostBudget.CPUMillis = 999 },
		func(w *config.WorkerRuntime) { w.ProjectQuota.MemoryBytes = (256 << 20) - 1 },
		func(w *config.WorkerRuntime) { w.ProjectQuota.Instances = 0 },
		func(w *config.WorkerRuntime) { w.ServiceGatewayAddress = "" },
		func(w *config.WorkerRuntime) { w.ServiceGatewayAddress = "host.docker.internal" },
		func(w *config.WorkerRuntime) { w.ServiceGatewayAddress = "host.docker.internal:0" },
		func(w *config.WorkerRuntime) { w.ServiceGatewayAddress = "127.0.0.1:8082" },
		func(w *config.WorkerRuntime) { w.ServiceGatewayAddress = "localhost:8082" },
	} {
		invalid := valid
		change(&invalid)
		if err := invalid.Validate(); err == nil {
			t.Fatalf("invalid configuration accepted: %+v", invalid)
		}
	}
	cfg := config.Config{APIAddress: "127.0.0.1:0", GatewayAddress: "127.0.0.1:0", Workers: &valid}
	if err := cfg.Validate(); err == nil {
		t.Fatal("Worker runtime accepted without management dependencies")
	}
}

func TestContainerRuntimeConfiguration(t *testing.T) {
	valid := config.ContainerRuntime{
		HostID:       "host-1",
		HostBudget:   config.ResourceBudget{CPUMillis: 4000, MemoryBytes: 4 << 30, Instances: 4},
		ProjectQuota: config.ResourceBudget{CPUMillis: 1000, MemoryBytes: 256 << 20, Instances: 1},
	}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*config.ContainerRuntime){
		func(c *config.ContainerRuntime) { c.HostID = "" },
		func(c *config.ContainerRuntime) { c.HostID = " host" },
		func(c *config.ContainerRuntime) { c.HostBudget.CPUMillis = 999 },
		func(c *config.ContainerRuntime) { c.ProjectQuota.MemoryBytes = (256 << 20) - 1 },
		func(c *config.ContainerRuntime) { c.ProjectQuota.Instances = 0 },
	} {
		invalid := valid
		change(&invalid)
		if err := invalid.Validate(); err == nil {
			t.Fatalf("invalid configuration accepted: %+v", invalid)
		}
	}
	cfg := config.Config{APIAddress: "127.0.0.1:0", GatewayAddress: "127.0.0.1:0", Containers: &valid}
	if err := cfg.Validate(); err == nil {
		t.Fatal("Container runtime accepted without management dependencies")
	}
}

func TestContainerRestartBudgetConfiguration(t *testing.T) {
	tests := []struct {
		name   string
		budget config.RestartBudget
		valid  bool
	}{
		{"disabled", config.RestartBudget{}, true},
		{"disabled with a window", config.RestartBudget{WindowSeconds: 300}, true},
		{"single restart", config.RestartBudget{MaxRestarts: 1, WindowSeconds: 1}, true},
		{"maximum values", config.RestartBudget{MaxRestarts: config.MaxRestartAttempts, WindowSeconds: config.MaxRestartWindowSeconds}, true},
		{"negative count", config.RestartBudget{MaxRestarts: -1, WindowSeconds: 300}, false},
		{"count above limit", config.RestartBudget{MaxRestarts: config.MaxRestartAttempts + 1, WindowSeconds: 300}, false},
		{"negative window", config.RestartBudget{MaxRestarts: 1, WindowSeconds: -1}, false},
		{"window above limit", config.RestartBudget{MaxRestarts: 1, WindowSeconds: config.MaxRestartWindowSeconds + 1}, false},
		{"missing window", config.RestartBudget{MaxRestarts: 1}, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := test.budget.Validate()
			if (err == nil) != test.valid {
				t.Fatalf("valid = %t, validation returned %v", test.valid, err)
			}
		})
	}

	valid := config.ContainerRuntime{
		HostID:        "host-1",
		HostBudget:    config.ResourceBudget{CPUMillis: 4000, MemoryBytes: 4 << 30, Instances: 4},
		ProjectQuota:  config.ResourceBudget{CPUMillis: 1000, MemoryBytes: 256 << 20, Instances: 1},
		RestartBudget: config.RestartBudget{MaxRestarts: 3, WindowSeconds: 300},
	}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	valid.RestartBudget.WindowSeconds = 0
	if err := valid.Validate(); err == nil {
		t.Fatal("container runtime accepted an enabled restart budget without a window")
	}
}

func TestContainerRestartBudgetDecodesFromJSON(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "server.json")
	t.Setenv("CLOUDLET_DATABASE_URL", "postgres://cloudlet:password@127.0.0.1:5432/cloudlet")
	content := fmt.Sprintf(`{
		"instance": "test",
		"site_storage_directory": %q,
		"api_address": "127.0.0.1:8080",
		"gateway_address": "127.0.0.1:8081",
		"routes": [],
		"containers": {
			"host_id": "host-1",
			"host_budget": {"cpu_millis": 4000, "memory_bytes": 4294967296, "instances": 4},
			"project_quota": {"cpu_millis": 1000, "memory_bytes": 268435456, "instances": 1},
			"restart_budget": {"max_restarts": 3, "window_seconds": 300}
		}
	}`, directory)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Containers == nil || cfg.Containers.RestartBudget != (config.RestartBudget{MaxRestarts: 3, WindowSeconds: 300}) {
		t.Fatalf("restart budget = %+v", cfg.Containers)
	}
	unknown := strings.Replace(content, `"window_seconds": 300`, `"window_seconds": 300, "extra": 1`, 1)
	if err := os.WriteFile(path, []byte(unknown), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(path); err == nil {
		t.Fatal("unknown restart budget field was accepted")
	}
}

func TestWorkerAndContainerRuntimesShareCapacity(t *testing.T) {
	workers := config.WorkerRuntime{
		Directory: t.TempDir(), HostID: "host-1",
		HostBudget:            config.ResourceBudget{CPUMillis: 4000, MemoryBytes: 4 << 30, Instances: 4},
		ProjectQuota:          config.ResourceBudget{CPUMillis: 1000, MemoryBytes: 256 << 20, Instances: 1},
		ServiceGatewayAddress: "host.docker.internal:8082",
	}
	containers := config.ContainerRuntime{
		HostID: workers.HostID, HostBudget: workers.HostBudget, ProjectQuota: workers.ProjectQuota,
	}
	cfg := config.Config{
		APIAddress: "127.0.0.1:0", GatewayAddress: "127.0.0.1:0",
		DatabaseURL: "postgres://example", Instance: "test", SiteStorageDirectory: t.TempDir(),
		Workers: &workers, Containers: &containers,
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	cfg.GatewayAddress = "127.0.0.1:8082"
	if err := cfg.Validate(); err == nil {
		t.Fatal("Worker service gateway port collision was accepted")
	}
	cfg.GatewayAddress = "127.0.0.1:0"
	containers.HostID = "host-2"
	if err := cfg.Validate(); err == nil {
		t.Fatal("different host identifiers were accepted")
	}
	containers.HostID = workers.HostID
	containers.HostBudget.Instances = 3
	if err := cfg.Validate(); err == nil {
		t.Fatal("different host budgets were accepted")
	}
	containers.HostBudget = workers.HostBudget
	containers.ProjectQuota.Instances = 2
	if err := cfg.Validate(); err == nil {
		t.Fatal("different project quotas were accepted")
	}
}

func TestManagementRequiresAbsoluteSiteStorageDirectory(t *testing.T) {
	cfg := config.Config{
		Environment: "development", Instance: "test", DatabaseURL: "postgres://example", SecretKey: make([]byte, 32),
		PublicOrigin: "http://localhost", APIAddress: "127.0.0.1:8080", GatewayAddress: "127.0.0.1:8081",
	}
	for _, directory := range []string{"", "relative/storage"} {
		cfg.SiteStorageDirectory = directory
		if err := cfg.Validate(); err == nil {
			t.Fatalf("accepted storage directory %q", directory)
		}
	}
	cfg.SiteStorageDirectory = t.TempDir()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
}
