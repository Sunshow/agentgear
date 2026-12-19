package audio

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

type fakeTTSUpstream struct {
	mu          sync.Mutex
	calls       int
	path        string
	apiKey      string
	auth        string
	requestID   string
	body        []byte
	status      int
	contentType string
	response    []byte
}

func (f *fakeTTSUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.calls++
	f.path = r.URL.Path
	f.apiKey = r.Header.Get("X-Api-Key")
	f.auth = r.Header.Get("Authorization")
	f.requestID = r.Header.Get("X-Request-Id")
	f.body = raw
	status, response, contentType := f.status, f.response, f.contentType
	f.mu.Unlock()
	if status == 0 {
		status = http.StatusOK
	}
	if contentType == "" {
		contentType = "text/plain; charset=utf-8"
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(status)
	_, _ = w.Write(response)
}

func (f *fakeTTSUpstream) snapshot() (int, string, string, string, string, []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, f.path, f.apiKey, f.auth, f.requestID, append([]byte(nil), f.body...)
}

func newTestTTSHandler(t *testing.T, upstream string, mutate func(*TTSConfig)) (*TTSHandler, *gin.Engine) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	cfg := TTSConfig{
		Prefix:         "/volc/voice",
		Upstream:       upstream,
		APIKey:         "speech-test-key",
		RequestTimeout: 5 * time.Second,
		StorePath:      filepath.Join(t.TempDir(), "audio_tasks.db"),
		TaskTTL:        time.Hour,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	handler, err := newTTSHandler(cfg, zap.NewNop())
	if err != nil {
		t.Fatalf("newTTSHandler: %v", err)
	}
	engine := gin.New()
	handler.Register(engine)
	return handler, engine
}

func TestCountBillableTTSCharacters(t *testing.T) {
	cases := []struct {
		in   string
		want int64
	}{
		{"", 0},
		{"你好，world!", 11},
		{"日本のアニメ", 8},
		{"A B\n", 4},
		{"<speak>你好</speak>", 19},
		{"[laughs]好", 10},
		{"😀", 1},
	}
	for _, tc := range cases {
		if got := countBillableTTSCharacters(tc.in); got != tc.want {
			t.Errorf("countBillableTTSCharacters(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestParseTTSStreamingPathAndBuildURL(t *testing.T) {
	valid := map[string]string{
		"/api/v3/text-to-speech/voice_a/streaming": "voice_a",
		"/v3/text-to-speech/voice%20b/streaming":   "voice b",
		"/text-to-speech/voice_c/streaming":        "voice_c",
	}
	for path, want := range valid {
		if got := parseTTSStreamingPath(path); got != want {
			t.Errorf("parseTTSStreamingPath(%q) = %q, want %q", path, got, want)
		}
	}
	for _, path := range []string{
		"/api/v3/text-to-speech//streaming",
		"/api/v3/text-to-speech/a/b/streaming",
		"/api/v3/text-to-speech/a",
		"/api/v3/contents/generations",
	} {
		if got := parseTTSStreamingPath(path); got != "" {
			t.Errorf("parseTTSStreamingPath(%q) = %q, want empty", path, got)
		}
	}

	urlCases := map[string]string{
		"https://voice.cn-beijing.volces.com/api/v3": "https://voice.cn-beijing.volces.com/api/v3/text-to-speech/voice_a/streaming",
		"https://voice.cn-beijing.volces.com":        "https://voice.cn-beijing.volces.com/api/v3/text-to-speech/voice_a/streaming",
		"https://voice.cn-beijing.volces.com/api":    "https://voice.cn-beijing.volces.com/api/v3/text-to-speech/voice_a/streaming",
		"https://example.test/custom/streaming":      "https://example.test/custom/streaming",
	}
	for upstream, want := range urlCases {
		if got := buildTTSStreamingURL(upstream, "voice_a"); got != want {
			t.Errorf("buildTTSStreamingURL(%q) = %q, want %q", upstream, got, want)
		}
	}
}

func TestTTSGenerateBilling(t *testing.T) {
	stream := `{"event":"ready","session_id":"sess-1"}` + "\n" +
		`{"event":"audio","audio":"YQ=="}` + "\n" +
		`{"event":"final","is_final":true,"reason":"TTS_STREAM_FINAL_REASON_CLOSED"}` + "\n"
	upstream := &fakeTTSUpstream{response: []byte(stream)}
	upServer := httptest.NewServer(upstream)
	defer upServer.Close()

	sub := &fakeSub2API{
		stubKey:     "stub-secret",
		expectedKey: "sk-user-key",
		stubPrefix:  "/volc/voice/stub",
	}
	subServer := httptest.NewServer(sub)
	defer subServer.Close()

	handler, engine := newTestTTSHandler(t, upServer.URL+"/api/v3", func(cfg *TTSConfig) {
		cfg.Billing = &TTSBillingConfig{
			Sub2APIURL:    subServer.URL,
			Model:         "seed-tts-3",
			StubAPIKey:    "stub-secret",
			RetryInterval: time.Hour,
		}
	})
	sub.mu.Lock()
	sub.engine = engine
	sub.mu.Unlock()

	body := `{"text":"你好，world!","model_id":"doubao-seed-tts-3.0"}`
	recorder := doAudioRequest(engine, http.MethodPost,
		"/volc/voice/api/v3/text-to-speech/voice_1/streaming", body,
		map[string]string{
			"X-Api-Key":    "sk-user-key",
			"Content-Type": "application/json",
			"X-Request-Id": "req-tts-1",
		})
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if recorder.Body.String() != stream {
		t.Fatalf("stream was not relayed verbatim: %q", recorder.Body.String())
	}
	if got := recorder.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Fatalf("content type = %q", got)
	}

	calls, path, apiKey, auth, requestID, raw := upstream.snapshot()
	if calls != 1 || path != "/api/v3/text-to-speech/voice_1/streaming" {
		t.Fatalf("upstream calls=%d path=%q", calls, path)
	}
	if apiKey != "speech-test-key" || auth != "" || requestID != "req-tts-1" {
		t.Fatalf("upstream headers apiKey=%q auth=%q requestID=%q", apiKey, auth, requestID)
	}
	if string(raw) != body {
		t.Fatalf("upstream body changed: %q", string(raw))
	}

	sub.mu.Lock()
	preflight, creates, gets, billed := sub.preflightCalls, sub.createCalls, sub.getCalls, sub.billed
	lastModel, lastMarker := sub.lastCreateModel, sub.lastMarker
	tokens := append([]int64(nil), sub.billedTokens...)
	sub.mu.Unlock()
	if preflight != 1 || creates != 1 || gets != 1 || billed != 1 {
		t.Fatalf("unexpected billing calls: preflight=%d creates=%d gets=%d billed=%d",
			preflight, creates, gets, billed)
	}
	if lastModel != "seed-tts-3" {
		t.Fatalf("billing model = %q, want seed-tts-3", lastModel)
	}
	wantID := handler.taskID("sess-1")
	if lastMarker != wantID || !strings.HasPrefix(lastMarker, "st_") {
		t.Fatalf("billing marker = %q, want %q", lastMarker, wantID)
	}
	if len(tokens) != 1 || tokens[0] != 11 {
		t.Fatalf("billed tokens = %#v, want [11]", tokens)
	}
	task, found, err := handler.store.Get(lastMarker)
	if err != nil || !found {
		t.Fatalf("stored tts billing task not found: found=%v err=%v", found, err)
	}
	if task.Status != BillingStatusSettled || task.Tier != ttsBillingTier || task.BillingModel != "seed-tts-3" ||
		task.BilledTokens != 11 || task.billingTokens() != 11 || task.DurationMs != 0 ||
		task.GatewayPrefix != "/volc/voice" || task.CredentialSource != CredentialSourceRequest ||
		task.UpstreamID != "sess-1" || task.Attempts != 1 {
		t.Fatalf("unexpected stored tts billing task: %#v", task)
	}
}

func TestTTSWithSSMLAndAuthorizationBearer(t *testing.T) {
	stream := "{\"event\":\"ready\",\"session_id\":\"sess-ssml\"}\n" +
		"{\"event\":\"final\",\"is_final\":true}\n"
	upstream := &fakeTTSUpstream{response: []byte(stream)}
	upServer := httptest.NewServer(upstream)
	defer upServer.Close()
	sub := &fakeSub2API{
		stubKey:     "stub-secret",
		expectedKey: "sk-bearer",
		stubPrefix:  "/volc/voice/stub",
	}
	subServer := httptest.NewServer(sub)
	defer subServer.Close()
	_, engine := newTestTTSHandler(t, upServer.URL, func(cfg *TTSConfig) {
		cfg.Billing = &TTSBillingConfig{
			Sub2APIURL: subServer.URL,
			Model:      "seed-tts-3",
			StubAPIKey: "stub-secret",
		}
	})
	sub.mu.Lock()
	sub.engine = engine
	sub.mu.Unlock()

	recorder := doAudioRequest(engine, http.MethodPost,
		"/volc/voice/text-to-speech/voice_1/streaming",
		`{"ssml":"<speak>你好</speak>"}`,
		map[string]string{
			"Authorization": "Bearer sk-bearer",
			"Content-Type":  "application/json",
		})
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	sub.mu.Lock()
	tokens := append([]int64(nil), sub.billedTokens...)
	sub.mu.Unlock()
	if len(tokens) != 1 || tokens[0] != 19 {
		t.Fatalf("billed tokens = %#v, want [19]", tokens)
	}
}

func TestTTSBillingThroughSharedSeedAudioStub(t *testing.T) {
	stream := "{\"event\":\"ready\",\"session_id\":\"sess-shared\"}\n" +
		"{\"event\":\"final\",\"is_final\":true}\n"
	upstream := &fakeTTSUpstream{response: []byte(stream)}
	upServer := httptest.NewServer(upstream)
	defer upServer.Close()
	sub := &fakeSub2API{
		stubKey:     "stub-secret",
		expectedKey: "sk-user-key",
		stubPrefix:  "/volc/ark/stub",
	}
	subServer := httptest.NewServer(sub)
	defer subServer.Close()

	audioHandler, engine := newTestHandler(t, "http://127.0.0.1:1", func(cfg *Config) {
		cfg.Prefix = "/volc/ark"
		cfg.Billing = &BillingConfig{
			Sub2APIURL:    subServer.URL,
			StubAPIKey:    "stub-secret",
			Models:        billingModels(),
			RetryInterval: time.Hour,
		}
	})
	ttsHandler, err := newTTSHandler(TTSConfig{
		Prefix:   "/volc/voice",
		Upstream: upServer.URL + "/api/v3",
		APIKey:   "speech-key",
		Store:    audioHandler.store,
		Billing: &TTSBillingConfig{
			Sub2APIURL: subServer.URL,
			Model:      "seed-tts-3",
		},
	}, zap.NewNop())
	if err != nil {
		t.Fatalf("newTTSHandler: %v", err)
	}
	t.Cleanup(func() { _ = ttsHandler.Close() })
	ttsHandler.Register(engine)
	sub.mu.Lock()
	sub.engine = engine
	sub.mu.Unlock()

	recorder := doAudioRequest(engine, http.MethodPost,
		"/volc/voice/api/v3/text-to-speech/voice_1/streaming",
		`{"text":"你好，world!"}`,
		map[string]string{"X-Api-Key": "sk-user-key", "Content-Type": "application/json"})
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	sub.mu.Lock()
	creates, gets, billed := sub.createCalls, sub.getCalls, sub.billed
	tokens := append([]int64(nil), sub.billedTokens...)
	sub.mu.Unlock()
	if creates != 1 || gets != 1 || billed != 1 || len(tokens) != 1 || tokens[0] != 11 {
		t.Fatalf("billing through shared seedaudio stub failed: creates=%d gets=%d billed=%d tokens=%v",
			creates, gets, billed, tokens)
	}
	taskID := ttsHandler.taskID("sess-shared")
	task, found, err := audioHandler.store.Get(taskID)
	if err != nil || !found || task.BillingModel != "seed-tts-3" ||
		task.GatewayPrefix != "/volc/voice" || task.Status != BillingStatusSettled {
		t.Fatalf("unexpected stored shared-store task: %#v found=%v err=%v", task, found, err)
	}
}

func TestTTSUpstreamErrorIsRelayedAndNotBilled(t *testing.T) {
	upstream := &fakeTTSUpstream{
		status:      http.StatusUnauthorized,
		contentType: "application/json",
		response:    []byte(`{"event":"error","error":{"code":"unauthorized"}}`),
	}
	upServer := httptest.NewServer(upstream)
	defer upServer.Close()
	sub := &fakeSub2API{stubKey: "stub-secret", expectedKey: "sk-user", stubPrefix: "/volc/voice/stub"}
	subServer := httptest.NewServer(sub)
	defer subServer.Close()
	handler, engine := newTestTTSHandler(t, upServer.URL+"/api/v3", func(cfg *TTSConfig) {
		cfg.Billing = &TTSBillingConfig{
			Sub2APIURL: subServer.URL,
			Model:      "seed-tts-3",
			StubAPIKey: "stub-secret",
		}
	})
	sub.mu.Lock()
	sub.engine = engine
	sub.mu.Unlock()
	recorder := doAudioRequest(engine, http.MethodPost,
		"/volc/voice/api/v3/text-to-speech/voice_1/streaming",
		`{"text":"hello"}`,
		map[string]string{"X-Api-Key": "sk-user", "Content-Type": "application/json"})
	if recorder.Code != http.StatusUnauthorized || !strings.Contains(recorder.Body.String(), `"event":"error"`) {
		t.Fatalf("upstream error not relayed: status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	sub.mu.Lock()
	preflight, creates, gets := sub.preflightCalls, sub.createCalls, sub.getCalls
	sub.mu.Unlock()
	if preflight != 1 || creates != 0 || gets != 0 {
		t.Fatalf("unexpected billing calls: preflight=%d creates=%d gets=%d", preflight, creates, gets)
	}
	if pending, _ := handler.store.ListPending(); len(pending) != 0 {
		t.Fatalf("unexpected pending tasks: %#v", pending)
	}
}

func TestTTSIncompleteStreamIsNotBilled(t *testing.T) {
	stream := "{\"event\":\"ready\",\"session_id\":\"sess-incomplete\"}\n" +
		"{\"event\":\"audio\",\"audio\":\"YQ==\"}\n"
	upstream := &fakeTTSUpstream{response: []byte(stream)}
	upServer := httptest.NewServer(upstream)
	defer upServer.Close()
	sub := &fakeSub2API{stubKey: "stub-secret", expectedKey: "sk-user", stubPrefix: "/volc/voice/stub"}
	subServer := httptest.NewServer(sub)
	defer subServer.Close()
	handler, engine := newTestTTSHandler(t, upServer.URL+"/api/v3", func(cfg *TTSConfig) {
		cfg.Billing = &TTSBillingConfig{
			Sub2APIURL: subServer.URL,
			Model:      "seed-tts-3",
			StubAPIKey: "stub-secret",
		}
	})
	sub.mu.Lock()
	sub.engine = engine
	sub.mu.Unlock()
	recorder := doAudioRequest(engine, http.MethodPost,
		"/volc/voice/api/v3/text-to-speech/voice_1/streaming",
		`{"text":"hello"}`,
		map[string]string{"X-Api-Key": "sk-user", "Content-Type": "application/json"})
	if recorder.Code != http.StatusOK || recorder.Body.String() != stream {
		t.Fatalf("response = %d %q", recorder.Code, recorder.Body.String())
	}
	sub.mu.Lock()
	creates, gets := sub.createCalls, sub.getCalls
	sub.mu.Unlock()
	if creates != 0 || gets != 0 {
		t.Fatalf("incomplete stream was billed: creates=%d gets=%d", creates, gets)
	}
	if pending, _ := handler.store.ListPending(); len(pending) != 0 {
		t.Fatalf("unexpected pending tasks: %#v", pending)
	}
}

func TestTTSRequestValidation(t *testing.T) {
	upstream := &fakeTTSUpstream{response: []byte(`{"event":"final","is_final":true}`)}
	upServer := httptest.NewServer(upstream)
	defer upServer.Close()
	_, engine := newTestTTSHandler(t, upServer.URL, func(cfg *TTSConfig) {
		cfg.Billing = &TTSBillingConfig{
			Sub2APIURL: "http://127.0.0.1:1",
			Model:      "seed-tts-3",
		}
	})
	path := "/volc/voice/api/v3/text-to-speech/voice_1/streaming"
	cases := []struct {
		name    string
		body    string
		headers map[string]string
		status  int
	}{
		{"invalid json", `{`, map[string]string{"Content-Type": "application/json"}, http.StatusBadRequest},
		{"missing text", `{}`, map[string]string{"Content-Type": "application/json"}, http.StatusBadRequest},
		{"both text and ssml", `{"text":"hi","ssml":"<speak>hi</speak>"}`, map[string]string{"Content-Type": "application/json"}, http.StatusBadRequest},
		{"unsupported model", `{"text":"hi","model_id":"other-model"}`, map[string]string{"Content-Type": "application/json"}, http.StatusBadRequest},
		{"multipart", `--x`, map[string]string{"Content-Type": "multipart/form-data"}, http.StatusUnsupportedMediaType},
		{"missing caller key", `{"text":"hi"}`, map[string]string{"Content-Type": "application/json"}, http.StatusUnauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := doAudioRequest(engine, http.MethodPost, path, tc.body, tc.headers)
			if recorder.Code != tc.status {
				t.Fatalf("status = %d, want %d, body=%s", recorder.Code, tc.status, recorder.Body.String())
			}
		})
	}
	if calls, _, _, _, _, _ := upstream.snapshot(); calls != 0 {
		t.Fatalf("invalid requests reached upstream: %d", calls)
	}
}

func TestTTSFixedKeyRetryWithWorker(t *testing.T) {
	stream := "{\"event\":\"ready\",\"session_id\":\"sess-retry\"}\n" +
		"{\"event\":\"final\",\"is_final\":true}\n"
	upstream := &fakeTTSUpstream{response: []byte(stream)}
	upServer := httptest.NewServer(upstream)
	defer upServer.Close()
	sub := &fakeSub2API{
		stubKey:     "stub-secret",
		expectedKey: "sk-fixed",
		stubPrefix:  "/volc/voice/stub",
		failGet:     1,
	}
	subServer := httptest.NewServer(sub)
	defer subServer.Close()
	handler, engine := newTestTTSHandler(t, upServer.URL, func(cfg *TTSConfig) {
		cfg.Billing = &TTSBillingConfig{
			Sub2APIURL:    subServer.URL,
			APIKey:        "sk-fixed",
			Model:         "seed-tts-3",
			StubAPIKey:    "stub-secret",
			RetryInterval: 200 * time.Millisecond,
		}
	})
	sub.mu.Lock()
	sub.engine = engine
	sub.mu.Unlock()
	recorder := doAudioRequest(engine, http.MethodPost,
		"/volc/voice/api/v3/text-to-speech/voice_1/streaming",
		`{"text":"hello"}`,
		map[string]string{"Content-Type": "application/json"})
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	taskID := handler.taskID("sess-retry")
	task, found, err := handler.store.Get(taskID)
	if err != nil || !found || task.Status != BillingStatusPending || task.Attempts != 1 {
		t.Fatalf("expected pending task after failed status, got %#v (found=%v err=%v)", task, found, err)
	}
	if !waitFor(t, 5*time.Second, func() bool {
		current, found, err := handler.store.Get(taskID)
		return err == nil && found && current.Status == BillingStatusSettled
	}) {
		current, _, _ := handler.store.Get(taskID)
		t.Fatalf("task did not settle by retry: %#v", current)
	}
	sub.mu.Lock()
	preflight, creates, gets := sub.preflightCalls, sub.createCalls, sub.getCalls
	tokens := append([]int64(nil), sub.billedTokens...)
	sub.mu.Unlock()
	if preflight != 0 || creates != 2 || gets != 2 || len(tokens) != 1 || tokens[0] != 5 {
		t.Fatalf("unexpected calls preflight=%d creates=%d gets=%d tokens=%v",
			preflight, creates, gets, tokens)
	}
}

func TestTTSBillingConfigValidation(t *testing.T) {
	base := TTSConfig{
		Prefix:    "/volc/voice",
		APIKey:    "speech-key",
		StorePath: filepath.Join(t.TempDir(), "audio_tasks.db"),
	}
	handler, err := newTTSHandler(base, zap.NewNop())
	if err != nil {
		t.Fatalf("base config should open store: %v", err)
	}
	_ = handler.Close()
	noKey := base
	noKey.APIKey = ""
	if _, err := newTTSHandler(noKey, zap.NewNop()); err == nil || !strings.Contains(err.Error(), "tts.api_key") {
		t.Fatalf("expected tts.api_key error, got %v", err)
	}
	noURL := base
	noURL.Billing = &TTSBillingConfig{Model: "seed-tts-3"}
	if _, err := newTTSHandler(noURL, zap.NewNop()); err == nil || !strings.Contains(err.Error(), "sub2api_url") {
		t.Fatalf("expected sub2api_url error, got %v", err)
	}
	noModel := base
	noModel.Billing = &TTSBillingConfig{Sub2APIURL: "http://127.0.0.1:1"}
	if _, err := newTTSHandler(noModel, zap.NewNop()); err == nil || !strings.Contains(err.Error(), "billing.model") {
		t.Fatalf("expected billing.model error, got %v", err)
	}
}

// Ensure JSON marshalling of a TTS billing task keeps billed tokens.
func TestTTSBillingTaskJSON(t *testing.T) {
	task := &BillingTask{BilledTokens: 11, GatewayPrefix: "/volc/voice"}
	raw, err := json.Marshal(task)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded BillingTask
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if decoded.billingTokens() != 11 || decoded.GatewayPrefix != "/volc/voice" {
		t.Fatalf("decoded = %#v", decoded)
	}
}
