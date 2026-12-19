package audio

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

const (
	// TTSProtocol selects the Doubao Seed TTS 3.0 adapter.
	TTSProtocol = "seedtts"

	defaultTTSBaseURL  = "https://voice.cn-beijing.volces.com/api/v3"
	defaultTTSModelID  = "doubao-seed-tts-3.0"
	defaultTTSMaxBody  = 2 << 20
	defaultTTSTimeout  = 600 * time.Second
	maxTTSErrorBody    = 1 << 20
	maxTTSLineBytes    = 4 << 20
	ttsBillingTier     = "tts"
	ttsBillingTaskPref = "st_"
)

// ttsStreamingPathBases are accepted inbound prefixes below the gateway mount.
var ttsStreamingPathBases = []string{"/api/v3", "/v3", ""}

// TTSConfig is the runtime configuration of one seedtts gateway adapter.
type TTSConfig struct {
	Prefix string
	// Upstream is the Doubao Speech API base, default
	// https://voice.cn-beijing.volces.com/api/v3.
	Upstream string
	// APIKey is the Doubao Speech console API key sent upstream as X-Api-Key.
	APIKey          string
	RequestTimeout  time.Duration
	MaxRequestBytes int64
	Store           *Store
	StorePath       string
	TaskTTL         time.Duration
	Billing         *TTSBillingConfig
}

// TTSBillingConfig enables character-billed settlement through sub2api's
// Seedance task protocol. SeedTTS has one fixed billing model alias.
type TTSBillingConfig struct {
	Sub2APIURL     string
	APIKey         string
	StubAPIKey     string
	Model          string
	RequestTimeout time.Duration
	RetryInterval  time.Duration
}

// TTSHandler is the SeedTTS adapter for one gateway. It forwards the Doubao
// Speech streaming TTS endpoint, relays the JSONL stream, and records one
// billing task per completed stream. Character counts come from the request
// text/ssml because the upstream response carries no usage field.
type TTSHandler struct {
	cfg       TTSConfig
	store     *Store
	ownsStore bool
	client    *http.Client
	billing   *billingClient
	log       *zap.Logger

	stop     chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup

	settleMu   sync.Mutex
	pendingKey sync.Map
}

// NewTTSAdapter builds the seedtts adapter.
func NewTTSAdapter(cfg TTSConfig, logger *zap.Logger) (Adapter, error) {
	return newTTSHandler(cfg, logger)
}

func newTTSHandler(cfg TTSConfig, logger *zap.Logger) (*TTSHandler, error) {
	if logger == nil {
		logger = zap.NewNop()
	}
	if strings.TrimSpace(cfg.Prefix) == "" {
		return nil, fmt.Errorf("tts gateway path is required")
	}
	cfg.Prefix = normalizePrefix(cfg.Prefix)
	cfg.APIKey = strings.TrimSpace(cfg.APIKey)
	if cfg.APIKey == "" {
		return nil, fmt.Errorf("tts.api_key is required (Doubao Speech console API key)")
	}
	if strings.TrimSpace(cfg.Upstream) == "" {
		cfg.Upstream = defaultTTSBaseURL
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = defaultTTSTimeout
	}
	if cfg.MaxRequestBytes <= 0 {
		cfg.MaxRequestBytes = defaultTTSMaxBody
	}
	if cfg.TaskTTL <= 0 {
		cfg.TaskTTL = 72 * time.Hour
	}
	if cfg.StorePath == "" {
		cfg.StorePath = "./data/audio_tasks.db"
	}

	var billing *billingClient
	var billingCfg *TTSBillingConfig
	if cfg.Billing != nil {
		copied := *cfg.Billing
		copied.Sub2APIURL = strings.TrimSpace(copied.Sub2APIURL)
		copied.Model = strings.TrimSpace(copied.Model)
		if copied.Sub2APIURL == "" {
			return nil, fmt.Errorf("tts billing requires billing.sub2api_url")
		}
		if copied.Model == "" {
			return nil, fmt.Errorf("tts billing requires billing.model (sub2api billing model alias)")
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
			logger.Warn("tts billing stub accepts any bearer token because tts.billing.stub_api_key is empty",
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

	h := &TTSHandler{
		cfg:       cfg,
		store:     store,
		ownsStore: ownsStore,
		billing:   billing,
		log:       logger,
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

func (h *TTSHandler) Close() error {
	if h.stop != nil {
		h.stopOnce.Do(func() { close(h.stop) })
		h.wg.Wait()
	}
	if !h.ownsStore {
		return nil
	}
	return h.store.Close()
}

func (h *TTSHandler) Register(engine *gin.Engine) {
	pattern := h.cfg.Prefix + "/*path"
	if h.cfg.Prefix == "" {
		pattern = "/*path"
	}
	engine.Any(pattern, h.Handle)
}

// Handle mounts:
//   - POST <prefix>/api/v3/text-to-speech/{voice_id}/streaming
//   - POST/GET <prefix>/stub/api/v3/contents/generations/tasks...
func (h *TTSHandler) Handle(c *gin.Context) {
	path := c.Param("path")
	if path == "" {
		path = "/"
	}
	method := c.Request.Method
	if method == http.MethodPost {
		if voiceID := parseTTSStreamingPath(path); voiceID != "" {
			h.stream(c, voiceID)
			return
		}
	}
	switch {
	case h.billing != nil && method == http.MethodPost && path == stubTasksPath:
		h.stubCreate(c)
	case h.billing != nil && method == http.MethodGet && strings.HasPrefix(path, stubTasksPath+"/"):
		rest := strings.TrimPrefix(path, stubTasksPath+"/")
		if rest == "" || strings.Contains(rest, "/") {
			h.writeError(c, http.StatusNotFound, "not_found", "unsupported seedtts endpoint")
			return
		}
		h.stubGet(c, decodePathParam(rest))
	default:
		h.writeError(c, http.StatusNotFound, "not_found", "unsupported seedtts endpoint")
	}
}

// parseTTSStreamingPath returns the decoded voice_id or an empty string.
func parseTTSStreamingPath(path string) string {
	for _, base := range ttsStreamingPathBases {
		prefix := base + "/text-to-speech/"
		if !strings.HasPrefix(path, prefix) || !strings.HasSuffix(path, "/streaming") {
			continue
		}
		voiceID := strings.TrimSuffix(strings.TrimPrefix(path, prefix), "/streaming")
		if voiceID == "" || strings.Contains(voiceID, "/") {
			return ""
		}
		return decodePathParam(voiceID)
	}
	return ""
}

// buildTTSStreamingURL resolves the gateway upstream base to the native
// Doubao Speech streaming TTS endpoint.
func buildTTSStreamingURL(upstream, voiceID string) string {
	base := strings.TrimRight(strings.TrimSpace(upstream), "/")
	if base == "" {
		base = defaultTTSBaseURL
	}
	if strings.HasSuffix(base, "/streaming") {
		return base
	}
	suffix := "/text-to-speech/" + url.PathEscape(voiceID) + "/streaming"
	switch {
	case strings.HasSuffix(base, "/api/v3"), strings.HasSuffix(base, "/v3"):
		return base + suffix
	case strings.HasSuffix(base, "/api"):
		return base + "/v3" + suffix
	default:
		return base + "/api/v3" + suffix
	}
}

type ttsRequestBody struct {
	Text    *string `json:"text"`
	SSML    *string `json:"ssml"`
	ModelID string  `json:"model_id"`
}

func parseTTSRequestBody(raw []byte) (ttsRequestBody, int64, error) {
	var body ttsRequestBody
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return body, 0, fmt.Errorf("request body must be a JSON object")
	}
	if err := json.Unmarshal(trimmed, &body); err != nil {
		return body, 0, fmt.Errorf("invalid JSON request body")
	}
	text := ""
	if body.Text != nil {
		text = *body.Text
	}
	ssml := ""
	if body.SSML != nil {
		ssml = *body.SSML
	}
	if text != "" && ssml != "" {
		return body, 0, fmt.Errorf("text and ssml are mutually exclusive")
	}
	content := text
	if content == "" {
		content = ssml
	}
	if content == "" {
		return body, 0, fmt.Errorf("text or ssml is required")
	}
	if model := strings.TrimSpace(body.ModelID); model != "" && model != defaultTTSModelID {
		return body, 0, fmt.Errorf("model_id %q is not supported; use %s", model, defaultTTSModelID)
	}
	chars := countBillableTTSCharacters(content)
	if chars <= 0 {
		return body, 0, fmt.Errorf("text or ssml has no billable characters")
	}
	return body, chars, nil
}

// countBillableTTSCharacters follows Doubao Seed TTS 3.0 billing:
// Han characters (including Japanese kanji) count as 2 characters; all other
// Unicode code points (letters, kana, punctuation, symbols, spaces, newlines,
// and SSML/audio tags) count as 1 character.
func countBillableTTSCharacters(content string) int64 {
	var count int64
	for _, r := range content {
		if unicode.Is(unicode.Han, r) {
			count += 2
		} else {
			count++
		}
	}
	return count
}

func ttsInboundKey(c *gin.Context) string {
	if key := strings.TrimSpace(c.GetHeader("X-Api-Key")); key != "" {
		return key
	}
	return bearerFromHeader(c.GetHeader("Authorization"))
}

func (h *TTSHandler) stream(c *gin.Context, voiceID string) {
	contentType := strings.ToLower(strings.TrimSpace(c.GetHeader("Content-Type")))
	if contentType != "" && !strings.HasPrefix(contentType, "application/json") {
		h.writeError(c, http.StatusUnsupportedMediaType, "unsupported_media_type",
			"JSON body required; multipart is not supported")
		return
	}
	raw, err := readLimited(http.MaxBytesReader(c.Writer, c.Request.Body, h.cfg.MaxRequestBytes), h.cfg.MaxRequestBytes)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			h.writeError(c, http.StatusRequestEntityTooLarge, "request_too_large", "request body is too large")
			return
		}
		h.writeError(c, http.StatusBadRequest, "invalid_request_error", "failed to read request body")
		return
	}
	requestBody, chars, err := parseTTSRequestBody(raw)
	if err != nil {
		h.writeError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	modelID := strings.TrimSpace(requestBody.ModelID)
	if modelID == "" {
		modelID = defaultTTSModelID
	}

	inboundKey := ttsInboundKey(c)
	var (
		billingKey string
		credSource string
	)
	if h.billing != nil {
		if configured := strings.TrimSpace(h.cfg.Billing.APIKey); configured != "" {
			billingKey, credSource = configured, CredentialSourceConfig
		} else {
			if inboundKey == "" {
				h.writeError(c, http.StatusUnauthorized, "unauthorized",
					"X-Api-Key or Authorization bearer token is required for billing")
				return
			}
			preflightCtx, cancel := context.WithTimeout(c.Request.Context(), h.cfg.Billing.RequestTimeout)
			err := h.billing.validateCredential(preflightCtx, inboundKey)
			cancel()
			if err != nil {
				if errors.Is(err, errSub2APIAuth) {
					h.log.Warn("seedtts billing credential rejected", zap.Error(err))
					h.writeError(c, http.StatusUnauthorized, "authentication_error", "sub2api rejected the API key")
					return
				}
				h.log.Warn("seedtts billing preflight failed", zap.Error(err))
				h.writeError(c, http.StatusBadGateway, "billing_unavailable", "seedtts billing preflight failed")
				return
			}
			billingKey, credSource = inboundKey, CredentialSourceRequest
		}
	}

	target := buildTTSStreamingURL(h.cfg.Upstream, voiceID)
	upstreamRequest, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, target, bytes.NewReader(raw))
	if err != nil {
		h.writeError(c, http.StatusBadGateway, "upstream_error", "failed to build seedtts upstream request")
		return
	}
	upstreamRequest.Header.Set("Content-Type", "application/json")
	upstreamRequest.Header.Set("X-Api-Key", h.cfg.APIKey)
	if requestID := strings.TrimSpace(c.GetHeader("X-Request-Id")); requestID != "" {
		upstreamRequest.Header.Set("X-Request-Id", requestID)
	}

	started := time.Now()
	response, err := h.client.Do(upstreamRequest)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			h.log.Warn("seedtts upstream request canceled",
				zap.String("voice_id", voiceID), zap.String("model", modelID), zap.Error(err))
		} else {
			h.log.Warn("seedtts upstream request failed",
				zap.String("voice_id", voiceID), zap.String("model", modelID), zap.Error(err))
		}
		h.writeError(c, http.StatusBadGateway, "upstream_error", "seedtts upstream request failed")
		return
	}
	defer response.Body.Close()

	if response.StatusCode < 200 || response.StatusCode >= 300 {
		body, readErr := readLimited(response.Body, maxTTSErrorBody)
		if readErr != nil {
			h.log.Warn("seedtts upstream error body read failed", zap.Error(readErr))
			h.writeError(c, http.StatusBadGateway, "upstream_error", "failed to read seedtts upstream response")
			return
		}
		writeUpstreamResponse(c, response, body)
		return
	}

	upstreamType := strings.TrimSpace(response.Header.Get("Content-Type"))
	if upstreamType == "" {
		upstreamType = "text/plain; charset=utf-8"
	}
	c.Header("Content-Type", upstreamType)
	if requestID := response.Header.Get("X-Request-Id"); requestID != "" {
		c.Header("X-Request-Id", requestID)
	}
	c.Status(response.StatusCode)

	flusher, _ := c.Writer.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}
	accumulator := &ttsStreamAccumulator{}
	buf := make([]byte, 32*1024)
	var streamErr error
	for {
		n, readErr := response.Body.Read(buf)
		if n > 0 {
			accumulator.feed(buf[:n])
			if _, writeErr := c.Writer.Write(buf[:n]); writeErr != nil {
				streamErr = writeErr
				break
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				streamErr = readErr
			}
			break
		}
	}
	accumulator.finish()
	elapsed := time.Since(started)
	if streamErr != nil {
		h.log.Warn("seedtts stream interrupted; billing skipped",
			zap.String("voice_id", voiceID), zap.String("model", modelID),
			zap.Int64("billable_chars", chars), zap.Error(streamErr))
		return
	}
	if accumulator.errorSeen || !accumulator.finalSeen {
		h.log.Warn("seedtts upstream stream did not complete successfully; billing skipped",
			zap.String("voice_id", voiceID), zap.String("model", modelID),
			zap.Int64("billable_chars", chars),
			zap.Bool("final_seen", accumulator.finalSeen),
			zap.Bool("error_seen", accumulator.errorSeen))
		return
	}
	sessionID := strings.TrimSpace(accumulator.sessionID)
	if sessionID == "" {
		sessionID = randomTTSID()
	}
	h.recordCompletedStream(c, sessionID, modelID, voiceID, chars, billingKey, credSource, elapsed)
}

// ttsStreamAccumulator extracts session_id, final, and error events from the
// upstream JSONL stream without retaining audio payloads.
type ttsStreamAccumulator struct {
	line      []byte
	skipLine  bool
	sessionID string
	finalSeen bool
	errorSeen bool
}

type ttsStreamEvent struct {
	Event     string          `json:"event"`
	SessionID string          `json:"session_id"`
	IsFinal   bool            `json:"is_final"`
	Error     json.RawMessage `json:"error"`
}

func (a *ttsStreamAccumulator) feed(chunk []byte) {
	for len(chunk) > 0 {
		idx := bytes.IndexByte(chunk, '\n')
		if idx < 0 {
			a.appendLine(chunk)
			return
		}
		a.appendLine(chunk[:idx])
		a.endLine()
		chunk = chunk[idx+1:]
	}
}

func (a *ttsStreamAccumulator) appendLine(part []byte) {
	if a.skipLine || len(part) == 0 {
		return
	}
	if len(a.line)+len(part) > maxTTSLineBytes {
		a.skipLine = true
		a.line = nil
		return
	}
	a.line = append(a.line, part...)
}

func (a *ttsStreamAccumulator) endLine() {
	if !a.skipLine {
		a.handleLine(a.line)
	}
	if cap(a.line) > 64*1024 {
		a.line = nil
	} else {
		a.line = a.line[:0]
	}
	a.skipLine = false
}

func (a *ttsStreamAccumulator) finish() {
	if len(a.line) > 0 && !a.skipLine {
		a.handleLine(a.line)
	}
	a.line = nil
}

func (a *ttsStreamAccumulator) handleLine(line []byte) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return
	}
	var event ttsStreamEvent
	if json.Unmarshal(line, &event) != nil {
		return
	}
	switch event.Event {
	case "ready":
		if sessionID := strings.TrimSpace(event.SessionID); sessionID != "" {
			a.sessionID = sessionID
		}
	case "final":
		if event.IsFinal {
			a.finalSeen = true
		}
	case "error":
		a.errorSeen = true
	}
}

func randomTTSID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "tts_" + hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("tts_%d", time.Now().UnixNano())
}

func (h *TTSHandler) taskID(upstreamID string) string {
	sum := sha256.Sum256([]byte(h.cfg.Prefix + "\x00" + upstreamID))
	return ttsBillingTaskPref + hex.EncodeToString(sum[:16])
}

func (h *TTSHandler) recordCompletedStream(
	c *gin.Context,
	sessionID, modelID, voiceID string,
	chars int64,
	billingKey, credSource string,
	elapsed time.Duration,
) {
	if h.billing == nil {
		h.log.Info("seedtts generation completed",
			zap.String("session_id", sessionID),
			zap.String("voice_id", voiceID),
			zap.String("model", modelID),
			zap.Int64("billable_chars", chars),
			zap.Bool("billing", false),
			zap.Duration("elapsed", elapsed))
		return
	}
	billingModel := strings.TrimSpace(h.cfg.Billing.Model)
	if billingModel == "" {
		h.log.Error("seedtts billing model alias missing", zap.String("session_id", sessionID))
		return
	}
	now := time.Now().Unix()
	task := &BillingTask{
		ID:               h.taskID(sessionID),
		UpstreamID:       sessionID,
		Model:            modelID,
		UpstreamModel:    modelID,
		Tier:             ttsBillingTier,
		BillingModel:     billingModel,
		BilledTokens:     chars,
		GatewayPrefix:    h.cfg.Prefix,
		CredentialSource: credSource,
		Status:           BillingStatusPending,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := h.store.Put(task); err != nil {
		h.log.Error("seedtts billing task persist failed",
			zap.String("upstream_id", sessionID), zap.Error(err))
		return
	}
	if credSource == CredentialSourceRequest && billingKey != "" {
		h.pendingKey.Store(task.ID, billingKey)
	}
	h.log.Info("seedtts generation completed",
		zap.String("upstream_id", sessionID),
		zap.String("billing_task_id", task.ID),
		zap.String("voice_id", voiceID),
		zap.String("model", modelID),
		zap.String("tier", ttsBillingTier),
		zap.String("billing_model", billingModel),
		zap.Int64("billable_chars", chars),
		zap.Int64("billed_tokens", task.billingTokens()),
		zap.Duration("elapsed", elapsed))
	h.settleTask(task, billingKey)
}

func (h *TTSHandler) settleTask(task *BillingTask, key string) bool {
	if h == nil || h.billing == nil || task == nil || key == "" {
		return false
	}
	h.settleMu.Lock()
	defer h.settleMu.Unlock()

	current, found, err := h.store.Get(task.ID)
	if err != nil {
		h.log.Warn("seedtts billing task load failed", zap.String("billing_task_id", task.ID), zap.Error(err))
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
		h.log.Warn("seedtts billing settlement failed",
			zap.String("billing_task_id", task.ID),
			zap.String("upstream_id", task.UpstreamID),
			zap.String("tier", task.Tier),
			zap.String("billing_model", task.BillingModel),
			zap.Int64("billable_chars", task.billingTokens()),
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
	h.log.Info("seedtts billing settled",
		zap.String("billing_task_id", task.ID),
		zap.String("upstream_id", task.UpstreamID),
		zap.String("tier", task.Tier),
		zap.String("billing_model", task.BillingModel),
		zap.Int64("billable_chars", task.billingTokens()),
		zap.Int("attempt", current.Attempts+1))
	return true
}

func (h *TTSHandler) retryLoop() {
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

func (h *TTSHandler) retryPending() {
	if h.billing == nil {
		return
	}
	h.store.sweep()
	tasks, err := h.store.ListPending()
	if err != nil {
		h.log.Warn("seedtts billing pending scan failed", zap.Error(err))
		return
	}
	fixedKey := strings.TrimSpace(h.cfg.Billing.APIKey)
	for _, task := range tasks {
		if !taskOwnedBy(task, h.cfg.Prefix) || task.Tier != ttsBillingTier {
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

// stubCreate implements POST <prefix>/stub/api/v3/contents/generations/tasks.
func (h *TTSHandler) stubCreate(c *gin.Context) {
	if !h.stubAuthorized(c) {
		h.writeError(c, http.StatusUnauthorized, "unauthorized", "invalid stub api key")
		return
	}
	raw, err := readLimited(http.MaxBytesReader(c.Writer, c.Request.Body, maxStubBody), maxStubBody)
	if err != nil {
		h.writeError(c, http.StatusBadRequest, "invalid_request_error", "invalid request body")
		return
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		h.writeError(c, http.StatusBadRequest, "invalid_request_error", "request body must be a JSON object")
		return
	}
	var taskID string
	if value, ok := body[billingMarker]; ok {
		_ = json.Unmarshal(value, &taskID)
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		h.writeError(c, http.StatusBadRequest, "invalid_request_error", "billing task id is required")
		return
	}
	if _, found, err := h.store.Get(taskID); err != nil || !found {
		h.writeError(c, http.StatusNotFound, "task_not_found", "seedtts billing task not found")
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": taskID})
}

func (h *TTSHandler) stubGet(c *gin.Context, id string) {
	if !h.stubAuthorized(c) {
		h.writeError(c, http.StatusUnauthorized, "unauthorized", "invalid stub api key")
		return
	}
	task, found, err := h.store.Get(id)
	if err != nil {
		h.writeError(c, http.StatusInternalServerError, "internal_error", "failed to load billing task")
		return
	}
	if !found {
		h.writeError(c, http.StatusNotFound, "task_not_found", "seedtts billing task not found")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"id":     task.ID,
		"model":  task.BillingModel,
		"status": "succeeded",
		"usage":  gin.H{"completion_tokens": task.billingTokens()},
	})
}

func (h *TTSHandler) stubAuthorized(c *gin.Context) bool {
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

func (h *TTSHandler) writeError(c *gin.Context, status int, code, message string) {
	c.JSON(status, gin.H{"error": gin.H{"code": code, "message": message}})
}
