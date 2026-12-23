package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func TestLoadVideoDefaults(t *testing.T) {
	path := writeConfig(t, `
video:
  store_path: /tmp/video_tasks.db
gateways:
  - name: orlucky-doubao
    path: /doubao
    upstream: http://127.0.0.1:19080
    protocol: doubao
    enabled: true
    video:
      models:
        doubao-seedance-2-0-mini-260615: seedance-mini
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Video.StorePath != "/tmp/video_tasks.db" {
		t.Fatalf("store path = %q", cfg.Video.StorePath)
	}
	if cfg.Video.TaskTTLHours != 72 || cfg.Video.CreateTimeoutSeconds != 300 ||
		cfg.Video.QueryTimeoutSeconds != 30 || cfg.Video.CacheTTLMs != 1500 {
		t.Fatalf("unexpected video defaults: %#v", cfg.Video)
	}
	if len(cfg.Gateways) != 1 {
		t.Fatalf("gateways = %#v", cfg.Gateways)
	}
	gateway := cfg.Gateways[0]
	if gateway.Protocol != "doubao" {
		t.Fatalf("protocol = %q", gateway.Protocol)
	}
	if gateway.Video == nil || gateway.Video.Models["doubao-seedance-2-0-mini-260615"] != "seedance-mini" {
		t.Fatalf("video models = %#v", gateway.Video)
	}
}

func TestLoadVideoGateways(t *testing.T) {
	path := writeConfig(t, `
video:
  api_key: sk-global
  public_base_url: http://agentgear:9000
gateways:
  - name: orlucky-doubao
    path: /doubao
    upstream: https://router.orlucky.com/model/api
    protocol: doubao
    enabled: true
  - name: orlucky-ali
    path: /ali
    upstream: https://router.orlucky.com/model/api
    protocol: ali
    enabled: false
    video:
      api_key: sk-ali
      models:
        wan3.0-video: wan-3.0
  - name: anthropic
    path: /v1
    upstream: https://api.anthropic.com
    enabled: true
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Video.APIKey != "sk-global" || cfg.Video.PublicBaseURL != "http://agentgear:9000" {
		t.Fatalf("unexpected shared settings: %#v", cfg.Video)
	}
	if len(cfg.Gateways) != 3 {
		t.Fatalf("gateways = %#v", cfg.Gateways)
	}
	ali := cfg.Gateways[1]
	if ali.Protocol != "ali" || ali.Enabled {
		t.Fatalf("ali gateway = %#v", ali)
	}
	if ali.Video == nil || ali.Video.APIKey != "sk-ali" || ali.Video.Models["wan3.0-video"] != "wan-3.0" {
		t.Fatalf("ali video settings = %#v", ali.Video)
	}
	if cfg.Gateways[2].Protocol != "" {
		t.Fatalf("transparent gateway protocol = %q", cfg.Gateways[2].Protocol)
	}
}

func TestLoadSeedanceBillingGateway(t *testing.T) {
	path := writeConfig(t, `
gateways:
  - name: volc-seedance
    path: /volc/video
    upstream: https://token.xinhankr.com/api/v3
    protocol: seedance
    enabled: true
    video:
      api_key: ark-key
      billing:
        enabled: true
        sub2api_url: http://sub2api:8080
        stub_api_key: stub-secret
        request_timeout_seconds: 7
        retry_interval_seconds: 15
        models:
          - model: doubao-seedance-2-5-flash-261115
            resolution: 480p
            video_input: false
            billing_model: seedance-2-5-flash
          - model: doubao-seedance-2-5-flash-261115
            resolution: 720p
            video_input: true
            billing_model: seedance-2-5-flash-video
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	video := cfg.Gateways[0].Video
	if video == nil || video.Billing == nil || !video.Billing.Enabled {
		t.Fatalf("video billing = %#v", video)
	}
	billing := video.Billing
	if billing.Sub2APIURL != "http://sub2api:8080" || billing.StubAPIKey != "stub-secret" ||
		billing.RequestTimeoutSeconds != 7 || billing.RetryIntervalSeconds != 15 || len(billing.Models) != 2 {
		t.Fatalf("seedance billing = %#v", billing)
	}
	if billing.Models[0].VideoInput || billing.Models[0].BillingModel != "seedance-2-5-flash" ||
		!billing.Models[1].VideoInput || billing.Models[1].Resolution != "720p" {
		t.Fatalf("seedance tiers = %#v", billing.Models)
	}
}

func TestLoadAudioDefaultsAndGateway(t *testing.T) {
	path := writeConfig(t, `
gateways:
  - name: seedaudio
    path: /seedaudio
    upstream: https://ark.cn-beijing.volces.com/api/v3
    protocol: seedaudio
    enabled: true
    audio:
      api_key: ark-key
      models:
        doubao-seed-audio-1-5-261128: ep-audio
      billing:
        enabled: true
        sub2api_url: http://127.0.0.1:8080
        stub_api_key: stub-secret
        retry_interval_seconds: 15
        models:
          text: seed-audio-text
          reference: seed-audio-reference
          video_reference: seed-audio-video-ref
          dubbing: seed-audio-dubbing
          separation: seed-audio-separation
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Audio.StorePath != "./data/audio_tasks.db" || cfg.Audio.TaskTTLHours != 72 ||
		cfg.Audio.RequestTimeoutSeconds != 600 || cfg.Audio.MaxRequestMB != 128 {
		t.Fatalf("unexpected audio defaults: %#v", cfg.Audio)
	}
	if len(cfg.Gateways) != 1 {
		t.Fatalf("gateways = %#v", cfg.Gateways)
	}
	gateway := cfg.Gateways[0]
	if gateway.Protocol != "seedaudio" || gateway.Audio == nil {
		t.Fatalf("audio gateway = %#v", gateway)
	}
	if gateway.Audio.APIKey != "ark-key" || gateway.Audio.Models["doubao-seed-audio-1-5-261128"] != "ep-audio" {
		t.Fatalf("audio settings = %#v", gateway.Audio)
	}
	billing := gateway.Audio.Billing
	if billing == nil || !billing.Enabled || billing.Sub2APIURL != "http://127.0.0.1:8080" ||
		billing.StubAPIKey != "stub-secret" || billing.RetryIntervalSeconds != 15 {
		t.Fatalf("audio billing = %#v", billing)
	}
	if billing.Models.Text != "seed-audio-text" ||
		billing.Models.Reference != "seed-audio-reference" ||
		billing.Models.VideoReference != "seed-audio-video-ref" ||
		billing.Models.Dubbing != "seed-audio-dubbing" ||
		billing.Models.Separation != "seed-audio-separation" {
		t.Fatalf("audio billing models = %#v", billing.Models)
	}

	// Gateway CRUD goes through JSON and YAML; make sure the audio block
	// survives the JSON round trip used by the management API.
	encoded, err := json.Marshal(gateway)
	if err != nil {
		t.Fatalf("marshal gateway: %v", err)
	}
	var decoded GatewayConfig
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal gateway: %v", err)
	}
	if decoded.Audio == nil || decoded.Audio.Billing == nil ||
		decoded.Audio.Billing.Models.VideoReference != "seed-audio-video-ref" {
		t.Fatalf("audio config lost in JSON round trip: %s", encoded)
	}
}

func TestLoadTTSGateway(t *testing.T) {
	path := writeConfig(t, `
gateways:
  - name: volc-seedtts
    path: /volc/voice
    upstream: https://voice.cn-beijing.volces.com/api/v3
    protocol: seedtts
    enabled: true
    tts:
      api_key: speech-key
      billing:
        enabled: true
        sub2api_url: http://127.0.0.1:8080
        stub_api_key: stub-secret
        model: seed-tts-3
        request_timeout_seconds: 12
        retry_interval_seconds: 20
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.Gateways) != 1 {
		t.Fatalf("gateways = %#v", cfg.Gateways)
	}
	gateway := cfg.Gateways[0]
	if gateway.Protocol != "seedtts" || gateway.TTS == nil {
		t.Fatalf("tts gateway = %#v", gateway)
	}
	if gateway.TTS.APIKey != "speech-key" || gateway.TTS.Billing == nil {
		t.Fatalf("tts settings = %#v", gateway.TTS)
	}
	billing := gateway.TTS.Billing
	if !billing.Enabled || billing.Sub2APIURL != "http://127.0.0.1:8080" ||
		billing.StubAPIKey != "stub-secret" || billing.Model != "seed-tts-3" ||
		billing.RequestTimeoutSeconds != 12 || billing.RetryIntervalSeconds != 20 {
		t.Fatalf("tts billing = %#v", billing)
	}
	encoded, err := json.Marshal(gateway)
	if err != nil {
		t.Fatalf("marshal gateway: %v", err)
	}
	var decoded GatewayConfig
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal gateway: %v", err)
	}
	if decoded.TTS == nil || decoded.TTS.Billing == nil || decoded.TTS.Billing.Model != "seed-tts-3" {
		t.Fatalf("tts config lost in JSON round trip: %s", encoded)
	}
}

func TestLoadASRGateway(t *testing.T) {
	path := writeConfig(t, `
gateways:
  - name: volc-seedasr
    path: /volc/asr
    upstream: wss://openspeech.bytedance.com/api/v3/sauc/bigmodel_nostream
    protocol: seedasr
    enabled: true
    asr:
      api_key: speech-key
      resource_id: volc.seedasr.sauc.duration
      billing:
        enabled: true
        sub2api_url: http://127.0.0.1:8080
        stub_api_key: stub-secret
        model: seed-asr-2
        request_timeout_seconds: 12
        retry_interval_seconds: 20
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.Gateways) != 1 {
		t.Fatalf("gateways = %#v", cfg.Gateways)
	}
	gateway := cfg.Gateways[0]
	if gateway.Protocol != "seedasr" || gateway.ASR == nil {
		t.Fatalf("asr gateway = %#v", gateway)
	}
	if gateway.ASR.APIKey != "speech-key" || gateway.ASR.ResourceID != "volc.seedasr.sauc.duration" ||
		gateway.ASR.Billing == nil {
		t.Fatalf("asr settings = %#v", gateway.ASR)
	}
	billing := gateway.ASR.Billing
	if !billing.Enabled || billing.Sub2APIURL != "http://127.0.0.1:8080" ||
		billing.StubAPIKey != "stub-secret" || billing.Model != "seed-asr-2" ||
		billing.RequestTimeoutSeconds != 12 || billing.RetryIntervalSeconds != 20 {
		t.Fatalf("asr billing = %#v", billing)
	}
	encoded, err := json.Marshal(gateway)
	if err != nil {
		t.Fatalf("marshal gateway: %v", err)
	}
	var decoded GatewayConfig
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal gateway: %v", err)
	}
	if decoded.ASR == nil || decoded.ASR.Billing == nil || decoded.ASR.Billing.Model != "seed-asr-2" ||
		decoded.ASR.ResourceID != "volc.seedasr.sauc.duration" {
		t.Fatalf("asr config lost in JSON round trip: %s", encoded)
	}
}

func TestLoadS3ConfigFromYAMLAndEnv(t *testing.T) {
	path := writeConfig(t, `
s3:
  enabled: true
  endpoint: https://acct.r2.cloudflarestorage.com
  bucket: media-bucket
  access_key_id: ak-yaml
  secret_access_key: sk-yaml
  prefix: seedance
  public_base_url: https://cdn.example.com/
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.S3.Active() {
		t.Fatalf("expected S3 active: %#v", cfg.S3)
	}
	norm := cfg.S3.Normalized()
	if norm.Region != "auto" || norm.Prefix != "seedance/" || norm.PublicBaseURL != "https://cdn.example.com" ||
		norm.PresignExpiryHours != 24 || norm.MaxImageBytes != DefaultS3MaxImageBytes {
		t.Fatalf("unexpected normalized S3 config: %#v", norm)
	}

	// Pure environment variable configuration without s3 block in YAML.
	emptyPath := writeConfig(t, "gateways: []\n")
	t.Setenv("AGENTGEAR_S3_ENABLED", "true")
	t.Setenv("AGENTGEAR_S3_ENDPOINT", "https://s3.example.com")
	t.Setenv("AGENTGEAR_S3_BUCKET", "env-bucket")
	t.Setenv("AGENTGEAR_S3_ACCESS_KEY_ID", "env-ak")
	t.Setenv("AGENTGEAR_S3_SECRET_ACCESS_KEY", "env-sk")
	t.Setenv("AGENTGEAR_S3_FORCE_PATH_STYLE", "true")

	envCfg, err := Load(emptyPath)
	if err != nil {
		t.Fatalf("Load env: %v", err)
	}
	if !envCfg.S3.Active() || !envCfg.S3.ForcePathStyle || envCfg.S3.Bucket != "env-bucket" ||
		envCfg.S3.Endpoint != "https://s3.example.com" {
		t.Fatalf("env S3 config = %#v", envCfg.S3)
	}
}
