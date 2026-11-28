package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paopaoandlingyia/PrismCat/internal/config"
)

func TestResolveReplayTargetFromUpstream(t *testing.T) {
	h := &Handler{
		cfg: &config.Config{
			Upstreams: map[string]config.UpstreamConfig{
				"openai": {
					Target:        "https://api.openai.com/base",
					Timeout:       42,
					OutboundProxy: "direct",
				},
			},
		},
	}

	fullURL, host, outboundProxy, timeout, err := h.resolveReplayTarget("openai", "", "/v1/chat/completions?debug=1")
	if err != nil {
		t.Fatalf("resolveReplayTarget returned error: %v", err)
	}
	if fullURL != "https://api.openai.com/base/v1/chat/completions?debug=1" {
		t.Fatalf("fullURL = %q", fullURL)
	}
	if host != "api.openai.com" {
		t.Fatalf("host = %q", host)
	}
	if outboundProxy != "direct" {
		t.Fatalf("outboundProxy = %q", outboundProxy)
	}
	if timeout != 42 {
		t.Fatalf("timeout = %d", timeout)
	}
}

func TestResolveReplayTargetFromCustomURL(t *testing.T) {
	h := &Handler{cfg: &config.Config{}}

	fullURL, host, outboundProxy, timeout, err := h.resolveReplayTarget("", "https://example.com/v1/messages?q=1", "")
	if err != nil {
		t.Fatalf("resolveReplayTarget returned error: %v", err)
	}
	if fullURL != "https://example.com/v1/messages?q=1" {
		t.Fatalf("fullURL = %q", fullURL)
	}
	if host != "example.com" {
		t.Fatalf("host = %q", host)
	}
	if outboundProxy != "env" {
		t.Fatalf("outboundProxy = %q", outboundProxy)
	}
	if timeout != config.DefaultUpstreamTimeoutSeconds {
		t.Fatalf("timeout = %d", timeout)
	}
}

func TestResolveReplayTargetRejectsUnsupportedCustomURL(t *testing.T) {
	h := &Handler{cfg: &config.Config{}}

	_, _, _, _, err := h.resolveReplayTarget("", "ftp://example.com/file", "")
	if err == nil {
		t.Fatal("resolveReplayTarget succeeded, want error")
	}
	if !strings.Contains(err.Error(), "http 或 https") {
		t.Fatalf("error = %q", err)
	}
}

func TestHandleConfigEnvOverridesAndLockRejection(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(configPath, []byte("server:\n  enable_path_routing: false\nstorage:\n  retention_days: 7\n"), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("PRISMCAT_ENABLE_PATH_ROUTING", "true")
	t.Setenv("PRISMCAT_RETENTION_DAYS", "30")

	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	h := &Handler{cfg: cfg}

	// GET returns env_overrides map.
	getRec := httptest.NewRecorder()
	h.handleConfig(getRec, httptest.NewRequest(http.MethodGet, "/api/config", nil))
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, body = %s", getRec.Code, getRec.Body.String())
	}
	var got struct {
		EnvOverrides map[string]string `json:"env_overrides"`
	}
	if err := json.Unmarshal(getRec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode GET response: %v", err)
	}
	if got.EnvOverrides[config.EnvKeyServerEnablePathRouting] != "PRISMCAT_ENABLE_PATH_ROUTING" ||
		got.EnvOverrides[config.EnvKeyStorageRetentionDays] != "PRISMCAT_RETENTION_DAYS" {
		t.Fatalf("env_overrides = %#v", got.EnvOverrides)
	}

	// PUT attempting to modify a locked field is rejected with 400.
	badRec := httptest.NewRecorder()
	h.handleConfig(badRec, httptest.NewRequest(http.MethodPut, "/api/config", strings.NewReader(`{"storage":{"retention_days":14}}`)))
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("PUT locked field status = %d, want 400, body = %s", badRec.Code, badRec.Body.String())
	}

	// PUT omitting locked fields succeeds and does not persist env values to disk.
	okRec := httptest.NewRecorder()
	h.handleConfig(okRec, httptest.NewRequest(http.MethodPut, "/api/config", strings.NewReader(`{"logging":{"body_preview_bytes":262144}}`)))
	if okRec.Code != http.StatusOK {
		t.Fatalf("PUT unlocked field status = %d, body = %s", okRec.Code, okRec.Body.String())
	}
	saved, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read saved config: %v", err)
	}
	if strings.Contains(string(saved), "retention_days: 30") || strings.Contains(string(saved), "enable_path_routing: true") {
		t.Fatalf("saved config leaked env overrides:\n%s", saved)
	}
	if !strings.Contains(string(saved), "body_preview_bytes: 262144") {
		t.Fatalf("saved config missing updated field:\n%s", saved)
	}
}

func TestHandleUpstreamsAtomicSaveWithBindings(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := config.WriteDefaultConfig(configPath); err != nil {
		t.Fatalf("WriteDefaultConfig: %v", err)
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	h := &Handler{cfg: cfg}

	body := `{
		"name": "openai",
		"target": "https://api.openai.com",
		"request_overrides_binding": {"enabled": true, "rule_names": ["rule-a"]},
		"usage_extraction_binding": {"enabled": true, "rule_names": ["OpenAI compatible"]}
	}`
	rec := httptest.NewRecorder()
	h.handleUpstreams(rec, httptest.NewRequest(http.MethodPost, "/api/upstreams", strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST status = %d, body = %s", rec.Code, rec.Body.String())
	}

	ov := cfg.RequestOverridesSnapshot().Upstreams["openai"]
	if !ov.Enabled || len(ov.RuleNames) != 1 || ov.RuleNames[0] != "rule-a" {
		t.Fatalf("override binding not saved atomically: %+v", ov)
	}
	usage := cfg.UsageExtractionSnapshot().Upstreams["openai"]
	if !usage.Enabled || len(usage.RuleNames) != 1 || usage.RuleNames[0] != "OpenAI compatible" {
		t.Fatalf("usage binding not saved atomically: %+v", usage)
	}
}
