package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtractSubdomain(t *testing.T) {
	tests := []struct {
		name         string
		host         string
		proxyDomains []string
		want         string
	}{
		{
			name:         "localhost_with_port",
			host:         "openai.localhost:8080",
			proxyDomains: []string{"localhost"},
			want:         "openai",
		},
		{
			name:         "case_insensitive",
			host:         "OpenAI.LocalHost",
			proxyDomains: []string{"LOCALHOST"},
			want:         "openai",
		},
		{
			name:         "custom_domain",
			host:         "gemini.prismcat.example.com",
			proxyDomains: []string{"prismcat.example.com"},
			want:         "gemini",
		},
		{
			name:         "multi_label_rejected",
			host:         "a.b.example.com",
			proxyDomains: []string{"example.com"},
			want:         "",
		},
		{
			name:         "no_subdomain",
			host:         "example.com",
			proxyDomains: []string{"example.com"},
			want:         "",
		},
		{
			name:         "nil_domains_default_localhost",
			host:         "openai.localhost",
			proxyDomains: nil,
			want:         "openai",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ExtractSubdomain(tt.host, tt.proxyDomains); got != tt.want {
				t.Fatalf("ExtractSubdomain(%q, %v) = %q, want %q", tt.host, tt.proxyDomains, got, tt.want)
			}
		})
	}
}

func TestLoadUsesNewDefaultPort(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(configPath, []byte("{}\n"), 0644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg, err := Load(configPath)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.Server.Port != 8711 {
		t.Fatalf("default server port = %d, want 8711", cfg.Server.Port)
	}
}

func TestLoadPreservesExplicitLegacyPort(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(configPath, []byte("server:\n  port: 8080\n"), 0644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg, err := Load(configPath)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.Server.Port != 8080 {
		t.Fatalf("explicit server port = %d, want 8080", cfg.Server.Port)
	}
}

func TestIsUIHostIncludesProxyDomainBase(t *testing.T) {
	cfg := &Config{
		Server: ServerConfig{
			UIHosts:      []string{"localhost"},
			ProxyDomains: []string{"prismcat.example.com"},
		},
	}

	if !cfg.IsUIHost("prismcat.example.com") {
		t.Fatal("proxy domain base should be treated as UI host")
	}
	if !cfg.IsUIHost("prismcat.example.com:8080") {
		t.Fatal("proxy domain base with port should be treated as UI host")
	}
	if cfg.IsUIHost("openai.prismcat.example.com") {
		t.Fatal("upstream subdomain should not be treated as UI host")
	}
}

func TestSaveDoesNotPersistEnvUIPassword(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.yaml")
	dbPath := filepath.Join(dir, "data", "prismcat.db")
	blobDir := filepath.Join(dir, "data", "blobs")
	content := "server:\n  ui_password: file-secret\nstorage:\n  database: " + strconvQuote(dbPath) + "\n  blob_dir: " + strconvQuote(blobDir) + "\n"
	if err := os.WriteFile(configPath, []byte(content), 0644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	t.Setenv("PRISMCAT_UI_PASSWORD", "env-secret")
	cfg, err := Load(configPath)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if got := cfg.AuthSnapshot().UIPassword; got != "env-secret" {
		t.Fatalf("runtime password = %q, want env-secret", got)
	}
	if err := cfg.Save(); err != nil {
		t.Fatalf("Save returned error: %v", err)
	}

	saved, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read saved config: %v", err)
	}
	if strings.Contains(string(saved), "env-secret") {
		t.Fatalf("saved config leaked env password:\n%s", saved)
	}
	if !strings.Contains(string(saved), "file-secret") {
		t.Fatalf("saved config did not preserve file password:\n%s", saved)
	}
}

func TestFileUIPasswordIsRuntimePasswordWhenNoEnvOverride(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.yaml")
	dbPath := filepath.Join(dir, "data", "prismcat.db")
	blobDir := filepath.Join(dir, "data", "blobs")
	content := "server:\n  ui_password: file-secret\n  ui_password_hash: generated-hash\nstorage:\n  database: " + strconvQuote(dbPath) + "\n  blob_dir: " + strconvQuote(blobDir) + "\n"
	if err := os.WriteFile(configPath, []byte(content), 0644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg, err := Load(configPath)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if got := cfg.AuthSnapshot().UIPassword; got != "file-secret" {
		t.Fatalf("runtime password = %q, want file-secret", got)
	}
}

func strconvQuote(s string) string {
	return `"` + strings.ReplaceAll(s, `\`, `\\`) + `"`
}

func TestNormalizePathRoutingPrefix(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{in: "", want: "/_proxy"},
		{in: "/_proxy", want: "/_proxy"},
		{in: "_proxy", want: "/_proxy"},
		{in: "/proxy/", want: "/proxy"},
		{in: "  /proxy/v2/  ", want: "/proxy/v2"},
		{in: "/", want: "/_proxy"},
	}

	for _, tt := range tests {
		if got := NormalizePathRoutingPrefix(tt.in); got != tt.want {
			t.Fatalf("NormalizePathRoutingPrefix(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestNormalizeOutboundProxy(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{name: "empty_defaults_to_env", in: "", want: "env"},
		{name: "env_case_insensitive", in: " ENV ", want: "env"},
		{name: "direct_case_insensitive", in: " Direct ", want: "direct"},
		{name: "http_url", in: "http://127.0.0.1:7890", want: "http://127.0.0.1:7890"},
		{name: "socks5_url", in: "socks5://127.0.0.1:7891", want: "socks5://127.0.0.1:7891"},
		{name: "missing_scheme", in: "127.0.0.1:7890", wantErr: true},
		{name: "unsupported_scheme", in: "ftp://127.0.0.1:7890", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NormalizeOutboundProxy(tt.in)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("NormalizeOutboundProxy(%q) succeeded, want error", tt.in)
				}
				return
			}
			if err != nil {
				t.Fatalf("NormalizeOutboundProxy(%q) error = %v", tt.in, err)
			}
			if got != tt.want {
				t.Fatalf("NormalizeOutboundProxy(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestNormalizeUpstreamsDefaultsTimeout(t *testing.T) {
	got, err := normalizeUpstreams(map[string]UpstreamConfig{
		"openai": {
			Target:                       "https://api.openai.com",
			ResponseHeaderTimeout:        -1,
			ResponseBodyFirstByteTimeout: -1,
			ResponseBodyIdleTimeout:      -1,
		},
	})
	if err != nil {
		t.Fatalf("normalizeUpstreams returned error: %v", err)
	}
	if got["openai"].Timeout != DefaultUpstreamTimeoutSeconds {
		t.Fatalf("Timeout = %d, want %d", got["openai"].Timeout, DefaultUpstreamTimeoutSeconds)
	}
	if got["openai"].ResponseHeaderTimeout != 0 {
		t.Fatalf("ResponseHeaderTimeout = %d, want 0", got["openai"].ResponseHeaderTimeout)
	}
	if got["openai"].ResponseBodyFirstByteTimeout != 0 {
		t.Fatalf("ResponseBodyFirstByteTimeout = %d, want 0", got["openai"].ResponseBodyFirstByteTimeout)
	}
	if got["openai"].ResponseBodyIdleTimeout != 0 {
		t.Fatalf("ResponseBodyIdleTimeout = %d, want 0", got["openai"].ResponseBodyIdleTimeout)
	}
}

func TestNormalizeSSEKeepalive(t *testing.T) {
	got, err := normalizeUpstreams(map[string]UpstreamConfig{
		"openai": {
			Target: "https://api.openai.com",
			SSEKeepalive: &SSEKeepaliveConfig{
				Mode:            " FULL ",
				IntervalSeconds: 15,
			},
		},
	})
	if err != nil {
		t.Fatalf("normalizeUpstreams returned error: %v", err)
	}
	keepalive := got["openai"].SSEKeepalive
	if keepalive == nil || keepalive.Mode != SSEKeepaliveModeFull || keepalive.IntervalSeconds != 15 {
		t.Fatalf("SSEKeepalive = %#v", keepalive)
	}

	_, err = normalizeUpstreams(map[string]UpstreamConfig{
		"openai": {
			Target:       "https://api.openai.com",
			SSEKeepalive: &SSEKeepaliveConfig{Mode: SSEKeepaliveModeFull},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "interval must be greater than zero") {
		t.Fatalf("invalid interval error = %v", err)
	}
}

func TestNormalizeRequestOverridesNormalizesBindingsAndRules(t *testing.T) {
	cfg := NormalizeRequestOverrides(RequestOverridesConfig{
		Enabled: true,
		Upstreams: map[string]RequestOverrideUpstreamBinding{
			" Anthropic ": {
				Enabled:   true,
				RuleNames: []string{" add metadata ", "add metadata", ""},
			},
		},
		Rules: []RequestOverrideRule{
			{
				Name: " add metadata ",
				Match: RequestOverrideMatch{
					Methods:      []string{"post"},
					PathPrefixes: []string{"v1/messages"},
				},
			},
		},
	})

	if cfg.MaxBodyBytes != 1<<20 {
		t.Fatalf("MaxBodyBytes = %d, want default", cfg.MaxBodyBytes)
	}
	binding := cfg.Upstreams["anthropic"]
	if !binding.Enabled {
		t.Fatal("anthropic binding is not enabled")
	}
	if len(binding.RuleNames) != 1 || binding.RuleNames[0] != "add metadata" {
		t.Fatalf("rule names = %#v", binding.RuleNames)
	}
	if len(cfg.Rules[0].Match.Methods) != 1 || cfg.Rules[0].Match.Methods[0] != "POST" {
		t.Fatalf("methods = %#v", cfg.Rules[0].Match.Methods)
	}
	if len(cfg.Rules[0].Match.PathPrefixes) != 1 || cfg.Rules[0].Match.PathPrefixes[0] != "/v1/messages" {
		t.Fatalf("path prefixes = %#v", cfg.Rules[0].Match.PathPrefixes)
	}
	if cfg.Rules[0].Name != "add metadata" {
		t.Fatalf("rule name = %q", cfg.Rules[0].Name)
	}
}

func TestRequestOverridesSnapshotDeepCopiesNestedValues(t *testing.T) {
	exists := true
	cfg := &Config{
		Overrides: RequestOverridesConfig{
			MaxBodyBytes: 1024,
			Upstreams: map[string]RequestOverrideUpstreamBinding{
				"openai": {
					Enabled:   true,
					RuleNames: []string{"rule-a"},
				},
			},
			Rules: []RequestOverrideRule{
				{
					Name:    "rule-a",
					Enabled: true,
					Match: RequestOverrideMatch{
						Methods: []string{"POST"},
						JSON: []RequestOverrideJSONCondition{
							{
								Path:   "/metadata",
								Exists: &exists,
								Equals: map[string]interface{}{
									"nested": []interface{}{"original"},
								},
								In: []interface{}{
									map[string]interface{}{"candidate": "original"},
								},
							},
						},
					},
					Patch: []RequestOverridePatch{
						{
							Op:   "add",
							Path: "/metadata",
							Value: map[string]interface{}{
								"nested": []interface{}{"original"},
							},
						},
					},
				},
			},
		},
	}

	snapshot := cfg.RequestOverridesSnapshot()
	binding := snapshot.Upstreams["openai"]
	binding.RuleNames[0] = "changed"
	snapshot.Upstreams["openai"] = binding
	*snapshot.Rules[0].Match.JSON[0].Exists = false
	snapshot.Rules[0].Match.JSON[0].Equals.(map[string]interface{})["nested"].([]interface{})[0] = "changed"
	snapshot.Rules[0].Match.JSON[0].In[0].(map[string]interface{})["candidate"] = "changed"
	snapshot.Rules[0].Patch[0].Value.(map[string]interface{})["nested"].([]interface{})[0] = "changed"

	if got := cfg.Overrides.Upstreams["openai"].RuleNames[0]; got != "rule-a" {
		t.Fatalf("original rule name = %q, want rule-a", got)
	}
	if got := *cfg.Overrides.Rules[0].Match.JSON[0].Exists; !got {
		t.Fatal("original exists pointer was mutated")
	}
	if got := cfg.Overrides.Rules[0].Match.JSON[0].Equals.(map[string]interface{})["nested"].([]interface{})[0]; got != "original" {
		t.Fatalf("original equals nested value = %v, want original", got)
	}
	if got := cfg.Overrides.Rules[0].Match.JSON[0].In[0].(map[string]interface{})["candidate"]; got != "original" {
		t.Fatalf("original in nested value = %v, want original", got)
	}
	if got := cfg.Overrides.Rules[0].Patch[0].Value.(map[string]interface{})["nested"].([]interface{})[0]; got != "original" {
		t.Fatalf("original patch value = %v, want original", got)
	}
}

func TestExtractPathUpstream(t *testing.T) {
	tests := []struct {
		name     string
		path     string
		prefix   string
		wantName string
		wantPath string
		wantOK   bool
	}{
		{
			name:     "default_prefix_with_rest_path",
			path:     "/_proxy/openai/v1/chat/completions",
			prefix:   "/_proxy",
			wantName: "openai",
			wantPath: "/v1/chat/completions",
			wantOK:   true,
		},
		{
			name:     "default_prefix_root_forward",
			path:     "/_proxy/openai",
			prefix:   "/_proxy",
			wantName: "openai",
			wantPath: "/",
			wantOK:   true,
		},
		{
			name:     "custom_prefix_without_leading_slash",
			path:     "/proxy/Claude/v1/messages",
			prefix:   "proxy",
			wantName: "claude",
			wantPath: "/v1/messages",
			wantOK:   true,
		},
		{
			name:   "prefix_boundary_required",
			path:   "/_proxyx/openai/v1",
			prefix: "/_proxy",
			wantOK: false,
		},
		{
			name:   "missing_upstream",
			path:   "/_proxy/",
			prefix: "/_proxy",
			wantOK: false,
		},
		{
			name:   "multi_label_upstream_rejected",
			path:   "/_proxy/a.b/v1",
			prefix: "/_proxy",
			wantOK: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotName, gotPath, gotOK := ExtractPathUpstream(tt.path, tt.prefix)
			if gotName != tt.wantName || gotPath != tt.wantPath || gotOK != tt.wantOK {
				t.Fatalf("ExtractPathUpstream(%q, %q) = (%q, %q, %v), want (%q, %q, %v)", tt.path, tt.prefix, gotName, gotPath, gotOK, tt.wantName, tt.wantPath, tt.wantOK)
			}
		})
	}
}

func TestTargetPresetSnapshotAndActivation(t *testing.T) {
	cfg := &Config{
		Upstreams: make(map[string]UpstreamConfig),
		Overrides: RequestOverridesConfig{
			Enabled: true,
			Upstreams: map[string]RequestOverrideUpstreamBinding{
				"codex": {Enabled: true, RuleNames: []string{"legacy"}},
			},
			Rules: []RequestOverrideRule{{Name: "a-key", Enabled: true}, {Name: "b-key", Enabled: true}},
		},
		Usage: UsageExtractionConfig{
			Enabled:   true,
			Upstreams: map[string]UsageExtractionUpstreamBinding{},
			Rules: []UsageExtractionRule{
				{Name: "a-usage", Enabled: true},
				{Name: "b-usage", Enabled: true},
			},
		},
		configPath: filepath.Join(t.TempDir(), "config.yaml"),
	}
	if err := cfg.AddUpstream("codex", UpstreamConfig{
		ActiveTarget: "a",
		Targets: map[string]UpstreamTargetConfig{
			"a": {
				URL:              "https://a.example.test",
				OutboundProxy:    "direct",
				SSEKeepalive:     &SSEKeepaliveConfig{Mode: SSEKeepaliveModeFull, IntervalSeconds: 11},
				RequestOverrides: &RequestOverrideUpstreamBinding{Enabled: true, RuleNames: []string{"a-key"}},
				UsageExtraction:  &UsageExtractionUpstreamBinding{Enabled: true, RuleNames: []string{"a-usage"}},
			},
			"b": {
				URL:              "https://b.example.test",
				OutboundProxy:    "env",
				SSEKeepalive:     &SSEKeepaliveConfig{Mode: SSEKeepaliveModeAfterHeaders, IntervalSeconds: 13},
				RequestOverrides: &RequestOverrideUpstreamBinding{Enabled: true, RuleNames: []string{"b-key"}},
				UsageExtraction:  &UsageExtractionUpstreamBinding{Enabled: true, RuleNames: []string{"b-usage"}},
			},
		},
	}); err != nil {
		t.Fatalf("AddUpstream() error = %v", err)
	}

	before, beforeOverrides, ok := cfg.ResolveUpstreamSnapshot("codex")
	if !ok || before.TargetName != "a" || before.Target != "https://a.example.test" || before.OutboundProxy != "direct" {
		t.Fatalf("unexpected target A snapshot: %#v, ok=%v", before, ok)
	}
	if before.SSEKeepalive.Mode != SSEKeepaliveModeFull || before.SSEKeepalive.IntervalSeconds != 11 {
		t.Fatalf("target A SSE keepalive = %#v", before.SSEKeepalive)
	}
	if got := beforeOverrides.Upstreams["codex"].RuleNames; len(got) != 1 || got[0] != "a-key" {
		t.Fatalf("target A override binding = %v, want [a-key]", got)
	}

	if err := cfg.ActivateUpstreamTarget("codex", "b"); err != nil {
		t.Fatalf("ActivateUpstreamTarget() error = %v", err)
	}
	after, afterOverrides, ok := cfg.ResolveUpstreamSnapshot("codex")
	if !ok || after.TargetName != "b" || after.Target != "https://b.example.test" || after.OutboundProxy != "env" {
		t.Fatalf("unexpected target B snapshot: %#v, ok=%v", after, ok)
	}
	if after.SSEKeepalive.Mode != SSEKeepaliveModeAfterHeaders || after.SSEKeepalive.IntervalSeconds != 13 {
		t.Fatalf("target B SSE keepalive = %#v", after.SSEKeepalive)
	}
	if got := afterOverrides.Upstreams["codex"].RuleNames; len(got) != 1 || got[0] != "b-key" {
		t.Fatalf("target B override binding = %v, want [b-key]", got)
	}
	if got := cfg.UsageExtractionSnapshotForTarget("codex", "a").Upstreams["codex"].RuleNames; len(got) != 1 || got[0] != "a-usage" {
		t.Fatalf("recorded target A usage binding = %v, want [a-usage]", got)
	}
	if got := cfg.UsageExtractionSnapshotForTarget("codex", "b").Upstreams["codex"].RuleNames; len(got) != 1 || got[0] != "b-usage" {
		t.Fatalf("target B usage binding = %v, want [b-usage]", got)
	}
	if before.TargetName != "a" || before.Target != "https://a.example.test" {
		t.Fatalf("prior request snapshot changed after activation: %#v", before)
	}

	saved, err := os.ReadFile(cfg.configPath)
	if err != nil {
		t.Fatalf("ReadFile(saved config) error = %v", err)
	}
	if !strings.Contains(string(saved), "active_target: b") {
		t.Fatalf("saved config does not contain activated target:\n%s", saved)
	}
}

func TestTargetPresetsRejectLegacyDestinationFields(t *testing.T) {
	_, err := normalizeUpstreams(map[string]UpstreamConfig{
		"codex": {
			Target:       "https://legacy.example.test",
			ActiveTarget: "new",
			Targets: map[string]UpstreamTargetConfig{
				"new": {URL: "https://new.example.test"},
			},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "both target and targets") {
		t.Fatalf("normalizeUpstreams() error = %v, want mixed-form validation error", err)
	}
}

func TestNormalizeUpstreamTarget(t *testing.T) {
	tests := []struct {
		name    string
		target  string
		want    string
		wantErr bool
	}{
		{name: "clean_http", target: "http://192.0.2.1:3564", want: "http://192.0.2.1:3564"},
		{name: "clean_https", target: "https://api.openai.com", want: "https://api.openai.com"},
		{name: "trailing_newline", target: "http://192.0.2.1:3564\n", want: "http://192.0.2.1:3564"},
		{name: "trailing_crlf", target: "http://192.0.2.1:3564\r\n", want: "http://192.0.2.1:3564"},
		{name: "trailing_space", target: "http://192.0.2.1:3564 ", want: "http://192.0.2.1:3564"},
		{name: "leading_space", target: "  http://192.0.2.1:3564", want: "http://192.0.2.1:3564"},
		{name: "tab", target: "http://192.0.2.1:3564\t", want: "http://192.0.2.1:3564"},
		{name: "empty", target: "", wantErr: true},
		{name: "whitespace_only", target: "   \n", wantErr: true},
		{name: "no_scheme", target: "192.0.2.1:3564", wantErr: true},
		{name: "unsupported_scheme", target: "ftp://example.com/file", wantErr: true},
		{name: "missing_host", target: "https://", wantErr: true},
		{name: "not_a_url", target: "not a url", wantErr: true},
		{name: "path_target", target: "http://example.com/base", want: "http://example.com/base"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NormalizeUpstreamTarget(tt.target)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("NormalizeUpstreamTarget(%q) succeeded with %q, want error", tt.target, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("NormalizeUpstreamTarget(%q) unexpected error: %v", tt.target, err)
			}
			if got != tt.want {
				t.Fatalf("NormalizeUpstreamTarget(%q) = %q, want %q", tt.target, got, tt.want)
			}
		})
	}
}

func TestNormalizeUpstreamsTrimsAndRejectsTargets(t *testing.T) {
	// Legacy single-target form: surrounding whitespace is stripped.
	got, err := normalizeUpstreams(map[string]UpstreamConfig{
		"demo": {Target: "http://192.0.2.1:3564\n"},
	})
	if err != nil {
		t.Fatalf("normalizeUpstreams returned error: %v", err)
	}
	if got["demo"].Target != "http://192.0.2.1:3564" {
		t.Fatalf("Target = %q, want trimmed %q", got["demo"].Target, "http://192.0.2.1:3564")
	}

	// Truly invalid targets are rejected with a clear error.
	if _, err := normalizeUpstreams(map[string]UpstreamConfig{
		"bad": {Target: "not a url"},
	}); err == nil || !strings.Contains(err.Error(), "bad") {
		t.Fatalf("normalizeUpstreams() error = %v, want validation error mentioning upstream name", err)
	}

	// Multi-target (preset) form: URL is trimmed and validated too.
	got, err = normalizeUpstreams(map[string]UpstreamConfig{
		"openai": {
			Targets: map[string]UpstreamTargetConfig{
				"primary": {URL: " https://api.openai.com "},
			},
			ActiveTarget: "primary",
		},
	})
	if err != nil {
		t.Fatalf("normalizeUpstreams (targets) returned error: %v", err)
	}
	if got["openai"].Targets["primary"].URL != "https://api.openai.com" {
		t.Fatalf("Target URL = %q, want trimmed %q", got["openai"].Targets["primary"].URL, "https://api.openai.com")
	}

	if _, err := normalizeUpstreams(map[string]UpstreamConfig{
		"openai": {
			Targets: map[string]UpstreamTargetConfig{
				"bad": {URL: "no scheme"},
			},
			ActiveTarget: "bad",
		},
	}); err == nil {
		t.Fatal("normalizeUpstreams accepted an invalid preset target URL")
	}
}

func TestEnvOverridesNeverPersistToConfigFile(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.yaml")
	content := `server:
  port: 8711
  enable_path_routing: false
  path_routing_prefix: /_proxy
  ui_password: file-password
storage:
  retention_days: 7
  max_storage_bytes: 1024
request_overrides:
  enabled: false
`
	if err := os.WriteFile(configPath, []byte(content), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	t.Setenv("PRISMCAT_PORT", "9090")
	t.Setenv("PRISMCAT_ENABLE_PATH_ROUTING", "true")
	t.Setenv("PRISMCAT_PATH_ROUTING_PREFIX", "/custom")
	t.Setenv("PRISMCAT_RETENTION_DAYS", "30")
	t.Setenv("PRISMCAT_MAX_STORAGE_BYTES", "4096")
	t.Setenv("PRISMCAT_REQUEST_OVERRIDES_ENABLED", "true")
	t.Setenv("PRISMCAT_UI_PASSWORD", "env-password")

	cfg, err := Load(configPath)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.Server.Port != 9090 || !cfg.Server.EnablePathRouting || cfg.Server.PathRoutingPrefix != "/custom" {
		t.Fatalf("env server overrides not applied: %+v", cfg.Server)
	}
	if cfg.Storage.RetentionDays != 30 || cfg.Storage.MaxStorageBytes != 4096 || !cfg.Overrides.Enabled {
		t.Fatalf("env storage/override overrides not applied: storage=%+v overrides=%+v", cfg.Storage, cfg.Overrides)
	}

	// Mutate an unrelated setting and save.
	if err := cfg.ApplyConfigUpdate(func(c *PersistedConfig) error {
		c.Logging.BodyPreviewBytes = 123456
		return nil
	}); err != nil {
		t.Fatalf("ApplyConfigUpdate returned error: %v", err)
	}

	// Effective runtime values should still reflect env overrides.
	if cfg.Server.Port != 9090 || !cfg.Server.EnablePathRouting || cfg.Storage.RetentionDays != 30 {
		t.Fatalf("runtime env overrides lost after save: server=%+v storage=%+v", cfg.Server, cfg.Storage)
	}

	// Disk file must preserve original file values and never persist env values.
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read saved config: %v", err)
	}
	savedText := string(raw)
	for _, leaked := range []string{"9090", "enable_path_routing: true", "/custom", "retention_days: 30", "max_storage_bytes: 4096", "env-password"} {
		if strings.Contains(savedText, leaked) {
			t.Fatalf("saved config leaked env override %q:\n%s", leaked, savedText)
		}
	}
	if !strings.Contains(savedText, "body_preview_bytes: 123456") {
		t.Fatalf("saved config missing updated non-env field:\n%s", savedText)
	}

	// Reload without env overrides and verify original file values come back.
	t.Setenv("PRISMCAT_PORT", "")
	t.Setenv("PRISMCAT_ENABLE_PATH_ROUTING", "")
	t.Setenv("PRISMCAT_PATH_ROUTING_PREFIX", "")
	t.Setenv("PRISMCAT_RETENTION_DAYS", "")
	t.Setenv("PRISMCAT_MAX_STORAGE_BYTES", "")
	t.Setenv("PRISMCAT_REQUEST_OVERRIDES_ENABLED", "")
	t.Setenv("PRISMCAT_UI_PASSWORD", "")

	reloaded, err := Load(configPath)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	if reloaded.Server.Port != 8711 || reloaded.Server.EnablePathRouting || reloaded.Storage.RetentionDays != 7 || reloaded.Overrides.Enabled {
		t.Fatalf("reloaded config did not restore file values: server=%+v storage=%+v overrides=%+v", reloaded.Server, reloaded.Storage, reloaded.Overrides)
	}
	if reloaded.Logging.BodyPreviewBytes != 123456 {
		t.Fatalf("reloaded body_preview_bytes = %d, want 123456", reloaded.Logging.BodyPreviewBytes)
	}
}

func TestLoadRejectsInvalidEnvAndUnknownYAMLFields(t *testing.T) {
	dir := t.TempDir()
	validPath := filepath.Join(dir, "valid.yaml")
	if err := os.WriteFile(validPath, []byte("server:\n  port: 8711\n"), 0600); err != nil {
		t.Fatalf("write valid config: %v", err)
	}

	for _, tc := range []struct {
		env string
		val string
	}{
		{"PRISMCAT_PORT", "abc"},
		{"PRISMCAT_PORT", "70000"},
		{"PRISMCAT_ENABLE_PATH_ROUTING", "yes"},
		{"PRISMCAT_RETENTION_DAYS", "-5"},
		{"PRISMCAT_MAX_STORAGE_BYTES", "-1"},
		{"PRISMCAT_ASYNC_BUFFER", "0"},
		{"PRISMCAT_REQUEST_OVERRIDES_ENABLED", "maybe"},
	} {
		t.Run(tc.env+"="+tc.val, func(t *testing.T) {
			t.Setenv(tc.env, tc.val)
			if _, err := Load(validPath); err == nil {
				t.Fatalf("Load succeeded with invalid %s=%q, want error", tc.env, tc.val)
			}
		})
	}

	typoPath := filepath.Join(dir, "typo.yaml")
	if err := os.WriteFile(typoPath, []byte("server:\n  portt: 8711\n"), 0600); err != nil {
		t.Fatalf("write typo config: %v", err)
	}
	if _, err := Load(typoPath); err == nil {
		t.Fatal("Load accepted unknown YAML field, want error")
	}
}

func TestLoadWithExplicitDataDirResolvesStoragePathsWithoutCreatingDirs(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "instance-a")
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		t.Fatalf("mkdir dataDir: %v", err)
	}
	configPath := filepath.Join(dataDir, "config.yaml")
	legacyYAML := "storage:\n  database: ./data/prismcat.db\n  blob_dir: ./data/blobs\n"
	if err := os.WriteFile(configPath, []byte(legacyYAML), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg, err := LoadWithOptions(configPath, LoadOptions{
		DataDir:         dataDir,
		ExplicitDataDir: true,
	})
	if err != nil {
		t.Fatalf("LoadWithOptions error: %v", err)
	}
	wantDB := filepath.Join(dataDir, "prismcat.db")
	wantBlobs := filepath.Join(dataDir, "blobs")
	if cfg.Storage.Database != wantDB {
		t.Fatalf("Storage.Database = %q, want %q", cfg.Storage.Database, wantDB)
	}
	if cfg.Storage.BlobDir != wantBlobs {
		t.Fatalf("Storage.BlobDir = %q, want %q", cfg.Storage.BlobDir, wantBlobs)
	}
	if _, err := os.Stat(wantBlobs); !os.IsNotExist(err) {
		t.Fatalf("LoadWithOptions should not create blob dir on disk, stat err = %v", err)
	}
}

func TestApplyConfigUpdateRollsBackOnWriteError(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.yaml")
	if err := WriteDefaultConfig(configPath); err != nil {
		t.Fatalf("WriteDefaultConfig error: %v", err)
	}
	cfg, err := Load(configPath)
	if err != nil {
		t.Fatalf("Load error: %v", err)
	}
	before := cfg.Logging.BodyPreviewBytes

	// Point configPath to a non-existent directory so atomic save fails.
	cfg.configPath = filepath.Join(dir, "missing-dir", "config.yaml")
	err = cfg.ApplyConfigUpdate(func(c *PersistedConfig) error {
		c.Logging.BodyPreviewBytes = 999999
		return nil
	})
	if err == nil {
		t.Fatal("ApplyConfigUpdate succeeded on missing directory, want error")
	}
	if cfg.Logging.BodyPreviewBytes != before {
		t.Fatalf("in-memory state mutated after failed save: got %d, want %d", cfg.Logging.BodyPreviewBytes, before)
	}
}

func TestExampleConfigLoadsStrictly(t *testing.T) {
	examplePath := filepath.Join("..", "..", "config.example.yaml")
	if _, err := Load(examplePath); err != nil {
		t.Fatalf("config.example.yaml failed strict Load: %v", err)
	}
}
