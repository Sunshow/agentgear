package audio

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"go.uber.org/zap"
)

const (
	// ASRProtocol selects the Doubao SeedASR chat-completions adapter.
	ASRProtocol = "seedasr"

	defaultASRUpstream   = "wss://openspeech.bytedance.com/api/v3/sauc/bigmodel_nostream"
	defaultASRResourceID = "volc.seedasr.sauc.duration"
	asrUpstreamModelName = "bigmodel"
	asrBillingTier       = "asr"
	asrBillingTaskPrefix = "asr_"

	asrChatCompletionsPath = "/v1/chat/completions"
	asrChatCompletionsFlat = "/chat/completions"
	defaultASRTimeout      = 600 * time.Second
	defaultASRMaxBody      = 128 << 20
)

// ASRConfig is the runtime configuration of one seedasr gateway adapter.
type ASRConfig struct {
	Prefix string
	// Upstream is the WebSocket endpoint or its API base. Empty uses the
	// standard Doubao Speech one-sentence endpoint at
	// wss://openspeech.bytedance.com/api/v3/sauc/bigmodel_nostream. The Ark
	// Agent Plan equivalent is .../api/v3/plan/sauc/bigmodel_nostream.
	Upstream string
	// APIKey is the Doubao Speech console API Key sent upstream as X-Api-Key.
	// For the optional Ark Agent Plan endpoint use its dedicated plan key.
	APIKey string
	// ResourceID selects the ASR 2.0 pricing resource. Empty uses
	// volc.seedasr.sauc.duration (hourly); set volc.seedasr.sauc.concurrent for
	// the concurrency plan.
	ResourceID string
	// RequestTimeout bounds the whole inbound chat-completions request,
	// including audio download and upstream recognition.
	RequestTimeout  time.Duration
	MaxRequestBytes int64
	Store           *Store
	StorePath       string
	TaskTTL         time.Duration
	Billing         *ASRBillingConfig
	// AUC selects the native recording-file recognition (volc.seedasr.auc)
	// submit/query adapter. The HTTP handler, store and billing plumbing are
	// shared with seedasr; only the request paths and upstream call differ.
	AUC bool
	// Uploader is used only by AUC to persist base64 audio and get a URL that
	// the upstream service can fetch. Nil means audio.data is unavailable.
	Uploader *ASRAudioUploader
}

// ASRBillingConfig enables duration-billed settlement through sub2api's
// Seedance task protocol. One gateway has one billing model alias; the stub
// reports completion_tokens = audio duration in milliseconds.
type ASRBillingConfig struct {
	Sub2APIURL     string
	APIKey         string
	StubAPIKey     string
	Model          string
	RequestTimeout time.Duration
	RetryInterval  time.Duration
}

// ASRHandler is the seedasr adapter for one gateway. It exposes an
// OpenAI-compatible chat-completions endpoint and translates its audio content
// to the Doubao Speech one-sentence ASR WebSocket protocol.
type ASRHandler struct {
	cfg          ASRConfig
	wsURL        string
	aucSubmitURL string
	aucQueryURL  string
	store        *Store
	ownsStore    bool
	client       *http.Client
	billing      *billingClient
	log          *zap.Logger

	stop     chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup

	settleMu   sync.Mutex
	pendingKey sync.Map
}

// NewASRAdapter builds the seedasr adapter.
func NewASRAdapter(cfg ASRConfig, logger *zap.Logger) (Adapter, error) {
	return newASRHandler(cfg, logger)
}

func newASRHandler(cfg ASRConfig, logger *zap.Logger) (*ASRHandler, error) {
	if logger == nil {
		logger = zap.NewNop()
	}
	if strings.TrimSpace(cfg.Prefix) == "" {
		return nil, fmt.Errorf("asr gateway path is required")
	}
	cfg.Prefix = normalizePrefix(cfg.Prefix)
	cfg.APIKey = strings.TrimSpace(cfg.APIKey)
	if cfg.APIKey == "" {
		return nil, fmt.Errorf("asr.api_key is required (Ark Agent Plan or Doubao Speech API key)")
	}
	var wsURL, aucSubmitURL, aucQueryURL string
	var err error
	if cfg.AUC {
		if strings.TrimSpace(cfg.ResourceID) == "" {
			cfg.ResourceID = defaultASRAUCResourceID
		}
		if strings.TrimSpace(cfg.Upstream) == "" {
			cfg.Upstream = defaultASRAUCUpstream
		}
		aucSubmitURL, aucQueryURL, err = buildASRAUCURLs(cfg.Upstream)
	} else {
		if strings.TrimSpace(cfg.ResourceID) == "" {
			cfg.ResourceID = defaultASRResourceID
		}
		if strings.TrimSpace(cfg.Upstream) == "" {
			cfg.Upstream = defaultASRUpstream
		}
		wsURL, err = buildASRWebSocketURL(cfg.Upstream)
	}
	if err != nil {
		return nil, err
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = defaultASRTimeout
	}
	if cfg.MaxRequestBytes <= 0 {
		cfg.MaxRequestBytes = defaultASRMaxBody
	}
	if cfg.TaskTTL <= 0 {
		cfg.TaskTTL = 72 * time.Hour
	}
	if cfg.StorePath == "" {
		cfg.StorePath = "./data/audio_tasks.db"
	}

	var billing *billingClient
	var billingCfg *ASRBillingConfig
	if cfg.Billing != nil {
		copied := *cfg.Billing
		copied.Sub2APIURL = strings.TrimSpace(copied.Sub2APIURL)
		copied.Model = strings.TrimSpace(copied.Model)
		if copied.Sub2APIURL == "" {
			return nil, fmt.Errorf("asr billing requires billing.sub2api_url")
		}
		if copied.Model == "" {
			return nil, fmt.Errorf("asr billing requires billing.model (sub2api billing model alias)")
		}
		if copied.RequestTimeout <= 0 {
			copied.RequestTimeout = 10 * time.Second
		}
		if copied.RetryInterval <= 0 {
			copied.RetryInterval = 30 * time.Second
		}
		billing = newBillingClient(copied.Sub2APIURL, copied.RequestTimeout)
		billingCfg = &copied
		if strings.TrimSpace(copied.StubAPIKey) == "" {
			logger.Warn("seedasr billing stub accepts any bearer token because asr.billing.stub_api_key is empty",
				zap.String("prefix", cfg.Prefix))
		}
	}

	store := cfg.Store
	ownsStore := false
	if store == nil {
		opened, err := OpenStore(cfg.StorePath, cfg.TaskTTL)
		if err != nil {
			return nil, err
		}
		store = opened
		ownsStore = true
	}

	h := &ASRHandler{
		cfg:          cfg,
		wsURL:        wsURL,
		aucSubmitURL: aucSubmitURL,
		aucQueryURL:  aucQueryURL,
		store:        store,
		ownsStore:    ownsStore,
		billing:      billing,
		log:          logger,
		client: &http.Client{
			Timeout: cfg.RequestTimeout,
			Transport: &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				MaxIdleConns:          100,
				IdleConnTimeout:       90 * time.Second,
				ResponseHeaderTimeout: cfg.RequestTimeout,
			},
		},
	}
	h.cfg.Billing = billingCfg
	if billing != nil {
		h.stop = make(chan struct{})
		h.wg.Add(1)
		go h.retryLoop()
	}
	return h, nil
}

func (h *ASRHandler) Close() error {
	if h.stop != nil {
		h.stopOnce.Do(func() { close(h.stop) })
		h.wg.Wait()
	}
	if !h.ownsStore {
		return nil
	}
	return h.store.Close()
}

func (h *ASRHandler) Register(engine *gin.Engine) {
	pattern := h.cfg.Prefix + "/*path"
	if h.cfg.Prefix == "" {
		pattern = "/*path"
	}
	engine.Any(pattern, h.Handle)
}

// Handle mounts:
//   - POST <prefix>/v1/chat/completions (OpenAI-compatible one-sentence ASR)
//   - POST <prefix>/api/v3/auc/bigmodel/{submit,query} (native AUC protocol)
//   - POST/GET <prefix>/stub/api/v3/contents/generations/tasks...
func (h *ASRHandler) Handle(c *gin.Context) {
	path := c.Param("path")
	if path == "" {
		path = "/"
	}
	method := c.Request.Method
	if h.cfg.AUC {
		if method == http.MethodPost {
			switch path {
			case asrAUCSubmitPath:
				h.aucSubmit(c)
				return
			case asrAUCQueryPath:
				h.aucQuery(c)
				return
			}
		}
	} else if method == http.MethodPost && (path == asrChatCompletionsPath || path == asrChatCompletionsFlat) {
		h.chat(c)
		return
	}
	switch {
	case h.billing != nil && method == http.MethodPost && path == stubTasksPath:
		h.stubCreate(c)
	case h.billing != nil && method == http.MethodGet && strings.HasPrefix(path, stubTasksPath+"/"):
		rest := strings.TrimPrefix(path, stubTasksPath+"/")
		if rest == "" || strings.Contains(rest, "/") {
			h.writeNotFound(c)
			return
		}
		h.stubGet(c, decodePathParam(rest))
	default:
		h.writeNotFound(c)
	}
}

func (h *ASRHandler) writeNotFound(c *gin.Context) {
	h.writeChatError(c, http.StatusNotFound, "invalid_request_error", "not_found", "unsupported seedasr endpoint")
}

func (h *ASRHandler) writeChatError(c *gin.Context, status int, errorType, code, message string) {
	if errorType == "" {
		switch {
		case status == http.StatusUnauthorized:
			errorType = "authentication_error"
		case status >= 500:
			errorType = "api_error"
		default:
			errorType = "invalid_request_error"
		}
	}
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{
		"message": message,
		"type":    errorType,
		"param":   nil,
		"code":    code,
	}})
}

// asrAudioSource is the audio extracted from an OpenAI chat request before it
// is materialised into bytes and an upstream format.
type asrAudioSource struct {
	Data   []byte
	URL    string
	Format string
}

type asrChatInput struct {
	Model        string
	Language     string
	Stream       bool
	IncludeUsage bool
	Audio        asrAudioSource
}

type asrChatRequestEnvelope struct {
	Model    string `json:"model"`
	Messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
	Stream        bool `json:"stream"`
	StreamOptions *struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options"`
	Language string          `json:"language"`
	AudioURL json.RawMessage `json:"audio_url"`
}

type asrContentPart struct {
	Type       string          `json:"type"`
	Text       string          `json:"text"`
	InputAudio json.RawMessage `json:"input_audio"`
	AudioURL   json.RawMessage `json:"audio_url"`
}

// parseASRChatRequest accepts a normal OpenAI chat-completions request whose
// user content contains either the standard input_audio part or an audio_url
// part (the latter also accepts a top-level request.audio_url shorthand).
func parseASRChatRequest(raw []byte) (*asrChatInput, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("request body must be a JSON object")
	}
	var envelope asrChatRequestEnvelope
	if err := json.Unmarshal(trimmed, &envelope); err != nil {
		return nil, fmt.Errorf("invalid JSON request body")
	}
	out := &asrChatInput{Model: strings.TrimSpace(envelope.Model), Language: strings.TrimSpace(envelope.Language)}
	if out.Model == "" {
		return nil, fmt.Errorf("model is required")
	}
	out.Stream = envelope.Stream
	out.IncludeUsage = envelope.StreamOptions != nil && envelope.StreamOptions.IncludeUsage
	audioParts := 0
	addAudio := func(src asrAudioSource) error {
		if audioParts > 0 {
			return fmt.Errorf("exactly one audio input is supported")
		}
		out.Audio = src
		audioParts++
		return nil
	}
	for _, message := range envelope.Messages {
		content := bytes.TrimSpace(message.Content)
		if len(content) == 0 || bytes.Equal(content, []byte("null")) {
			continue
		}
		switch content[0] {
		case '"':
			// Plain text messages are valid context, but ASR needs an audio part.
			continue
		case '[':
			var parts []json.RawMessage
			if err := json.Unmarshal(content, &parts); err != nil {
				return nil, fmt.Errorf("invalid message content array")
			}
			for _, partRaw := range parts {
				var part asrContentPart
				if err := json.Unmarshal(partRaw, &part); err != nil {
					return nil, fmt.Errorf("invalid message content part")
				}
				switch strings.ToLower(strings.TrimSpace(part.Type)) {
				case "text":
					continue
				case "input_audio":
					src, err := parseASRInputAudio(part.InputAudio, part.AudioURL)
					if err != nil {
						return nil, err
					}
					if err := addAudio(src); err != nil {
						return nil, err
					}
				case "audio_url":
					src, err := parseASRAudioURLValue(part.AudioURL)
					if err != nil {
						return nil, err
					}
					if err := addAudio(src); err != nil {
						return nil, err
					}
				}
			}
		default:
			return nil, fmt.Errorf("message content must be a string or an array")
		}
	}
	if len(bytes.TrimSpace(envelope.AudioURL)) > 0 && !bytes.Equal(bytes.TrimSpace(envelope.AudioURL), []byte("null")) {
		src, err := parseASRAudioURLValue(envelope.AudioURL)
		if err != nil {
			return nil, err
		}
		if err := addAudio(src); err != nil {
			return nil, err
		}
	}
	if audioParts == 0 {
		return nil, fmt.Errorf("an input_audio or audio_url audio input is required")
	}
	return out, nil
}

func parseASRInputAudio(raw, fallbackAudioURL json.RawMessage) (asrAudioSource, error) {
	var out asrAudioSource
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		if len(bytes.TrimSpace(fallbackAudioURL)) > 0 {
			return parseASRAudioURLValue(fallbackAudioURL)
		}
		return out, fmt.Errorf("input_audio is required")
	}
	var obj struct {
		Data     string          `json:"data"`
		Format   string          `json:"format"`
		URL      string          `json:"url"`
		AudioURL json.RawMessage `json:"audio_url"`
	}
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return out, fmt.Errorf("input_audio must be an object")
	}
	out.Format = strings.TrimSpace(obj.Format)
	dataString := strings.TrimSpace(obj.Data)
	urlString := strings.TrimSpace(obj.URL)
	if urlString == "" && len(bytes.TrimSpace(obj.AudioURL)) > 0 {
		nested, err := parseASRAudioURLValue(obj.AudioURL)
		if err != nil {
			return out, err
		}
		if out.Format == "" {
			out.Format = nested.Format
		}
		urlString = nested.URL
		if len(nested.Data) > 0 {
			dataString = ""
			out.Data = nested.Data
		}
	}
	if dataString != "" && urlString != "" {
		return out, fmt.Errorf("input_audio.data and input_audio.url are mutually exclusive")
	}
	if dataString != "" {
		data, formatHint, err := decodeASRBase64OrDataURL(dataString)
		if err != nil {
			return out, err
		}
		out.Data = data
		if out.Format == "" {
			out.Format = formatHint
		}
	}
	if urlString != "" {
		out.URL = urlString
	}
	if len(out.Data) == 0 && out.URL == "" {
		return out, fmt.Errorf("input_audio.data or input_audio.url is required")
	}
	return out, nil
}

func parseASRAudioURLValue(raw json.RawMessage) (asrAudioSource, error) {
	var out asrAudioSource
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return out, fmt.Errorf("audio_url is required")
	}
	switch trimmed[0] {
	case '"':
		if err := json.Unmarshal(trimmed, &out.URL); err != nil {
			return out, fmt.Errorf("audio_url must be a URL string")
		}
	case '{':
		var obj struct {
			URL    string `json:"url"`
			Format string `json:"format"`
		}
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return out, fmt.Errorf("invalid audio_url object")
		}
		out.URL = obj.URL
		out.Format = strings.TrimSpace(obj.Format)
	default:
		return out, fmt.Errorf("audio_url must be a URL string or object")
	}
	out.URL = strings.TrimSpace(out.URL)
	if out.URL == "" {
		return out, fmt.Errorf("audio_url.url is required")
	}
	return out, nil
}

func decodeASRBase64OrDataURL(value string) ([]byte, string, error) {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(strings.ToLower(value), "data:") {
		return decodeASRDataURL(value)
	}
	data, err := decodeASRBase64(value)
	if err != nil {
		return nil, "", fmt.Errorf("input_audio.data is not valid base64")
	}
	return data, "", nil
}

func decodeASRBase64(value string) ([]byte, error) {
	clean := strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\n', '\r', '\t':
			return -1
		default:
			return r
		}
	}, value)
	if clean == "" {
		return nil, fmt.Errorf("empty base64")
	}
	if data, err := base64.StdEncoding.DecodeString(clean); err == nil {
		return data, nil
	}
	return base64.RawStdEncoding.DecodeString(clean)
}

func decodeASRDataURL(value string) ([]byte, string, error) {
	comma := strings.IndexByte(value, ',')
	if comma < 0 {
		return nil, "", fmt.Errorf("audio data URL is invalid")
	}
	header := value[len("data:"):comma]
	body := value[comma+1:]
	parts := strings.Split(header, ";")
	format := ""
	if len(parts) > 0 {
		format = normalizeASRFormat(parts[0])
	}
	isBase64 := false
	for _, part := range parts[1:] {
		if strings.EqualFold(strings.TrimSpace(part), "base64") {
			isBase64 = true
		}
	}
	if !isBase64 {
		return nil, "", fmt.Errorf("audio data URL must be base64 encoded")
	}
	data, err := decodeASRBase64(body)
	if err != nil {
		return nil, "", fmt.Errorf("audio data URL is not valid base64")
	}
	return data, format, nil
}

func normalizeASRFormat(value string) string {
	v := strings.ToLower(strings.TrimSpace(value))
	if index := strings.IndexByte(v, ';'); index >= 0 {
		v = strings.TrimSpace(v[:index])
	}
	v = strings.TrimPrefix(v, "audio/")
	v = strings.TrimPrefix(v, "x-")
	switch v {
	case "wav", "wave", "vnd.wave":
		return "wav"
	case "mp3", "mpeg":
		return "mp3"
	case "ogg":
		return "ogg"
	case "pcm", "l16":
		return "pcm"
	default:
		return ""
	}
}

func inferASRFormatFromBytes(data []byte) string {
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WAVE" {
		return "wav"
	}
	if len(data) >= 4 && string(data[:4]) == "OggS" {
		return "ogg"
	}
	if len(data) >= 3 && string(data[:3]) == "ID3" {
		return "mp3"
	}
	if len(data) >= 2 && data[0] == 0xff && data[1]&0xe0 == 0xe0 {
		return "mp3"
	}
	return ""
}

func asrFormatFromURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	ext := strings.ToLower(path.Ext(parsed.Path))
	switch ext {
	case ".wav", ".wave":
		return "wav"
	case ".mp3":
		return "mp3"
	case ".ogg", ".oga":
		return "ogg"
	case ".pcm":
		return "pcm"
	default:
		return ""
	}
}

func asrFormatFromContentType(contentType string) string {
	if mediaType, _, err := mime.ParseMediaType(contentType); err == nil {
		return normalizeASRFormat(mediaType)
	}
	return normalizeASRFormat(contentType)
}

func canonicalASRFormat(rawFormat, hint string, data []byte) (string, error) {
	rawFormat = strings.TrimSpace(rawFormat)
	format := normalizeASRFormat(rawFormat)
	if rawFormat != "" && format == "" {
		return "", fmt.Errorf("unsupported audio format %q; use wav, mp3, ogg or pcm", rawFormat)
	}
	if format == "" {
		format = normalizeASRFormat(hint)
	}
	if format == "" {
		format = inferASRFormatFromBytes(data)
	}
	if format == "" {
		return "", fmt.Errorf("audio format is required (wav, mp3, ogg or pcm)")
	}
	return format, nil
}

func (h *ASRHandler) loadASRAudio(ctx context.Context, src asrAudioSource) ([]byte, string, error) {
	if len(src.Data) > 0 {
		format, err := canonicalASRFormat(src.Format, "", src.Data)
		if err != nil {
			return nil, "", err
		}
		return src.Data, format, nil
	}
	rawURL := strings.TrimSpace(src.URL)
	if rawURL == "" {
		return nil, "", fmt.Errorf("audio input is empty")
	}
	if strings.HasPrefix(strings.ToLower(rawURL), "data:") {
		data, formatHint, err := decodeASRDataURL(rawURL)
		if err != nil {
			return nil, "", err
		}
		if int64(len(data)) > h.cfg.MaxRequestBytes {
			return nil, "", fmt.Errorf("audio is too large")
		}
		format, err := canonicalASRFormat(src.Format, formatHint, data)
		if err != nil {
			return nil, "", err
		}
		return data, format, nil
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, "", fmt.Errorf("audio_url must be an http(s) URL or a base64 data URL")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", fmt.Errorf("invalid audio_url")
	}
	request.Header.Set("Accept", "audio/*")
	response, err := h.client.Do(request)
	if err != nil {
		h.log.Warn("seedasr audio_url download failed", zap.String("url_host", parsed.Host), zap.Error(err))
		return nil, "", fmt.Errorf("failed to download audio_url")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		h.log.Warn("seedasr audio_url returned non-2xx", zap.Int("status", response.StatusCode), zap.String("url_host", parsed.Host))
		return nil, "", fmt.Errorf("audio_url returned HTTP %d", response.StatusCode)
	}
	if response.ContentLength > 0 && response.ContentLength > h.cfg.MaxRequestBytes {
		return nil, "", fmt.Errorf("audio is too large")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, h.cfg.MaxRequestBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("failed to read audio_url")
	}
	if int64(len(data)) > h.cfg.MaxRequestBytes {
		return nil, "", fmt.Errorf("audio is too large")
	}
	format, err := canonicalASRFormat(src.Format, func() string {
		if format := asrFormatFromURL(rawURL); format != "" {
			return format
		}
		return asrFormatFromContentType(response.Header.Get("Content-Type"))
	}(), data)
	if err != nil {
		return nil, "", err
	}
	return data, format, nil
}

type asrTranscript struct {
	Text       string
	DurationMs int64
	LogID      string
	Utterances []volcASRUtterance
}

func (t *asrTranscript) merge(payload *volcASRResultPayload) {
	if payload == nil {
		return
	}
	if strings.TrimSpace(payload.Result.Text) != "" {
		t.Text = payload.Result.Text
	}
	if payload.AudioInfo.Duration > 0 {
		t.DurationMs = payload.AudioInfo.Duration
	}
	if logID := strings.TrimSpace(payload.Result.Additions.LogID); logID != "" {
		t.LogID = logID
	}
	if len(payload.Result.Utterances) > 0 {
		t.Utterances = payload.Result.Utterances
	}
}

func asrWireError(response *volcASRWireResponse) error {
	if response == nil {
		return fmt.Errorf("empty asr response")
	}
	if response.Code != 0 {
		message := ""
		if response.Payload != nil {
			message = strings.TrimSpace(response.Payload.Error)
			if message == "" {
				message = strings.TrimSpace(response.Payload.Message)
			}
		}
		if message == "" {
			return fmt.Errorf("volc asr failed with code %d", response.Code)
		}
		return fmt.Errorf("volc asr failed with code %d: %s", response.Code, message)
	}
	if response.Payload != nil {
		if message := strings.TrimSpace(response.Payload.Error); message != "" {
			return fmt.Errorf("volc asr returned an error: %s", message)
		}
	}
	return nil
}

// recognizeVolcASR performs the one-sentence ASR WebSocket exchange. It sends
// the initial JSON request, waits for the acknowledgement, sends the whole
// audio as 200 ms binary frames (the last one with a negative sequence), and
// consumes responses until the final package arrives.
func recognizeVolcASR(ctx context.Context, endpoint, apiKey, resourceID, requestID string, payload volcASRRequestPayload, audio []byte) (*asrTranscript, error) {
	if len(audio) == 0 {
		return nil, fmt.Errorf("audio is empty")
	}
	headers := http.Header{}
	headers.Set("X-Api-Key", apiKey)
	headers.Set("X-Api-Resource-Id", resourceID)
	headers.Set("X-Api-Request-Id", requestID)
	headers.Set("X-Api-Connect-Id", requestID)
	headers.Set("X-Api-Sequence", "-1")

	dialer := *websocket.DefaultDialer
	dialer.HandshakeTimeout = 15 * time.Second
	conn, response, err := dialer.DialContext(ctx, endpoint, headers)
	if err != nil {
		detail := ""
		if response != nil {
			detail = fmt.Sprintf(" (HTTP %d)", response.StatusCode)
			if response.Body != nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
				_ = response.Body.Close()
			}
		}
		return nil, fmt.Errorf("volc asr websocket dial failed%s: %w", detail, err)
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetReadDeadline(deadline)
		_ = conn.SetWriteDeadline(deadline)
	}
	conn.SetReadLimit(64 << 20)

	full, err := buildASRFullRequest(1, payload)
	if err != nil {
		return nil, err
	}
	if err := conn.WriteMessage(websocket.BinaryMessage, full); err != nil {
		return nil, fmt.Errorf("send asr initialization: %w", err)
	}
	readResponse := func() (*volcASRWireResponse, error) {
		_, msg, err := conn.ReadMessage()
		if err != nil {
			return nil, err
		}
		parsed, err := parseASRWireResponse(msg)
		if err != nil {
			return nil, err
		}
		if err := asrWireError(parsed); err != nil {
			return nil, err
		}
		return parsed, nil
	}

	first, err := readResponse()
	if err != nil {
		return nil, fmt.Errorf("read asr initialization response: %w", err)
	}
	transcript := &asrTranscript{}
	transcript.merge(first.Payload)
	if first.IsLastPackage {
		return transcript, nil
	}

	audioCount := (len(audio) + asrAudioFrameBytes - 1) / asrAudioFrameBytes
	sendErr := make(chan error, 1)
	go func() {
		for index := 0; index < audioCount; index++ {
			start := index * asrAudioFrameBytes
			end := start + asrAudioFrameBytes
			if end > len(audio) {
				end = len(audio)
			}
			frame, err := buildASRAudioFrame(int32(index+2), index == audioCount-1, audio[start:end])
			if err != nil {
				sendErr <- err
				return
			}
			if err := conn.WriteMessage(websocket.BinaryMessage, frame); err != nil {
				sendErr <- err
				return
			}
		}
		sendErr <- nil
	}()

	for {
		reply, err := readResponse()
		if err != nil {
			select {
			case send := <-sendErr:
				if send != nil {
					return nil, fmt.Errorf("asr websocket: read=%v send=%v", err, send)
				}
			default:
			}
			return nil, fmt.Errorf("read asr response: %w", err)
		}
		transcript.merge(reply.Payload)
		if reply.IsLastPackage {
			return transcript, nil
		}
	}
}

func (h *ASRHandler) chat(c *gin.Context) {
	contentType := strings.ToLower(strings.TrimSpace(c.GetHeader("Content-Type")))
	if contentType != "" && !strings.HasPrefix(contentType, "application/json") {
		h.writeChatError(c, http.StatusUnsupportedMediaType, "invalid_request_error", "unsupported_media_type",
			"JSON body required")
		return
	}
	raw, err := readLimited(http.MaxBytesReader(c.Writer, c.Request.Body, h.cfg.MaxRequestBytes), h.cfg.MaxRequestBytes)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			h.writeChatError(c, http.StatusRequestEntityTooLarge, "invalid_request_error", "request_too_large", "request body is too large")
			return
		}
		h.writeChatError(c, http.StatusBadRequest, "invalid_request_error", "invalid_request", "failed to read request body")
		return
	}
	input, err := parseASRChatRequest(raw)
	if err != nil {
		h.writeChatError(c, http.StatusBadRequest, "invalid_request_error", "invalid_request", err.Error())
		return
	}

	inboundKey := ttsInboundKey(c)
	var billingKey, credentialSource string
	if h.billing != nil {
		if configured := strings.TrimSpace(h.cfg.Billing.APIKey); configured != "" {
			billingKey, credentialSource = configured, CredentialSourceConfig
		} else {
			if inboundKey == "" {
				h.writeChatError(c, http.StatusUnauthorized, "authentication_error", "unauthorized",
					"X-Api-Key or Authorization bearer token is required for billing")
				return
			}
			preflightCtx, cancel := context.WithTimeout(c.Request.Context(), h.cfg.Billing.RequestTimeout)
			err := h.billing.validateCredential(preflightCtx, inboundKey)
			cancel()
			if err != nil {
				if errors.Is(err, errSub2APIAuth) {
					h.log.Warn("seedasr billing credential rejected", zap.Error(err))
					h.writeChatError(c, http.StatusUnauthorized, "authentication_error", "authentication_error",
						"sub2api rejected the API key")
					return
				}
				h.log.Warn("seedasr billing preflight failed", zap.Error(err))
				h.writeChatError(c, http.StatusBadGateway, "api_error", "billing_unavailable", "seedasr billing preflight failed")
				return
			}
			billingKey, credentialSource = inboundKey, CredentialSourceRequest
		}
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), h.cfg.RequestTimeout)
	defer cancel()
	audio, format, err := h.loadASRAudio(ctx, input.Audio)
	if err != nil {
		h.writeChatError(c, http.StatusBadRequest, "invalid_request_error", "invalid_audio", err.Error())
		return
	}
	payload := volcASRRequestPayload{
		Audio: volcASRRequestAudio{
			Format:   format,
			Rate:     16000,
			Bits:     16,
			Channel:  1,
			Language: input.Language,
		},
		Request: volcASRRequestOptions{
			ModelName:      asrUpstreamModelName,
			EnableITN:      true,
			EnablePUNC:     true,
			EnableDDC:      true,
			ShowUtterances: true,
			ResultType:     "full",
		},
	}
	requestID := uuid.NewString()
	started := time.Now()
	transcript, err := recognizeVolcASR(ctx, h.wsURL, h.cfg.APIKey, h.cfg.ResourceID, requestID, payload, audio)
	if err != nil {
		h.log.Warn("seedasr recognition failed",
			zap.String("request_id", requestID),
			zap.String("model", input.Model),
			zap.String("resource_id", h.cfg.ResourceID),
			zap.String("format", format),
			zap.Int("audio_bytes", len(audio)),
			zap.Duration("elapsed", time.Since(started)),
			zap.Error(err))
		h.writeChatError(c, http.StatusBadGateway, "api_error", "asr_upstream_error",
			"seedasr upstream request failed")
		return
	}
	if transcript == nil {
		transcript = &asrTranscript{}
	}
	if h.billing != nil {
		h.recordCompletedRecognition(requestID, input.Model, format, transcript, billingKey, credentialSource, time.Since(started))
	}
	completionID := "chatcmpl-" + strings.ReplaceAll(uuid.NewString(), "-", "")
	created := started.Unix()
	if input.Stream {
		h.writeASRStream(c, completionID, input.Model, transcript.Text, transcript.DurationMs, created, input.IncludeUsage)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"id":      completionID,
		"object":  "chat.completion",
		"created": created,
		"model":   input.Model,
		"choices": []gin.H{{
			"index":         0,
			"message":       gin.H{"role": "assistant", "content": transcript.Text},
			"logprobs":      nil,
			"finish_reason": "stop",
		}},
		"usage": asrUsage(transcript.DurationMs),
	})
}

func asrUsage(tokens int64) gin.H {
	return gin.H{
		"prompt_tokens":     0,
		"completion_tokens": tokens,
		"total_tokens":      tokens,
	}
}

func (h *ASRHandler) writeASRStream(c *gin.Context, id, model, text string, tokens, created int64, includeUsage bool) {
	c.Header("Content-Type", "text/event-stream; charset=utf-8")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Status(http.StatusOK)
	flusher, _ := c.Writer.(http.Flusher)
	write := func(data any) {
		raw, _ := json.Marshal(data)
		_, _ = c.Writer.Write([]byte("data: "))
		_, _ = c.Writer.Write(raw)
		_, _ = c.Writer.Write([]byte("\n\n"))
		if flusher != nil {
			flusher.Flush()
		}
	}
	write(gin.H{
		"id":      id,
		"object":  "chat.completion.chunk",
		"created": created,
		"model":   model,
		"choices": []gin.H{{
			"index":         0,
			"delta":         gin.H{"role": "assistant", "content": text},
			"logprobs":      nil,
			"finish_reason": nil,
		}},
	})
	write(gin.H{
		"id":      id,
		"object":  "chat.completion.chunk",
		"created": created,
		"model":   model,
		"choices": []gin.H{{
			"index":         0,
			"delta":         gin.H{},
			"logprobs":      nil,
			"finish_reason": "stop",
		}},
	})
	if includeUsage {
		write(gin.H{
			"id":      id,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   model,
			"choices": []gin.H{},
			"usage":   asrUsage(tokens),
		})
	}
	_, _ = c.Writer.Write([]byte("data: [DONE]\n\n"))
	if flusher != nil {
		flusher.Flush()
	}
}

func (h *ASRHandler) taskID(requestID string) string {
	sum := sha256.Sum256([]byte(h.cfg.Prefix + "\x00" + requestID))
	return asrBillingTaskPrefix + hex.EncodeToString(sum[:16])
}

func (h *ASRHandler) recordCompletedRecognition(
	requestID, clientModel, format string,
	transcript *asrTranscript,
	billingKey, credentialSource string,
	elapsed time.Duration,
) {
	if h.billing == nil {
		h.log.Info("seedasr recognition completed",
			zap.String("request_id", requestID),
			zap.String("log_id", transcript.LogID),
			zap.String("model", clientModel),
			zap.String("resource_id", h.cfg.ResourceID),
			zap.String("format", format),
			zap.Int64("duration_ms", transcript.DurationMs),
			zap.Int("utterances", len(transcript.Utterances)),
			zap.Bool("billing", false),
			zap.Duration("elapsed", elapsed))
		return
	}
	if transcript.DurationMs <= 0 {
		h.log.Warn("seedasr upstream response has no positive audio duration; billing skipped",
			zap.String("request_id", requestID), zap.String("log_id", transcript.LogID),
			zap.String("model", clientModel))
		return
	}
	billingModel := strings.TrimSpace(h.cfg.Billing.Model)
	if billingModel == "" {
		h.log.Error("seedasr billing model alias missing", zap.String("request_id", requestID))
		return
	}
	now := time.Now().Unix()
	task := &BillingTask{
		ID:               h.taskID(requestID),
		UpstreamID:       requestID,
		Model:            clientModel,
		UpstreamModel:    h.cfg.ResourceID,
		Tier:             asrBillingTier,
		BillingModel:     billingModel,
		DurationMs:       transcript.DurationMs,
		BilledTokens:     transcript.DurationMs,
		GatewayPrefix:    h.cfg.Prefix,
		CredentialSource: credentialSource,
		Status:           BillingStatusPending,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := h.store.Put(task); err != nil {
		h.log.Error("seedasr billing task persist failed",
			zap.String("request_id", requestID), zap.Error(err))
		return
	}
	if credentialSource == CredentialSourceRequest && billingKey != "" {
		h.pendingKey.Store(task.ID, billingKey)
	}
	h.log.Info("seedasr recognition completed",
		zap.String("request_id", requestID),
		zap.String("log_id", transcript.LogID),
		zap.String("billing_task_id", task.ID),
		zap.String("model", clientModel),
		zap.String("resource_id", h.cfg.ResourceID),
		zap.String("tier", asrBillingTier),
		zap.String("billing_model", billingModel),
		zap.Int64("duration_ms", transcript.DurationMs),
		zap.Int64("billed_tokens", task.billingTokens()),
		zap.Int("utterances", len(transcript.Utterances)),
		zap.Duration("elapsed", elapsed))
	h.settleTask(task, billingKey)
}

func (h *ASRHandler) settleTask(task *BillingTask, key string) bool {
	if h == nil || h.billing == nil || task == nil || key == "" {
		return false
	}
	h.settleMu.Lock()
	defer h.settleMu.Unlock()
	current, found, err := h.store.Get(task.ID)
	if err != nil {
		h.log.Warn("seedasr billing task load failed", zap.String("billing_task_id", task.ID), zap.Error(err))
		return false
	}
	if !found {
		return false
	}
	if current.Status == BillingStatusSettled {
		h.pendingKey.Delete(task.ID)
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*h.cfg.Billing.RequestTimeout+time.Second)
	defer cancel()
	if err := h.billing.settle(ctx, key, current); err != nil {
		message := truncateString(err.Error(), 512)
		_, _ = h.store.Update(task.ID, func(stored *BillingTask) {
			stored.Attempts++
			stored.LastError = message
		})
		h.log.Warn("seedasr billing settlement failed",
			zap.String("billing_task_id", task.ID),
			zap.String("upstream_id", task.UpstreamID),
			zap.String("tier", task.Tier),
			zap.String("billing_model", task.BillingModel),
			zap.Int64("billed_tokens", task.billingTokens()),
			zap.Int("attempt", current.Attempts+1),
			zap.Error(err))
		return false
	}
	now := time.Now().Unix()
	_, _ = h.store.Update(task.ID, func(stored *BillingTask) {
		stored.Attempts++
		stored.LastError = ""
		stored.Status = BillingStatusSettled
		stored.SettledAt = now
	})
	h.pendingKey.Delete(task.ID)
	h.log.Info("seedasr billing settled",
		zap.String("billing_task_id", task.ID),
		zap.String("upstream_id", task.UpstreamID),
		zap.String("tier", task.Tier),
		zap.String("billing_model", task.BillingModel),
		zap.Int64("billed_tokens", task.billingTokens()),
		zap.Int("attempt", current.Attempts+1))
	return true
}

func (h *ASRHandler) retryLoop() {
	defer h.wg.Done()
	h.retryPending()
	ticker := time.NewTicker(h.cfg.Billing.RetryInterval)
	defer ticker.Stop()
	for {
		select {
		case <-h.stop:
			return
		case <-ticker.C:
			h.retryPending()
		}
	}
}

func (h *ASRHandler) retryPending() {
	if h.billing == nil {
		return
	}
	h.store.sweep()
	tasks, err := h.store.ListPending()
	if err != nil {
		h.log.Warn("seedasr billing pending scan failed", zap.Error(err))
		return
	}
	fixedKey := strings.TrimSpace(h.cfg.Billing.APIKey)
	for _, task := range tasks {
		if !taskOwnedBy(task, h.cfg.Prefix) || task.Tier != asrBillingTier {
			continue
		}
		var key string
		if task.CredentialSource == CredentialSourceConfig {
			key = fixedKey
		} else if value, ok := h.pendingKey.Load(task.ID); ok {
			key, _ = value.(string)
		}
		if strings.TrimSpace(key) == "" {
			continue
		}
		h.settleTask(task, key)
	}
}

func (h *ASRHandler) stubCreate(c *gin.Context) {
	if !h.stubAuthorized(c) {
		h.writeStubError(c, http.StatusUnauthorized, "unauthorized", "invalid stub api key")
		return
	}
	raw, err := readLimited(http.MaxBytesReader(c.Writer, c.Request.Body, maxStubBody), maxStubBody)
	if err != nil {
		h.writeStubError(c, http.StatusBadRequest, "invalid_request_error", "invalid request body")
		return
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		h.writeStubError(c, http.StatusBadRequest, "invalid_request_error", "request body must be a JSON object")
		return
	}
	var taskID string
	if value, ok := body[billingMarker]; ok {
		_ = json.Unmarshal(value, &taskID)
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		h.writeStubError(c, http.StatusBadRequest, "invalid_request_error", "billing task id is required")
		return
	}
	if _, found, err := h.store.Get(taskID); err != nil || !found {
		h.writeStubError(c, http.StatusNotFound, "task_not_found", "seedasr billing task not found")
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": taskID})
}

func (h *ASRHandler) stubGet(c *gin.Context, id string) {
	if !h.stubAuthorized(c) {
		h.writeStubError(c, http.StatusUnauthorized, "unauthorized", "invalid stub api key")
		return
	}
	task, found, err := h.store.Get(id)
	if err != nil {
		h.writeStubError(c, http.StatusInternalServerError, "internal_error", "failed to load billing task")
		return
	}
	if !found {
		h.writeStubError(c, http.StatusNotFound, "task_not_found", "seedasr billing task not found")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"id":     task.ID,
		"model":  task.BillingModel,
		"status": "succeeded",
		"usage":  gin.H{"completion_tokens": task.billingTokens()},
	})
}

func (h *ASRHandler) stubAuthorized(c *gin.Context) bool {
	token := bearerFromHeader(c.GetHeader("Authorization"))
	if token == "" {
		return false
	}
	expected := strings.TrimSpace(h.cfg.Billing.StubAPIKey)
	if expected == "" {
		return true
	}
	return token == expected
}

func (h *ASRHandler) writeStubError(c *gin.Context, status int, code, message string) {
	c.JSON(status, gin.H{"error": gin.H{"code": code, "message": message}})
}
