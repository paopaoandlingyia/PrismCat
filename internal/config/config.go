package config

import (
	"bytes"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

var Version = "1.15.0"

const (
	DefaultUpstreamTimeoutSeconds      = 300
	DefaultSSEKeepaliveIntervalSeconds = 15
	SSEKeepaliveModeOff                = "off"
	SSEKeepaliveModeAfterHeaders       = "after_headers"
	SSEKeepaliveModeFull               = "full"

	// ConfigFileMode restricts config.yaml to the owner because it may contain
	// UI password hashes or sensitive request override headers.
	ConfigFileMode os.FileMode = 0600

	DefaultRetentionDaysForInit = 7
)

// Canonical field keys used when reporting environment-variable overrides.
const (
	EnvKeyServerAddr              = "server.addr"
	EnvKeyServerPort              = "server.port"
	EnvKeyServerUIHosts           = "server.ui_hosts"
	EnvKeyServerProxyDomains      = "server.proxy_domains"
	EnvKeyServerUIPassword        = "server.ui_password"
	EnvKeyServerEnablePathRouting = "server.enable_path_routing"
	EnvKeyServerPathRoutingPrefix = "server.path_routing_prefix"
	EnvKeyStorageDatabase         = "storage.database"
	EnvKeyStorageBlobDir          = "storage.blob_dir"
	EnvKeyStorageRetentionDays    = "storage.retention_days"
	EnvKeyStorageMaxStorageBytes  = "storage.max_storage_bytes"
	EnvKeyStorageAsyncBuffer      = "storage.async_buffer"
	EnvKeyRequestOverridesEnabled = "request_overrides.enabled"
)

// LoadOptions controls how LoadWithOptions resolves instance paths.
type LoadOptions struct {
	// DataDir is the instance data directory used when storage.database or
	// storage.blob_dir are omitted (or hold legacy default relative paths when
	// ExplicitDataDir is true).
	DataDir string
	// ExplicitDataDir marks DataDir as explicitly chosen by -data or PRISMCAT_DATA_DIR.
	ExplicitDataDir bool
}

// Config 应用配置
type Config struct {
	Server    ServerConfig              `yaml:"server"`
	Upstreams map[string]UpstreamConfig `yaml:"upstreams"`
	Logging   LoggingConfig             `yaml:"logging"`
	LogRules  LoggingRulesConfig        `yaml:"logging_rules"`
	Storage   StorageConfig             `yaml:"storage"`
	Overrides RequestOverridesConfig    `yaml:"request_overrides"`
	Usage     UsageExtractionConfig     `yaml:"usage_extraction"`

	configPath      string // 配置文件路径
	dataDir         string // 实例数据目录
	explicitDataDir bool
	loaded          bool
	file            PersistedConfig // 磁盘上持久化的真实配置（不含环境变量覆盖）
	env             envOverrides    // 启动时解析的环境变量覆盖层（只读，永不落盘）
	mu              sync.RWMutex
}

// PersistedConfig contains only fields that belong in config.yaml. Keeping
// runtime state and env overrides out of this struct avoids copying Config's
// mutex or leaking env values during Save.
type PersistedConfig struct {
	Server    ServerConfig              `yaml:"server"`
	Upstreams map[string]UpstreamConfig `yaml:"upstreams"`
	Logging   LoggingConfig             `yaml:"logging"`
	LogRules  LoggingRulesConfig        `yaml:"logging_rules"`
	Storage   StorageConfig             `yaml:"storage"`
	Overrides RequestOverridesConfig    `yaml:"request_overrides"`
	Usage     UsageExtractionConfig     `yaml:"usage_extraction"`
}

type envOverrides struct {
	locked map[string]string

	addr                    *string
	port                    *int
	uiHosts                 []string
	hasUIHosts              bool
	proxyDomains            []string
	hasProxyDomains         bool
	enablePathRouting       *bool
	pathRoutingPrefix       *string
	database                *string
	blobDir                 *string
	retentionDays           *int
	maxStorageBytes         *int64
	asyncBuffer             *int
	uiPassword              *string
	requestOverridesEnabled *bool
}

// ServerConfig 服务器配置
type ServerConfig struct {
	Addr           string   `yaml:"addr"`
	Port           int      `yaml:"port"`
	UIHosts        []string `yaml:"ui_hosts"`
	UIPassword     string   `yaml:"ui_password"`
	UIPasswordHash string   `yaml:"ui_password_hash"`

	// ProxyDomains defines the base domains used for host-based upstream routing.
	// For example, if ProxyDomains contains "localhost", then requests to
	// "openai.localhost" will be routed to upstream "openai".
	//
	// Cloud deployments typically set this to something like "prismcat.example.com"
	// so that "openai.prismcat.example.com" routes to upstream "openai".
	ProxyDomains []string `yaml:"proxy_domains"`

	// EnablePathRouting allows routing requests through a reserved path prefix
	// on the UI host, e.g. /_proxy/openai/v1/chat/completions.
	EnablePathRouting bool `yaml:"enable_path_routing"`
	// PathRoutingPrefix controls the reserved path prefix used when
	// EnablePathRouting is on.
	PathRoutingPrefix string `yaml:"path_routing_prefix"`

	// ShutdownTimeoutSeconds controls graceful shutdown time budget.
	ShutdownTimeoutSeconds int `yaml:"shutdown_timeout_seconds"`

	// CORS settings (primarily for local/dev UI usage).
	// Use cors_allow_origins: ["*"] to keep current permissive behaviour.
	CORSAllowOrigins []string `yaml:"cors_allow_origins"`
	CORSAllowMethods []string `yaml:"cors_allow_methods"`
	CORSAllowHeaders []string `yaml:"cors_allow_headers"`
}

// UpstreamConfig 上游配置
type UpstreamConfig struct {
	// Target and the network fields below are the legacy single-target form.
	// When Targets is non-empty, ActiveTarget selects the complete target preset
	// used for new requests and the legacy destination fields must be empty.
	Target                       string                          `yaml:"target,omitempty"`
	Timeout                      int                             `yaml:"timeout,omitempty"`                          // 秒
	ResponseHeaderTimeout        int                             `yaml:"response_header_timeout,omitempty"`          // 秒；0 = 禁用
	ResponseBodyFirstByteTimeout int                             `yaml:"response_body_first_byte_timeout,omitempty"` // 秒；0 = 禁用
	ResponseBodyIdleTimeout      int                             `yaml:"response_body_idle_timeout,omitempty"`       // 秒；0 = 禁用
	SSEKeepalive                 *SSEKeepaliveConfig             `yaml:"sse_keepalive,omitempty"`
	Order                        int                             `yaml:"order,omitempty"`
	OutboundProxy                string                          `yaml:"outbound_proxy,omitempty"`
	LoggingDisabled              bool                            `yaml:"logging_disabled,omitempty"`
	LoggingPathFilter            *LoggingPathFilterConfig        `yaml:"logging_path_filter,omitempty"`
	ActiveTarget                 string                          `yaml:"active_target,omitempty"`
	Targets                      map[string]UpstreamTargetConfig `yaml:"targets,omitempty"`
}

// UpstreamTargetConfig is a complete, manually selectable destination preset
// behind one stable upstream route. Rule definitions remain in the global
// libraries; a target only stores the bindings that must switch with its URL.
type UpstreamTargetConfig struct {
	URL                          string                          `yaml:"url" json:"url"`
	Timeout                      int                             `yaml:"timeout,omitempty" json:"timeout,omitempty"`
	ResponseHeaderTimeout        int                             `yaml:"response_header_timeout,omitempty" json:"response_header_timeout,omitempty"`
	ResponseBodyFirstByteTimeout int                             `yaml:"response_body_first_byte_timeout,omitempty" json:"response_body_first_byte_timeout,omitempty"`
	ResponseBodyIdleTimeout      int                             `yaml:"response_body_idle_timeout,omitempty" json:"response_body_idle_timeout,omitempty"`
	SSEKeepalive                 *SSEKeepaliveConfig             `yaml:"sse_keepalive,omitempty" json:"sse_keepalive,omitempty"`
	OutboundProxy                string                          `yaml:"outbound_proxy,omitempty" json:"outbound_proxy,omitempty"`
	RequestOverrides             *RequestOverrideUpstreamBinding `yaml:"request_overrides,omitempty" json:"request_overrides,omitempty"`
	UsageExtraction              *UsageExtractionUpstreamBinding `yaml:"usage_extraction,omitempty" json:"usage_extraction,omitempty"`
}

// ResolvedUpstream is an immutable per-request routing snapshot. It keeps the
// selected destination and its rule bindings together so a concurrent target
// switch cannot combine a new URL with old credentials.
type ResolvedUpstream struct {
	Name                         string
	TargetName                   string
	Target                       string
	Timeout                      int
	ResponseHeaderTimeout        int
	ResponseBodyFirstByteTimeout int
	ResponseBodyIdleTimeout      int
	SSEKeepalive                 SSEKeepaliveConfig
	Order                        int
	OutboundProxy                string
	LoggingDisabled              bool
	LoggingPathFilter            *LoggingPathFilterConfig
}

// SSEKeepaliveConfig controls downstream SSE comments injected by PrismCat.
// The off value is represented as nil in persisted upstream configuration.
type SSEKeepaliveConfig struct {
	Mode            string `yaml:"mode" json:"mode"`
	IntervalSeconds int    `yaml:"interval" json:"interval"`
}

type RequestOverridesConfig struct {
	Enabled      bool                                      `yaml:"enabled" json:"enabled"`
	MaxBodyBytes int64                                     `yaml:"max_body_bytes" json:"max_body_bytes"`
	Upstreams    map[string]RequestOverrideUpstreamBinding `yaml:"upstreams" json:"upstreams"`
	Rules        []RequestOverrideRule                     `yaml:"rules" json:"rules"`
}

type RequestOverrideUpstreamBinding struct {
	Enabled   bool     `yaml:"enabled" json:"enabled"`
	RuleNames []string `yaml:"rule_names" json:"rule_names"`
}

type RequestOverrideRule struct {
	Name    string                  `yaml:"name" json:"name"`
	Enabled bool                    `yaml:"enabled" json:"enabled"`
	Match   RequestOverrideMatch    `yaml:"match" json:"match"`
	Patch   []RequestOverridePatch  `yaml:"patch" json:"patch"`
	Headers []RequestOverrideHeader `yaml:"headers,omitempty" json:"headers,omitempty"`
}

type RequestOverrideHeader struct {
	Op    string `yaml:"op" json:"op"`
	Name  string `yaml:"name" json:"name"`
	Value string `yaml:"value,omitempty" json:"value,omitempty"`
}

type RequestOverrideMatch struct {
	Methods      []string                       `yaml:"methods" json:"methods"`
	PathPrefixes []string                       `yaml:"path_prefixes" json:"path_prefixes"`
	Paths        []string                       `yaml:"paths" json:"paths"`
	JSON         []RequestOverrideJSONCondition `yaml:"json" json:"json"`
}

type RequestOverrideJSONCondition struct {
	Path       string        `yaml:"path" json:"path"`
	Exists     *bool         `yaml:"exists,omitempty" json:"exists,omitempty"`
	Equals     interface{}   `yaml:"equals,omitempty" json:"equals,omitempty"`
	StartsWith string        `yaml:"starts_with,omitempty" json:"starts_with,omitempty"`
	In         []interface{} `yaml:"in,omitempty" json:"in,omitempty"`
}

type RequestOverridePatch struct {
	Op    string      `yaml:"op" json:"op"`
	Path  string      `yaml:"path" json:"path"`
	Value interface{} `yaml:"value,omitempty" json:"value,omitempty"`
}

type UsageExtractionConfig struct {
	Enabled   bool                                      `yaml:"enabled" json:"enabled"`
	Upstreams map[string]UsageExtractionUpstreamBinding `yaml:"upstreams" json:"upstreams"`
	Rules     []UsageExtractionRule                     `yaml:"rules" json:"rules"`
}

type UsageExtractionUpstreamBinding struct {
	Enabled   bool     `yaml:"enabled" json:"enabled"`
	RuleNames []string `yaml:"rule_names" json:"rule_names"`
}

type UsageExtractionRule struct {
	Name    string               `yaml:"name" json:"name"`
	Enabled bool                 `yaml:"enabled" json:"enabled"`
	Match   UsageExtractionMatch `yaml:"match" json:"match"`
	Paths   UsageExtractionPaths `yaml:"paths" json:"paths"`
}

type UsageExtractionMatch struct {
	ContentTypes []string `yaml:"content_types" json:"content_types"`
}

type UsageExtractionPaths struct {
	InputTokens  []string `yaml:"input_tokens" json:"input_tokens"`
	OutputTokens []string `yaml:"output_tokens" json:"output_tokens"`
	TotalTokens  []string `yaml:"total_tokens" json:"total_tokens"`
	RawUsage     []string `yaml:"raw_usage,omitempty" json:"raw_usage,omitempty"`
}

// LoggingConfig 日志配置
type LoggingConfig struct {
	MaxRequestBody   int64    `yaml:"max_request_body"`
	MaxResponseBody  int64    `yaml:"max_response_body"`
	SensitiveHeaders []string `yaml:"sensitive_headers"`
	StoreBase64      bool     `yaml:"store_base64"`

	// EarlyRequestBodySnapshot controls whether PrismCat persists an additional
	// log snapshot right after the request body has been fully sent to the
	// upstream (i.e. before the upstream responds).
	//
	// Live log detail updates do not depend on this setting; this is only useful
	// when you want the in-flight request body to survive process restarts or UI
	// reloads before the final response is saved. It adds an extra DB write per
	// request.
	EarlyRequestBodySnapshot bool `yaml:"early_request_body_snapshot"`

	// DetachBodyOverBytes detaches large captured bodies into the blob store.
	// Log details keep only an inline preview + a content-addressed reference.
	//
	// 0: disable detaching. Omit the field to use the default.
	DetachBodyOverBytes int64 `yaml:"detach_body_over_bytes"`
	// BodyPreviewBytes controls how many bytes of readable body preview are kept
	// inline in request_logs.request_body/response_body while the full body is
	// loaded on demand from the blob store when detached.
	// 0: disable preview (store empty preview).
	BodyPreviewBytes int64 `yaml:"body_preview_bytes"`
}

// StorageConfig 存储配置
type StorageConfig struct {
	Database      string `yaml:"database,omitempty"`
	RetentionDays int    `yaml:"retention_days"`
	// MaxStorageBytes caps total storage (database + blobs). When exceeded the
	// oldest unsaved logs are deleted until usage drops below the limit. 0 disables.
	MaxStorageBytes int64 `yaml:"max_storage_bytes"`

	// BlobStore defines where detached bodies are stored.
	// Supported values: "fs" (filesystem). (Others can be added later, e.g. "sqlite", "s3".)
	BlobStore string `yaml:"blob_store"`
	// BlobDir is used when BlobStore == "fs".
	BlobDir string `yaml:"blob_dir,omitempty"`
	// AsyncBuffer controls the capacity of the async log queue.
	AsyncBuffer int `yaml:"async_buffer"`
}

var (
	cfg  *Config
	once sync.Once
)

func defaultLoadedPersistedConfig() PersistedConfig {
	return PersistedConfig{
		Server: ServerConfig{
			Port:                   8711,
			UIHosts:                []string{"localhost", "127.0.0.1"},
			ProxyDomains:           []string{"localhost"},
			PathRoutingPrefix:      "/_proxy",
			ShutdownTimeoutSeconds: 10,
			CORSAllowOrigins:       []string{"*"},
			CORSAllowMethods:       []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
			CORSAllowHeaders:       []string{"Content-Type", "Authorization"},
		},
		Logging: LoggingConfig{
			MaxRequestBody:           5 << 20,  // 5MB
			MaxResponseBody:          32 << 20, // 32MB
			SensitiveHeaders:         []string{"Authorization", "x-api-key", "api-key"},
			StoreBase64:              true,
			EarlyRequestBodySnapshot: false,
			DetachBodyOverBytes:      2 << 20,    // 2MB
			BodyPreviewBytes:         512 * 1024, // 512KB
		},
		Storage: StorageConfig{
			BlobStore:   "fs",
			AsyncBuffer: 4096,
		},
		Overrides: RequestOverridesConfig{
			MaxBodyBytes: 1 << 20,
			Upstreams:    make(map[string]RequestOverrideUpstreamBinding),
		},
		Usage:     defaultUsageExtractionConfig(),
		Upstreams: make(map[string]UpstreamConfig),
	}
}

// DefaultInitConfig returns the single canonical default config written when
// initializing a brand-new config.yaml.
func DefaultInitConfig() PersistedConfig {
	c := defaultLoadedPersistedConfig()
	c.Storage.RetentionDays = DefaultRetentionDaysForInit
	return c
}

// WriteDefaultConfig writes the canonical default configuration to path with
// owner-only permissions (0600).
func WriteDefaultConfig(path string) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("创建配置目录失败: %w", err)
		}
	}
	initCfg := DefaultInitConfig()
	data, err := yaml.Marshal(&initCfg)
	if err != nil {
		return fmt.Errorf("序列化默认配置失败: %w", err)
	}
	if err := writeFileAtomic(path, data, ConfigFileMode); err != nil {
		return fmt.Errorf("写入默认配置失败: %w", err)
	}
	return nil
}

// Load 加载配置文件
func Load(path string) (*Config, error) {
	return LoadWithOptions(path, LoadOptions{})
}

// LoadWithOptions loads a config file with explicit instance directory options.
// It does not create database or blob directories on disk; storage constructors
// are responsible for creating their own directories when opened.
func LoadWithOptions(path string, opts LoadOptions) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取配置文件失败: %w", err)
	}

	fileCfg := defaultLoadedPersistedConfig()
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&fileCfg); err != nil && err != io.EOF {
		return nil, fmt.Errorf("解析配置文件失败: %w", err)
	}

	fileCfg, err = normalizePersistedConfig(fileCfg)
	if err != nil {
		return nil, err
	}

	envOv, err := parseEnvOverrides()
	if err != nil {
		return nil, err
	}

	dataDir := strings.TrimSpace(opts.DataDir)
	if dataDir == "" {
		dataDir = filepath.Dir(path)
	}
	if abs, err := filepath.Abs(dataDir); err == nil {
		dataDir = abs
	}

	c := Config{
		configPath:      path,
		dataDir:         dataDir,
		explicitDataDir: opts.ExplicitDataDir,
		loaded:          true,
		file:            fileCfg,
		env:             envOv,
	}
	c.publishLocked()

	cfg = &c
	return &c, nil
}

func parseEnvOverrides() (envOverrides, error) {
	ov := envOverrides{
		locked: make(map[string]string),
	}

	if v := strings.TrimSpace(os.Getenv("PRISMCAT_ADDR")); v != "" {
		ov.addr = &v
		ov.locked[EnvKeyServerAddr] = "PRISMCAT_ADDR"
	}
	if v := strings.TrimSpace(os.Getenv("PRISMCAT_PORT")); v != "" {
		p, err := strconv.Atoi(v)
		if err != nil || p < 1 || p > 65535 {
			return envOverrides{}, fmt.Errorf("环境变量 PRISMCAT_PORT 无效 (%q): 必须为 1-65535 的整数", v)
		}
		ov.port = &p
		ov.locked[EnvKeyServerPort] = "PRISMCAT_PORT"
	}
	if v := strings.TrimSpace(os.Getenv("PRISMCAT_UI_HOSTS")); v != "" {
		ov.uiHosts = splitCSV(v)
		ov.hasUIHosts = true
		ov.locked[EnvKeyServerUIHosts] = "PRISMCAT_UI_HOSTS"
	}
	if v := strings.TrimSpace(os.Getenv("PRISMCAT_PROXY_DOMAINS")); v != "" {
		ov.proxyDomains = splitCSV(v)
		ov.hasProxyDomains = true
		ov.locked[EnvKeyServerProxyDomains] = "PRISMCAT_PROXY_DOMAINS"
	}
	if v := strings.TrimSpace(os.Getenv("PRISMCAT_ENABLE_PATH_ROUTING")); v != "" {
		enabled, err := strconv.ParseBool(v)
		if err != nil {
			return envOverrides{}, fmt.Errorf("环境变量 PRISMCAT_ENABLE_PATH_ROUTING 无效 (%q): 必须为 true 或 false", v)
		}
		ov.enablePathRouting = &enabled
		ov.locked[EnvKeyServerEnablePathRouting] = "PRISMCAT_ENABLE_PATH_ROUTING"
	}
	if v := strings.TrimSpace(os.Getenv("PRISMCAT_PATH_ROUTING_PREFIX")); v != "" {
		ov.pathRoutingPrefix = &v
		ov.locked[EnvKeyServerPathRoutingPrefix] = "PRISMCAT_PATH_ROUTING_PREFIX"
	}
	if v := strings.TrimSpace(os.Getenv("PRISMCAT_DB_PATH")); v != "" {
		ov.database = &v
		ov.locked[EnvKeyStorageDatabase] = "PRISMCAT_DB_PATH"
	}
	if v := strings.TrimSpace(os.Getenv("PRISMCAT_BLOB_DIR")); v != "" {
		ov.blobDir = &v
		ov.locked[EnvKeyStorageBlobDir] = "PRISMCAT_BLOB_DIR"
	}
	if v := strings.TrimSpace(os.Getenv("PRISMCAT_RETENTION_DAYS")); v != "" {
		d, err := strconv.Atoi(v)
		if err != nil || d < 0 {
			return envOverrides{}, fmt.Errorf("环境变量 PRISMCAT_RETENTION_DAYS 无效 (%q): 必须为非负整数", v)
		}
		ov.retentionDays = &d
		ov.locked[EnvKeyStorageRetentionDays] = "PRISMCAT_RETENTION_DAYS"
	}
	if v := strings.TrimSpace(os.Getenv("PRISMCAT_MAX_STORAGE_BYTES")); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			return envOverrides{}, fmt.Errorf("环境变量 PRISMCAT_MAX_STORAGE_BYTES 无效 (%q): 必须为非负整数", v)
		}
		ov.maxStorageBytes = &n
		ov.locked[EnvKeyStorageMaxStorageBytes] = "PRISMCAT_MAX_STORAGE_BYTES"
	}
	if v := strings.TrimSpace(os.Getenv("PRISMCAT_ASYNC_BUFFER")); v != "" {
		b, err := strconv.Atoi(v)
		if err != nil || b <= 0 {
			return envOverrides{}, fmt.Errorf("环境变量 PRISMCAT_ASYNC_BUFFER 无效 (%q): 必须为正整数", v)
		}
		ov.asyncBuffer = &b
		ov.locked[EnvKeyStorageAsyncBuffer] = "PRISMCAT_ASYNC_BUFFER"
	}
	if v := os.Getenv("PRISMCAT_UI_PASSWORD"); v != "" {
		ov.uiPassword = &v
		ov.locked[EnvKeyServerUIPassword] = "PRISMCAT_UI_PASSWORD"
	}
	if v := strings.TrimSpace(os.Getenv("PRISMCAT_REQUEST_OVERRIDES_ENABLED")); v != "" {
		enabled, err := strconv.ParseBool(v)
		if err != nil {
			return envOverrides{}, fmt.Errorf("环境变量 PRISMCAT_REQUEST_OVERRIDES_ENABLED 无效 (%q): 必须为 true 或 false", v)
		}
		ov.requestOverridesEnabled = &enabled
		ov.locked[EnvKeyRequestOverridesEnabled] = "PRISMCAT_REQUEST_OVERRIDES_ENABLED"
	}

	return ov, nil
}

func (ov envOverrides) apply(in PersistedConfig) PersistedConfig {
	out := clonePersistedConfig(in)
	if ov.addr != nil {
		out.Server.Addr = *ov.addr
	}
	if ov.port != nil {
		out.Server.Port = *ov.port
	}
	if ov.hasUIHosts {
		out.Server.UIHosts = append([]string(nil), ov.uiHosts...)
	}
	if ov.hasProxyDomains {
		out.Server.ProxyDomains = append([]string(nil), ov.proxyDomains...)
	}
	if ov.enablePathRouting != nil {
		out.Server.EnablePathRouting = *ov.enablePathRouting
	}
	if ov.pathRoutingPrefix != nil {
		out.Server.PathRoutingPrefix = *ov.pathRoutingPrefix
	}
	if ov.database != nil {
		out.Storage.Database = *ov.database
	}
	if ov.blobDir != nil {
		out.Storage.BlobDir = *ov.blobDir
	}
	if ov.retentionDays != nil {
		out.Storage.RetentionDays = *ov.retentionDays
	}
	if ov.maxStorageBytes != nil {
		out.Storage.MaxStorageBytes = *ov.maxStorageBytes
	}
	if ov.asyncBuffer != nil {
		out.Storage.AsyncBuffer = *ov.asyncBuffer
	}
	if ov.uiPassword != nil {
		out.Server.UIPassword = *ov.uiPassword
	}
	if ov.requestOverridesEnabled != nil {
		out.Overrides.Enabled = *ov.requestOverridesEnabled
	}
	out.Server = normalizeServerConfig(out.Server)
	return out
}

func isLegacyDefaultPath(raw, legacyRelative string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || filepath.IsAbs(trimmed) {
		return false
	}
	return filepath.Clean(trimmed) == filepath.Clean(legacyRelative)
}

func resolveStoragePaths(in StorageConfig, dataDir string, explicitDataDir bool, env envOverrides) StorageConfig {
	out := in
	if strings.TrimSpace(out.BlobStore) == "" {
		out.BlobStore = "fs"
	}
	if out.AsyncBuffer <= 0 {
		out.AsyncBuffer = 4096
	}
	if dataDir == "" {
		return out
	}

	db := strings.TrimSpace(out.Database)
	if db == "" || (explicitDataDir && env.database == nil && isLegacyDefaultPath(db, filepath.Join("data", "prismcat.db"))) {
		out.Database = filepath.Join(dataDir, "prismcat.db")
	}

	blobDir := strings.TrimSpace(out.BlobDir)
	if blobDir == "" || (explicitDataDir && env.blobDir == nil && isLegacyDefaultPath(blobDir, filepath.Join("data", "blobs"))) {
		out.BlobDir = filepath.Join(dataDir, "blobs")
	}
	return out
}

func normalizePersistedConfig(in PersistedConfig) (PersistedConfig, error) {
	in.Server = normalizeServerConfig(in.Server)
	if in.Server.Port == 0 {
		in.Server.Port = 8711
	}
	if in.Server.Port < 1 || in.Server.Port > 65535 {
		return PersistedConfig{}, fmt.Errorf("无效的 server.port: %d（必须为 1-65535）", in.Server.Port)
	}
	if in.Logging.MaxRequestBody < 0 {
		return PersistedConfig{}, fmt.Errorf("logging.max_request_body 不能为负数")
	}
	if in.Logging.MaxResponseBody < 0 {
		return PersistedConfig{}, fmt.Errorf("logging.max_response_body 不能为负数")
	}
	if in.Logging.DetachBodyOverBytes < 0 {
		return PersistedConfig{}, fmt.Errorf("logging.detach_body_over_bytes 不能为负数")
	}
	if in.Logging.BodyPreviewBytes < 0 {
		return PersistedConfig{}, fmt.Errorf("logging.body_preview_bytes 不能为负数")
	}
	if in.Storage.RetentionDays < 0 {
		return PersistedConfig{}, fmt.Errorf("storage.retention_days 不能为负数")
	}
	if in.Storage.MaxStorageBytes < 0 {
		return PersistedConfig{}, fmt.Errorf("storage.max_storage_bytes 不能为负数")
	}
	if in.Storage.AsyncBuffer <= 0 {
		in.Storage.AsyncBuffer = 4096
	}
	if strings.TrimSpace(in.Storage.BlobStore) == "" {
		in.Storage.BlobStore = "fs"
	}

	normalizedUpstreams, err := normalizeUpstreams(in.Upstreams)
	if err != nil {
		return PersistedConfig{}, err
	}
	in.Upstreams = normalizedUpstreams

	logRules, err := NormalizeLoggingRules(in.LogRules)
	if err != nil {
		return PersistedConfig{}, err
	}
	in.LogRules = logRules
	in.Overrides = NormalizeRequestOverrides(in.Overrides)
	in.Usage = NormalizeUsageExtraction(in.Usage)
	return in, nil
}

func clonePersistedConfig(in PersistedConfig) PersistedConfig {
	out := in
	if len(in.Server.UIHosts) > 0 {
		out.Server.UIHosts = append([]string(nil), in.Server.UIHosts...)
	}
	if len(in.Server.ProxyDomains) > 0 {
		out.Server.ProxyDomains = append([]string(nil), in.Server.ProxyDomains...)
	}
	if len(in.Server.CORSAllowOrigins) > 0 {
		out.Server.CORSAllowOrigins = append([]string(nil), in.Server.CORSAllowOrigins...)
	}
	if len(in.Server.CORSAllowMethods) > 0 {
		out.Server.CORSAllowMethods = append([]string(nil), in.Server.CORSAllowMethods...)
	}
	if len(in.Server.CORSAllowHeaders) > 0 {
		out.Server.CORSAllowHeaders = append([]string(nil), in.Server.CORSAllowHeaders...)
	}
	if in.Upstreams != nil {
		out.Upstreams = make(map[string]UpstreamConfig, len(in.Upstreams))
		for k, v := range in.Upstreams {
			out.Upstreams[k] = cloneUpstreamConfig(v)
		}
	} else {
		out.Upstreams = make(map[string]UpstreamConfig)
	}
	if len(in.Logging.SensitiveHeaders) > 0 {
		out.Logging.SensitiveHeaders = append([]string(nil), in.Logging.SensitiveHeaders...)
	}
	out.LogRules.ModelPathTemplates = cloneModelPathTemplates(in.LogRules.ModelPathTemplates)
	out.Overrides = cloneRequestOverridesConfig(in.Overrides)
	out.Usage = cloneUsageExtractionConfig(in.Usage)
	return out
}

func (c *Config) fileBaseLocked() PersistedConfig {
	if c.loaded {
		return clonePersistedConfig(c.file)
	}
	return clonePersistedConfig(PersistedConfig{
		Server:    c.Server,
		Upstreams: c.Upstreams,
		Logging:   c.Logging,
		LogRules:  c.LogRules,
		Storage:   c.Storage,
		Overrides: c.Overrides,
		Usage:     c.Usage,
	})
}

func (c *Config) publishLocked() {
	effective := c.env.apply(c.file)
	effective.Storage = resolveStoragePaths(effective.Storage, c.dataDir, c.explicitDataDir, c.env)
	c.Server = effective.Server
	c.Upstreams = effective.Upstreams
	c.Logging = effective.Logging
	c.LogRules = effective.LogRules
	c.Storage = effective.Storage
	c.Overrides = effective.Overrides
	c.Usage = effective.Usage
}

func (c *Config) commitFileLocked(nextFile PersistedConfig) error {
	normalized, err := normalizePersistedConfig(nextFile)
	if err != nil {
		return err
	}
	data, err := yaml.Marshal(&normalized)
	if err != nil {
		return fmt.Errorf("序列化配置失败: %w", err)
	}
	if err := writeFileAtomic(c.configPath, data, ConfigFileMode); err != nil {
		return fmt.Errorf("写入配置文件失败: %w", err)
	}
	c.file = normalized
	c.loaded = true
	c.publishLocked()
	return nil
}

// EnvLockedFields returns a copy of field keys currently overridden by
// environment variables, mapped to the environment variable name.
func (c *Config) EnvLockedFields() map[string]string {
	c.mu.RLock()
	defer c.mu.RUnlock()

	out := make(map[string]string, len(c.env.locked))
	for k, v := range c.env.locked {
		out[k] = v
	}
	return out
}

// EnvLockedField checks whether a canonical config field key is overridden by
// an environment variable and returns that variable name.
func (c *Config) EnvLockedField(key string) (string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	envName, ok := c.env.locked[key]
	return envName, ok
}

// DataDir returns the resolved instance data directory.
func (c *Config) DataDir() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.dataDir
}

// ConfigPath returns the active configuration file path.
func (c *Config) ConfigPath() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.configPath
}

// StoragePathMismatchWarning returns a warning when only one of
// storage.database or storage.blob_dir was explicitly customized while the
// other relies on the default path.
func (c *Config) StoragePathMismatchWarning() string {
	c.mu.RLock()
	defer c.mu.RUnlock()

	hasCustomDB := c.env.database != nil || (strings.TrimSpace(c.file.Storage.Database) != "" && !isLegacyDefaultPath(c.file.Storage.Database, filepath.Join("data", "prismcat.db")))
	hasCustomBlob := c.env.blobDir != nil || (strings.TrimSpace(c.file.Storage.BlobDir) != "" && !isLegacyDefaultPath(c.file.Storage.BlobDir, filepath.Join("data", "blobs")))
	if hasCustomDB != hasCustomBlob {
		return fmt.Sprintf("检测到仅自定义了 storage.database (%s) 或 storage.blob_dir (%s) 之一；建议成对配置或改用 -data / PRISMCAT_DATA_DIR 整体切换数据目录，以避免数据库与 blob 目录错配", c.Storage.Database, c.Storage.BlobDir)
	}
	return ""
}

func splitCSV(s string) []string {
	parts := strings.Split(s, ",")
	res := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			res = append(res, trimmed)
		}
	}
	return res
}

func normalizeLower(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

func normalizeLowerList(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, v := range in {
		n := normalizeLower(v)
		if n == "" {
			continue
		}
		if _, ok := seen[n]; ok {
			continue
		}
		seen[n] = struct{}{}
		out = append(out, n)
	}
	return out
}

func normalizeServerConfig(in ServerConfig) ServerConfig {
	in.UIHosts = normalizeLowerList(in.UIHosts)
	in.ProxyDomains = normalizeLowerList(in.ProxyDomains)
	in.PathRoutingPrefix = NormalizePathRoutingPrefix(in.PathRoutingPrefix)
	return in
}

func NormalizePathRoutingPrefix(prefix string) string {
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		return "/_proxy"
	}
	if !strings.HasPrefix(prefix, "/") {
		prefix = "/" + prefix
	}
	prefix = strings.TrimRight(prefix, "/")
	if prefix == "" || prefix == "/" {
		return "/_proxy"
	}
	return prefix
}

// NormalizeUpstreamTarget validates and normalizes an upstream destination URL.
// It strips surrounding whitespace (clipboards often carry a trailing newline or
// space when pasting a URL, which later makes url.Parse fail and every request
// return 500 / "上游配置无效") and requires an http/https URL with a host.
func NormalizeUpstreamTarget(target string) (string, error) {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return "", fmt.Errorf("target is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid target %q: %v", trimmed, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("target %q must be an http or https URL", trimmed)
	}
	if u.Host == "" {
		return "", fmt.Errorf("target %q is missing a host", trimmed)
	}
	return trimmed, nil
}

func normalizeUpstreams(in map[string]UpstreamConfig) (map[string]UpstreamConfig, error) {
	if in == nil {
		return make(map[string]UpstreamConfig), nil
	}
	out := make(map[string]UpstreamConfig, len(in))
	for k, v := range in {
		n := normalizeLower(k)
		if n == "" {
			continue
		}
		if _, exists := out[n]; exists {
			return nil, fmt.Errorf("重复的 upstream 名称（大小写不敏感）: %q", n)
		}
		filter, err := NormalizeLoggingPathFilter(v.LoggingPathFilter)
		if err != nil {
			return nil, fmt.Errorf("upstream %q: %w", n, err)
		}
		v.LoggingPathFilter = filter
		if len(v.Targets) > 0 {
			if strings.TrimSpace(v.Target) != "" {
				return nil, fmt.Errorf("upstream %q cannot define both target and targets", n)
			}
			targets, err := normalizeUpstreamTargets(n, v.Targets)
			if err != nil {
				return nil, err
			}
			v.Targets = targets
			v.ActiveTarget = normalizeLower(v.ActiveTarget)
			if v.ActiveTarget == "" {
				return nil, fmt.Errorf("upstream %q: active_target is required when targets are configured", n)
			}
			if _, ok := targets[v.ActiveTarget]; !ok {
				return nil, fmt.Errorf("upstream %q: active_target %q does not exist", n, v.ActiveTarget)
			}
			// Destination-specific values live only in the selected target form.
			v.Timeout = 0
			v.ResponseHeaderTimeout = 0
			v.ResponseBodyFirstByteTimeout = 0
			v.ResponseBodyIdleTimeout = 0
			v.SSEKeepalive = nil
			v.OutboundProxy = ""
		} else if strings.TrimSpace(v.OutboundProxy) != "" {
			outboundProxy, err := NormalizeOutboundProxy(v.OutboundProxy)
			if err != nil {
				return nil, fmt.Errorf("upstream %q: %w", n, err)
			}
			v.OutboundProxy = outboundProxy
		}
		if len(v.Targets) == 0 {
			target, err := NormalizeUpstreamTarget(v.Target)
			if err != nil {
				return nil, fmt.Errorf("upstream %q: %w", n, err)
			}
			v.Target = target
			v.ActiveTarget = ""
			if v.Timeout <= 0 {
				v.Timeout = DefaultUpstreamTimeoutSeconds
			}
			normalizeUpstreamStageTimeouts(&v)
			keepalive, err := normalizeSSEKeepalive(v.SSEKeepalive)
			if err != nil {
				return nil, fmt.Errorf("upstream %q: %w", n, err)
			}
			v.SSEKeepalive = keepalive
		}
		out[n] = v
	}
	return out, nil
}

func normalizeUpstreamTargets(upstreamName string, in map[string]UpstreamTargetConfig) (map[string]UpstreamTargetConfig, error) {
	out := make(map[string]UpstreamTargetConfig, len(in))
	for name, target := range in {
		n := normalizeLower(name)
		if n == "" {
			continue
		}
		if _, exists := out[n]; exists {
			return nil, fmt.Errorf("upstream %q has duplicate target name %q (case-insensitive)", upstreamName, n)
		}
		normalizedURL, err := NormalizeUpstreamTarget(target.URL)
		if err != nil {
			return nil, fmt.Errorf("upstream %q target %q: %w", upstreamName, n, err)
		}
		target.URL = normalizedURL
		if target.Timeout <= 0 {
			target.Timeout = DefaultUpstreamTimeoutSeconds
		}
		normalizeTargetStageTimeouts(&target)
		keepalive, err := normalizeSSEKeepalive(target.SSEKeepalive)
		if err != nil {
			return nil, fmt.Errorf("upstream %q target %q: %w", upstreamName, n, err)
		}
		target.SSEKeepalive = keepalive
		if strings.TrimSpace(target.OutboundProxy) != "" {
			outboundProxy, err := NormalizeOutboundProxy(target.OutboundProxy)
			if err != nil {
				return nil, fmt.Errorf("upstream %q target %q: %w", upstreamName, n, err)
			}
			target.OutboundProxy = outboundProxy
		} else {
			target.OutboundProxy = "env"
		}
		if target.RequestOverrides != nil {
			binding := *target.RequestOverrides
			binding.RuleNames = normalizeNameList(binding.RuleNames)
			target.RequestOverrides = &binding
		}
		if target.UsageExtraction != nil {
			binding := *target.UsageExtraction
			binding.RuleNames = normalizeNameList(binding.RuleNames)
			target.UsageExtraction = &binding
		}
		out[n] = target
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("upstream %q: targets must contain at least one valid target", upstreamName)
	}
	return out, nil
}

func normalizeTargetStageTimeouts(target *UpstreamTargetConfig) {
	if target.ResponseHeaderTimeout < 0 {
		target.ResponseHeaderTimeout = 0
	}
	if target.ResponseBodyFirstByteTimeout < 0 {
		target.ResponseBodyFirstByteTimeout = 0
	}
	if target.ResponseBodyIdleTimeout < 0 {
		target.ResponseBodyIdleTimeout = 0
	}
}

func normalizeUpstreamStageTimeouts(upstream *UpstreamConfig) {
	if upstream.ResponseHeaderTimeout < 0 {
		upstream.ResponseHeaderTimeout = 0
	}
	if upstream.ResponseBodyFirstByteTimeout < 0 {
		upstream.ResponseBodyFirstByteTimeout = 0
	}
	if upstream.ResponseBodyIdleTimeout < 0 {
		upstream.ResponseBodyIdleTimeout = 0
	}
}

func normalizeSSEKeepalive(in *SSEKeepaliveConfig) (*SSEKeepaliveConfig, error) {
	if in == nil {
		return nil, nil
	}
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode == SSEKeepaliveModeOff {
		return nil, nil
	}
	if mode != SSEKeepaliveModeAfterHeaders && mode != SSEKeepaliveModeFull {
		return nil, fmt.Errorf("invalid sse_keepalive mode %q: use off, after_headers, or full", in.Mode)
	}
	if in.IntervalSeconds <= 0 {
		return nil, fmt.Errorf("sse_keepalive interval must be greater than zero when enabled")
	}
	return &SSEKeepaliveConfig{Mode: mode, IntervalSeconds: in.IntervalSeconds}, nil
}

func resolvedSSEKeepalive(in *SSEKeepaliveConfig) SSEKeepaliveConfig {
	if in == nil {
		return SSEKeepaliveConfig{
			Mode:            SSEKeepaliveModeOff,
			IntervalSeconds: DefaultSSEKeepaliveIntervalSeconds,
		}
	}
	return *in
}

func NormalizeOutboundProxy(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" || strings.EqualFold(value, "env") {
		return "env", nil
	}
	if strings.EqualFold(value, "direct") {
		return "direct", nil
	}

	u, err := url.Parse(value)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("invalid outbound_proxy %q: use env, direct, or a proxy URL", value)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	switch u.Scheme {
	case "http", "https", "socks5":
	default:
		return "", fmt.Errorf("unsupported outbound_proxy scheme %q", u.Scheme)
	}
	return u.String(), nil
}

func NormalizeRequestOverrides(in RequestOverridesConfig) RequestOverridesConfig {
	if in.MaxBodyBytes <= 0 {
		in.MaxBodyBytes = 1 << 20
	}
	if in.Upstreams == nil {
		in.Upstreams = make(map[string]RequestOverrideUpstreamBinding)
	} else {
		normalized := make(map[string]RequestOverrideUpstreamBinding, len(in.Upstreams))
		for name, binding := range in.Upstreams {
			n := normalizeLower(name)
			if n == "" {
				continue
			}
			binding.RuleNames = normalizeNameList(binding.RuleNames)
			normalized[n] = binding
		}
		in.Upstreams = normalized
	}
	for i := range in.Rules {
		in.Rules[i].Name = strings.TrimSpace(in.Rules[i].Name)
		in.Rules[i].Match.Methods = normalizeUpperList(in.Rules[i].Match.Methods)
		in.Rules[i].Match.PathPrefixes = normalizePathList(in.Rules[i].Match.PathPrefixes)
		in.Rules[i].Match.Paths = normalizePathList(in.Rules[i].Match.Paths)
		for j := range in.Rules[i].Patch {
			in.Rules[i].Patch[j].Op = strings.ToLower(strings.TrimSpace(in.Rules[i].Patch[j].Op))
			in.Rules[i].Patch[j].Path = strings.TrimSpace(in.Rules[i].Patch[j].Path)
		}
		for j := range in.Rules[i].Headers {
			in.Rules[i].Headers[j].Op = strings.ToLower(strings.TrimSpace(in.Rules[i].Headers[j].Op))
			in.Rules[i].Headers[j].Name = strings.TrimSpace(in.Rules[i].Headers[j].Name)
		}
	}
	return in
}

func defaultUsageExtractionConfig() UsageExtractionConfig {
	return UsageExtractionConfig{
		Enabled:   false,
		Upstreams: map[string]UsageExtractionUpstreamBinding{},
		Rules: []UsageExtractionRule{
			{
				Name:    "OpenAI compatible",
				Enabled: true,
				Match: UsageExtractionMatch{
					ContentTypes: []string{"application/json", "text/event-stream"},
				},
				Paths: UsageExtractionPaths{
					InputTokens:  []string{"/usage/prompt_tokens", "/usage/input_tokens"},
					OutputTokens: []string{"/usage/completion_tokens", "/usage/output_tokens"},
					TotalTokens:  []string{"/usage/total_tokens"},
					RawUsage:     []string{"/usage"},
				},
			},
			{
				Name:    "OpenAI Responses",
				Enabled: true,
				Match: UsageExtractionMatch{
					ContentTypes: []string{"application/json", "text/event-stream"},
				},
				Paths: UsageExtractionPaths{
					InputTokens:  []string{"/usage/input_tokens", "/response/usage/input_tokens"},
					OutputTokens: []string{"/usage/output_tokens", "/response/usage/output_tokens"},
					TotalTokens:  []string{"/usage/total_tokens", "/response/usage/total_tokens"},
					RawUsage:     []string{"/usage", "/response/usage"},
				},
			},
			{
				Name:    "Anthropic",
				Enabled: true,
				Match: UsageExtractionMatch{
					ContentTypes: []string{"application/json", "text/event-stream"},
				},
				Paths: UsageExtractionPaths{
					InputTokens:  []string{"/usage/input_tokens", "/message/usage/input_tokens"},
					OutputTokens: []string{"/usage/output_tokens", "/message/usage/output_tokens"},
					RawUsage:     []string{"/usage", "/message/usage"},
				},
			},
			{
				Name:    "Gemini",
				Enabled: true,
				Match: UsageExtractionMatch{
					ContentTypes: []string{"application/json", "text/event-stream"},
				},
				Paths: UsageExtractionPaths{
					InputTokens:  []string{"/usageMetadata/promptTokenCount"},
					OutputTokens: []string{"/usageMetadata/candidatesTokenCount"},
					TotalTokens:  []string{"/usageMetadata/totalTokenCount"},
					RawUsage:     []string{"/usageMetadata"},
				},
			},
		},
	}
}

func NormalizeUsageExtraction(in UsageExtractionConfig) UsageExtractionConfig {
	if in.Upstreams == nil {
		in.Upstreams = make(map[string]UsageExtractionUpstreamBinding)
	} else {
		normalized := make(map[string]UsageExtractionUpstreamBinding, len(in.Upstreams))
		for name, binding := range in.Upstreams {
			n := normalizeLower(name)
			if n == "" {
				continue
			}
			binding.RuleNames = normalizeNameList(binding.RuleNames)
			normalized[n] = binding
		}
		in.Upstreams = normalized
	}
	for i := range in.Rules {
		in.Rules[i].Name = strings.TrimSpace(in.Rules[i].Name)
		in.Rules[i].Match.ContentTypes = normalizeContentTypeList(in.Rules[i].Match.ContentTypes)
		in.Rules[i].Paths.InputTokens = normalizeNameList(in.Rules[i].Paths.InputTokens)
		in.Rules[i].Paths.OutputTokens = normalizeNameList(in.Rules[i].Paths.OutputTokens)
		in.Rules[i].Paths.TotalTokens = normalizeNameList(in.Rules[i].Paths.TotalTokens)
		in.Rules[i].Paths.RawUsage = normalizeNameList(in.Rules[i].Paths.RawUsage)
	}
	return in
}

func normalizeNameList(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, v := range in {
		n := strings.TrimSpace(v)
		if n == "" {
			continue
		}
		if _, ok := seen[n]; ok {
			continue
		}
		seen[n] = struct{}{}
		out = append(out, n)
	}
	return out
}

func normalizeContentTypeList(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, v := range in {
		n := strings.ToLower(strings.TrimSpace(strings.Split(v, ";")[0]))
		if n == "" {
			continue
		}
		if _, ok := seen[n]; ok {
			continue
		}
		seen[n] = struct{}{}
		out = append(out, n)
	}
	return out
}

func normalizeUpperList(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, v := range in {
		n := strings.ToUpper(strings.TrimSpace(v))
		if n == "" {
			continue
		}
		if _, ok := seen[n]; ok {
			continue
		}
		seen[n] = struct{}{}
		out = append(out, n)
	}
	return out
}

func normalizePathList(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, v := range in {
		n := strings.TrimSpace(v)
		if n == "" {
			continue
		}
		if !strings.HasPrefix(n, "/") {
			n = "/" + n
		}
		if _, ok := seen[n]; ok {
			continue
		}
		seen[n] = struct{}{}
		out = append(out, n)
	}
	return out
}

// Update applies an in-memory update under an exclusive lock.
// Callers should call Save separately if persistence is required.
func (c *Config) Update(fn func(*Config)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	fn(c)
}

// LoggingSnapshot returns a copy of the current logging config safe for use
// without holding locks.
func (c *Config) LoggingSnapshot() LoggingConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()

	out := c.Logging
	if len(out.SensitiveHeaders) > 0 {
		out.SensitiveHeaders = append([]string(nil), c.Logging.SensitiveHeaders...)
	}
	return out
}

// StorageSnapshot returns a copy of the current storage config.
func (c *Config) StorageSnapshot() StorageConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Storage
}

func (c *Config) RequestOverridesSnapshot() RequestOverridesConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()

	return NormalizeRequestOverrides(cloneRequestOverridesConfig(c.Overrides))
}

func (c *Config) UsageExtractionSnapshot() UsageExtractionConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()

	return NormalizeUsageExtraction(cloneUsageExtractionConfig(c.Usage))
}

func cloneRequestOverridesConfig(in RequestOverridesConfig) RequestOverridesConfig {
	out := in
	if len(in.Upstreams) > 0 {
		out.Upstreams = make(map[string]RequestOverrideUpstreamBinding, len(in.Upstreams))
		for name, binding := range in.Upstreams {
			next := binding
			if len(binding.RuleNames) > 0 {
				next.RuleNames = append([]string(nil), binding.RuleNames...)
			}
			out.Upstreams[name] = next
		}
	}
	if len(in.Rules) > 0 {
		out.Rules = make([]RequestOverrideRule, len(in.Rules))
		for i, rule := range in.Rules {
			out.Rules[i] = cloneRequestOverrideRule(rule)
		}
	}
	return out
}

func cloneRequestOverrideRule(in RequestOverrideRule) RequestOverrideRule {
	out := in
	if len(in.Match.Methods) > 0 {
		out.Match.Methods = append([]string(nil), in.Match.Methods...)
	}
	if len(in.Match.PathPrefixes) > 0 {
		out.Match.PathPrefixes = append([]string(nil), in.Match.PathPrefixes...)
	}
	if len(in.Match.Paths) > 0 {
		out.Match.Paths = append([]string(nil), in.Match.Paths...)
	}
	if len(in.Match.JSON) > 0 {
		out.Match.JSON = make([]RequestOverrideJSONCondition, len(in.Match.JSON))
		for i, condition := range in.Match.JSON {
			next := condition
			if condition.Exists != nil {
				exists := *condition.Exists
				next.Exists = &exists
			}
			next.Equals = cloneRequestOverrideValue(condition.Equals)
			if len(condition.In) > 0 {
				next.In = make([]interface{}, len(condition.In))
				for j, value := range condition.In {
					next.In[j] = cloneRequestOverrideValue(value)
				}
			}
			out.Match.JSON[i] = next
		}
	}
	if len(in.Patch) > 0 {
		out.Patch = make([]RequestOverridePatch, len(in.Patch))
		for i, patch := range in.Patch {
			next := patch
			next.Value = cloneRequestOverrideValue(patch.Value)
			out.Patch[i] = next
		}
	}
	if len(in.Headers) > 0 {
		out.Headers = append([]RequestOverrideHeader(nil), in.Headers...)
	}
	return out
}

func cloneRequestOverrideValue(in interface{}) interface{} {
	switch value := in.(type) {
	case map[string]interface{}:
		out := make(map[string]interface{}, len(value))
		for k, v := range value {
			out[k] = cloneRequestOverrideValue(v)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(value))
		for i, v := range value {
			out[i] = cloneRequestOverrideValue(v)
		}
		return out
	default:
		return in
	}
}

func cloneUsageExtractionConfig(in UsageExtractionConfig) UsageExtractionConfig {
	out := in
	if len(in.Upstreams) > 0 {
		out.Upstreams = make(map[string]UsageExtractionUpstreamBinding, len(in.Upstreams))
		for name, binding := range in.Upstreams {
			next := binding
			if len(binding.RuleNames) > 0 {
				next.RuleNames = append([]string(nil), binding.RuleNames...)
			}
			out.Upstreams[name] = next
		}
	}
	if len(in.Rules) > 0 {
		out.Rules = make([]UsageExtractionRule, len(in.Rules))
		for i, rule := range in.Rules {
			out.Rules[i] = cloneUsageExtractionRule(rule)
		}
	}
	return out
}

func cloneUsageExtractionRule(in UsageExtractionRule) UsageExtractionRule {
	out := in
	if len(in.Match.ContentTypes) > 0 {
		out.Match.ContentTypes = append([]string(nil), in.Match.ContentTypes...)
	}
	if len(in.Paths.InputTokens) > 0 {
		out.Paths.InputTokens = append([]string(nil), in.Paths.InputTokens...)
	}
	if len(in.Paths.OutputTokens) > 0 {
		out.Paths.OutputTokens = append([]string(nil), in.Paths.OutputTokens...)
	}
	if len(in.Paths.TotalTokens) > 0 {
		out.Paths.TotalTokens = append([]string(nil), in.Paths.TotalTokens...)
	}
	if len(in.Paths.RawUsage) > 0 {
		out.Paths.RawUsage = append([]string(nil), in.Paths.RawUsage...)
	}
	return out
}

// ServerSnapshot returns a copy of the current server config safe for use
// without holding locks.
func (c *Config) ServerSnapshot() ServerConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()

	out := c.Server
	if len(out.UIHosts) > 0 {
		out.UIHosts = append([]string(nil), c.Server.UIHosts...)
	}
	if len(out.ProxyDomains) > 0 {
		out.ProxyDomains = append([]string(nil), c.Server.ProxyDomains...)
	}
	if len(out.CORSAllowOrigins) > 0 {
		out.CORSAllowOrigins = append([]string(nil), c.Server.CORSAllowOrigins...)
	}
	if len(out.CORSAllowMethods) > 0 {
		out.CORSAllowMethods = append([]string(nil), c.Server.CORSAllowMethods...)
	}
	if len(out.CORSAllowHeaders) > 0 {
		out.CORSAllowHeaders = append([]string(nil), c.Server.CORSAllowHeaders...)
	}
	return out
}

type AuthSnapshot struct {
	UIPassword     string
	UIPasswordHash string
}

func (c *Config) AuthSnapshot() AuthSnapshot {
	c.mu.RLock()
	defer c.mu.RUnlock()

	return AuthSnapshot{
		UIPassword:     c.Server.UIPassword,
		UIPasswordHash: c.Server.UIPasswordHash,
	}
}

// Get 获取当前配置（需要先调用 Load）
func Get() *Config {
	return cfg
}

// Save 保存配置文件
func (c *Config) Save() error {
	// Save writes the config file; it must be exclusive to avoid concurrent writes.
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.saveLocked()
}

func (c *Config) saveLocked() error {
	saved := c.fileBaseLocked()
	data, err := yaml.Marshal(&saved)
	if err != nil {
		return fmt.Errorf("序列化配置失败: %w", err)
	}

	if err := writeFileAtomic(c.configPath, data, ConfigFileMode); err != nil {
		return fmt.Errorf("写入配置文件失败: %w", err)
	}
	return nil
}

// ApplyConfigUpdate validates, persists, and publishes an atomic update to the
// on-disk configuration. If validation or disk write fails, in-memory state
// remains completely unchanged.
func (c *Config) ApplyConfigUpdate(fn func(*PersistedConfig) error) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	nextFile := c.fileBaseLocked()
	if err := fn(&nextFile); err != nil {
		return err
	}
	return c.commitFileLocked(nextFile)
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	temp, err := os.CreateTemp(dir, ".prismcat-config-*")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	cleanup := func() { _ = os.Remove(tempPath) }
	defer cleanup()

	if err := temp.Chmod(mode); err != nil {
		_ = temp.Close()
		return err
	}
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := replaceConfigFile(tempPath, path); err != nil {
		return err
	}
	return nil
}

// SetupUIPasswordHash atomically checks that no UI password is configured yet,
// persists the hash to disk, and publishes it to memory. Returns (false, nil)
// if a password is already configured.
func (c *Config) SetupUIPasswordHash(hash string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.Server.UIPassword != "" || strings.TrimSpace(c.Server.UIPasswordHash) != "" {
		return false, nil
	}
	nextFile := c.fileBaseLocked()
	nextFile.Server.UIPassword = ""
	nextFile.Server.UIPasswordHash = strings.TrimSpace(hash)
	if err := c.commitFileLocked(nextFile); err != nil {
		return false, err
	}
	return true, nil
}

func (c *Config) SetUIPasswordHash(hash string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	trimmed := strings.TrimSpace(hash)
	if c.loaded {
		c.file.Server.UIPassword = ""
		c.file.Server.UIPasswordHash = trimmed
		c.publishLocked()
		return
	}
	c.Server.UIPassword = ""
	c.Server.UIPasswordHash = trimmed
}

// SaveUpstream validates, persists, and publishes an upstream upsert together
// with optional single-target rule bindings in a single atomic write.
func (c *Config) SaveUpstream(
	name string,
	upstream UpstreamConfig,
	overrideBinding *RequestOverrideUpstreamBinding,
	usageBinding *UsageExtractionUpstreamBinding,
	clearLegacyBindings bool,
) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	name = normalizeLower(name)
	if name == "" {
		return fmt.Errorf("upstream name is empty")
	}
	normalized, err := normalizeUpstreams(map[string]UpstreamConfig{name: upstream})
	if err != nil {
		return err
	}

	nextFile := c.fileBaseLocked()
	if nextFile.Upstreams == nil {
		nextFile.Upstreams = make(map[string]UpstreamConfig)
	}
	nextFile.Upstreams[name] = normalized[name]

	if clearLegacyBindings {
		if nextFile.Overrides.Upstreams != nil {
			delete(nextFile.Overrides.Upstreams, name)
		}
		if nextFile.Usage.Upstreams != nil {
			delete(nextFile.Usage.Upstreams, name)
		}
	} else {
		if overrideBinding != nil {
			if nextFile.Overrides.Upstreams == nil {
				nextFile.Overrides.Upstreams = make(map[string]RequestOverrideUpstreamBinding)
			}
			binding := *overrideBinding
			binding.RuleNames = normalizeNameList(binding.RuleNames)
			nextFile.Overrides.Upstreams[name] = binding
		}
		if usageBinding != nil {
			if nextFile.Usage.Upstreams == nil {
				nextFile.Usage.Upstreams = make(map[string]UsageExtractionUpstreamBinding)
			}
			binding := *usageBinding
			binding.RuleNames = normalizeNameList(binding.RuleNames)
			nextFile.Usage.Upstreams[name] = binding
		}
	}

	return c.commitFileLocked(nextFile)
}

// DeleteUpstream atomically removes an upstream and its rule bindings from disk
// before updating in-memory state.
func (c *Config) DeleteUpstream(name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	name = normalizeLower(name)
	if name == "" {
		return fmt.Errorf("upstream name is empty")
	}
	nextFile := c.fileBaseLocked()
	delete(nextFile.Upstreams, name)
	if nextFile.Overrides.Upstreams != nil {
		delete(nextFile.Overrides.Upstreams, name)
	}
	if nextFile.Usage.Upstreams != nil {
		delete(nextFile.Usage.Upstreams, name)
	}
	return c.commitFileLocked(nextFile)
}

// AddUpstream 添加或更新上游配置
func (c *Config) AddUpstream(name string, config UpstreamConfig) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	name = normalizeLower(name)
	if name == "" {
		return fmt.Errorf("upstream name is empty")
	}
	normalized, err := normalizeUpstreams(map[string]UpstreamConfig{name: config})
	if err != nil {
		return err
	}
	if c.loaded {
		if c.file.Upstreams == nil {
			c.file.Upstreams = make(map[string]UpstreamConfig)
		}
		c.file.Upstreams[name] = normalized[name]
		c.publishLocked()
		return nil
	}
	if c.Upstreams == nil {
		c.Upstreams = make(map[string]UpstreamConfig)
	}
	c.Upstreams[name] = normalized[name]
	return nil
}

// RemoveUpstream 删除上游配置
func (c *Config) RemoveUpstream(name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	name = normalizeLower(name)
	if name == "" {
		return fmt.Errorf("upstream name is empty")
	}
	if c.loaded {
		delete(c.file.Upstreams, name)
		if c.file.Overrides.Upstreams != nil {
			delete(c.file.Overrides.Upstreams, name)
		}
		if c.file.Usage.Upstreams != nil {
			delete(c.file.Usage.Upstreams, name)
		}
		c.publishLocked()
		return nil
	}
	delete(c.Upstreams, name)
	if c.Overrides.Upstreams != nil {
		delete(c.Overrides.Upstreams, name)
	}
	if c.Usage.Upstreams != nil {
		delete(c.Usage.Upstreams, name)
	}
	return nil
}

// IsUIHost 判断是否为 UI 请求的 Host
func (c *Config) IsUIHost(host string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()

	// 移除端口号
	if idx := len(host) - 1; idx > 0 {
		for i := idx; i >= 0; i-- {
			if host[i] == ':' {
				host = host[:i]
				break
			}
			if host[i] == ']' { // IPv6
				break
			}
		}
	}

	host = normalizeLower(host)
	for _, h := range c.Server.UIHosts {
		if normalizeLower(h) == host {
			return true
		}
	}
	for _, d := range c.Server.ProxyDomains {
		d = normalizeLower(strings.TrimPrefix(d, "."))
		if d != "" && d == host {
			return true
		}
	}
	return false
}

// GetUpstream 根据子域名获取上游配置
func (c *Config) GetUpstream(subdomain string) (*UpstreamConfig, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	subdomain = normalizeLower(subdomain)
	if subdomain == "" {
		return nil, false
	}
	up, ok := c.Upstreams[subdomain]
	if !ok {
		return nil, false
	}
	copy := cloneUpstreamConfig(up)
	return &copy, true
}

// ListUpstreams returns a copy of upstream configs for safe iteration.
func (c *Config) ListUpstreams() map[string]UpstreamConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()

	out := make(map[string]UpstreamConfig, len(c.Upstreams))
	for k, v := range c.Upstreams {
		out[k] = cloneUpstreamConfig(v)
	}
	return out
}

func cloneUpstreamConfig(in UpstreamConfig) UpstreamConfig {
	out := in
	out.LoggingPathFilter = cloneLoggingPathFilter(in.LoggingPathFilter)
	if in.SSEKeepalive != nil {
		keepalive := *in.SSEKeepalive
		out.SSEKeepalive = &keepalive
	}
	if len(in.Targets) > 0 {
		out.Targets = make(map[string]UpstreamTargetConfig, len(in.Targets))
		for name, target := range in.Targets {
			next := target
			if target.SSEKeepalive != nil {
				keepalive := *target.SSEKeepalive
				next.SSEKeepalive = &keepalive
			}
			if target.RequestOverrides != nil {
				binding := *target.RequestOverrides
				binding.RuleNames = append([]string(nil), binding.RuleNames...)
				next.RequestOverrides = &binding
			}
			if target.UsageExtraction != nil {
				binding := *target.UsageExtraction
				binding.RuleNames = append([]string(nil), binding.RuleNames...)
				next.UsageExtraction = &binding
			}
			out.Targets[name] = next
		}
	}
	return out
}

// ResolveUpstreamSnapshot selects one destination and its bindings under the
// same read lock. New requests keep this immutable snapshot even if the active
// target changes while they are streaming.
func (c *Config) ResolveUpstreamSnapshot(name string) (ResolvedUpstream, RequestOverridesConfig, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	name = normalizeLower(name)
	upstream, ok := c.Upstreams[name]
	if !ok {
		return ResolvedUpstream{}, RequestOverridesConfig{}, false
	}

	resolved := ResolvedUpstream{
		Name:              name,
		Order:             upstream.Order,
		LoggingDisabled:   upstream.LoggingDisabled,
		LoggingPathFilter: cloneLoggingPathFilter(upstream.LoggingPathFilter),
	}
	overrides := cloneRequestOverridesConfig(c.Overrides)

	if len(upstream.Targets) == 0 {
		resolved.Target = upstream.Target
		resolved.Timeout = upstream.Timeout
		resolved.ResponseHeaderTimeout = upstream.ResponseHeaderTimeout
		resolved.ResponseBodyFirstByteTimeout = upstream.ResponseBodyFirstByteTimeout
		resolved.ResponseBodyIdleTimeout = upstream.ResponseBodyIdleTimeout
		resolved.SSEKeepalive = resolvedSSEKeepalive(upstream.SSEKeepalive)
		resolved.OutboundProxy = upstream.OutboundProxy
		return resolved, NormalizeRequestOverrides(overrides), true
	}

	targetName := normalizeLower(upstream.ActiveTarget)
	target, ok := upstream.Targets[targetName]
	if !ok {
		return ResolvedUpstream{}, RequestOverridesConfig{}, false
	}
	resolved.TargetName = targetName
	resolved.Target = target.URL
	resolved.Timeout = target.Timeout
	resolved.ResponseHeaderTimeout = target.ResponseHeaderTimeout
	resolved.ResponseBodyFirstByteTimeout = target.ResponseBodyFirstByteTimeout
	resolved.ResponseBodyIdleTimeout = target.ResponseBodyIdleTimeout
	resolved.SSEKeepalive = resolvedSSEKeepalive(target.SSEKeepalive)
	resolved.OutboundProxy = target.OutboundProxy
	if target.RequestOverrides == nil {
		delete(overrides.Upstreams, name)
	} else {
		binding := *target.RequestOverrides
		binding.RuleNames = append([]string(nil), binding.RuleNames...)
		overrides.Upstreams[name] = binding
	}
	return resolved, NormalizeRequestOverrides(overrides), true
}

// UsageExtractionSnapshotForTarget resolves the binding for the target name
// recorded at request start, rather than whichever target happens to be active
// when an async log is persisted later.
func (c *Config) UsageExtractionSnapshotForTarget(upstreamName, targetName string) UsageExtractionConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()

	out := cloneUsageExtractionConfig(c.Usage)
	upstreamName = normalizeLower(upstreamName)
	targetName = normalizeLower(targetName)
	if targetName == "" {
		return NormalizeUsageExtraction(out)
	}
	upstream, ok := c.Upstreams[upstreamName]
	if !ok {
		delete(out.Upstreams, upstreamName)
		return NormalizeUsageExtraction(out)
	}
	target, ok := upstream.Targets[targetName]
	if !ok || target.UsageExtraction == nil {
		delete(out.Upstreams, upstreamName)
		return NormalizeUsageExtraction(out)
	}
	binding := *target.UsageExtraction
	binding.RuleNames = append([]string(nil), binding.RuleNames...)
	out.Upstreams[upstreamName] = binding
	return NormalizeUsageExtraction(out)
}

// ActivateUpstreamTarget validates and persists a single pointer change. The
// in-memory value is updated only after the config file is replaced on disk.
func (c *Config) ActivateUpstreamTarget(upstreamName, targetName string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	upstreamName = normalizeLower(upstreamName)
	targetName = normalizeLower(targetName)
	nextFile := c.fileBaseLocked()
	upstream, ok := nextFile.Upstreams[upstreamName]
	if !ok {
		return fmt.Errorf("unknown upstream: %s", upstreamName)
	}
	if len(upstream.Targets) == 0 {
		return fmt.Errorf("upstream %q does not use target presets", upstreamName)
	}
	if _, ok := upstream.Targets[targetName]; !ok {
		return fmt.Errorf("upstream %q has no target %q", upstreamName, targetName)
	}
	upstream.ActiveTarget = targetName
	nextFile.Upstreams[upstreamName] = upstream
	return c.commitFileLocked(nextFile)
}

// ExtractSubdomain 从 Host 中提取子域名
// 例如: openai.localhost:8711 -> openai
func ExtractSubdomain(host string, proxyDomains []string) string {
	// 移除端口号
	for i := len(host) - 1; i >= 0; i-- {
		if host[i] == ':' {
			host = host[:i]
			break
		}
		if host[i] == ']' { // IPv6
			break
		}
	}

	host = strings.ToLower(host)
	if len(proxyDomains) == 0 {
		proxyDomains = []string{"localhost"}
	}

	for _, d := range proxyDomains {
		d = strings.TrimSpace(strings.ToLower(d))
		if d == "" {
			continue
		}
		d = strings.TrimPrefix(d, ".") // tolerate ".localhost"

		suffix := "." + d
		if len(host) <= len(suffix) || !strings.HasSuffix(host, suffix) {
			continue
		}
		sub := strings.TrimSuffix(host, suffix)
		// Require single-label subdomain to avoid ambiguity (a.b.example.com).
		if sub == "" || strings.Contains(sub, ".") {
			continue
		}
		return sub
	}

	return ""
}

func ExtractPathUpstream(path, prefix string) (string, string, bool) {
	prefix = NormalizePathRoutingPrefix(prefix)
	if path == "" {
		path = "/"
	}
	if path != prefix && !strings.HasPrefix(path, prefix+"/") {
		return "", "", false
	}

	rest := strings.TrimPrefix(path, prefix)
	rest = strings.TrimPrefix(rest, "/")
	if rest == "" {
		return "", "", false
	}

	upstream := rest
	forwardPath := "/"
	if idx := strings.IndexByte(rest, '/'); idx >= 0 {
		upstream = rest[:idx]
		forwardPath = rest[idx:]
	}

	upstream = normalizeLower(upstream)
	if upstream == "" || strings.Contains(upstream, ".") {
		return "", "", false
	}
	if forwardPath == "" {
		forwardPath = "/"
	}
	return upstream, forwardPath, true
}

func IsPathRoutingRequest(path, prefix string) bool {
	_, _, ok := ExtractPathUpstream(path, prefix)
	return ok
}
