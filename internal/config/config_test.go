package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// isolate runs the test in a temporary working directory and HOME so no
// developer config file is picked up, and clears variables that influence
// Load.
func isolate(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)

	for _, key := range []string{
		"CONFIG",
		"SERVER_ADDR", "SERVER_COMPRESS_ENABLED",
		"METRICS_ENABLED", "METRICS_ADDR",
		"TRACER_ENABLED", "TRACER_SERVICE_NAME", "TRACER_ENDPOINT",
		"TRACER_INSECURE", "PPROF_ENABLED",
		"REDIS_ADDR", "REDIS_PASSWORD", "REDIS_DB", "REDIS_CHANNEL_PREFIX",
		"RUNNER_STEP_DELAY", "RUNNER_STREAM_KEY", "RUNNER_STREAM_MAXLEN",
	} {
		t.Setenv(envName(key), "")
	}

	return dir
}

// envName returns the environment variable name for a config key suffix.
func envName(key string) string {
	return strings.ToUpper(AppName) + "_" + key
}

// withArgs replaces os.Args so Load only sees the given flags instead of the
// test binary's flags.
func withArgs(t *testing.T, flags ...string) {
	t.Helper()
	old := os.Args
	t.Cleanup(func() { os.Args = old })
	os.Args = append([]string{AppName}, flags...)
}

func writeConfig(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func TestLoadDefaults(t *testing.T) {
	isolate(t)
	withArgs(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if cfg.Server.Addr != DefaultAddr {
		t.Errorf("Addr = %q, want %q", cfg.Server.Addr, DefaultAddr)
	}
	if cfg.Metrics.Addr != DefaultMetricsAddr {
		t.Errorf("MetricsAddr = %q, want %q", cfg.Metrics.Addr, DefaultMetricsAddr)
	}
	if cfg.Tracer.ServiceName != DefaultTracerServiceName {
		t.Errorf("TracerServiceName = %q, want %q", cfg.Tracer.ServiceName, DefaultTracerServiceName)
	}
	if cfg.Tracer.Endpoint != DefaultTracerEndpoint {
		t.Errorf("TracerEndpoint = %q, want %q", cfg.Tracer.Endpoint, DefaultTracerEndpoint)
	}
	if !cfg.Server.CompressEnabled || !cfg.Metrics.Enabled {
		t.Errorf("CompressEnabled = %t, MetricsEnabled = %t, want both true", cfg.Server.CompressEnabled, cfg.Metrics.Enabled)
	}
	if cfg.Tracer.Enabled || cfg.Tracer.Insecure || cfg.Pprof.Enabled {
		t.Errorf("TracerEnabled = %t, TracerInsecure = %t, PprofEnabled = %t, want all false",
			cfg.Tracer.Enabled, cfg.Tracer.Insecure, cfg.Pprof.Enabled)
	}
	if cfg.Redis.Addr != DefaultRedisAddr || cfg.Redis.ChannelPrefix != DefaultChannelPrefix {
		t.Errorf("Redis = %+v, want defaults", cfg.Redis)
	}
	if cfg.Runner.StepDelay != DefaultStepDelay || cfg.Runner.StreamKey != DefaultStreamKey ||
		cfg.Runner.StreamMaxLen != DefaultStreamMaxLen {
		t.Errorf("Runner = %+v, want defaults", cfg.Runner)
	}
}

func TestLoadFile(t *testing.T) {
	dir := isolate(t)
	writeConfig(t, dir, "config.toml", `
[server]
addr = "127.0.0.1:7777"
compress_enabled = false

[metrics]
enabled = false
addr = "127.0.0.1:9091"

[tracer]
enabled = true
service_name = "jobs-api"
endpoint = "collector:4317"
insecure = true

[pprof]
enabled = true

[redis]
addr = "redis.internal:6380"
password = "secret"
db = 2
channel_prefix = "example:sse:"

[runner]
step_delay = "250ms"
stream_key = "example:events"
stream_maxlen = 500
`)
	withArgs(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if cfg.Server.Addr != "127.0.0.1:7777" {
		t.Errorf("Addr = %q", cfg.Server.Addr)
	}
	if cfg.Server.CompressEnabled || cfg.Metrics.Enabled {
		t.Errorf("CompressEnabled = %t, MetricsEnabled = %t, want both false", cfg.Server.CompressEnabled, cfg.Metrics.Enabled)
	}
	if cfg.Metrics.Addr != "127.0.0.1:9091" {
		t.Errorf("MetricsAddr = %q", cfg.Metrics.Addr)
	}
	if !cfg.Tracer.Enabled || !cfg.Tracer.Insecure ||
		cfg.Tracer.ServiceName != "jobs-api" || cfg.Tracer.Endpoint != "collector:4317" {
		t.Errorf("tracer config = %+v", cfg)
	}
	if !cfg.Pprof.Enabled {
		t.Error("PprofEnabled = false, want true")
	}
	if cfg.Redis.Addr != "redis.internal:6380" || cfg.Redis.Password != "secret" ||
		cfg.Redis.DB != 2 || cfg.Redis.ChannelPrefix != "example:sse:" {
		t.Errorf("redis config = %+v", cfg.Redis)
	}
	if cfg.Runner.StepDelay != 250*time.Millisecond || cfg.Runner.StreamKey != "example:events" ||
		cfg.Runner.StreamMaxLen != 500 {
		t.Errorf("runner config = %+v", cfg.Runner)
	}
}

func TestLoadFileFromHomeConfig(t *testing.T) {
	dir := isolate(t)
	homeConfig := filepath.Join(dir, ".config", AppName)
	if err := os.MkdirAll(homeConfig, 0o700); err != nil {
		t.Fatalf("create home config dir: %v", err)
	}
	writeConfig(t, homeConfig, "config.toml", "[server]\naddr = \"127.0.0.1:4444\"\n")
	withArgs(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Server.Addr != "127.0.0.1:4444" {
		t.Errorf("Addr = %q", cfg.Server.Addr)
	}
}

func TestLoadExplicitFileFromFlag(t *testing.T) {
	dir := isolate(t)
	path := writeConfig(t, dir, "custom.toml", "[server]\naddr = \"127.0.0.1:6666\"\n")
	withArgs(t, "--config", path)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Server.Addr != "127.0.0.1:6666" {
		t.Errorf("Addr = %q", cfg.Server.Addr)
	}
}

func TestLoadExplicitFileFromEnv(t *testing.T) {
	dir := isolate(t)
	path := writeConfig(t, dir, "custom.toml", "[server]\naddr = \"127.0.0.1:5555\"\n")
	t.Setenv(envName("CONFIG"), path)
	withArgs(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Server.Addr != "127.0.0.1:5555" {
		t.Errorf("Addr = %q", cfg.Server.Addr)
	}
}

func TestLoadEnvOverridesFile(t *testing.T) {
	dir := isolate(t)
	writeConfig(t, dir, "config.toml", `
[server]
addr = "127.0.0.1:7777"
compress_enabled = false
`)
	t.Setenv(envName("SERVER_ADDR"), "127.0.0.1:9999")
	t.Setenv(envName("SERVER_COMPRESS_ENABLED"), "true")
	withArgs(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Server.Addr != "127.0.0.1:9999" {
		t.Errorf("Addr = %q, want env value", cfg.Server.Addr)
	}
	if !cfg.Server.CompressEnabled {
		t.Error("CompressEnabled = false, want env value true")
	}
}

func TestLoadFlagsOverrideEnvAndFile(t *testing.T) {
	dir := isolate(t)
	writeConfig(t, dir, "config.toml", `
[server]
addr = "127.0.0.1:7777"

[metrics]
enabled = false
addr = "127.0.0.1:9091"

[tracer]
enabled = false
service_name = "file-service"
endpoint = "file:4317"
insecure = false

[pprof]
enabled = false
`)
	t.Setenv(envName("SERVER_ADDR"), "127.0.0.1:9999")
	t.Setenv(envName("METRICS_ADDR"), "127.0.0.1:9998")
	t.Setenv(envName("TRACER_SERVICE_NAME"), "env-service")
	t.Setenv(envName("TRACER_ENDPOINT"), "env:4317")
	t.Setenv(envName("PPROF_ENABLED"), "true")
	withArgs(t,
		"--addr", "127.0.0.1:4444",
		"--metrics-enabled=true",
		"--metrics-addr", "127.0.0.1:4445",
		"--tracer-enabled=true",
		"--tracer-service-name", "flag-service",
		"--tracer-endpoint", "flag:4317",
		"--tracer-insecure=true",
		"--pprof-enabled=false",
	)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if cfg.Server.Addr != "127.0.0.1:4444" {
		t.Errorf("Addr = %q, want flag value", cfg.Server.Addr)
	}
	if !cfg.Metrics.Enabled {
		t.Error("MetricsEnabled = false, want flag value true")
	}
	if cfg.Metrics.Addr != "127.0.0.1:4445" {
		t.Errorf("MetricsAddr = %q, want flag value", cfg.Metrics.Addr)
	}
	if !cfg.Tracer.Enabled || !cfg.Tracer.Insecure ||
		cfg.Tracer.ServiceName != "flag-service" || cfg.Tracer.Endpoint != "flag:4317" {
		t.Errorf("tracer config = %+v", cfg)
	}
	if cfg.Pprof.Enabled {
		t.Error("PprofEnabled = true, want flag value false")
	}
}

func TestLoadHelp(t *testing.T) {
	isolate(t)
	withArgs(t, "--help")

	_, err := Load()
	if !errors.Is(err, ErrHelp) {
		t.Fatalf("Load error = %v, want ErrHelp", err)
	}
}

func TestLoadRejectsInvalidBool(t *testing.T) {
	isolate(t)
	t.Setenv(envName("METRICS_ENABLED"), "not-a-bool")
	withArgs(t)

	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "metrics.enabled") {
		t.Fatalf("Load error = %v, want metrics.enabled parse error", err)
	}
}

func TestLoadRejectsNonTOMLFile(t *testing.T) {
	isolate(t)
	withArgs(t, "--config", "config.json")

	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), ".toml") {
		t.Fatalf("Load error = %v, want .toml extension error", err)
	}
}

func TestLoadRejectsMissingExplicitFile(t *testing.T) {
	dir := isolate(t)
	withArgs(t, "--config", filepath.Join(dir, "missing.toml"))

	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "read config file") {
		t.Fatalf("Load error = %v, want read error", err)
	}
}
