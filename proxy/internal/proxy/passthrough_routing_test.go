package proxy

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/sunshow/agentgear/proxy/internal/routing"
	"github.com/sunshow/agentgear/proxy/internal/tagging"
)

func TestPassthroughRouting_UARoutingFailoverBlockAndOpenAISSE(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var pool1Calls atomic.Int32
	pool1RateLimited := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pool1Calls.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"rate limit"}}`))
	}))
	defer pool1RateLimited.Close()

	pool1Backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer sk-codex-backup" {
			t.Errorf("expected Bearer sk-codex-backup, got %q", got)
		}
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("expected /v1/chat/completions, got %q", r.URL.Path)
		}
		// Verify OpenAI SSE without "event:" lines preserves double-newline "\n\n" framing
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hel\"}}]}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"lo\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer pool1Backup.Close()

	var claudeReceivedBody string
	var claudeReceivedAcceptEncoding string
	var claudeReceivedXFF string
	claudePool := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Api-Key"); got != "sk-claude-pool" {
			t.Errorf("expected X-Api-Key sk-claude-pool, got %q", got)
		}
		claudeReceivedAcceptEncoding = r.Header.Get("Accept-Encoding")
		claudeReceivedXFF = r.Header.Get("X-Forwarded-For")
		b, _ := io.ReadAll(r.Body)
		claudeReceivedBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"msg_123","type":"message"}`))
	}))
	defer claudePool.Close()

	taggingEngine := tagging.NewEngine(tagging.Config{})
	en := true
	routingEngine := routing.NewEngine(routing.Config{
		Rules: []routing.Rule{
			{
				Name:     "codex_pool",
				Priority: 10,
				Enabled:  &en,
				Tags:     []string{"$a_codex"},
				Action:   routing.ActionRoute,
				Strategy: routing.StrategyFailover,
				Targets: []routing.Target{
					{Name: "codex-primary-429", Upstream: pool1RateLimited.URL, APIKey: "sk-codex-primary"},
					{Name: "codex-backup", Upstream: pool1Backup.URL, APIKey: "sk-codex-backup"},
				},
			},
			{
				Name:     "claude_pool",
				Priority: 20,
				Enabled:  &en,
				Tags:     []string{"$a_claudecode"},
				Action:   routing.ActionRoute,
				Targets: []routing.Target{
					{Name: "claude-target", Upstream: claudePool.URL, APIKey: "sk-claude-pool", AuthHeader: routing.AuthHeaderXAPIKey},
				},
			},
		},
	})

	handler := NewHandler(Config{
		GatewayName:         "sub2api-router",
		GatewayPath:         "/router",
		Passthrough:         true,
		DefaultAction:       "block",
		DefaultBlockStatus:  http.StatusForbidden,
		DefaultBlockMessage: "UA not allowed in this sub2api account",
		Timeout:             5 * time.Second,
		TaggingEngine:       taggingEngine,
		RoutingEngine:       routingEngine,
	})

	router := gin.New()
	router.Any("/router/*path", handler.ProxyRequest)

	// Case 1: Codex CLI UA -> hits codex_pool -> primary returns 429 -> fails over to backup -> preserves OpenAI SSE "\n\n"
	req1 := httptest.NewRequest(http.MethodPost, "/router/v1/chat/completions", strings.NewReader(`{"model":"gpt-5","stream":true}`))
	req1.Header.Set("User-Agent", "codex_cli_rs/0.177.3 (Ubuntu 22.4.0; x86_64)")
	req1.Header.Set("Authorization", "Bearer sk-sub2api-placeholder")
	rec1 := httptest.NewRecorder()
	router.ServeHTTP(rec1, req1)

	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200 after 429 failover, got %d: %s", rec1.Code, rec1.Body.String())
	}
	if pool1Calls.Load() != 1 {
		t.Fatalf("expected primary to be tried once before failover, got %d", pool1Calls.Load())
	}
	wantSSE := "data: {\"choices\":[{\"delta\":{\"content\":\"Hel\"}}]}\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"lo\"}}]}\n\ndata: [DONE]\n\n"
	if rec1.Body.String() != wantSSE {
		t.Fatalf("SSE framing altered:\ngot:  %q\nwant: %q", rec1.Body.String(), wantSSE)
	}

	// Case 2: Claude Code UA -> hits claude_pool -> raw body preserved untouched (even with "<system-reminder>...ExitSpecMode")
	rawClaudeBody := `{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":[{"type":"text","text":"<system-reminder>use the ExitSpecMode tool</system-reminder>"}]}]}`
	req2 := httptest.NewRequest(http.MethodPost, "/router/v1/messages", strings.NewReader(rawClaudeBody))
	req2.Header.Set("User-Agent", "claude-cli/1.0.50")
	req2.Header.Set("X-Api-Key", "sk-sub2api-placeholder")
	req2.Header.Set("Accept-Encoding", "gzip")
	req2.Header.Set("X-Forwarded-For", "119.8.189.120")
	req2.Header.Set("X-Real-Ip", "119.8.189.120")
	req2.Header.Set("X-Forwarded-Proto", "https")
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, req2)

	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 for Claude Code UA, got %d: %s", rec2.Code, rec2.Body.String())
	}
	if claudeReceivedBody != rawClaudeBody {
		t.Fatalf("expected passthrough not to mutate body:\ngot:  %s\nwant: %s", claudeReceivedBody, rawClaudeBody)
	}
	if claudeReceivedAcceptEncoding != "gzip" {
		t.Fatalf("expected Accept-Encoding gzip preserved untouched, got %q", claudeReceivedAcceptEncoding)
	}
	if claudeReceivedXFF != "" {
		t.Fatalf("expected X-Forwarded-For stripped before upstream, got %q", claudeReceivedXFF)
	}

	// Case 3: Unmatched UA -> default_action="block" returns 403
	req3 := httptest.NewRequest(http.MethodPost, "/router/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-6"}`))
	req3.Header.Set("User-Agent", "curl/8.4.0")
	rec3 := httptest.NewRecorder()
	router.ServeHTTP(rec3, req3)

	if rec3.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unmatched UA, got %d: %s", rec3.Code, rec3.Body.String())
	}
	if !strings.Contains(rec3.Body.String(), "UA not allowed in this sub2api account") {
		t.Fatalf("expected custom block message, got %s", rec3.Body.String())
	}
}
