package audio

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// Adapter is one gateway's protocol implementation.
type Adapter interface {
	Register(engine *gin.Engine)
	Close() error
}

// Handler is the SeedAudio protocol adapter for one gateway. It forwards
// native Ark audio generation requests and, when billing is enabled, also
// serves the sub2api Seedance billing stub below <prefix>/stub.
type Handler struct {
	cfg       Config
	store     *Store
	ownsStore bool
	client    *http.Client
	billing   *billingClient
	log       *zap.Logger

	stop     chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup

	settleMu   sync.Mutex
	pendingKey sync.Map // billing task id -> sub2api key (request-sourced credentials only)
}

// NewAdapter builds the seedaudio adapter.
func NewAdapter(cfg Config, logger *zap.Logger) (Adapter, error) {
	return newHandler(cfg, logger)
}

func newHandler(cfg Config, logger *zap.Logger) (*Handler, error) {
	if logger == nil {
		logger = zap.NewNop()
	}
	if strings.TrimSpace(cfg.Prefix) == "" {
		return nil, fmt.Errorf("audio gateway path is required")
	}
	cfg.Prefix = normalizePrefix(cfg.Prefix)
	if strings.TrimSpace(cfg.Upstream) == "" {
		cfg.Upstream = defaultArkBaseURL
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = 600 * time.Second
	}
	if cfg.MaxRequestBytes <= 0 {
		cfg.MaxRequestBytes = defaultMaxBody
	}
	if cfg.TaskTTL <= 0 {
		cfg.TaskTTL = 72 * time.Hour
	}
	if cfg.StorePath == "" {
		cfg.StorePath = "./data/audio_tasks.db"
	}

	var billing *billingClient
	if cfg.Billing != nil {
		billingCfg := cfg.Billing
		if strings.TrimSpace(billingCfg.Sub2APIURL) == "" {
			return nil, fmt.Errorf("audio billing requires billing.sub2api_url")
		}
		if missing := billingCfg.Models.missing(); len(missing) > 0 {
			return nil, fmt.Errorf("audio billing requires a model alias for tier(s): %s", strings.Join(missing, ", "))
		}
		if strings.TrimSpace(billingCfg.APIKey) == "" && strings.TrimSpace(cfg.APIKey) == "" {
			return nil, fmt.Errorf("audio billing with caller credentials requires audio.api_key for the Ark upstream")
		}
		if billingCfg.RequestTimeout <= 0 {
			billingCfg.RequestTimeout = 10 * time.Second
		}
		if billingCfg.RetryInterval <= 0 {
			billingCfg.RetryInterval = 30 * time.Second
		}
		billing = newBillingClient(billingCfg.Sub2APIURL, billingCfg.RequestTimeout)
		if strings.TrimSpace(billingCfg.StubAPIKey) == "" {
			logger.Warn("audio billing stub accepts any bearer token because billing.stub_api_key is empty",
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

	h := &Handler{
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
	if billing != nil {
		h.stop = make(chan struct{})
		h.wg.Add(1)
		go h.retryLoop()
	}
	return h, nil
}

func normalizePrefix(prefix string) string {
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		return ""
	}
	if !strings.HasPrefix(prefix, "/") {
		prefix = "/" + prefix
	}
	return strings.TrimRight(prefix, "/")
}

func (h *Handler) Close() error {
	if h.stop != nil {
		h.stopOnce.Do(func() { close(h.stop) })
		h.wg.Wait()
	}
	if !h.ownsStore {
		return nil
	}
	return h.store.Close()
}

// Register mounts the adapter under its configured prefix.
func (h *Handler) Register(engine *gin.Engine) {
	pattern := h.cfg.Prefix + "/*path"
	if h.cfg.Prefix == "" {
		pattern = "/*path"
	}
	engine.Any(pattern, h.Handle)
}

func (h *Handler) Handle(c *gin.Context) {
	path := c.Param("path")
	if path == "" {
		path = "/"
	}
	method := c.Request.Method
	switch {
	case method == http.MethodPost && isGeneratePath(path):
		h.generate(c)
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

func isGeneratePath(path string) bool {
	switch path {
	case "/api/v3/contents/generations", "/v3/contents/generations", "/contents/generations":
		return true
	default:
		return false
	}
}

func decodePathParam(value string) string {
	decoded, err := url.PathUnescape(value)
	if err != nil {
		return value
	}
	return decoded
}

func (h *Handler) generate(c *gin.Context) {
	inboundKey := bearerFromHeader(c.GetHeader("Authorization"))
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
	request, err := parseGenerateRequest(raw)
	if err != nil {
		h.writeError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	tier := classifyTier(request.Content)

	arkKey := strings.TrimSpace(h.cfg.APIKey)
	if arkKey == "" {
		arkKey = inboundKey
	}
	if arkKey == "" {
		h.writeError(c, http.StatusUnauthorized, "unauthorized", "Authorization bearer token is required")
		return
	}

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
					"Authorization bearer token is required for billing")
				return
			}
			preflightCtx, cancel := context.WithTimeout(c.Request.Context(), h.cfg.Billing.RequestTimeout)
			err := h.billing.validateCredential(preflightCtx, inboundKey)
			cancel()
			if err != nil {
				if errors.Is(err, errSub2APIAuth) {
					h.log.Warn("seedaudio billing credential rejected", zap.Error(err))
					h.writeError(c, http.StatusUnauthorized, "authentication_error", "sub2api rejected the API key")
					return
				}
				h.log.Warn("seedaudio billing preflight failed", zap.Error(err))
				h.writeError(c, http.StatusBadGateway, "billing_unavailable", "seedaudio billing preflight failed")
				return
			}
			billingKey, credSource = inboundKey, CredentialSourceRequest
		}
	}

	upstreamModel := request.Model
	upstreamBody := raw
	if mapped, ok := h.cfg.Models[request.Model]; ok {
		if mapped = strings.TrimSpace(mapped); mapped != "" && mapped != request.Model {
			rewritten, rewriteErr := rewriteModel(raw, mapped)
			if rewriteErr != nil {
				h.writeError(c, http.StatusBadRequest, "invalid_request_error", "failed to map model")
				return
			}
			upstreamModel = mapped
			upstreamBody = rewritten
		}
	}

	started := time.Now()
	response, responseBody, err := h.callArk(c.Request.Context(), arkKey, upstreamBody)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			h.log.Warn("seedaudio upstream request canceled",
				zap.String("model", request.Model), zap.Error(err))
		} else {
			h.log.Warn("seedaudio upstream request failed",
				zap.String("model", request.Model), zap.String("upstream_model", upstreamModel), zap.Error(err))
		}
		h.writeError(c, http.StatusBadGateway, "upstream_error", "seedaudio upstream request failed")
		return
	}
	elapsed := time.Since(started)

	if response.StatusCode >= 200 && response.StatusCode < 300 {
		h.recordCompletedGeneration(c, responseBody, request.Model, upstreamModel, tier, billingKey, credSource, elapsed)
	}
	writeUpstreamResponse(c, response, responseBody)
}

func (h *Handler) callArk(ctx context.Context, apiKey string, body []byte) (*http.Response, []byte, error) {
	target := buildGenerationURL(h.cfg.Upstream)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+apiKey)
	response, err := h.client.Do(request)
	if err != nil {
		return nil, nil, err
	}
	defer response.Body.Close()
	raw, err := readLimited(response.Body, maxResponse)
	if err != nil {
		return nil, nil, fmt.Errorf("read seedaudio upstream response: %w", err)
	}
	return response, raw, nil
}

// buildGenerationURL resolves the gateway's upstream base to the native
// SeedAudio generation endpoint. The base may be an origin, a prefix ending
// in /api/v3 (the Ark convention), or the full endpoint.
func buildGenerationURL(upstream string) string {
	base := strings.TrimRight(strings.TrimSpace(upstream), "/")
	if base == "" {
		base = defaultArkBaseURL
	}
	switch {
	case strings.HasSuffix(base, "/contents/generations"):
		return base
	case strings.HasSuffix(base, "/api/v3"), strings.HasSuffix(base, "/v3"):
		return base + "/contents/generations"
	case strings.HasSuffix(base, "/api"):
		return base + "/v3/contents/generations"
	default:
		return base + "/api/v3/contents/generations"
	}
}

type seedAudioUsage struct {
	DurationMs int64 `json:"duration_ms"`
}

// recordCompletedGeneration parses Ark's usage and, when billing is enabled,
// stores one billing task before returning the response to the caller. The
// record is durable; settlement is attempted immediately and retried by the
// background worker on failure.
func (h *Handler) recordCompletedGeneration(
	c *gin.Context,
	responseBody []byte,
	clientModel, upstreamModel, tier, billingKey, credSource string,
	elapsed time.Duration,
) {
	if h.billing == nil {
		return
	}
	var envelope struct {
		ID    string          `json:"id"`
		Usage json.RawMessage `json:"usage"`
	}
	if err := json.Unmarshal(responseBody, &envelope); err != nil {
		h.log.Warn("seedaudio upstream success response is not valid JSON; billing skipped", zap.Error(err))
		return
	}
	upstreamID := strings.TrimSpace(envelope.ID)
	if upstreamID == "" {
		h.log.Warn("seedaudio upstream success response has no id; billing skipped",
			zap.String("model", clientModel))
		return
	}
	var usage seedAudioUsage
	if len(envelope.Usage) == 0 || json.Unmarshal(envelope.Usage, &usage) != nil || usage.DurationMs <= 0 {
		h.log.Warn("seedaudio upstream success response has no positive usage.duration_ms; billing skipped",
			zap.String("model", clientModel), zap.String("upstream_id", upstreamID))
		return
	}
	billingModel := h.cfg.Billing.Models.forTier(tier)
	if billingModel == "" {
		h.log.Error("seedaudio billing model alias missing for tier",
			zap.String("tier", tier), zap.String("upstream_id", upstreamID))
		return
	}
	now := time.Now().Unix()
	task := &BillingTask{
		ID:               h.taskID(upstreamID),
		UpstreamID:       upstreamID,
		Model:            clientModel,
		UpstreamModel:    upstreamModel,
		Tier:             tier,
		BillingModel:     billingModel,
		DurationMs:       usage.DurationMs,
		BilledDurationMs: billableDurationMs(usage.DurationMs),
		GatewayPrefix:    h.cfg.Prefix,
		CredentialSource: credSource,
		Status:           BillingStatusPending,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := h.store.Put(task); err != nil {
		h.log.Error("seedaudio billing task persist failed",
			zap.String("upstream_id", upstreamID), zap.String("tier", tier), zap.Error(err))
		return
	}
	if credSource == CredentialSourceRequest && billingKey != "" {
		h.pendingKey.Store(task.ID, billingKey)
	}
	h.log.Info("seedaudio generation completed",
		zap.String("upstream_id", upstreamID),
		zap.String("billing_task_id", task.ID),
		zap.String("model", clientModel),
		zap.String("tier", tier),
		zap.String("billing_model", billingModel),
		zap.Int64("duration_ms", usage.DurationMs),
		zap.Int64("billed_duration_ms", task.BilledDurationMs),
		zap.Duration("elapsed", elapsed))

	h.settleTask(task, billingKey)
}

// taskID derives the deterministic stub task id from the Ark response id.
// The gateway prefix is included so two gateways sharing one store can never
// collide, and the id is a fixed opaque token sub2api can embed in URLs.
func (h *Handler) taskID(upstreamID string) string {
	sum := sha256.Sum256([]byte(h.cfg.Prefix + "\x00" + upstreamID))
	return "sa_" + hex.EncodeToString(sum[:16])
}

// settleTask performs one settlement attempt under a detached context so a
// client disconnect cannot interrupt billing after Ark already succeeded.
func (h *Handler) settleTask(task *BillingTask, key string) bool {
	if h == nil || h.billing == nil || task == nil || key == "" {
		return false
	}
	h.settleMu.Lock()
	defer h.settleMu.Unlock()

	current, found, err := h.store.Get(task.ID)
	if err != nil {
		h.log.Warn("seedaudio billing task load failed", zap.String("billing_task_id", task.ID), zap.Error(err))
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
		h.log.Warn("seedaudio billing settlement failed",
			zap.String("billing_task_id", task.ID),
			zap.String("upstream_id", task.UpstreamID),
			zap.String("tier", task.Tier),
			zap.String("billing_model", task.BillingModel),
			zap.Int64("duration_ms", task.DurationMs),
			zap.Int64("billed_duration_ms", task.billingTokens()),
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
	h.log.Info("seedaudio billing settled",
		zap.String("billing_task_id", task.ID),
		zap.String("upstream_id", task.UpstreamID),
		zap.String("tier", task.Tier),
		zap.String("billing_model", task.BillingModel),
		zap.Int64("duration_ms", task.DurationMs),
		zap.Int64("billed_duration_ms", task.billingTokens()),
		zap.Int("attempt", current.Attempts+1))
	return true
}

func (h *Handler) retryLoop() {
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

func (h *Handler) retryPending() {
	if h.billing == nil {
		return
	}
	h.store.sweep()
	tasks, err := h.store.ListPending()
	if err != nil {
		h.log.Warn("seedaudio billing pending scan failed", zap.Error(err))
		return
	}
	fixedKey := strings.TrimSpace(h.cfg.Billing.APIKey)
	for _, task := range tasks {
		if !taskOwnedBy(task, h.cfg.Prefix) {
			continue
		}
		var key string
		if task.CredentialSource == CredentialSourceConfig {
			key = fixedKey
		} else if value, ok := h.pendingKey.Load(task.ID); ok {
			key, _ = value.(string)
		}
		if strings.TrimSpace(key) == "" {
			// Request-sourced credentials are only kept in memory. After a
			// restart the task remains visible until TTL but cannot be retried.
			continue
		}
		h.settleTask(task, key)
	}
}

// stubCreate implements POST <prefix>/stub/api/v3/contents/generations/tasks.
// It is called by sub2api's Seedance forwarder using the dedicated Seedance
// account. It returns the deterministic stub task id for the billing record
// referenced by the request body.
func (h *Handler) stubCreate(c *gin.Context) {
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
		h.writeError(c, http.StatusNotFound, "task_not_found", "seedaudio billing task not found")
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": taskID})
}

// stubGet implements GET <prefix>/stub/api/v3/contents/generations/tasks/{id}.
// A billing record is only created after Ark returned a successful response,
// so the stub always reports it as succeeded with completion_tokens set to
// usage.duration_ms rounded up to whole seconds. sub2api then settles the
// billing model alias.
func (h *Handler) stubGet(c *gin.Context, id string) {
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
		h.writeError(c, http.StatusNotFound, "task_not_found", "seedaudio billing task not found")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"id":     task.ID,
		"model":  task.BillingModel,
		"status": "succeeded",
		"usage":  gin.H{"completion_tokens": task.billingTokens()},
	})
}

func (h *Handler) stubAuthorized(c *gin.Context) bool {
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

func bearerFromHeader(header string) string {
	header = strings.TrimSpace(header)
	if header == "" {
		return ""
	}
	scheme, value, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "bearer") {
		return ""
	}
	return strings.TrimSpace(value)
}

func writeUpstreamResponse(c *gin.Context, response *http.Response, body []byte) {
	contentType := response.Header.Get("Content-Type")
	if strings.TrimSpace(contentType) == "" {
		contentType = "application/json"
	}
	c.Header("Content-Type", contentType)
	for _, name := range []string{"X-Request-Id", "X-Tt-Logid"} {
		if value := response.Header.Get(name); value != "" {
			c.Header(name, value)
		}
	}
	c.Status(response.StatusCode)
	_, _ = c.Writer.Write(body)
}

func (h *Handler) writeError(c *gin.Context, status int, code, message string) {
	c.JSON(status, gin.H{"error": gin.H{"code": code, "message": message}})
}

func (h *Handler) writeNotFound(c *gin.Context) {
	h.writeError(c, http.StatusNotFound, "not_found", "unsupported seedaudio endpoint")
}

func truncateString(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[:limit] + "..."
}
