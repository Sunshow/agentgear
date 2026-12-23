package config

import (
	"strings"

	"github.com/spf13/viper"
	"github.com/sunshow/agentgear/proxy/internal/memory"
	"github.com/sunshow/agentgear/proxy/internal/routing"
	"github.com/sunshow/agentgear/proxy/internal/tagging"
	"github.com/sunshow/agentgear/proxy/internal/transformer"
)

type Config struct {
	Server        ServerConfig               `mapstructure:"server" yaml:"server"`
	Gateways      []GatewayConfig            `mapstructure:"gateways" yaml:"gateways"`
	Logging       LoggingConfig              `mapstructure:"logging" yaml:"logging"`
	Memory        memory.StoreConfig         `mapstructure:"memory" yaml:"memory"`
	ThinkingStore memory.ThinkingStoreConfig `mapstructure:"thinking_store" yaml:"thinking_store"`
	Tagging       tagging.Config             `mapstructure:"tagging" yaml:"tagging"`
	Routing       routing.Config             `mapstructure:"routing" yaml:"routing,omitempty"`
	Transformers  transformer.Config         `mapstructure:"transformers" yaml:"transformers"`
	Video         VideoConfig                `mapstructure:"video" yaml:"video"`
	Audio         AudioConfig                `mapstructure:"audio" yaml:"audio"`
	S3            S3Config                   `mapstructure:"s3" yaml:"s3,omitempty"`
}

// DefaultS3MaxImageBytes bounds one decoded base64 input image (32 MiB).
const DefaultS3MaxImageBytes int64 = 32 << 20

// S3Config configures an S3-compatible object storage service (AWS S3,
// Cloudflare R2, Aliyun OSS, Volcengine TOS, MinIO, etc.) used to offload
// base64 data-URL input images into HTTP(S) URLs before forwarding upstream.
type S3Config struct {
	Enabled            bool   `mapstructure:"enabled" json:"enabled" yaml:"enabled"`
	Endpoint           string `mapstructure:"endpoint" json:"endpoint" yaml:"endpoint,omitempty"`
	Region             string `mapstructure:"region" json:"region" yaml:"region,omitempty"`
	Bucket             string `mapstructure:"bucket" json:"bucket" yaml:"bucket,omitempty"`
	AccessKeyID        string `mapstructure:"access_key_id" json:"access_key_id" yaml:"access_key_id,omitempty"`
	SecretAccessKey    string `mapstructure:"secret_access_key" json:"secret_access_key,omitempty" yaml:"secret_access_key,omitempty"`
	Prefix             string `mapstructure:"prefix" json:"prefix" yaml:"prefix,omitempty"`
	ForcePathStyle     bool   `mapstructure:"force_path_style" json:"force_path_style" yaml:"force_path_style,omitempty"`
	PublicBaseURL      string `mapstructure:"public_base_url" json:"public_base_url" yaml:"public_base_url,omitempty"`
	PresignExpiryHours int    `mapstructure:"presign_expiry_hours" json:"presign_expiry_hours" yaml:"presign_expiry_hours,omitempty"`
	MaxImageBytes      int64  `mapstructure:"max_image_bytes" json:"max_image_bytes" yaml:"max_image_bytes,omitempty"`
}

// Normalized returns a copy with trimmed strings and safe defaults filled in.
func (c S3Config) Normalized() S3Config {
	c.Endpoint = strings.TrimSpace(c.Endpoint)
	c.Region = strings.TrimSpace(c.Region)
	if c.Region == "" {
		c.Region = "auto"
	}
	c.Bucket = strings.TrimSpace(c.Bucket)
	c.AccessKeyID = strings.TrimSpace(c.AccessKeyID)
	c.SecretAccessKey = strings.TrimSpace(c.SecretAccessKey)
	c.PublicBaseURL = strings.TrimRight(strings.TrimSpace(c.PublicBaseURL), "/")
	c.Prefix = strings.TrimLeft(strings.TrimSpace(c.Prefix), "/")
	if c.Prefix == "" {
		c.Prefix = "images/"
	} else if !strings.HasSuffix(c.Prefix, "/") {
		c.Prefix += "/"
	}
	if c.PresignExpiryHours <= 0 {
		c.PresignExpiryHours = 24
	}
	if c.MaxImageBytes <= 0 {
		c.MaxImageBytes = DefaultS3MaxImageBytes
	}
	return c
}

// IsConfigured reports whether the required S3 credentials and bucket are present.
func (c S3Config) IsConfigured() bool {
	return strings.TrimSpace(c.Bucket) != "" &&
		strings.TrimSpace(c.AccessKeyID) != "" &&
		strings.TrimSpace(c.SecretAccessKey) != ""
}

// Active reports whether S3 offloading is enabled and fully configured.
func (c S3Config) Active() bool {
	return c.Enabled && c.IsConfigured()
}

// MissingCredentialKeys lists missing required keys for startup diagnostics.
func (c S3Config) MissingCredentialKeys() []string {
	var missing []string
	if strings.TrimSpace(c.Bucket) == "" {
		missing = append(missing, "s3.bucket")
	}
	if strings.TrimSpace(c.AccessKeyID) == "" {
		missing = append(missing, "s3.access_key_id")
	}
	if strings.TrimSpace(c.SecretAccessKey) == "" {
		missing = append(missing, "s3.secret_access_key")
	}
	return missing
}

type ServerConfig struct {
	Port     int        `mapstructure:"port" yaml:"port"`
	Host     string     `mapstructure:"host" yaml:"host"`
	APIPort  int        `mapstructure:"api_port" yaml:"api_port"`
	APIHost  string     `mapstructure:"api_host" yaml:"api_host"`
	WebUIDir string     `mapstructure:"webui_dir" yaml:"webui_dir,omitempty"`
	Auth     AuthConfig `mapstructure:"auth" yaml:"auth,omitempty"`
}

// AuthConfig controls authentication for the internal Management API and embedded WebUI.
type AuthConfig struct {
	// Enabled explicitly toggles authentication. When nil, auth is automatically
	// enabled if Password or Token is non-empty.
	Enabled         *bool  `mapstructure:"enabled" json:"enabled,omitempty" yaml:"enabled,omitempty"`
	Username        string `mapstructure:"username" json:"username,omitempty" yaml:"username,omitempty"`
	Password        string `mapstructure:"password" json:"password,omitempty" yaml:"password,omitempty"`
	Token           string `mapstructure:"token" json:"token,omitempty" yaml:"token,omitempty"`
	SessionTTLHours int    `mapstructure:"session_ttl_hours" json:"session_ttl_hours,omitempty" yaml:"session_ttl_hours,omitempty"`
}

func (a AuthConfig) IsEnabled() bool {
	if a.Enabled != nil {
		return *a.Enabled
	}
	return strings.TrimSpace(a.Password) != "" || strings.TrimSpace(a.Token) != ""
}

type GatewayConfig struct {
	Name     string `mapstructure:"name" json:"name" yaml:"name"`
	Path     string `mapstructure:"path" json:"path" yaml:"path"`
	Upstream string `mapstructure:"upstream" json:"upstream" yaml:"upstream"`
	Type     string `mapstructure:"type" json:"type" yaml:"type"`
	// Passthrough forwards request/response bodies without Anthropic body/SSE rewriting.
	Passthrough bool `mapstructure:"passthrough" json:"passthrough,omitempty" yaml:"passthrough,omitempty"`
	// DefaultAction controls behavior when no routing rule matches: "" / "fallback" (default) or "block".
	DefaultAction       string `mapstructure:"default_action" json:"default_action,omitempty" yaml:"default_action,omitempty"`
	APIKey              string `mapstructure:"api_key" json:"api_key,omitempty" yaml:"api_key,omitempty"`
	AuthHeader          string `mapstructure:"auth_header" json:"auth_header,omitempty" yaml:"auth_header,omitempty"`
	DefaultBlockStatus  int    `mapstructure:"default_block_status" json:"default_block_status,omitempty" yaml:"default_block_status,omitempty"`
	DefaultBlockMessage string `mapstructure:"default_block_message" json:"default_block_message,omitempty" yaml:"default_block_message,omitempty"`
	// Protocol turns this gateway into a protocol adapter instead of a
	// transparent proxy. Empty keeps the existing transparent behavior.
	Protocol string              `mapstructure:"protocol" json:"protocol" yaml:"protocol"`
	Video    *VideoGatewayConfig `mapstructure:"video" json:"video,omitempty" yaml:"video,omitempty"`
	Audio    *AudioGatewayConfig `mapstructure:"audio" json:"audio,omitempty" yaml:"audio,omitempty"`
	TTS      *TTSGatewayConfig   `mapstructure:"tts" json:"tts,omitempty" yaml:"tts,omitempty"`
	ASR      *ASRGatewayConfig   `mapstructure:"asr" json:"asr,omitempty" yaml:"asr,omitempty"`
	Timeout  int                 `mapstructure:"timeout" json:"timeout" yaml:"timeout"`
	Enabled  bool                `mapstructure:"enabled" json:"enabled" yaml:"enabled"`
}

// VideoGatewayConfig holds the per-gateway overrides for a video protocol
// adapter (doubao, ali, ...). Empty values fall back to the shared VideoConfig.
type VideoGatewayConfig struct {
	APIKey        string            `mapstructure:"api_key" json:"api_key" yaml:"api_key"`
	PublicBaseURL string            `mapstructure:"public_base_url" json:"public_base_url" yaml:"public_base_url"`
	Models        map[string]string `mapstructure:"models" json:"models" yaml:"models"`
	// Billing enables token-based settlement through sub2api for the
	// Seedance protocol. Other video protocols ignore it.
	Billing *SeedanceBillingConfig `mapstructure:"billing" json:"billing,omitempty" yaml:"billing,omitempty"`
	// S3Enabled optionally overrides global s3.enabled for this gateway.
	// Nil follows global s3.enabled; false disables S3 image offload here.
	S3Enabled *bool `mapstructure:"s3_enabled" json:"s3_enabled,omitempty" yaml:"s3_enabled,omitempty"`
}

// SeedanceBillingConfig maps a Seedance request to the sub2api model alias
// whose output token price matches the request's resolution and input type.
type SeedanceBillingConfig struct {
	Enabled bool `mapstructure:"enabled" json:"enabled" yaml:"enabled"`
	// Sub2APIURL is the Sub2API base URL, e.g. http://sub2api:8080.
	Sub2APIURL string `mapstructure:"sub2api_url" json:"sub2api_url" yaml:"sub2api_url"`
	// APIKey is an optional fixed sub2api key. When empty, the caller's key is
	// validated and used for settlement.
	APIKey string `mapstructure:"api_key" json:"api_key,omitempty" yaml:"api_key,omitempty"`
	// StubAPIKey is the API key configured on the sub2api Seedance billing
	// stub account. Empty accepts any non-empty bearer on the stub routes.
	StubAPIKey            string `mapstructure:"stub_api_key" json:"stub_api_key,omitempty" yaml:"stub_api_key,omitempty"`
	RequestTimeoutSeconds int    `mapstructure:"request_timeout_seconds" json:"request_timeout_seconds,omitempty" yaml:"request_timeout_seconds,omitempty"`
	RetryIntervalSeconds  int    `mapstructure:"retry_interval_seconds" json:"retry_interval_seconds,omitempty" yaml:"retry_interval_seconds,omitempty"`
	// Models maps (client model, resolution, video_input) to a sub2api model
	// alias configured with that tier's output token price.
	Models []SeedanceBillingTier `mapstructure:"models" json:"models" yaml:"models"`
}

// SeedanceBillingTier is one tuple that selects a billing model alias.
type SeedanceBillingTier struct {
	Model        string `mapstructure:"model" json:"model" yaml:"model"`
	Resolution   string `mapstructure:"resolution" json:"resolution" yaml:"resolution"`
	VideoInput   bool   `mapstructure:"video_input" json:"video_input" yaml:"video_input"`
	BillingModel string `mapstructure:"billing_model" json:"billing_model" yaml:"billing_model"`
}

// VideoConfig holds the settings shared by every video protocol gateway.
type VideoConfig struct {
	StorePath            string `mapstructure:"store_path" json:"store_path" yaml:"store_path"`
	TaskTTLHours         int    `mapstructure:"task_ttl_hours" json:"task_ttl_hours" yaml:"task_ttl_hours"`
	CreateTimeoutSeconds int    `mapstructure:"create_timeout_seconds" json:"create_timeout_seconds" yaml:"create_timeout_seconds"`
	QueryTimeoutSeconds  int    `mapstructure:"query_timeout_seconds" json:"query_timeout_seconds" yaml:"query_timeout_seconds"`
	CacheTTLMs           int    `mapstructure:"cache_ttl_ms" json:"cache_ttl_ms" yaml:"cache_ttl_ms"`
	// APIKey is the default upstream key for every video gateway. Empty means
	// "forward the inbound Authorization bearer token".
	APIKey string `mapstructure:"api_key" json:"api_key" yaml:"api_key"`
	// PublicBaseURL is the default externally reachable base URL used to build
	// the local content proxy URL. Empty returns the upstream asset URL.
	PublicBaseURL string `mapstructure:"public_base_url" json:"public_base_url" yaml:"public_base_url"`
}

// AudioConfig holds the settings shared by SeedAudio, SeedTTS and SeedASR gateways.
type AudioConfig struct {
	StorePath             string `mapstructure:"store_path" json:"store_path" yaml:"store_path"`
	TaskTTLHours          int    `mapstructure:"task_ttl_hours" json:"task_ttl_hours" yaml:"task_ttl_hours"`
	RequestTimeoutSeconds int    `mapstructure:"request_timeout_seconds" json:"request_timeout_seconds" yaml:"request_timeout_seconds"`
	// APIKey is the default Ark API key for every seedaudio gateway. Empty
	// forwards the inbound Authorization bearer token to Ark.
	APIKey string `mapstructure:"api_key" json:"api_key,omitempty" yaml:"api_key,omitempty"`
	// MaxRequestMB bounds the SeedAudio JSON body. Ark accepts up to 128 MB
	// because reference media may be sent as base64 data URLs.
	MaxRequestMB int `mapstructure:"max_request_mb" json:"max_request_mb" yaml:"max_request_mb"`
}

// AudioGatewayConfig holds the per-gateway overrides for a seedaudio adapter.
type AudioGatewayConfig struct {
	// APIKey overrides audio.api_key for this gateway.
	APIKey string `mapstructure:"api_key" json:"api_key,omitempty" yaml:"api_key,omitempty"`
	// Models maps a client-facing model name to the Ark model or endpoint ID.
	// When empty the request model is forwarded unchanged.
	Models map[string]string `mapstructure:"models" json:"models,omitempty" yaml:"models,omitempty"`
	// Billing enables settlement through sub2api's Seedance task protocol and
	// exposes the local billing stub below <path>/stub.
	Billing *AudioBillingConfig `mapstructure:"billing" json:"billing,omitempty" yaml:"billing,omitempty"`
}

// AudioBillingConfig mirrors sub2api's pricing aliases for one seedaudio gateway.
type AudioBillingConfig struct {
	Enabled bool `mapstructure:"enabled" json:"enabled" yaml:"enabled"`
	// Sub2APIURL is the base URL of the sub2api deployment, e.g.
	// http://127.0.0.1:8080.
	Sub2APIURL string `mapstructure:"sub2api_url" json:"sub2api_url" yaml:"sub2api_url"`
	// APIKey is an optional fixed sub2api API key. When empty each request is
	// billed with the caller's Authorization bearer token.
	APIKey string `mapstructure:"api_key" json:"api_key,omitempty" yaml:"api_key,omitempty"`
	// StubAPIKey is the API key configured on the dedicated Seedance account
	// in sub2api. Empty accepts any non-empty bearer on the stub routes.
	StubAPIKey string `mapstructure:"stub_api_key" json:"stub_api_key,omitempty" yaml:"stub_api_key,omitempty"`
	// RequestTimeoutSeconds bounds one sub2api settlement HTTP call.
	RequestTimeoutSeconds int `mapstructure:"request_timeout_seconds" json:"request_timeout_seconds,omitempty" yaml:"request_timeout_seconds,omitempty"`
	// RetryIntervalSeconds is the background retry period for pending billing.
	RetryIntervalSeconds int `mapstructure:"retry_interval_seconds" json:"retry_interval_seconds,omitempty" yaml:"retry_interval_seconds,omitempty"`
	// Models maps each detected SeedAudio task tier to its sub2api billing
	// model alias. All five aliases are required when billing is enabled.
	Models AudioBillingModels `mapstructure:"models" json:"models" yaml:"models"`
}

// AudioBillingModels maps the five SeedAudio pricing tiers to sub2api models.
type AudioBillingModels struct {
	Text           string `mapstructure:"text" json:"text" yaml:"text"`
	Reference      string `mapstructure:"reference" json:"reference" yaml:"reference"`
	VideoReference string `mapstructure:"video_reference" json:"video_reference" yaml:"video_reference"`
	Dubbing        string `mapstructure:"dubbing" json:"dubbing" yaml:"dubbing"`
	Separation     string `mapstructure:"separation" json:"separation" yaml:"separation"`
}

// TTSGatewayConfig holds per-gateway settings for a seedtts adapter.
type TTSGatewayConfig struct {
	// APIKey is the Doubao Speech console API Key sent upstream as X-Api-Key.
	APIKey  string            `mapstructure:"api_key" json:"api_key,omitempty" yaml:"api_key,omitempty"`
	Billing *TTSBillingConfig `mapstructure:"billing" json:"billing,omitempty" yaml:"billing,omitempty"`
}

// TTSBillingConfig enables character-based settlement through one sub2api
// billing model alias. The stub returns completion_tokens = billable chars.
type TTSBillingConfig struct {
	Enabled bool `mapstructure:"enabled" json:"enabled" yaml:"enabled"`
	// Sub2APIURL is the base URL of the sub2api deployment.
	Sub2APIURL string `mapstructure:"sub2api_url" json:"sub2api_url" yaml:"sub2api_url"`
	// APIKey is an optional fixed sub2api API key. Empty uses the caller's
	// X-Api-Key / Authorization bearer token.
	APIKey string `mapstructure:"api_key" json:"api_key,omitempty" yaml:"api_key,omitempty"`
	// StubAPIKey authenticates the Seedance account when it calls this
	// gateway's stub.
	StubAPIKey string `mapstructure:"stub_api_key" json:"stub_api_key,omitempty" yaml:"stub_api_key,omitempty"`
	// Model is the sub2api billing model alias, e.g. seed-tts-3.
	Model                 string `mapstructure:"model" json:"model" yaml:"model"`
	RequestTimeoutSeconds int    `mapstructure:"request_timeout_seconds" json:"request_timeout_seconds,omitempty" yaml:"request_timeout_seconds,omitempty"`
	RetryIntervalSeconds  int    `mapstructure:"retry_interval_seconds" json:"retry_interval_seconds,omitempty" yaml:"retry_interval_seconds,omitempty"`
}

// ASRGatewayConfig holds per-gateway settings for a seedasr adapter. The
// adapter exposes an OpenAI-compatible chat-completions endpoint and bridges
// it to Doubao Speech's one-sentence streaming ASR WebSocket protocol.
type ASRGatewayConfig struct {
	// APIKey is the Doubao Speech console API Key sent upstream as X-Api-Key.
	// For the optional Ark Agent Plan /plan/ upstream use its dedicated key.
	APIKey string `mapstructure:"api_key" json:"api_key,omitempty" yaml:"api_key,omitempty"`
	// ResourceID selects the Doubao Speech ASR 2.0 billing resource. Empty
	// defaults to volc.seedasr.sauc.duration (the hourly plan); use
	// volc.seedasr.sauc.concurrent for the concurrency plan.
	ResourceID string            `mapstructure:"resource_id" json:"resource_id,omitempty" yaml:"resource_id,omitempty"`
	Billing    *ASRBillingConfig `mapstructure:"billing" json:"billing,omitempty" yaml:"billing,omitempty"`
}

// ASRBillingConfig enables duration-based settlement through one sub2api
// billing model alias. The stub returns completion_tokens = audio duration_ms.
type ASRBillingConfig struct {
	Enabled bool `mapstructure:"enabled" json:"enabled" yaml:"enabled"`
	// Sub2APIURL is the base URL of the sub2api deployment.
	Sub2APIURL string `mapstructure:"sub2api_url" json:"sub2api_url" yaml:"sub2api_url"`
	// APIKey is an optional fixed sub2api API key. Empty uses the caller's
	// X-Api-Key / Authorization bearer token after validating it via /v1/usage.
	APIKey string `mapstructure:"api_key" json:"api_key,omitempty" yaml:"api_key,omitempty"`
	// StubAPIKey authenticates the Seedance account when it calls this
	// gateway's stub.
	StubAPIKey string `mapstructure:"stub_api_key" json:"stub_api_key,omitempty" yaml:"stub_api_key,omitempty"`
	// Model is the sub2api billing model alias, e.g. seed-asr-2. The alias's
	// output price is charged against completion_tokens = audio duration_ms.
	Model                 string `mapstructure:"model" json:"model" yaml:"model"`
	RequestTimeoutSeconds int    `mapstructure:"request_timeout_seconds" json:"request_timeout_seconds,omitempty" yaml:"request_timeout_seconds,omitempty"`
	RetryIntervalSeconds  int    `mapstructure:"retry_interval_seconds" json:"retry_interval_seconds,omitempty" yaml:"retry_interval_seconds,omitempty"`
}

type LoggingConfig struct {
	Enabled    bool   `mapstructure:"enabled"`
	Dir        string `mapstructure:"dir"`
	MaxSize    int    `mapstructure:"max_size"`
	MaxBackups int    `mapstructure:"max_backups"`
	MaxAge     int    `mapstructure:"max_age"`
}

func Load(configPath string) (*Config, error) {
	v := viper.New()
	if configPath != "" {
		v.SetConfigFile(configPath)
	} else {
		v.SetConfigName("config")
		v.SetConfigType("yaml")
		v.AddConfigPath(".")
		v.AddConfigPath("./configs")
	}

	v.SetEnvPrefix("AGENTGEAR")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	// Server defaults
	v.SetDefault("server.port", 9000)
	v.SetDefault("server.host", "0.0.0.0")
	v.SetDefault("server.api_port", 9001)
	v.SetDefault("server.api_host", "0.0.0.0")
	v.SetDefault("server.auth.username", "admin")
	v.SetDefault("server.auth.password", "")
	v.SetDefault("server.auth.token", "")
	v.SetDefault("server.auth.session_ttl_hours", 168)

	// Logging defaults
	v.SetDefault("logging.enabled", true)
	v.SetDefault("logging.dir", "./logs")
	v.SetDefault("logging.max_size", 100)
	v.SetDefault("logging.max_backups", 10)
	v.SetDefault("logging.max_age", 30)

	// Memory defaults
	v.SetDefault("memory.max_connections", 1000)
	v.SetDefault("memory.max_request_body_kb", 512)
	v.SetDefault("memory.max_response_body_kb", 512)
	v.SetDefault("memory.retention_minutes", 60)

	// Thinking preserve defaults
	v.SetDefault("thinking_store.max_entries", 50000)
	v.SetDefault("thinking_store.entry_ttl_minutes", 24*60)
	v.SetDefault("thinking_store.persist_path", "./data/thinking_store.db")

	// Video protocol adapters share these settings; each gateway carries its
	// own path, upstream and protocol.
	v.SetDefault("video.store_path", "./data/video_tasks.db")
	v.SetDefault("video.task_ttl_hours", 72)
	v.SetDefault("video.create_timeout_seconds", 300)
	v.SetDefault("video.query_timeout_seconds", 30)
	v.SetDefault("video.cache_ttl_ms", 1500)

	// SeedAudio protocol adapters.
	v.SetDefault("audio.store_path", "./data/audio_tasks.db")
	v.SetDefault("audio.task_ttl_hours", 72)
	v.SetDefault("audio.request_timeout_seconds", 600)
	v.SetDefault("audio.max_request_mb", 128)

	// S3-compatible object storage defaults. Empty credential keys are
	// explicitly registered so AGENTGEAR_S3_* environment variables are
	// discovered by viper.AllKeys() even when omitted from config.yaml.
	v.SetDefault("s3.enabled", false)
	v.SetDefault("s3.endpoint", "")
	v.SetDefault("s3.region", "auto")
	v.SetDefault("s3.bucket", "")
	v.SetDefault("s3.access_key_id", "")
	v.SetDefault("s3.secret_access_key", "")
	v.SetDefault("s3.prefix", "images/")
	v.SetDefault("s3.force_path_style", false)
	v.SetDefault("s3.public_base_url", "")
	v.SetDefault("s3.presign_expiry_hours", 24)
	v.SetDefault("s3.max_image_bytes", DefaultS3MaxImageBytes)

	if err := v.ReadInConfig(); err != nil {
		if _, ok := err.(viper.ConfigFileNotFoundError); !ok {
			return nil, err
		}
	}

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, err
	}

	return &cfg, nil
}

func (c *Config) HasTransformers() bool {
	return len(c.Transformers.Definitions) > 0 || len(c.Transformers.Mappings) > 0
}

func (c *Config) HasTagging() bool {
	return len(c.Tagging.Rules) > 0
}
