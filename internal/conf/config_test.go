package conf

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestInitObservability(t *testing.T) {
	restoreConfigAfterTest(t)

	tests := []struct {
		name        string
		config      string
		wantTracing TracingConfig
		wantMetrics MetricsConfig
	}{
		{
			name: "both enabled with independent settings",
			config: `observability:
  tracing:
    enabled: true
    endpoint: collector:4317
    token: example-token
  metrics:
    enabled: true
    whitelist:
      - "127.0.0.1"
      - "::1"
      - "10.0.0.0/24"
      - "2001:db8::/64"
`,
			wantTracing: TracingConfig{Enabled: true, Endpoint: "collector:4317", Token: "example-token"},
			wantMetrics: MetricsConfig{Enabled: true, Whitelist: []string{"127.0.0.1", "::1", "10.0.0.0/24", "2001:db8::/64"}},
		},
		{
			name:   "omitted observability defaults both to disabled",
			config: "app:\n  drain_delay: 5s\n",
		},
		{
			name: "metrics only leaves tracing disabled",
			config: `observability:
  metrics:
    enabled: true
    whitelist: ["127.0.0.1"]
`,
			wantMetrics: MetricsConfig{Enabled: true, Whitelist: []string{"127.0.0.1"}},
		},
		{
			name: "tracing only leaves metrics disabled",
			config: `observability:
  tracing:
    enabled: true
    endpoint: collector:4317
`,
			wantTracing: TracingConfig{Enabled: true, Endpoint: "collector:4317"},
		},
		{
			name: "omitted fields retain zero defaults",
			config: `observability:
  tracing:
    enabled: true
  metrics:
    enabled: true
`,
			wantTracing: TracingConfig{Enabled: true},
			wantMetrics: MetricsConfig{Enabled: true},
		},
		{
			name: "disabled tracing preserves settings while metrics enabled",
			config: `observability:
  tracing:
    enabled: false
    endpoint: collector:4317
    token: example-token
  metrics:
    enabled: true
`,
			wantTracing: TracingConfig{Endpoint: "collector:4317", Token: "example-token"},
			wantMetrics: MetricsConfig{Enabled: true},
		},
		{
			name: "disabled metrics preserves whitelist while tracing enabled",
			config: `observability:
  tracing:
    enabled: true
  metrics:
    enabled: false
    whitelist: ["127.0.0.1"]
`,
			wantTracing: TracingConfig{Enabled: true},
			wantMetrics: MetricsConfig{Whitelist: []string{"127.0.0.1"}},
		},
		{
			name: "omitted enable flags default independently to false",
			config: `observability:
  tracing:
    endpoint: collector:4317
  metrics:
    whitelist: ["127.0.0.1"]
`,
			wantTracing: TracingConfig{Endpoint: "collector:4317"},
			wantMetrics: MetricsConfig{Whitelist: []string{"127.0.0.1"}},
		},
		{
			name: "legacy top-level configuration is ignored",
			config: `tracing:
  enabled: true
  endpoint: legacy-collector:4317
  token: legacy-token
metrics:
  enabled: true
  whitelist: ["127.0.0.1"]
`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			Observability.Tracing = TracingConfig{}
			Observability.Metrics = MetricsConfig{}
			if err := Init(writeTestConfig(t, test.config)); err != nil {
				t.Fatalf("Init() failed: %v", err)
			}
			if Observability.Tracing != test.wantTracing {
				t.Errorf("Observability.Tracing = %#v, want %#v", Observability.Tracing, test.wantTracing)
			}
			if !reflect.DeepEqual(Observability.Metrics, test.wantMetrics) {
				t.Errorf("Observability.Metrics = %#v, want %#v", Observability.Metrics, test.wantMetrics)
			}
		})
	}
}

func TestInitInvalidObservabilityConfig(t *testing.T) {
	restoreConfigAfterTest(t)
	tests := []struct {
		name   string
		config string
	}{
		{"tracing enabled", "observability:\n  tracing:\n    enabled: invalid\n"},
		{"metrics enabled", "observability:\n  metrics:\n    enabled: invalid\n"},
		{"tracing endpoint", "observability:\n  tracing:\n    endpoint: [collector:4317]\n"},
		{"metrics whitelist", "observability:\n  metrics:\n    whitelist: {invalid: value}\n"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			Observability.Tracing = TracingConfig{}
			Observability.Metrics = MetricsConfig{}
			err := Init(writeTestConfig(t, test.config))
			if err == nil || !strings.Contains(err.Error(), "parse observability") {
				t.Fatalf("Init() error = %v, want an observability parse error", err)
			}
		})
	}
}

func TestInitApp(t *testing.T) {
	restoreConfigAfterTest(t)
	t.Setenv("IP_HEADER", "X-Environment-IP")
	App.IPHeader = ""

	if err := Init(writeTestConfig(t, "app:\n  drain_delay: 5s\n")); err != nil {
		t.Fatalf("Init() failed: %v", err)
	}
	if App.IPHeader != "" {
		t.Errorf("App = %#v, want no IP header", App)
	}

	if err := Init(writeTestConfig(t, "app:\n  ip_header: X-Real-IP\n")); err != nil {
		t.Fatalf("Init() failed: %v", err)
	}
	if App.IPHeader != "X-Real-IP" {
		t.Errorf("App = %#v, want the YAML values regardless of environment variables", App)
	}

	// The listening port comes from the command line, the legacy option is still accepted.
	if err := Init(writeTestConfig(t, "app:\n  port: 2831\n")); err != nil {
		t.Fatalf("Init() with app.port failed: %v", err)
	}
}

func TestInitDefault(t *testing.T) {
	restoreConfigAfterTest(t)
	App.DrainDelay, App.ShutdownTimeout = 0, 0

	if err := InitDefault(); err != nil {
		t.Fatalf("InitDefault() failed: %v", err)
	}
	if App.DrainDelay != 5*time.Second || App.ShutdownTimeout != 30*time.Second {
		t.Errorf("App = %#v, want the default shutdown timings", App)
	}
	if Storage.Type != "local" || Shortcut.Workers != 4 {
		t.Errorf("Storage = %#v, Shortcut = %#v, want the defaults", Storage, Shortcut)
	}
}

func TestSharedAuthSecretKey(t *testing.T) {
	restoreConfigAfterTest(t)

	const shared = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	t.Setenv(AuthSecretKeyEnv, shared)
	if err := InitDefault(); err != nil {
		t.Fatal(err)
	}
	if Auth.SecretKey != shared {
		t.Fatal("setup did not load the shared key")
	}

	path := writeTestConfig(t, "auth:\n  secret_key: file-key\n")
	if err := Init(path); err != nil {
		t.Fatal(err)
	}
	if Auth.SecretKey != shared {
		t.Fatal("environment did not override the config key")
	}

	t.Setenv(AuthSecretKeyEnv, "")
	if err := Init(path); err != nil {
		t.Fatal(err)
	}
	if Auth.SecretKey != "file-key" {
		t.Fatal("file key was not loaded without an environment override")
	}
}

func TestInitRedis(t *testing.T) {
	restoreConfigAfterTest(t)
	t.Setenv("REDIS_ADDRESS", "env-redis:6380")
	t.Setenv("REDIS_PASSWORD", "env-password")

	config := `redis:
  address: yaml-redis:6379
  username: yaml-user
  password: yaml-password
`
	if err := Init(writeTestConfig(t, config)); err != nil {
		t.Fatalf("Init() failed: %v", err)
	}
	if Redis.Address != "yaml-redis:6379" || Redis.Username != "yaml-user" || Redis.Password != "yaml-password" {
		t.Errorf("Redis = %#v, want the YAML values regardless of environment variables", Redis)
	}
}

func TestInitShortcut(t *testing.T) {
	restoreConfigAfterTest(t)

	if err := Init(writeTestConfig(t, "app:\n  drain_delay: 5s\n")); err != nil {
		t.Fatalf("Init() failed: %v", err)
	}
	if Shortcut.Workers != 4 {
		t.Errorf("defaults = %#v", Shortcut)
	}

	if err := Init(writeTestConfig(t, "shortcut:\n  workers: 2\n")); err != nil {
		t.Fatalf("Init() failed: %v", err)
	}
	if Shortcut.Workers != 2 {
		t.Errorf("configured = %#v", Shortcut)
	}
}

func TestInitStorage(t *testing.T) {
	restoreConfigAfterTest(t)

	Storage = StorageConfig{}
	if err := Init(writeTestConfig(t, "app:\n  drain_delay: 5s\n")); err != nil {
		t.Fatalf("Init() failed: %v", err)
	}
	want := StorageConfig{Type: "local", URLExpiry: time.Hour, Local: LocalStorageConfig{Path: "./data/storage"}}
	if Storage != want {
		t.Errorf("defaults = %#v", Storage)
	}

	Storage = StorageConfig{}
	if err := Init(writeTestConfig(t, `storage:
  type: s3
  url_expiry: 15m
  s3:
    endpoint: http://127.0.0.1:9000
    region: auto
    bucket: sayrud
    access_key_id: id
    secret_access_key: secret
    use_path_style: true
    base_path: files
    public_url: https://cdn.example.com
`)); err != nil {
		t.Fatalf("Init() failed: %v", err)
	}
	want = StorageConfig{
		Type:      "s3",
		URLExpiry: 15 * time.Minute,
		Local:     LocalStorageConfig{Path: "./data/storage"},
		S3: S3StorageConfig{
			Endpoint: "http://127.0.0.1:9000", Region: "auto", Bucket: "sayrud",
			AccessKeyID: "id", SecretAccessKey: "secret", UsePathStyle: true,
			BasePath: "files", PublicURL: "https://cdn.example.com",
		},
	}
	if Storage != want {
		t.Errorf("configured = %#v", Storage)
	}
}

func restoreConfigAfterTest(t *testing.T) {
	t.Helper()
	previousApp, previousPostgres, previousRedis, previousObservability := App, Postgres, Redis, Observability
	previousShortcut, previousStorage, previousAuth, previousEvents, previousMCP := Shortcut, Storage, Auth, Events, MCP
	t.Cleanup(func() {
		App, Postgres, Redis, Observability = previousApp, previousPostgres, previousRedis, previousObservability
		Shortcut, Storage, Events, MCP = previousShortcut, previousStorage, previousEvents, previousMCP
		Auth = previousAuth
	})
}

func writeTestConfig(t *testing.T, config string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sayrud.yaml")
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestShutdownConfiguration(t *testing.T) {
	restoreConfigAfterTest(t)
	for _, tc := range []struct {
		name, config   string
		delay, timeout time.Duration
		invalid        bool
	}{
		{"defaults", "app:\n  drain_delay: 5s\n", 5 * time.Second, 30 * time.Second, false},
		{"no delay", "app:\n  drain_delay: 0s\n  shutdown_timeout: 10s\n", 0, 10 * time.Second, false},
		{"delay below grace", "app:\n  drain_delay: 24s\n  shutdown_timeout: 30s\n", 24 * time.Second, 30 * time.Second, false},
		{"delay equals grace", "app:\n  drain_delay: 25s\n  shutdown_timeout: 30s\n", 0, 0, true},
		{"delay consumes cleanup reserve", "app:\n  drain_delay: 28s\n  shutdown_timeout: 30s\n", 0, 0, true},
		{"short timeout delay below grace", "app:\n  drain_delay: 1999ms\n  shutdown_timeout: 4s\n", 1999 * time.Millisecond, 4 * time.Second, false},
		{"short timeout delay equals grace", "app:\n  drain_delay: 2s\n  shutdown_timeout: 4s\n", 0, 0, true},
		{"short timeout delay exceeds grace", "app:\n  drain_delay: 3s\n  shutdown_timeout: 4s\n", 0, 0, true},
		{"negative delay", "app:\n  drain_delay: -1s\n", 0, 0, true},
		{"zero timeout", "app:\n  shutdown_timeout: 0s\n", 0, 0, true},
		{"negative timeout", "app:\n  shutdown_timeout: -1s\n", 0, 0, true},
		{"delay exceeds budget", "app:\n  drain_delay: 30s\n  shutdown_timeout: 10s\n", 0, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := Init(writeTestConfig(t, tc.config))
			if tc.invalid {
				if err == nil {
					t.Fatal("invalid shutdown configuration accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if App.DrainDelay != tc.delay || App.ShutdownTimeout != tc.timeout {
				t.Fatalf("shutdown settings: %v / %v, want %v / %v", App.DrainDelay, App.ShutdownTimeout, tc.delay, tc.timeout)
			}
		})
	}
}

func TestEventsConfiguration(t *testing.T) {
	restoreConfigAfterTest(t)
	if err := Init(writeTestConfig(t, "app:\n  drain_delay: 5s\n")); err != nil {
		t.Fatal(err)
	}
	if Events.Retention != 720*time.Hour || Events.WebhookWorkers != 4 {
		t.Fatalf("defaults: %v / %d", Events.Retention, Events.WebhookWorkers)
	}
	if err := Init(writeTestConfig(t, "events:\n  retention: 48h\n  webhook_workers: 2\n")); err != nil {
		t.Fatal(err)
	}
	if Events.Retention != 48*time.Hour || Events.WebhookWorkers != 2 {
		t.Fatalf("configured: %v / %d", Events.Retention, Events.WebhookWorkers)
	}
	if err := Init(writeTestConfig(t, "events:\n  retention: 30m\n")); err == nil {
		t.Fatal("a retention shorter than an hour is accepted")
	}
}

func TestMCPConfiguration(t *testing.T) {
	restoreConfigAfterTest(t)
	for _, tc := range []struct {
		name, config string
		want         int
		invalid      bool
	}{
		{"default", "app:\n  drain_delay: 5s\n", 120, false},
		{"configured", "mcp:\n  calls_per_minute: 30\n", 30, false},
		{"no limit", "mcp:\n  calls_per_minute: 0\n", 0, false},
		{"section without the limit", "mcp:\n", 120, false},
		{"negative", "mcp:\n  calls_per_minute: -1\n", 0, true},
		{"not a number", "mcp:\n  calls_per_minute: 120/min\n", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := Init(writeTestConfig(t, tc.config))
			if (err != nil) != tc.invalid {
				t.Fatalf("Init() error = %v, invalid %v", err, tc.invalid)
			}
			if err == nil && MCP.CallsPerMinute != tc.want {
				t.Fatalf("CallsPerMinute = %d, want %d", MCP.CallsPerMinute, tc.want)
			}
		})
	}
}
