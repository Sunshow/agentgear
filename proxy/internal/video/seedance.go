package video

import (
	"bytes"
	"context"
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

	"github.com/gin-gonic/gin"
	"github.com/sunshow/agentgear/proxy/internal/storage"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"
)

// seedanceHandler is the native Ark asynchronous video adapter. It forwards
// create/get/delete to an Ark-compatible upstream and, when billing is enabled,
// settles each succeeded task in sub2api under a billing model alias selected
// from (client model, resolution, whether the request contained a video).
type seedanceHandler struct {
	cfg       Config
	store     *Store
	ownsStore bool
	client    *http.Client
	billing   *seedanceBillingClient
	aliases   map[seedanceTierKey]string
	log       *zap.Logger

	stop     chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup

	settleMu    sync.Mutex
	pendingKeys sync.Map // public task id -> sub2api caller key (request-sourced only)
}

func newSeedanceHandler(cfg Config, logger *zap.Logger) (*seedanceHandler, error) {
	if logger == nil {
		logger = zap.NewNop()
	}
	if cfg.Protocol == "" {
		cfg.Protocol = SeedanceProtocol
	}
	if strings.TrimSpace(cfg.Prefix) == "" {
		return nil, fmt.Errorf("video gateway path is required")
	}
	cfg.Prefix = normalizePrefix(cfg.Prefix)
	if strings.TrimSpace(cfg.Upstream) == "" {
		cfg.Upstream = "https://ark.cn-beijing.volces.com/api/v3"
	}
	if cfg.StorePath == "" {
		cfg.StorePath = "./data/video_tasks.db"
	}
	if cfg.TaskTTL <= 0 {
		cfg.TaskTTL = 72 * time.Hour
	}
	if cfg.CreateTimeout <= 0 {
		cfg.CreateTimeout = 300 * time.Second
	}
	if cfg.QueryTimeout <= 0 {
		cfg.QueryTimeout = 30 * time.Second
	}
	var (
		aliases map[seedanceTierKey]string
		billing *seedanceBillingClient
	)
	if cfg.Billing != nil {
		billingCfg := cfg.Billing
		if strings.TrimSpace(billingCfg.Sub2APIURL) == "" {
			return nil, fmt.Errorf("seedance billing requires video.billing.sub2api_url")
		}
		if len(billingCfg.Models) == 0 {
			return nil, fmt.Errorf("seedance billing requires at least one video.billing.models entry")
		}
		if strings.TrimSpace(billingCfg.APIKey) == "" && strings.TrimSpace(cfg.APIKey) == "" {
			return nil, fmt.Errorf("seedance billing with caller credentials requires video.api_key for the Ark upstream")
		}
		if billingCfg.RequestTimeout <= 0 {
			billingCfg.RequestTimeout = 10 * time.Second
		}
		if billingCfg.RetryInterval <= 0 {
			billingCfg.RetryInterval = 30 * time.Second
		}
		var err error
		aliases, err = buildSeedanceAliases(billingCfg.Models)
		if err != nil {
			return nil, err
		}
		billing = newSeedanceBillingClient(billingCfg.Sub2APIURL, billingCfg.RequestTimeout)
		if strings.TrimSpace(billingCfg.StubAPIKey) == "" {
			logger.Warn("seedance billing stub accepts any bearer token because video.billing.stub_api_key is empty",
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

	h := &seedanceHandler{
		cfg:       cfg,
		store:     store,
		ownsStore: ownsStore,
		log:       logger,
		client: &http.Client{
			Transport: &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				MaxIdleConns:          64,
				IdleConnTimeout:       90 * time.Second,
				ResponseHeaderTimeout: cfg.CreateTimeout,
			},
		},
		billing: billing,
		aliases: aliases,
	}
	if billing != nil {
		h.stop = make(chan struct{})
		h.wg.Add(1)
		go h.retryLoop()
	}
	return h, nil
}

func buildSeedanceAliases(models []SeedanceBillingTier) (map[seedanceTierKey]string, error) {
	aliases := make(map[seedanceTierKey]string, len(models))
	for _, tier := range models {
		model := strings.TrimSpace(tier.Model)
		resolution := normalizeSeedanceResolution(tier.Resolution)
		billingModel := strings.TrimSpace(tier.BillingModel)
		if model == "" || resolution == "" || billingModel == "" {
			return nil, fmt.Errorf("seedance billing model entry requires model, resolution and billing_model")
		}
		key := seedanceTierKey{model: model, resolution: resolution, videoInput: tier.VideoInput}
		if _, exists := aliases[key]; exists {
			return nil, fmt.Errorf("duplicate seedance billing entry for model=%s resolution=%s video_input=%t", model, resolution, tier.VideoInput)
		}
		aliases[key] = billingModel
	}
	return aliases, nil
}

func (h *seedanceHandler) Close() error {
	if h.stop != nil {
		h.stopOnce.Do(func() { close(h.stop) })
		h.wg.Wait()
	}
	if h.ownsStore {
		return h.store.Close()
	}
	return nil
}

// Register mounts the adapter under its gateway prefix.
func (h *seedanceHandler) Register(engine *gin.Engine) {
	pattern := h.cfg.Prefix + "/*path"
	if h.cfg.Prefix == "" {
		pattern = "/*path"
	}
	engine.Any(pattern, h.Handle)
}

// seedanceTaskRoute resolves the supported task aliases. It accepts
// /api/v3/contents/generations/tasks, /v3/contents/... and /contents/...
// below the gateway mount (and below /stub).
func seedanceTaskRoute(path string) (collection bool, taskID string) {
	for _, prefix := range []string{"/api/v3", "/v3"} {
		if rest, found := strings.CutPrefix(path, prefix); found {
			path = rest
			break
		}
	}
	const tasks = "/contents/generations/tasks"
	if path == tasks {
		return true, ""
	}
	if rest, found := strings.CutPrefix(path, tasks+"/"); found {
		if rest != "" && !strings.Contains(rest, "/") {
			return false, decodeParam(rest)
		}
	}
	return false, ""
}

func (h *seedanceHandler) Handle(c *gin.Context) {
	path := c.Param("path")
	if path == "" {
		path = "/"
	}
	if strings.HasPrefix(path, seedanceStubRoot+"/") {
		h.handleStub(c, strings.TrimPrefix(path, seedanceStubRoot))
		return
	}
	collection, taskID := seedanceTaskRoute(path)
	if !collection && taskID == "" {
		h.writeNotFound(c)
		return
	}
	method := c.Request.Method
	if collection {
		if method == http.MethodPost {
			h.create(c)
			return
		}
	} else {
		switch method {
		case http.MethodGet, http.MethodHead:
			h.get(c, taskID)
			return
		case http.MethodDelete:
			h.deleteTask(c, taskID)
			return
		}
	}
	h.writeNotFound(c)
}

func (h *seedanceHandler) handleStub(c *gin.Context, path string) {
	collection, taskID := seedanceTaskRoute(path)
	if !collection && taskID == "" {
		h.writeNotFound(c)
		return
	}
	if collection && c.Request.Method == http.MethodPost {
		h.stubCreate(c)
		return
	}
	if !collection && c.Request.Method == http.MethodGet {
		h.stubGet(c, taskID)
		return
	}
	h.writeNotFound(c)
}

func seedanceInboundKey(c *gin.Context) string {
	header := strings.TrimSpace(c.GetHeader("Authorization"))
	if header != "" {
		if scheme, value, ok := strings.Cut(header, " "); ok && strings.EqualFold(scheme, "bearer") {
			if token := strings.TrimSpace(value); token != "" {
				return token
			}
		}
	}
	return strings.TrimSpace(c.GetHeader("X-Api-Key"))
}

func seedanceCredentialHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func seedanceHasVideoInput(content []arkContent) bool {
	for _, item := range content {
		if item.VideoURL != nil || strings.Contains(strings.ToLower(strings.TrimSpace(item.Type)), "video") {
			return true
		}
	}
	return false
}

func seedanceHasBase64Image(content []arkContent) bool {
	for _, item := range content {
		if item.ImageURL != nil && storage.IsDataURL(item.ImageURL.URL) {
			return true
		}
	}
	return false
}

// offloadSeedanceBase64Images scans content[].image_url.url for base64 data URLs,
// uploads distinct images to S3 (with bounded concurrency), and rewrites only
// those URL fields while preserving all other top-level and item JSON fields.
func offloadSeedanceBase64Images(ctx context.Context, raw []byte, uploader *storage.ImageUploader) ([]byte, int, error) {
	if uploader == nil {
		return raw, 0, nil
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, 0, &storage.InvalidDataURLError{Err: fmt.Errorf("parse request body: %w", err)}
	}
	rawContent, ok := top["content"]
	if !ok {
		return raw, 0, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(rawContent, &items); err != nil {
		return nil, 0, &storage.InvalidDataURLError{Err: fmt.Errorf("parse request content: %w", err)}
	}

	type imageTarget struct {
		index       int
		itemMap     map[string]json.RawMessage
		imageURLMap map[string]json.RawMessage
		dataURL     string
	}

	var targets []imageTarget
	uniqueIdx := make(map[string]int)
	var uniqueDataURLs []string

	for i, rawItem := range items {
		var itemMap map[string]json.RawMessage
		if err := json.Unmarshal(rawItem, &itemMap); err != nil {
			continue
		}
		rawImageURL, hasImageURL := itemMap["image_url"]
		if !hasImageURL {
			continue
		}
		var imageURLMap map[string]json.RawMessage
		if err := json.Unmarshal(rawImageURL, &imageURLMap); err != nil {
			continue
		}
		rawURLField, hasURL := imageURLMap["url"]
		if !hasURL {
			continue
		}
		var urlStr string
		if err := json.Unmarshal(rawURLField, &urlStr); err != nil {
			continue
		}
		if !storage.IsDataURL(urlStr) {
			continue
		}
		trimmed := strings.TrimSpace(urlStr)
		if _, exists := uniqueIdx[trimmed]; !exists {
			uniqueIdx[trimmed] = len(uniqueDataURLs)
			uniqueDataURLs = append(uniqueDataURLs, trimmed)
		}
		targets = append(targets, imageTarget{
			index:       i,
			itemMap:     itemMap,
			imageURLMap: imageURLMap,
			dataURL:     trimmed,
		})
	}

	if len(targets) == 0 {
		return raw, 0, nil
	}

	uploadedURLs := make([]string, len(uniqueDataURLs))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(4)
	for idx, dataURL := range uniqueDataURLs {
		idx, dataURL := idx, dataURL
		g.Go(func() error {
			uploaded, _, err := uploader.UploadDataURL(gctx, dataURL)
			if err != nil {
				return err
			}
			uploadedURLs[idx] = uploaded
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, 0, err
	}

	for _, t := range targets {
		newURLJSON, err := json.Marshal(uploadedURLs[uniqueIdx[t.dataURL]])
		if err != nil {
			return nil, 0, err
		}
		t.imageURLMap["url"] = newURLJSON
		newImageURLJSON, err := json.Marshal(t.imageURLMap)
		if err != nil {
			return nil, 0, err
		}
		t.itemMap["image_url"] = newImageURLJSON
		newItemJSON, err := json.Marshal(t.itemMap)
		if err != nil {
			return nil, 0, err
		}
		items[t.index] = newItemJSON
	}

	newContentJSON, err := json.Marshal(items)
	if err != nil {
		return nil, 0, err
	}
	top["content"] = newContentJSON
	rewritten, err := json.Marshal(top)
	if err != nil {
		return nil, 0, err
	}
	return rewritten, len(targets), nil
}

func seedanceTasksURL(upstream string) string {
	base := strings.TrimRight(strings.TrimSpace(upstream), "/")
	if base == "" {
		base = "https://ark.cn-beijing.volces.com/api/v3"
	}
	switch {
	case strings.HasSuffix(base, "/contents/generations/tasks"):
		return base
	case strings.HasSuffix(base, "/api/v3"), strings.HasSuffix(base, "/v3"):
		return base + "/contents/generations/tasks"
	case strings.HasSuffix(base, "/api"):
		return base + "/v3/contents/generations/tasks"
	default:
		return base + "/api/v3/contents/generations/tasks"
	}
}

func replaceSeedanceModel(raw []byte, model string) ([]byte, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(strings.TrimSpace(model))
	if err != nil {
		return nil, err
	}
	object["model"] = encoded
	return json.Marshal(object)
}

func (h *seedanceHandler) checkContentType(c *gin.Context) bool {
	contentType := strings.ToLower(strings.TrimSpace(c.GetHeader("Content-Type")))
	if contentType != "" && !strings.HasPrefix(contentType, "application/json") {
		h.writeError(c, http.StatusUnsupportedMediaType, "unsupported_media_type", "JSON body required")
		return false
	}
	return true
}

func (h *seedanceHandler) create(c *gin.Context) {
	inboundKey := seedanceInboundKey(c)
	if inboundKey == "" {
		h.writeError(c, http.StatusUnauthorized, "unauthorized", "Authorization bearer token is required")
		return
	}
	if !h.checkContentType(c) {
		return
	}
	raw, err := readSeedanceLimited(http.MaxBytesReader(c.Writer, c.Request.Body, seedanceMaxRequest), seedanceMaxRequest)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			h.writeError(c, http.StatusRequestEntityTooLarge, "request_too_large", "request body is too large")
			return
		}
		h.writeError(c, http.StatusBadRequest, "invalid_request_error", "failed to read request body")
		return
	}
	var request arkCreateRequest
	if err := json.Unmarshal(raw, &request); err != nil {
		h.writeError(c, http.StatusBadRequest, "invalid_request_error", "request body must be a JSON object")
		return
	}
	if err := request.validate(); err != nil {
		h.writeError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	clientModel := strings.TrimSpace(request.Model)
	resolution := normalizeSeedanceResolution(request.Resolution)
	hasVideo := seedanceHasVideoInput(request.Content)

	var billingModel string
	if h.billing != nil {
		alias, ok := h.aliases[seedanceTierKey{model: clientModel, resolution: resolution, videoInput: hasVideo}]
		if !ok {
			h.writeError(c, http.StatusBadRequest, "model_not_supported",
				fmt.Sprintf("no seedance billing tier for model=%s resolution=%s video_input=%t", clientModel, resolution, hasVideo))
			return
		}
		billingModel = alias
		if strings.TrimSpace(h.cfg.Billing.APIKey) == "" {
			preflightCtx, cancel := context.WithTimeout(c.Request.Context(), h.cfg.Billing.RequestTimeout)
			err := h.billing.validateCredential(preflightCtx, inboundKey)
			cancel()
			if err != nil {
				if errors.Is(err, errSeedanceSub2APIAuth) {
					h.log.Warn("seedance billing credential rejected", zap.Error(err))
					h.writeError(c, http.StatusUnauthorized, "authentication_error", "sub2api rejected the API key")
					return
				}
				h.log.Warn("seedance billing preflight failed", zap.Error(err))
				h.writeError(c, http.StatusBadGateway, "billing_unavailable", "seedance billing preflight failed")
				return
			}
		}
	}
	upstreamKey := strings.TrimSpace(h.cfg.APIKey)
	if upstreamKey == "" {
		upstreamKey = inboundKey
	}
	upstreamModel := clientModel
	upstreamBody := raw
	if mapped, ok := h.cfg.Models[clientModel]; ok {
		if mapped = strings.TrimSpace(mapped); mapped != "" && mapped != clientModel {
			rewritten, rewriteErr := replaceSeedanceModel(raw, mapped)
			if rewriteErr != nil {
				h.writeError(c, http.StatusBadRequest, "invalid_request_error", "failed to map model")
				return
			}
			upstreamModel = mapped
			upstreamBody = rewritten
		}
	}

	started := time.Now()
	ctx, cancel := context.WithTimeout(c.Request.Context(), h.cfg.CreateTimeout)
	defer cancel()

	offloadedImages := 0
	if h.cfg.ImageUploader != nil && seedanceHasBase64Image(request.Content) {
		offloadStarted := time.Now()
		rewritten, count, offloadErr := offloadSeedanceBase64Images(ctx, upstreamBody, h.cfg.ImageUploader)
		if offloadErr != nil {
			if storage.IsInvalidDataURLError(offloadErr) {
				h.log.Warn("seedance invalid base64 image input",
					zap.String("model", clientModel), zap.Error(offloadErr))
				h.writeError(c, http.StatusBadRequest, "invalid_request_error", offloadErr.Error())
				return
			}
			h.log.Error("seedance s3 image offload failed",
				zap.String("model", clientModel),
				zap.Duration("elapsed", time.Since(offloadStarted)),
				zap.Error(offloadErr))
			h.writeError(c, http.StatusBadGateway, "storage_error", "failed to upload input image to object storage")
			return
		}
		upstreamBody = rewritten
		offloadedImages = count
		if offloadedImages > 0 {
			h.log.Info("seedance base64 images offloaded to s3",
				zap.String("model", clientModel),
				zap.Int("images", offloadedImages),
				zap.Int("before_bytes", len(raw)),
				zap.Int("after_bytes", len(upstreamBody)),
				zap.Duration("elapsed", time.Since(offloadStarted)))
		}
	}

	response, responseBody, err := h.callUpstream(ctx, http.MethodPost, "", upstreamKey, upstreamBody)
	if err != nil {
		h.log.Warn("seedance task creation failed",
			zap.String("model", clientModel), zap.String("upstream_model", upstreamModel),
			zap.String("resolution", resolution), zap.Bool("video_input", hasVideo),
			zap.Int("request_bytes", len(raw)), zap.Int("upstream_bytes", len(upstreamBody)),
			zap.Int("offloaded_images", offloadedImages),
			zap.Duration("elapsed", time.Since(started)), zap.Error(err))
		h.writeError(c, http.StatusBadGateway, "upstream_error", "seedance upstream request failed")
		return
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		h.log.Warn("seedance task creation rejected",
			zap.String("model", clientModel), zap.Int("status", response.StatusCode))
		h.writeUpstreamResponse(c, response, responseBody)
		return
	}
	var created struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(responseBody, &created); err != nil || strings.TrimSpace(created.ID) == "" {
		h.log.Error("seedance upstream create response missing task id", zap.String("model", clientModel))
		h.writeError(c, http.StatusBadGateway, "upstream_error", "seedance upstream response missing task id")
		return
	}
	taskID := strings.TrimSpace(created.ID)
	status := strings.ToLower(strings.TrimSpace(created.Status))
	if status == "" {
		status = "queued"
	}
	now := time.Now().Unix()
	task := &Task{
		PublicID:       taskID,
		UpstreamID:     taskID,
		ClientModel:    clientModel,
		TargetModel:    upstreamModel,
		Resolution:     resolution,
		VideoInput:     hasVideo,
		Status:         status,
		CreatedAt:      now,
		UpdatedAt:      now,
		CredentialHash: seedanceCredentialHash(inboundKey),
	}
	if h.billing != nil {
		task.BillingGateway = h.cfg.Prefix
		task.BillingModel = billingModel
		task.BillingTaskID = h.billingTaskID(task.UpstreamID)
	}
	if err := h.store.Put(task); err != nil {
		h.log.Error("failed to persist seedance task",
			zap.String("upstream_id", task.UpstreamID), zap.String("model", clientModel), zap.Error(err))
		h.writeError(c, http.StatusInternalServerError, "internal_error", "failed to persist seedance task")
		return
	}
	h.log.Info("seedance task created",
		zap.String("task_id", task.PublicID),
		zap.String("upstream_id", task.UpstreamID),
		zap.String("model", clientModel),
		zap.String("upstream_model", upstreamModel),
		zap.String("resolution", resolution),
		zap.Bool("video_input", hasVideo),
		zap.String("billing_model", billingModel),
		zap.Int("request_bytes", len(raw)),
		zap.Int("upstream_bytes", len(upstreamBody)),
		zap.Int("offloaded_images", offloadedImages),
		zap.Duration("elapsed", time.Since(started)))
	h.writeUpstreamResponse(c, response, responseBody)
}

func (h *seedanceHandler) authorizeTask(c *gin.Context, task *Task) (string, bool) {
	inboundKey := seedanceInboundKey(c)
	if inboundKey == "" {
		h.writeError(c, http.StatusUnauthorized, "unauthorized", "Authorization bearer token is required")
		return "", false
	}
	if task != nil && task.CredentialHash != "" && task.CredentialHash != seedanceCredentialHash(inboundKey) {
		h.writeError(c, http.StatusForbidden, "permission_error", "this task belongs to a different API key")
		return "", false
	}
	if h.billing != nil && strings.TrimSpace(h.cfg.Billing.APIKey) != "" {
		return strings.TrimSpace(h.cfg.Billing.APIKey), true
	}
	return inboundKey, true
}

func (h *seedanceHandler) get(c *gin.Context, taskID string) {
	task, found, err := h.store.Get(taskID)
	if err != nil {
		h.writeError(c, http.StatusInternalServerError, "internal_error", "failed to load seedance task")
		return
	}
	if !found {
		h.writeError(c, http.StatusNotFound, "task_not_found", "seedance task not found")
		return
	}
	billingKey, ok := h.authorizeTask(c, task)
	if !ok {
		return
	}
	upstreamKey := strings.TrimSpace(h.cfg.APIKey)
	if upstreamKey == "" {
		upstreamKey = seedanceInboundKey(c)
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), h.cfg.QueryTimeout)
	response, responseBody, err := h.callUpstream(ctx, http.MethodGet, task.UpstreamID, upstreamKey, nil)
	cancel()
	if err != nil {
		h.log.Warn("seedance task query failed", zap.String("task_id", taskID), zap.Error(err))
		h.writeError(c, http.StatusBadGateway, "upstream_error", "seedance upstream request failed")
		return
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		h.writeUpstreamResponse(c, response, responseBody)
		return
	}
	var parsed struct {
		ID     string          `json:"id"`
		Status string          `json:"status"`
		Usage  json.RawMessage `json:"usage"`
	}
	if err := json.Unmarshal(responseBody, &parsed); err == nil {
		status := strings.ToLower(strings.TrimSpace(parsed.Status))
		tokens := seedanceCompletionTokens(parsed.Usage)
		now := time.Now().Unix()
		updated, updateErr := h.store.Update(taskID, func(stored *Task) {
			if status != "" {
				stored.Status = status
			}
			if len(parsed.Usage) > 0 {
				stored.Usage = append(json.RawMessage(nil), parsed.Usage...)
			}
			if tokens > 0 {
				stored.BillingTokens = tokens
			}
			stored.LastSyncedAt = now
			if stored.terminal() && stored.CompletedAt == 0 {
				stored.CompletedAt = now
			}
		})
		if updateErr != nil {
			h.log.Warn("failed to persist seedance task status", zap.String("task_id", taskID), zap.Error(updateErr))
			updated = nil
		}
		if updated != nil && status == "succeeded" && updated.BillingTokens > 0 && h.billing != nil && updated.BillingModel != "" {
			if updated.BillingTaskID == "" {
				updated, updateErr = h.store.Update(taskID, func(stored *Task) {
					stored.BillingTaskID = h.billingTaskID(stored.UpstreamID)
					stored.BillingGateway = h.cfg.Prefix
				})
				if updateErr != nil {
					updated = nil
				}
			}
			if updated != nil && !updated.BillingSettled {
				if strings.TrimSpace(h.cfg.Billing.APIKey) == "" {
					h.pendingKeys.Store(updated.PublicID, billingKey)
				}
				h.settleTask(updated, billingKey)
			}
		}
	}
	h.writeUpstreamResponse(c, response, responseBody)
}

func (h *seedanceHandler) deleteTask(c *gin.Context, taskID string) {
	task, found, err := h.store.Get(taskID)
	if err != nil {
		h.writeError(c, http.StatusInternalServerError, "internal_error", "failed to load seedance task")
		return
	}
	if !found {
		h.writeError(c, http.StatusNotFound, "task_not_found", "seedance task not found")
		return
	}
	if _, ok := h.authorizeTask(c, task); !ok {
		return
	}
	upstreamKey := strings.TrimSpace(h.cfg.APIKey)
	if upstreamKey == "" {
		upstreamKey = seedanceInboundKey(c)
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), h.cfg.QueryTimeout)
	response, responseBody, err := h.callUpstream(ctx, http.MethodDelete, task.UpstreamID, upstreamKey, nil)
	cancel()
	if err != nil {
		h.writeError(c, http.StatusBadGateway, "upstream_error", "seedance upstream request failed")
		return
	}
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		_, _ = h.store.Update(taskID, func(stored *Task) {
			stored.Status = "cancelled"
			if stored.CompletedAt == 0 {
				stored.CompletedAt = time.Now().Unix()
			}
		})
	}
	h.writeUpstreamResponse(c, response, responseBody)
}

func seedanceCompletionTokens(raw json.RawMessage) int64 {
	if len(raw) == 0 {
		return 0
	}
	var usage struct {
		CompletionTokens int64 `json:"completion_tokens"`
	}
	if err := json.Unmarshal(raw, &usage); err != nil {
		return 0
	}
	return usage.CompletionTokens
}

func (h *seedanceHandler) callUpstream(ctx context.Context, method, taskID, apiKey string, body []byte) (*http.Response, []byte, error) {
	target := seedanceTasksURL(h.cfg.Upstream)
	if taskID != "" {
		target += "/" + url.PathEscape(taskID)
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	request, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, nil, err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+apiKey)
	response, err := h.client.Do(request)
	if err != nil {
		return nil, nil, err
	}
	defer response.Body.Close()
	raw, err := readSeedanceLimited(response.Body, seedanceMaxUpstreamBody)
	if err != nil {
		return nil, nil, fmt.Errorf("read seedance upstream response: %w", err)
	}
	return response, raw, nil
}

func (h *seedanceHandler) writeUpstreamResponse(c *gin.Context, response *http.Response, body []byte) {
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

func (h *seedanceHandler) writeError(c *gin.Context, status int, code, message string) {
	c.JSON(status, gin.H{"error": gin.H{"code": code, "message": message}})
}

func (h *seedanceHandler) writeNotFound(c *gin.Context) {
	h.writeError(c, http.StatusNotFound, "not_found", "unsupported seedance endpoint")
}

func (h *seedanceHandler) billingTaskID(upstreamID string) string {
	sum := sha256.Sum256([]byte(h.cfg.Prefix + "\x00" + upstreamID))
	return "sd_" + hex.EncodeToString(sum[:16])
}

// stubCreate answers sub2api's Seedance account create call. The marker was
// supplied by this gateway in the billing settlement request.
func (h *seedanceHandler) stubCreate(c *gin.Context) {
	if !h.stubAuthorized(c) {
		h.writeError(c, http.StatusUnauthorized, "unauthorized", "invalid stub api key")
		return
	}
	raw, err := readSeedanceLimited(http.MaxBytesReader(c.Writer, c.Request.Body, seedanceMaxStubBody), seedanceMaxStubBody)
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
	if value, ok := body[seedanceBillingMarker]; ok {
		_ = json.Unmarshal(value, &taskID)
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		h.writeError(c, http.StatusBadRequest, "invalid_request_error", "billing task id is required")
		return
	}
	if _, found, err := h.store.GetSeedanceBillingRecord(taskID); err != nil || !found {
		h.writeError(c, http.StatusNotFound, "task_not_found", "seedance billing task not found")
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": taskID})
}

// stubGet is polled by sub2api after stubCreate. It returns the actual
// completion_tokens Ark reported for the succeeded task.
func (h *seedanceHandler) stubGet(c *gin.Context, id string) {
	if !h.stubAuthorized(c) {
		h.writeError(c, http.StatusUnauthorized, "unauthorized", "invalid stub api key")
		return
	}
	record, found, err := h.store.GetSeedanceBillingRecord(id)
	if err != nil {
		h.writeError(c, http.StatusInternalServerError, "internal_error", "failed to load seedance billing task")
		return
	}
	if !found {
		h.writeError(c, http.StatusNotFound, "task_not_found", "seedance billing task not found")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"id":     record.ID,
		"model":  record.BillingModel,
		"status": "succeeded",
		"usage":  gin.H{"completion_tokens": record.Tokens},
	})
}

func (h *seedanceHandler) stubAuthorized(c *gin.Context) bool {
	token := seedanceInboundKey(c)
	if token == "" {
		return false
	}
	expected := strings.TrimSpace(h.cfg.Billing.StubAPIKey)
	if expected == "" {
		return true
	}
	return token == expected
}

func (h *seedanceHandler) settleTask(task *Task, key string) bool {
	if h == nil || h.billing == nil || task == nil || strings.TrimSpace(key) == "" {
		return false
	}
	h.settleMu.Lock()
	defer h.settleMu.Unlock()
	current, found, err := h.store.Get(task.PublicID)
	if err != nil {
		h.log.Warn("seedance billing task load failed", zap.String("task_id", task.PublicID), zap.Error(err))
		return false
	}
	if !found {
		return false
	}
	if current.BillingSettled {
		return true
	}
	if current.BillingModel == "" || current.BillingTokens <= 0 {
		return false
	}
	if current.BillingTaskID == "" {
		current.BillingTaskID = h.billingTaskID(current.UpstreamID)
		current.BillingGateway = h.cfg.Prefix
	}
	record := &SeedanceBillingRecord{
		ID:           current.BillingTaskID,
		SourceTask:   current.PublicID,
		UpstreamID:   current.UpstreamID,
		ClientModel:  current.ClientModel,
		BillingModel: current.BillingModel,
		Tokens:       current.BillingTokens,
		CreatedAt:    time.Now().Unix(),
	}
	if err := h.store.PutSeedanceBillingRecord(record); err != nil {
		h.log.Warn("seedance billing record persist failed", zap.String("task_id", current.PublicID), zap.Error(err))
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*h.cfg.Billing.RequestTimeout+time.Second)
	err = h.billing.settle(ctx, key, record)
	cancel()
	if err != nil {
		message := err.Error()
		if len(message) > 512 {
			message = message[:512] + "..."
		}
		_, _ = h.store.Update(current.PublicID, func(stored *Task) {
			stored.BillingAttempts++
			stored.BillingLastError = message
		})
		h.log.Warn("seedance billing settlement failed",
			zap.String("task_id", current.PublicID),
			zap.String("billing_task_id", current.BillingTaskID),
			zap.String("billing_model", current.BillingModel),
			zap.Int64("billing_tokens", current.BillingTokens),
			zap.Int("attempt", current.BillingAttempts+1), zap.Error(err))
		return false
	}
	now := time.Now().Unix()
	_, _ = h.store.Update(current.PublicID, func(stored *Task) {
		stored.BillingAttempts++
		stored.BillingLastError = ""
		stored.BillingSettled = true
		stored.BillingSettledAt = now
	})
	h.pendingKeys.Delete(current.PublicID)
	h.log.Info("seedance billing settled",
		zap.String("task_id", current.PublicID),
		zap.String("billing_task_id", current.BillingTaskID),
		zap.String("billing_model", current.BillingModel),
		zap.Int64("billing_tokens", current.BillingTokens),
		zap.Int("attempt", current.BillingAttempts+1))
	return true
}

func (h *seedanceHandler) retryLoop() {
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

func (h *seedanceHandler) retryPending() {
	if h.billing == nil {
		return
	}
	tasks, err := h.store.ListPendingSeedanceBilling()
	if err != nil {
		h.log.Warn("seedance billing pending scan failed", zap.Error(err))
		return
	}
	fixedKey := strings.TrimSpace(h.cfg.Billing.APIKey)
	for _, task := range tasks {
		if task.BillingGateway != h.cfg.Prefix {
			continue
		}
		var key string
		if fixedKey != "" {
			key = fixedKey
		} else if value, ok := h.pendingKeys.Load(task.PublicID); ok {
			key, _ = value.(string)
		}
		if strings.TrimSpace(key) == "" {
			// Caller-sourced keys are memory-only. After a restart the task
			// remains visible until TTL but no automatic retry is possible.
			continue
		}
		h.settleTask(task, key)
	}
}
