package proxy

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/sunshow/agentgear/proxy/internal/memory"
	"github.com/sunshow/agentgear/proxy/internal/routing"
	"go.uber.org/zap"
)

var hopByHopHeaders = map[string]bool{
	"Connection":          true,
	"Keep-Alive":          true,
	"Proxy-Authenticate":  true,
	"Proxy-Authorization": true,
	"Te":                  true,
	"Trailer":             true,
	"Transfer-Encoding":   true,
	"Upgrade":             true,
}

func isReverseProxyTraceHeader(canonKey string) bool {
	if strings.HasPrefix(canonKey, "X-Forwarded-") || strings.HasPrefix(canonKey, "Cf-") {
		return true
	}
	switch canonKey {
	case "X-Real-Ip", "Forwarded", "Via", "True-Client-Ip", "X-Client-Ip",
		"Cdn-Loop", "X-Original-Forwarded-For", "X-Scheme", "X-Request-Start":
		return true
	default:
		return false
	}
}

const maxCapturePreviewBytes = 512 * 1024

type resolvedRoutePlan struct {
	matchedRoute  string
	routeAction   string
	blocked       bool
	blockStatus   int
	blockMessage  string
	targets       []routing.Target
	retryStatuses map[int]bool
}

func (h *Handler) resolveRoutePlan(tags []string) (resolvedRoutePlan, []string) {
	if h.routingEngine != nil {
		dec := h.routingEngine.Resolve(h.gatewayName, tags)
		if dec.Matched {
			if routeTag := routing.GetRouteTag(dec.RuleName); routeTag != "" {
				tags = append(tags, routeTag)
			}
			if dec.Action == routing.ActionBlock {
				return resolvedRoutePlan{
					matchedRoute: dec.RuleName,
					routeAction:  string(routing.ActionBlock),
					blocked:      true,
					blockStatus:  dec.BlockStatus,
					blockMessage: dec.BlockMessage,
				}, tags
			}
			return resolvedRoutePlan{
				matchedRoute:  dec.RuleName,
				routeAction:   string(routing.ActionRoute),
				targets:       dec.Targets,
				retryStatuses: dec.RetryStatuses,
			}, tags
		}
	}

	if h.defaultAction == "block" {
		status := h.defaultBlockStatus
		if status == 0 {
			status = http.StatusForbidden
		}
		msg := strings.TrimSpace(h.defaultBlockMessage)
		if msg == "" {
			msg = "No routing rule matched request"
		}
		return resolvedRoutePlan{
			routeAction:  "default_block",
			blocked:      true,
			blockStatus:  status,
			blockMessage: msg,
		}, tags
	}

	authMode := routing.AuthHeaderMode(h.defaultAuthHeader)
	if authMode == "" {
		authMode = routing.AuthHeaderAuto
	}
	return resolvedRoutePlan{
		routeAction: "fallback",
		targets: []routing.Target{
			{
				Name:       "gateway_default",
				Upstream:   h.upstreamURL,
				APIKey:     h.defaultAPIKey,
				AuthHeader: authMode,
			},
		},
		retryStatuses: routing.DefaultRetryStatusSet(nil),
	}, tags
}

func (h *Handler) writeRoutingBlockedResponse(
	c *gin.Context,
	reqCtx *requestContext,
	plan resolvedRoutePlan,
	startTime time.Time,
) {
	status := plan.blockStatus
	if status < 400 || status > 599 {
		status = http.StatusForbidden
	}
	payload := gin.H{
		"type": "error",
		"error": gin.H{
			"type":    "forbidden_error",
			"code":    "routing_blocked",
			"message": plan.blockMessage,
		},
	}

	h.businessLogger.Warn("request blocked by routing policy",
		zap.String("gateway", h.gatewayName),
		zap.String("matched_route", plan.matchedRoute),
		zap.String("action", plan.routeAction),
		zap.Int("status", status),
		zap.Strings("tags", reqCtx.tags),
	)

	durationMs := time.Since(startTime).Milliseconds()
	reqCtx.meta.DurationMs = durationMs
	reqCtx.meta.Response = &ResponseMeta{
		Status:  status,
		Headers: map[string][]string{"Content-Type": {"application/json"}},
	}

	if reqCtx.connInfo != nil && h.memoryStore != nil {
		h.memoryStore.Update(reqCtx.connInfo.ID, func(ci *memory.ConnectionInfo) {
			ci.Status = "blocked"
			ci.DurationMs = durationMs
			ci.EndTime = time.Now()
			ci.ResponseStatus = status
			ci.MatchedRoute = plan.matchedRoute
			ci.RouteAction = plan.routeAction
			ci.ResponseBody = []byte(fmt.Sprintf(`{"type":"error","error":{"type":"forbidden_error","code":"routing_blocked","message":%q}}`, plan.blockMessage))
		})
		if h.wsHub != nil {
			h.wsHub.Broadcast(reqCtx.connInfo)
		}
	}

	if h.logEnabled != nil && h.logEnabled.Load() {
		h.saveLog(reqCtx)
	}

	c.JSON(status, payload)
}

func (h *Handler) stripGatewayPrefix(rawPath string) string {
	if h.gatewayPath == "" || h.gatewayPath == "/" {
		return rawPath
	}
	trimmed := strings.TrimPrefix(rawPath, h.gatewayPath)
	if trimmed == "" {
		return ""
	}
	return trimmed
}

func (h *Handler) buildTargetUpstreamRequest(
	c *gin.Context,
	body []byte,
	target routing.Target,
	tags []string,
	reqCtx *requestContext,
	forceSupportedAcceptEncoding bool,
) (*http.Request, string, error) {
	baseUpstream := strings.TrimSpace(target.Upstream)
	if baseUpstream == "" {
		baseUpstream = strings.TrimSpace(h.upstreamURL)
	}
	if baseUpstream == "" {
		return nil, "", fmt.Errorf("no upstream URL configured for target %q on gateway %q", target.Name, h.gatewayName)
	}

	strippedPath := h.stripGatewayPrefix(c.Request.URL.Path)
	targetURL := routing.JoinUpstreamURL(baseUpstream, strippedPath, c.Request.URL.RawQuery)

	var bodyReader io.Reader
	if len(body) > 0 {
		bodyReader = bytes.NewReader(body)
	}
	proxyReq, err := http.NewRequestWithContext(c.Request.Context(), c.Request.Method, targetURL, bodyReader)
	if err != nil {
		return nil, "", err
	}
	proxyReq.ContentLength = int64(len(body))

	for key, values := range c.Request.Header {
		canon := http.CanonicalHeaderKey(key)
		if hopByHopHeaders[canon] || isReverseProxyTraceHeader(canon) || canon == "Host" || canon == "Content-Length" {
			continue
		}
		for _, value := range values {
			proxyReq.Header.Add(key, value)
		}
	}

	if forceSupportedAcceptEncoding {
		proxyReq.Header.Set("Accept-Encoding", supportedContentEncodings)
	}

	// Apply route target authentication & custom headers
	routing.ApplyAuthHeader(proxyReq.Header, target.APIKey, target.AuthHeader)
	for k, v := range target.Headers {
		if strings.TrimSpace(k) != "" {
			proxyReq.Header.Set(k, v)
		}
	}

	// Apply header_inject transformers if configured
	h.applyRequestHeaderInjections(proxyReq, tags, reqCtx)

	return proxyReq, targetURL, nil
}

func (h *Handler) doWithFailover(
	c *gin.Context,
	client *http.Client,
	body []byte,
	plan resolvedRoutePlan,
	tags []string,
	reqCtx *requestContext,
	forceSupportedAcceptEncoding bool,
) (*http.Response, routing.Target, string, error) {
	targets := plan.targets
	if len(targets) == 0 {
		return nil, routing.Target{}, "", fmt.Errorf("no routing targets available for gateway %q", h.gatewayName)
	}

	var lastResp *http.Response
	var lastTarget routing.Target
	var lastURL string
	var lastErr error

	for i, target := range targets {
		if c.Request.Context().Err() != nil {
			if lastResp != nil {
				_ = lastResp.Body.Close()
			}
			return nil, target, "", c.Request.Context().Err()
		}

		proxyReq, targetURL, buildErr := h.buildTargetUpstreamRequest(c, body, target, tags, reqCtx, forceSupportedAcceptEncoding)
		if buildErr != nil {
			lastErr = buildErr
			lastTarget = target
			if i < len(targets)-1 {
				h.businessLogger.Warn("target request build failed, failing over",
					zap.String("gateway", h.gatewayName),
					zap.String("route", plan.matchedRoute),
					zap.String("target", target.Name),
					zap.Error(buildErr),
				)
				continue
			}
			break
		}

		// Apply session_inject only in non-passthrough mode
		if !h.passthrough && h.sessionInjector != nil && h.transformerRegistry != nil {
			defs := h.transformerRegistry.GetSessionInjectTransformers(tags)
			for _, def := range defs {
				if newBody, ok := h.sessionInjector.Inject(body, proxyReq); ok {
					if !bytes.Equal(newBody, body) {
						body = newBody
						reqCtx.transformedReqBody = newBody
						proxyReq.Body = io.NopCloser(bytes.NewReader(newBody))
						proxyReq.ContentLength = int64(len(newBody))
						if reqCtx.connInfo != nil {
							reqCtx.connInfo.TransformedRequest = true
							reqCtx.connInfo.TransformedRequestBody = newBody
							reqCtx.connInfo.AppliedRequestTransformers = append(reqCtx.connInfo.AppliedRequestTransformers, "session_inject:"+def.Name)
						}
					}
				}
			}
		}

		resp, err := client.Do(proxyReq)
		lastTarget = target
		lastURL = targetURL
		if err != nil {
			lastErr = err
			if i < len(targets)-1 && c.Request.Context().Err() == nil {
				h.businessLogger.Warn("target upstream transport failed, failing over",
					zap.String("gateway", h.gatewayName),
					zap.String("route", plan.matchedRoute),
					zap.String("target", target.Name),
					zap.String("url", targetURL),
					zap.Error(err),
				)
				continue
			}
			return nil, target, targetURL, err
		}

		if i < len(targets)-1 && plan.retryStatuses[resp.StatusCode] {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			h.businessLogger.Warn("target upstream returned retryable status, failing over",
				zap.String("gateway", h.gatewayName),
				zap.String("route", plan.matchedRoute),
				zap.String("target", target.Name),
				zap.String("url", targetURL),
				zap.Int("status", resp.StatusCode),
			)
			continue
		}

		lastResp = resp
		lastErr = nil
		break
	}

	if lastResp == nil {
		if lastErr == nil {
			lastErr = fmt.Errorf("all upstream targets failed")
		}
		return nil, lastTarget, lastURL, lastErr
	}

	return lastResp, lastTarget, lastURL, nil
}

func (h *Handler) handlePassthroughForward(
	c *gin.Context,
	body []byte,
	plan resolvedRoutePlan,
	tags []string,
	reqCtx *requestContext,
	shouldStore bool,
	startTime time.Time,
) {
	// Use ResponseHeaderTimeout instead of total Client.Timeout so long-lived SSE streams are never truncated mid-stream.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if h.timeout > 0 {
		transport.ResponseHeaderTimeout = h.timeout
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   0,
	}

	capturePreview := shouldStore || (h.logEnabled != nil && h.logEnabled.Load())
	// Never overwrite Accept-Encoding in passthrough mode so upstream anti-relay/WAF checks see the exact client headers.
	resp, chosenTarget, targetURL, err := h.doWithFailover(c, client, body, plan, tags, reqCtx, false)
	if err != nil {
		h.businessLogger.Error("passthrough upstream request failed",
			zap.String("gateway", h.gatewayName),
			zap.String("route", plan.matchedRoute),
			zap.String("target", chosenTarget.Name),
			zap.Error(err),
		)
		durationMs := time.Since(startTime).Milliseconds()
		reqCtx.meta.Error = err.Error()
		reqCtx.meta.DurationMs = durationMs
		if reqCtx.connInfo != nil && h.memoryStore != nil {
			h.memoryStore.Update(reqCtx.connInfo.ID, func(ci *memory.ConnectionInfo) {
				ci.Status = "error"
				ci.DurationMs = durationMs
				ci.EndTime = time.Now()
				ci.MatchedRoute = plan.matchedRoute
				ci.RouteAction = plan.routeAction
				ci.TargetName = chosenTarget.Name
				ci.TargetUpstream = targetURL
			})
			if h.wsHub != nil && h.wsHub.HasClients() {
				h.wsHub.Broadcast(reqCtx.connInfo)
			}
		}
		if h.logEnabled != nil && h.logEnabled.Load() {
			h.saveLog(reqCtx)
		}
		c.JSON(http.StatusBadGateway, gin.H{
			"type": "error",
			"error": gin.H{
				"type":    "bad_gateway",
				"message": "upstream request failed: " + err.Error(),
			},
		})
		return
	}
	defer resp.Body.Close()

	for key, values := range resp.Header {
		canon := http.CanonicalHeaderKey(key)
		if hopByHopHeaders[canon] {
			continue
		}
		for _, value := range values {
			c.Writer.Header().Add(key, value)
		}
	}

	h.applyResponseHeaderInjections(c, tags, reqCtx)
	c.Status(resp.StatusCode)

	flusher, canFlush := c.Writer.(http.Flusher)
	isEventStream := strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream")

	var rawPreviewBuf bytes.Buffer
	buf := make([]byte, 32*1024)
	var streamErr error

	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			if capturePreview && rawPreviewBuf.Len() < maxCapturePreviewBytes {
				rem := maxCapturePreviewBytes - rawPreviewBuf.Len()
				if rem > len(chunk) {
					rem = len(chunk)
				}
				rawPreviewBuf.Write(chunk[:rem])
			}
			if _, writeErr := c.Writer.Write(chunk); writeErr != nil {
				streamErr = writeErr
				break
			}
			if canFlush && isEventStream {
				flusher.Flush()
			}
		}
		if readErr != nil {
			if readErr != io.EOF {
				streamErr = readErr
			}
			break
		}
	}
	if canFlush {
		flusher.Flush()
	}

	var readablePreview []byte
	if capturePreview && rawPreviewBuf.Len() > 0 {
		readablePreview = decodePreviewBytesForStore(rawPreviewBuf.Bytes(), resp.Header)
	}

	durationMs := time.Since(startTime).Milliseconds()
	reqCtx.meta.DurationMs = durationMs
	reqCtx.meta.Response = &ResponseMeta{
		Status:  resp.StatusCode,
		Headers: sanitizeHeaders(resp.Header),
	}
	if capturePreview {
		reqCtx.respBody = readablePreview
	}
	if streamErr != nil {
		reqCtx.meta.Error = streamErr.Error()
	}

	h.businessLogger.Info("passthrough request completed",
		zap.String("gateway", h.gatewayName),
		zap.String("matched_route", plan.matchedRoute),
		zap.String("route_action", plan.routeAction),
		zap.String("target", chosenTarget.Name),
		zap.String("upstream_url", targetURL),
		zap.Int("status", resp.StatusCode),
		zap.Int64("duration_ms", durationMs),
	)

	if reqCtx.connInfo != nil && h.memoryStore != nil {
		h.memoryStore.Update(reqCtx.connInfo.ID, func(ci *memory.ConnectionInfo) {
			if streamErr != nil || resp.StatusCode >= 400 {
				ci.Status = "error"
			} else {
				ci.Status = "completed"
			}
			ci.DurationMs = durationMs
			ci.EndTime = time.Now()
			ci.ResponseStatus = resp.StatusCode
			ci.ResponseHeaders = flattenHeaders(resp.Header)
			ci.ResponseBody = readablePreview
			ci.MatchedRoute = plan.matchedRoute
			ci.RouteAction = plan.routeAction
			ci.TargetName = chosenTarget.Name
			ci.TargetUpstream = targetURL
		})
		if h.wsHub != nil && h.wsHub.HasClients() {
			h.wsHub.Broadcast(reqCtx.connInfo)
		}
	}

	if h.logEnabled != nil && h.logEnabled.Load() {
		h.saveLog(reqCtx)
	}
}

func decodePreviewBytesForStore(raw []byte, headers http.Header) []byte {
	if len(raw) == 0 || headers.Get("Content-Encoding") == "" {
		return raw
	}
	reader, closer, err := decodedBodyReader(bytes.NewReader(raw), headers)
	if err != nil {
		return raw
	}
	defer closer()
	decoded, readErr := io.ReadAll(io.LimitReader(reader, maxCapturePreviewBytes))
	if readErr != nil && len(decoded) == 0 {
		return raw
	}
	return decoded
}
