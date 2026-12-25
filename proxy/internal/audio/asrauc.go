package audio

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/sunshow/agentgear/proxy/internal/storage"
	"go.uber.org/zap"
)

const (
	// ASRAUCProtocol selects the native Doubao recording-file recognition
	// (volc.seedasr.auc) submit/query adapter.
	ASRAUCProtocol = "seedasrauc"

	defaultASRAUCUpstream   = "https://openspeech.bytedance.com/api/v3"
	defaultASRAUCResourceID = "volc.seedasr.auc"

	asrAUCSubmitPath = "/api/v3/auc/bigmodel/submit"
	asrAUCQueryPath  = "/api/v3/auc/bigmodel/query"

	asrAUCStatusSuccess = "20000000"
	asrAUCModelName     = "doubao-seed-asr-2.0-auc"
)

// ASRAudioUploader stores decoded base64 audio and returns a URL that the
// Doubao AUC service can fetch. It is only needed for the audio.data extension
// to the native submit request; audio.url callers do not touch S3.
type ASRAudioUploader struct {
	storage  storage.ObjectStorage
	prefix   string
	maxBytes int64
	now      func() time.Time
}

// NewASRAudioUploader creates an uploader. It returns nil when storage is nil.
func NewASRAudioUploader(store storage.ObjectStorage, prefix string, maxBytes int64) *ASRAudioUploader {
	if store == nil {
		return nil
	}
	prefix = strings.TrimLeft(strings.TrimSpace(prefix), "/")
	if prefix == "" {
		prefix = "asr/"
	} else if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	if maxBytes <= 0 {
		maxBytes = defaultASRMaxBody
	}
	return &ASRAudioUploader{
		storage:  store,
		prefix:   prefix,
		maxBytes: maxBytes,
		now:      time.Now,
	}
}

// Upload saves audio bytes under a content-addressed object key and returns
// the public or presigned GET URL produced by the S3 storage implementation.
func (u *ASRAudioUploader) Upload(ctx context.Context, data []byte, format string) (string, error) {
	if u == nil || u.storage == nil {
		return "", fmt.Errorf("audio uploader is not configured")
	}
	if len(data) == 0 {
		return "", fmt.Errorf("audio is empty")
	}
	if u.maxBytes > 0 && int64(len(data)) > u.maxBytes {
		return "", fmt.Errorf("audio is too large")
	}
	contentType, ext := asrAUCFileType(format)
	sum := sha256.Sum256(data)
	key := u.prefix + u.now().UTC().Format("2006/01/02") + "/" + hex.EncodeToString(sum[:]) + ext
	uploadedURL, err := u.storage.Save(ctx, key, contentType, data)
	if err != nil {
		return "", fmt.Errorf("upload audio to S3: %w", err)
	}
	return uploadedURL, nil
}

func asrAUCFileType(format string) (string, string) {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "wav":
		return "audio/wav", ".wav"
	case "mp3":
		return "audio/mpeg", ".mp3"
	case "ogg":
		return "audio/ogg", ".ogg"
	case "pcm":
		return "audio/L16", ".pcm"
	case "spx":
		return "audio/speex", ".spx"
	case "amr":
		return "audio/amr", ".amr"
	case "aac":
		return "audio/aac", ".aac"
	case "m4a":
		return "audio/mp4", ".m4a"
	default:
		return "application/octet-stream", ""
	}
}

// buildASRAUCURLs resolves an ordinary upstream base (for example
// https://openspeech.bytedance.com/api/v3) to the submit and query endpoints.
func buildASRAUCURLs(upstream string) (string, string, error) {
	raw := strings.TrimSpace(upstream)
	if raw == "" {
		raw = defaultASRAUCUpstream
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return "", "", fmt.Errorf("invalid seedasrauc upstream URL %q", raw)
	}
	if scheme := strings.ToLower(parsed.Scheme); scheme != "http" && scheme != "https" {
		return "", "", fmt.Errorf("seedasrauc upstream must use http or https: %q", raw)
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	base := strings.TrimRight(parsed.Path, "/")
	for _, suffix := range []string{asrAUCSubmitPath, asrAUCQueryPath} {
		if strings.HasSuffix(base, suffix) {
			base = strings.TrimSuffix(base, suffix)
			break
		}
	}
	switch {
	case strings.HasSuffix(base, "/api/v3/auc/bigmodel"):
	case strings.HasSuffix(base, "/api/v3/auc"):
		base += "/bigmodel"
	case strings.HasSuffix(base, "/api/v3"):
		base += "/auc/bigmodel"
	case base == "":
		base = "/api/v3/auc/bigmodel"
	default:
		base += "/api/v3/auc/bigmodel"
	}
	parsed.Path = base + "/submit"
	submitURL := parsed.String()
	parsed.Path = base + "/query"
	queryURL := parsed.String()
	return submitURL, queryURL, nil
}

// NewASRAUCAdapter builds the recording-file recognition adapter. It shares
// the ASR handler's store, billing client, stub and retry loop with seedasr.
func NewASRAUCAdapter(cfg ASRConfig, uploader *ASRAudioUploader, logger *zap.Logger) (Adapter, error) {
	cfg.AUC = true
	cfg.Uploader = uploader
	return newASRHandler(cfg, logger)
}

func (h *ASRHandler) aucSubmit(c *gin.Context) {
	contentType := strings.ToLower(strings.TrimSpace(c.GetHeader("Content-Type")))
	isMultipart := strings.HasPrefix(contentType, "multipart/form-data")
	if !isMultipart && !h.requireAUCJSON(c) {
		return
	}
	requestID := strings.TrimSpace(c.GetHeader("X-Api-Request-Id"))
	if requestID == "" {
		requestID = uuid.NewString()
	}
	billingKey, credentialSource, ok := h.aucBillingCredential(c)
	if !ok {
		return
	}
	var body []byte
	if isMultipart {
		var err error
		body, err = h.prepareAUCSubmitMultipart(c)
		if err != nil {
			var uploadErr *asrAUCUploadError
			if errors.As(err, &uploadErr) {
				h.writeAUCError(c, http.StatusBadGateway, "audio_upload_failed", err.Error())
			} else if isHTTPBodyTooLarge(err) {
				h.writeAUCError(c, http.StatusRequestEntityTooLarge, "request_too_large", "request body is too large")
			} else {
				h.writeAUCError(c, http.StatusBadRequest, "invalid_request", err.Error())
			}
			return
		}
	} else {
		raw, err := readLimited(http.MaxBytesReader(c.Writer, c.Request.Body, h.cfg.MaxRequestBytes), h.cfg.MaxRequestBytes)
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				h.writeAUCError(c, http.StatusRequestEntityTooLarge, "request_too_large", "request body is too large")
			} else {
				h.writeAUCError(c, http.StatusBadRequest, "invalid_request", "failed to read request body")
			}
			return
		}
		body, err = h.prepareAUCSubmitBody(c.Request.Context(), raw)
		if err != nil {
			var uploadErr *asrAUCUploadError
			if errors.As(err, &uploadErr) {
				h.writeAUCError(c, http.StatusBadGateway, "audio_upload_failed", err.Error())
			} else {
				h.writeAUCError(c, http.StatusBadRequest, "invalid_audio", err.Error())
			}
			return
		}
	}
	if h.billing != nil {
		if _, found, err := h.store.Get(h.taskID(requestID)); err != nil {
			h.log.Error("seedasrauc billing task lookup failed", zap.String("request_id", requestID), zap.Error(err))
			h.writeAUCError(c, http.StatusInternalServerError, "internal_error", "failed to read billing task")
			return
		} else if found {
			h.writeAUCError(c, http.StatusConflict, "duplicate_request_id", "X-Api-Request-Id has already been used")
			return
		}
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), h.cfg.RequestTimeout)
	defer cancel()
	resp, respBody, err := h.doAUCUpstream(ctx, h.aucSubmitURL, requestID, body, true)
	if err != nil {
		h.log.Warn("seedasrauc submit failed", zap.String("request_id", requestID), zap.Error(err))
		h.writeAUCError(c, http.StatusBadGateway, "asr_upstream_error", "seedasr upstream request failed")
		return
	}
	statusCode := strings.TrimSpace(resp.Header.Get("X-Api-Status-Code"))
	if h.billing != nil && statusCode == asrAUCStatusSuccess {
		task := h.newAUCTask(requestID, credentialSource, billingKey)
		if err := h.store.Put(task); err != nil {
			h.log.Error("seedasrauc billing task persist failed", zap.String("request_id", requestID), zap.Error(err))
		}
	}
	h.log.Info("seedasrauc submit completed",
		zap.String("request_id", requestID),
		zap.String("log_id", resp.Header.Get("X-Tt-Logid")),
		zap.String("status_code", statusCode),
		zap.Int("http_status", resp.StatusCode))
	h.writeAUCUpstreamResponse(c, resp, respBody, requestID)
}

func (h *ASRHandler) aucQuery(c *gin.Context) {
	if !h.requireAUCJSON(c) {
		return
	}
	requestID := strings.TrimSpace(c.GetHeader("X-Api-Request-Id"))
	if requestID == "" {
		h.writeAUCError(c, http.StatusBadRequest, "invalid_request", "X-Api-Request-Id is required")
		return
	}
	billingKey, _, ok := h.aucBillingCredential(c)
	if !ok {
		return
	}
	var task *BillingTask
	if h.billing != nil {
		var found bool
		var err error
		task, found, err = h.store.Get(h.taskID(requestID))
		if err != nil {
			h.log.Error("seedasrauc billing task lookup failed", zap.String("request_id", requestID), zap.Error(err))
			h.writeAUCError(c, http.StatusInternalServerError, "internal_error", "failed to read billing task")
			return
		}
		if !found || (task.CredentialSource == CredentialSourceRequest && !asrCredentialMatches(task.CredentialHash, billingKey)) {
			h.writeAUCError(c, http.StatusNotFound, "task_not_found", "seedasr auc task not found")
			return
		}
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), h.cfg.RequestTimeout)
	defer cancel()
	resp, respBody, err := h.doAUCUpstream(ctx, h.aucQueryURL, requestID, []byte(`{}`), false)
	if err != nil {
		h.log.Warn("seedasrauc query failed", zap.String("request_id", requestID), zap.Error(err))
		h.writeAUCError(c, http.StatusBadGateway, "asr_upstream_error", "seedasr upstream request failed")
		return
	}
	statusCode := strings.TrimSpace(resp.Header.Get("X-Api-Status-Code"))
	if h.billing != nil && task != nil && statusCode == asrAUCStatusSuccess {
		if durationMs := asrAUCQueryDuration(respBody); durationMs > 0 {
			h.recordAUCDuration(task, durationMs, billingKey, resp.Header.Get("X-Tt-Logid"))
		} else {
			h.log.Warn("seedasrauc query succeeded without positive audio duration",
				zap.String("request_id", requestID), zap.String("log_id", resp.Header.Get("X-Tt-Logid")))
		}
	}
	h.writeAUCUpstreamResponse(c, resp, respBody, requestID)
}

func (h *ASRHandler) newAUCTask(requestID, credentialSource, billingKey string) *BillingTask {
	now := time.Now().Unix()
	task := &BillingTask{
		ID:               h.taskID(requestID),
		UpstreamID:       requestID,
		Model:            asrAUCModelName,
		UpstreamModel:    h.cfg.ResourceID,
		Tier:             asrBillingTier,
		BillingModel:     h.cfg.Billing.Model,
		GatewayPrefix:    h.cfg.Prefix,
		CredentialSource: credentialSource,
		Status:           BillingStatusSubmitted,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if credentialSource == CredentialSourceRequest {
		task.CredentialHash = asrCredentialFingerprint(billingKey)
	}
	return task
}

func (h *ASRHandler) recordAUCDuration(task *BillingTask, durationMs int64, billingKey, logID string) {
	if h.billing == nil || task == nil || durationMs <= 0 || task.Status == BillingStatusSettled {
		return
	}
	updated, err := h.store.Update(task.ID, func(stored *BillingTask) {
		if stored.Status == BillingStatusSettled {
			return
		}
		stored.DurationMs = durationMs
		stored.BilledTokens = durationMs
		stored.Status = BillingStatusPending
		stored.LastError = ""
	})
	if err != nil {
		h.log.Error("seedasrauc billing task update failed", zap.String("billing_task_id", task.ID), zap.Error(err))
		return
	}
	if updated.Status == BillingStatusSettled {
		// Another concurrent query already settled this task.
		h.pendingKey.Delete(updated.ID)
		return
	}
	if task.CredentialSource == CredentialSourceRequest && billingKey != "" {
		h.pendingKey.Store(updated.ID, billingKey)
	}
	h.log.Info("seedasrauc recognition completed",
		zap.String("request_id", task.UpstreamID),
		zap.String("log_id", logID),
		zap.String("billing_task_id", updated.ID),
		zap.String("model", updated.Model),
		zap.String("resource_id", h.cfg.ResourceID),
		zap.String("tier", updated.Tier),
		zap.String("billing_model", updated.BillingModel),
		zap.Int64("duration_ms", durationMs),
		zap.Int64("billed_tokens", updated.billingTokens()))
	h.settleTask(updated, billingKey)
}

func (h *ASRHandler) aucBillingCredential(c *gin.Context) (string, string, bool) {
	if h.billing == nil {
		return "", "", true
	}
	if configured := strings.TrimSpace(h.cfg.Billing.APIKey); configured != "" {
		return configured, CredentialSourceConfig, true
	}
	inboundKey := ttsInboundKey(c)
	if inboundKey == "" {
		h.writeAUCError(c, http.StatusUnauthorized, "unauthorized",
			"X-Api-Key or Authorization bearer token is required for billing")
		return "", "", false
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), h.cfg.Billing.RequestTimeout)
	defer cancel()
	if err := h.billing.validateCredential(ctx, inboundKey); err != nil {
		if errors.Is(err, errSub2APIAuth) {
			h.log.Warn("seedasrauc billing credential rejected", zap.Error(err))
			h.writeAUCError(c, http.StatusUnauthorized, "authentication_error", "sub2api rejected the API key")
			return "", "", false
		}
		h.log.Warn("seedasrauc billing preflight failed", zap.Error(err))
		h.writeAUCError(c, http.StatusBadGateway, "billing_unavailable", "seedasr billing preflight failed")
		return "", "", false
	}
	return inboundKey, CredentialSourceRequest, true
}

func (h *ASRHandler) requireAUCJSON(c *gin.Context) bool {
	contentType := strings.ToLower(strings.TrimSpace(c.GetHeader("Content-Type")))
	if contentType != "" && !strings.HasPrefix(contentType, "application/json") {
		h.writeAUCError(c, http.StatusUnsupportedMediaType, "unsupported_media_type", "JSON body required")
		return false
	}
	return true
}

func isHTTPBodyTooLarge(err error) bool {
	var tooLarge *http.MaxBytesError
	return errors.As(err, &tooLarge) || strings.Contains(err.Error(), "request body too large")
}

// prepareAUCSubmitMultipart accepts the common browser/upload shape without
// changing the submit response contract:
//
//	file     required audio file part
//	request  optional JSON object string (defaults model_name to bigmodel)
//	format   optional audio format
//	language optional language
//
// The file is uploaded to S3 and converted to the same official JSON submit
// body used by audio.url/audio.data before it is sent upstream.
func (h *ASRHandler) prepareAUCSubmitMultipart(c *gin.Context) ([]byte, error) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, h.cfg.MaxRequestBytes)
	if err := c.Request.ParseMultipartForm(32 << 20); err != nil {
		return nil, fmt.Errorf("invalid multipart form: %w", err)
	}
	form := c.Request.MultipartForm
	if form == nil {
		return nil, fmt.Errorf("invalid multipart form")
	}
	defer form.RemoveAll()

	files := form.File["file"]
	if len(files) == 0 {
		return nil, fmt.Errorf("file is required")
	}
	if len(files) != 1 {
		return nil, fmt.Errorf("exactly one file is required")
	}
	fileHeader := files[0]
	file, err := fileHeader.Open()
	if err != nil {
		return nil, fmt.Errorf("failed to open uploaded file")
	}
	data, err := readLimited(file, h.cfg.MaxRequestBytes)
	_ = file.Close()
	if err != nil {
		return nil, fmt.Errorf("uploaded file is too large or unreadable")
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("uploaded file is empty")
	}

	rawFormat := asrAUCFirstFormValue(form.Value, "format")
	hint := asrAUCFormatFromFilename(fileHeader.Filename)
	if hint == "" {
		hint = normalizeASRAUCFormat(fileHeader.Header.Get("Content-Type"))
	}
	format, err := canonicalASRAUCFormat(rawFormat, hint, data)
	if err != nil {
		return nil, err
	}
	if h.cfg.Uploader == nil {
		return nil, fmt.Errorf("file upload requires S3 audio upload (enable s3 and configure the audio uploader)")
	}
	uploadedURL, err := h.cfg.Uploader.Upload(c.Request.Context(), data, format)
	if err != nil {
		return nil, &asrAUCUploadError{err: err}
	}

	request := map[string]json.RawMessage{}
	if rawRequest := strings.TrimSpace(asrAUCFirstFormValue(form.Value, "request")); rawRequest != "" {
		if !strings.HasPrefix(rawRequest, "{") {
			return nil, fmt.Errorf("request must be a JSON object")
		}
		if err := json.Unmarshal([]byte(rawRequest), &request); err != nil {
			return nil, fmt.Errorf("request must be a JSON object")
		}
	}
	if _, ok := request["model_name"]; !ok {
		request["model_name"] = json.RawMessage(`"bigmodel"`)
	}
	requestJSON, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}

	audio := map[string]any{"url": uploadedURL, "format": format}
	if language := strings.TrimSpace(asrAUCFirstFormValue(form.Value, "language")); language != "" {
		audio["language"] = language
	}
	audioJSON, err := json.Marshal(audio)
	if err != nil {
		return nil, err
	}
	top := map[string]json.RawMessage{"audio": audioJSON, "request": requestJSON}
	return json.Marshal(top)
}

func asrAUCFirstFormValue(values url.Values, name string) string {
	if len(values[name]) == 0 {
		return ""
	}
	return strings.TrimSpace(values[name][0])
}

func asrAUCFormatFromFilename(name string) string {
	name = strings.TrimSpace(name)
	if index := strings.LastIndexAny(name, `/\`); index >= 0 {
		name = name[index+1:]
	}
	index := strings.LastIndexByte(name, '.')
	if index < 0 || index == len(name)-1 {
		return ""
	}
	return normalizeASRAUCFormat(name[index+1:])
}

func (h *ASRHandler) doAUCUpstream(ctx context.Context, target, requestID string, body []byte, submit bool) (*http.Response, []byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Api-Key", h.cfg.APIKey)
	request.Header.Set("X-Api-Resource-Id", h.cfg.ResourceID)
	request.Header.Set("X-Api-Request-Id", requestID)
	if submit {
		request.Header.Set("X-Api-Sequence", "-1")
	}
	response, err := h.client.Do(request)
	if err != nil {
		return nil, nil, err
	}
	defer response.Body.Close()
	bodyBytes, err := io.ReadAll(io.LimitReader(response.Body, maxResponse+1))
	if err != nil {
		return nil, nil, fmt.Errorf("read asr upstream response: %w", err)
	}
	if len(bodyBytes) > maxResponse {
		return nil, nil, fmt.Errorf("asr upstream response exceeds %d bytes", maxResponse)
	}
	return response, bodyBytes, nil
}

func (h *ASRHandler) writeAUCUpstreamResponse(c *gin.Context, response *http.Response, body []byte, requestID string) {
	c.Header("X-Api-Request-Id", requestID)
	for _, name := range []string{"X-Api-Status-Code", "X-Api-Message", "X-Tt-Logid"} {
		if value := response.Header.Get(name); value != "" {
			c.Header(name, value)
		}
	}
	contentType := response.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/json"
	}
	c.Data(response.StatusCode, contentType, body)
}

func (h *ASRHandler) writeAUCError(c *gin.Context, status int, code, message string) {
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{
		"code":    code,
		"message": message,
	}})
}

func asrAUCQueryDuration(body []byte) int64 {
	var parsed struct {
		AudioInfo struct {
			Duration int64 `json:"duration"`
		} `json:"audio_info"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return 0
	}
	return parsed.AudioInfo.Duration
}

func asrCredentialFingerprint(key string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(key)))
	return hex.EncodeToString(sum[:])
}

func asrCredentialMatches(want, key string) bool {
	if want == "" || key == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(want), []byte(asrCredentialFingerprint(key))) == 1
}

type asrAUCUploadError struct{ err error }

func (e *asrAUCUploadError) Error() string { return e.err.Error() }
func (e *asrAUCUploadError) Unwrap() error { return e.err }

func (h *ASRHandler) prepareAUCSubmitBody(ctx context.Context, raw []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("request body must be a JSON object")
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &top); err != nil {
		return nil, fmt.Errorf("invalid JSON request body")
	}
	audioRaw, ok := top["audio"]
	if !ok || !asrJSONValueSet(audioRaw) {
		return trimmed, nil
	}
	var audio map[string]json.RawMessage
	if err := json.Unmarshal(audioRaw, &audio); err != nil {
		return nil, fmt.Errorf("audio must be a JSON object")
	}
	var rawURL string
	if value, ok := audio["url"]; ok && asrJSONValueSet(value) {
		if err := json.Unmarshal(value, &rawURL); err != nil {
			return nil, fmt.Errorf("audio.url must be a string")
		}
	}
	var rawFormat string
	if value, ok := audio["format"]; ok && asrJSONValueSet(value) {
		if err := json.Unmarshal(value, &rawFormat); err != nil {
			return nil, fmt.Errorf("audio.format must be a string")
		}
	}
	var dataValue string
	hasData := false
	if value, ok := audio["data"]; ok && asrJSONValueSet(value) {
		hasData = true
		if err := json.Unmarshal(value, &dataValue); err != nil {
			return nil, fmt.Errorf("audio.data must be a base64 string")
		}
	}
	if hasData && strings.TrimSpace(rawURL) != "" {
		return nil, fmt.Errorf("audio.url and audio.data are mutually exclusive")
	}
	var payload []byte
	var hint string
	upload := false
	if hasData {
		var err error
		payload, hint, err = decodeASRAUCBase64OrDataURL(dataValue)
		if err != nil {
			return nil, err
		}
		upload = true
	} else if strings.HasPrefix(strings.ToLower(strings.TrimSpace(rawURL)), "data:") {
		var err error
		payload, hint, err = decodeASRAUCDataURL(rawURL)
		if err != nil {
			return nil, err
		}
		upload = true
	}
	if !upload {
		return trimmed, nil
	}
	if h.cfg.Uploader == nil {
		return nil, fmt.Errorf("audio.data requires S3 audio upload (enable s3 and configure the audio uploader)")
	}
	format, err := canonicalASRAUCFormat(rawFormat, hint, payload)
	if err != nil {
		return nil, err
	}
	uploadedURL, err := h.cfg.Uploader.Upload(ctx, payload, format)
	if err != nil {
		return nil, &asrAUCUploadError{err: err}
	}
	urlJSON, _ := json.Marshal(uploadedURL)
	formatJSON, _ := json.Marshal(format)
	audio["url"] = urlJSON
	audio["format"] = formatJSON
	delete(audio, "data")
	audioJSON, err := json.Marshal(audio)
	if err != nil {
		return nil, err
	}
	top["audio"] = audioJSON
	out, err := json.Marshal(top)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func asrJSONValueSet(value json.RawMessage) bool {
	trimmed := bytes.TrimSpace(value)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func decodeASRAUCBase64OrDataURL(value string) ([]byte, string, error) {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(strings.ToLower(value), "data:") {
		return decodeASRAUCDataURL(value)
	}
	data, err := decodeASRBase64(value)
	if err != nil {
		return nil, "", fmt.Errorf("audio.data is not valid base64")
	}
	return data, "", nil
}

func decodeASRAUCDataURL(value string) ([]byte, string, error) {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(strings.ToLower(value), "data:") {
		return nil, "", fmt.Errorf("audio data URL is invalid")
	}
	comma := strings.IndexByte(value, ',')
	if comma < 0 {
		return nil, "", fmt.Errorf("audio data URL is invalid")
	}
	header := value[len("data:"):comma]
	body := value[comma+1:]
	parts := strings.Split(header, ";")
	hint := ""
	if len(parts) > 0 {
		hint = normalizeASRAUCFormat(parts[0])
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
	return data, hint, nil
}

func normalizeASRAUCFormat(value string) string {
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
	case "spx", "speex":
		return "spx"
	case "amr":
		return "amr"
	case "aac":
		return "aac"
	case "m4a", "mp4", "x-m4a":
		return "m4a"
	default:
		return ""
	}
}

func canonicalASRAUCFormat(rawFormat, hint string, data []byte) (string, error) {
	rawFormat = strings.TrimSpace(rawFormat)
	format := normalizeASRAUCFormat(rawFormat)
	if rawFormat != "" && format == "" {
		return "", fmt.Errorf("unsupported audio format %q; use wav, mp3, ogg, spx, amr, aac or m4a", rawFormat)
	}
	if format == "" {
		format = normalizeASRAUCFormat(hint)
	}
	if format == "" {
		format = inferASRAUCFormatFromBytes(data)
	}
	if format == "" {
		return "", fmt.Errorf("audio format is required (wav, mp3, ogg, spx, amr, aac or m4a)")
	}
	return format, nil
}

func inferASRAUCFormatFromBytes(data []byte) string {
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WAVE" {
		return "wav"
	}
	if len(data) >= 4 && string(data[:4]) == "OggS" {
		return "ogg"
	}
	if len(data) >= 5 && string(data[:5]) == "#!AMR" {
		return "amr"
	}
	if len(data) >= 12 && string(data[4:8]) == "ftyp" {
		return "m4a"
	}
	if len(data) >= 2 && data[0] == 0xff && data[1]&0xf6 == 0xf0 {
		return "aac"
	}
	if len(data) >= 3 && string(data[:3]) == "ID3" {
		return "mp3"
	}
	if len(data) >= 2 && data[0] == 0xff && data[1]&0xe0 == 0xe0 {
		return "mp3"
	}
	return ""
}
