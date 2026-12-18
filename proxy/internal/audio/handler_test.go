package audio

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

type fakeArk struct {
	mu          sync.Mutex
	calls       int
	method      string
	path        string
	auth        string
	body        []byte
	status      int
	response    []byte
	contentType string
	handler     func(http.ResponseWriter, *http.Request)
}

func (f *fakeArk) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.calls++
	f.method = r.Method
	f.path = r.URL.Path
	f.auth = r.Header.Get("Authorization")
	f.body = raw
	status, response, contentType, handler := f.status, f.response, f.contentType, f.handler
	f.mu.Unlock()
	if handler != nil {
		handler(w, r)
		return
	}
	if status == 0 {
		status = http.StatusOK
	}
	if contentType == "" {
		contentType = "application/json"
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(status)
	_, _ = w.Write(response)
}

func (f *fakeArk) snapshot() (calls int, method, path, auth string, body []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, f.method, f.path, f.auth, append([]byte(nil), f.body...)
}

// fakeSub2API emulates the slice of sub2api's Seedance billing path the
// agentgear billing client relies on: /v1/usage preflight, create, and status
// polling that forwards to the gateway's stub with the Seedance account key.
type fakeSub2API struct {
	mu sync.Mutex

	engine      http.Handler
	stubPrefix  string
	stubKey     string
	expectedKey string

	failCreate int
	failGet    int

	preflightCalls int
	createCalls    int
	getCalls       int
	billed         int
	billedTokens   []int64
	billedIDs      map[string]bool

	lastCreateModel string
	lastMarker      string
	lastCreateBody  map[string]json.RawMessage
}

func (f *fakeSub2API) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	const tasksPath = "/api/v3/contents/generations/tasks"
	if r.Method == http.MethodGet && r.URL.Path == "/v1/usage" {
		f.mu.Lock()
		f.preflightCalls++
		expected := f.expectedKey
		f.mu.Unlock()
		if !hasBearer(r, expected) {
			writeJSONError(w, http.StatusUnauthorized, "INVALID_API_KEY", "Invalid API key")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"mode":"unrestricted"}`))
		return
	}

	isCreate := r.Method == http.MethodPost && r.URL.Path == tasksPath
	isStatus := r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, tasksPath+"/")
	if !isCreate && !isStatus {
		http.NotFound(w, r)
		return
	}
	f.mu.Lock()
	expected := f.expectedKey
	f.mu.Unlock()
	if !hasBearer(r, expected) {
		writeJSONError(w, http.StatusUnauthorized, "INVALID_API_KEY", "Invalid API key")
		return
	}

	if isCreate {
		f.mu.Lock()
		f.createCalls++
		if f.failCreate > 0 {
			f.failCreate--
			f.mu.Unlock()
			writeJSONError(w, http.StatusInternalServerError, "internal_error", "temporary failure")
			return
		}
		f.mu.Unlock()
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid_request_error", "bad body")
			return
		}
		var body map[string]json.RawMessage
		if err := json.Unmarshal(raw, &body); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid_request_error", "bad json")
			return
		}
		var model, marker string
		_ = json.Unmarshal(body["model"], &model)
		_ = json.Unmarshal(body[billingMarker], &marker)
		f.mu.Lock()
		f.lastCreateModel = model
		f.lastMarker = marker
		f.lastCreateBody = body
		f.mu.Unlock()

		// sub2api's ForwardSeedance only rewrites the top-level model before
		// forwarding to the stub. Simulate that rewrite with the account map.
		body["model"] = json.RawMessage(`"mapped-by-sub2api"`)
		forwarded, _ := json.Marshal(body)
		status, stubBody := f.callStub(http.MethodPost, f.stubPrefix+tasksPath, forwarded)
		if status != http.StatusOK {
			w.WriteHeader(status)
			_, _ = w.Write(stubBody)
			return
		}
		var created struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(stubBody, &created); err != nil || created.ID == "" {
			writeJSONError(w, http.StatusBadGateway, "upstream_error", "stub create returned no id")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(stubBody)
		return
	}

	id, err := url.PathUnescape(strings.TrimPrefix(r.URL.Path, tasksPath+"/"))
	if err != nil || id == "" || strings.Contains(id, "/") {
		writeJSONError(w, http.StatusNotFound, "task_not_found", "task not found")
		return
	}
	f.mu.Lock()
	f.getCalls++
	if f.failGet > 0 {
		f.failGet--
		f.mu.Unlock()
		writeJSONError(w, http.StatusInternalServerError, "internal_error", "temporary failure")
		return
	}
	f.mu.Unlock()

	status, stubBody := f.callStub(http.MethodGet, f.stubPrefix+tasksPath+"/"+url.PathEscape(id), nil)
	if status != http.StatusOK {
		w.WriteHeader(status)
		_, _ = w.Write(stubBody)
		return
	}
	var result struct {
		Status string `json:"status"`
		Usage  struct {
			CompletionTokens int64 `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(stubBody, &result); err != nil {
		writeJSONError(w, http.StatusBadGateway, "upstream_error", "stub status is invalid")
		return
	}
	if result.Status == "succeeded" {
		f.mu.Lock()
		if f.billedIDs == nil {
			f.billedIDs = map[string]bool{}
		}
		if !f.billedIDs[id] {
			f.billedIDs[id] = true
			f.billed++
			f.billedTokens = append(f.billedTokens, result.Usage.CompletionTokens)
		}
		f.mu.Unlock()
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(stubBody)
}

func (f *fakeSub2API) callStub(method, path string, body []byte) (int, []byte) {
	f.mu.Lock()
	engine := f.engine
	stubKey := f.stubKey
	f.mu.Unlock()
	if engine == nil {
		return http.StatusInternalServerError, []byte(`{"error":"stub engine is not set"}`)
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	request := httptest.NewRequest(method, path, reader)
	request.Header.Set("Authorization", "Bearer "+stubKey)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	return recorder.Code, recorder.Body.Bytes()
}

func hasBearer(r *http.Request, key string) bool {
	return key != "" && r.Header.Get("Authorization") == "Bearer "+key
}

func writeJSONError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"error":{"code":"` + code + `","message":"` + message + `"}}`))
}

func newTestHandler(t *testing.T, upstream string, mutate func(*Config)) (*Handler, *gin.Engine) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	cfg := Config{
		Prefix:         "/seedaudio",
		Upstream:       upstream,
		APIKey:         "ark-test-key",
		RequestTimeout: 5 * time.Second,
		StorePath:      filepath.Join(t.TempDir(), "audio_tasks.db"),
		TaskTTL:        time.Hour,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	handler, err := newHandler(cfg, zap.NewNop())
	if err != nil {
		t.Fatalf("newHandler: %v", err)
	}
	t.Cleanup(func() {
		if err := handler.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	engine := gin.New()
	handler.Register(engine)
	return handler, engine
}

func doAudioRequest(engine *gin.Engine, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	return recorder
}

func billingModels() BillingModels {
	return BillingModels{
		Text:           "seed-audio-text",
		Reference:      "seed-audio-reference",
		VideoReference: "seed-audio-video-ref",
		Dubbing:        "seed-audio-dubbing",
		Separation:     "seed-audio-separation",
	}
}

func waitFor(t *testing.T, timeout time.Duration, condition func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return condition()
}

func TestGenerateBillingTiers(t *testing.T) {
	cases := []struct {
		name      string
		content   string
		wantTier  string
		wantAlias string
	}{
		{
			name:      "text to audio",
			content:   `[{"type":"text","text":"rain on a rooftop"}]`,
			wantTier:  TierText,
			wantAlias: "seed-audio-text",
		},
		{
			name:      "reference without video",
			content:   `[{"type":"text","text":"match this voice"},{"type":"audio_url","audio_url":{"url":"https://example.com/ref.wav"},"role":"reference_audio"}]`,
			wantTier:  TierReference,
			wantAlias: "seed-audio-reference",
		},
		{
			name:      "reference with video",
			content:   `[{"type":"text","text":"describe this clip"},{"type":"video_url","video_url":{"url":"https://example.com/ref.mp4"},"role":"reference_video"}]`,
			wantTier:  TierVideoReference,
			wantAlias: "seed-audio-video-ref",
		},
		{
			name:      "video dubbing",
			content:   `[{"type":"video_url","video_url":{"url":"https://example.com/dub.mp4"},"role":"dubbing_video"}]`,
			wantTier:  TierDubbing,
			wantAlias: "seed-audio-dubbing",
		},
		{
			name:      "audio separation",
			content:   `[{"type":"text","text":"split vocals and bgm"},{"type":"audio_url","audio_url":{"url":"https://example.com/mix.wav"},"role":"separate_audio"}]`,
			wantTier:  TierSeparation,
			wantAlias: "seed-audio-separation",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			upstreamID := "cg-" + tc.wantTier
			arkResponse := `{"id":"` + upstreamID + `","model":"doubao-seed-audio-1-5-261128","content":{"audios":[{"url":"https://cdn.example/a.wav"}]},"usage":{"duration_ms":25080,"final_duration_ms":24990}}`
			ark := &fakeArk{response: []byte(arkResponse)}
			arkServer := httptest.NewServer(ark)
			defer arkServer.Close()
			sub := &fakeSub2API{
				stubKey:     "stub-secret",
				expectedKey: "sk-user-key",
				stubPrefix:  "/seedaudio/stub",
			}
			subServer := httptest.NewServer(sub)
			defer subServer.Close()

			var engine *gin.Engine
			handler, builtEngine := newTestHandler(t, arkServer.URL, func(cfg *Config) {
				cfg.APIKey = "ark-test-key"
				cfg.Billing = &BillingConfig{
					Sub2APIURL:    subServer.URL,
					StubAPIKey:    "stub-secret",
					Models:        billingModels(),
					RetryInterval: time.Hour,
				}
			})
			engine = builtEngine
			sub.mu.Lock()
			sub.engine = engine
			sub.mu.Unlock()

			body := `{"model":"doubao-seed-audio-1-5-261128","content":` + tc.content + `}`
			recorder := doAudioRequest(engine, http.MethodPost, "/seedaudio/api/v3/contents/generations", body, map[string]string{
				"Authorization": "Bearer sk-user-key",
				"Content-Type":  "application/json",
			})
			if recorder.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
			}
			if recorder.Body.String() != arkResponse {
				t.Fatalf("response was not relayed verbatim: %s", recorder.Body.String())
			}

			sub.mu.Lock()
			createCalls, getCalls, billed := sub.createCalls, sub.getCalls, sub.billed
			lastModel, lastMarker, tokens := sub.lastCreateModel, sub.lastMarker, append([]int64(nil), sub.billedTokens...)
			preflightCalls := sub.preflightCalls
			sub.mu.Unlock()
			if preflightCalls != 1 || createCalls != 1 || getCalls != 1 || billed != 1 {
				t.Fatalf("unexpected billing calls: preflight=%d create=%d get=%d billed=%d", preflightCalls, createCalls, getCalls, billed)
			}
			if lastModel != tc.wantAlias {
				t.Fatalf("billing model = %q, want %q", lastModel, tc.wantAlias)
			}
			if lastMarker != handler.taskID(upstreamID) || !strings.HasPrefix(lastMarker, "sa_") {
				t.Fatalf("billing marker = %q, want %q", lastMarker, handler.taskID(upstreamID))
			}
			if len(tokens) != 1 || tokens[0] != 26000 {
				t.Fatalf("billed tokens = %#v, want [26000] (25080ms rounded up to whole seconds)", tokens)
			}

			task, found, err := handler.store.Get(lastMarker)
			if err != nil || !found {
				t.Fatalf("stored billing task not found: found=%v err=%v", found, err)
			}
			if task.Status != BillingStatusSettled || task.Tier != tc.wantTier || task.BillingModel != tc.wantAlias ||
				task.DurationMs != 25080 || task.BilledDurationMs != 26000 || task.Attempts != 1 || task.CredentialSource != CredentialSourceRequest ||
				task.UpstreamID != upstreamID || task.UpstreamModel != "doubao-seed-audio-1-5-261128" {
				t.Fatalf("unexpected stored billing task: %#v", task)
			}
			if _, ok := handler.pendingKey.Load(lastMarker); ok {
				t.Fatalf("settled request credential was not cleared from memory")
			}
		})
	}
}

func TestBillableDurationMsRoundsUpToWholeSeconds(t *testing.T) {
	cases := map[int64]int64{
		0:     0,
		1:     1000,
		999:   1000,
		1000:  1000,
		1001:  2000,
		3280:  4000,
		25080: 26000,
		60000: 60000,
	}
	for input, want := range cases {
		if got := billableDurationMs(input); got != want {
			t.Errorf("billableDurationMs(%d) = %d, want %d", input, got, want)
		}
	}
	legacy := &BillingTask{DurationMs: 1234}
	if got := legacy.billingTokens(); got != 2000 {
		t.Errorf("legacy task billingTokens() = %d, want 2000", got)
	}
}

func TestGenerateForwardsRequestAndMapsModel(t *testing.T) {
	arkResponse := `{"id":"cg-1","usage":{"duration_ms":1000}}`
	ark := &fakeArk{response: []byte(arkResponse)}
	arkServer := httptest.NewServer(ark)
	defer arkServer.Close()

	_, engine := newTestHandler(t, arkServer.URL+"/api/v3", func(cfg *Config) {
		cfg.APIKey = "ark-configured-key"
		cfg.Models = map[string]string{
			"doubao-seed-audio-1-5-261128": "ep-20261218-audio",
		}
	})
	body := `{"model":"doubao-seed-audio-1-5-261128","content":[{"type":"text","text":"hello"}],"output_format":"mp3","audio_config":{"sample_rate":48000,"speech_rate":10},"watermark":false,"future_field":{"nested":true}}`
	recorder := doAudioRequest(engine, http.MethodPost, "/seedaudio/v3/contents/generations", body, map[string]string{
		"Content-Type": "application/json",
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if recorder.Body.String() != arkResponse {
		t.Fatalf("response = %s", recorder.Body.String())
	}
	calls, method, path, auth, forwarded := ark.snapshot()
	if calls != 1 || method != http.MethodPost || path != "/api/v3/contents/generations" {
		t.Fatalf("unexpected upstream call: calls=%d method=%s path=%s", calls, method, path)
	}
	if auth != "Bearer ark-configured-key" {
		t.Fatalf("upstream authorization = %q", auth)
	}
	var request map[string]json.RawMessage
	if err := json.Unmarshal(forwarded, &request); err != nil {
		t.Fatalf("decode forwarded body: %v", err)
	}
	if string(request["model"]) != `"ep-20261218-audio"` {
		t.Fatalf("forwarded model = %s", request["model"])
	}
	for _, field := range []string{"content", "output_format", "audio_config", "watermark", "future_field"} {
		if _, ok := request[field]; !ok {
			t.Fatalf("forwarded body lost field %q: %s", field, forwarded)
		}
	}
}

func TestPreflightRejectsInvalidSub2APIKeyBeforeUpstream(t *testing.T) {
	ark := &fakeArk{response: []byte(`{"id":"cg-never","usage":{"duration_ms":10}}`)}
	arkServer := httptest.NewServer(ark)
	defer arkServer.Close()
	sub := &fakeSub2API{
		stubKey:     "stub-secret",
		expectedKey: "sk-correct",
		stubPrefix:  "/seedaudio/stub",
	}
	subServer := httptest.NewServer(sub)
	defer subServer.Close()
	var engine *gin.Engine
	_, engine = newTestHandler(t, arkServer.URL, func(cfg *Config) {
		cfg.Billing = &BillingConfig{
			Sub2APIURL:    subServer.URL + "/api/v3/",
			StubAPIKey:    "stub-secret",
			Models:        billingModels(),
			RetryInterval: time.Hour,
		}
	})
	sub.mu.Lock()
	sub.engine = engine
	sub.mu.Unlock()

	recorder := doAudioRequest(engine, http.MethodPost, "/seedaudio/api/v3/contents/generations",
		`{"model":"m","content":[{"type":"text","text":"hi"}]}`,
		map[string]string{"Authorization": "Bearer sk-wrong", "Content-Type": "application/json"})
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), `"authentication_error"`) {
		t.Fatalf("unexpected error body: %s", recorder.Body.String())
	}
	calls, _, _, _, _ := ark.snapshot()
	if calls != 0 {
		t.Fatalf("upstream was called %d times despite rejected credential", calls)
	}
	sub.mu.Lock()
	preflight, creates := sub.preflightCalls, sub.createCalls
	sub.mu.Unlock()
	if preflight != 1 || creates != 0 {
		t.Fatalf("preflight=%d creates=%d, want 1 and 0", preflight, creates)
	}
}

func TestConfiguredBillingKeyRetriesWithWorker(t *testing.T) {
	ark := &fakeArk{response: []byte(`{"id":"cg-retry","usage":{"duration_ms":4321}}`)}
	arkServer := httptest.NewServer(ark)
	defer arkServer.Close()
	sub := &fakeSub2API{
		stubKey:     "stub-secret",
		expectedKey: "sk-fixed-billing",
		stubPrefix:  "/seedaudio/stub",
		failCreate:  1,
	}
	subServer := httptest.NewServer(sub)
	defer subServer.Close()

	var engine *gin.Engine
	handler, builtEngine := newTestHandler(t, arkServer.URL, func(cfg *Config) {
		cfg.Billing = &BillingConfig{
			Sub2APIURL:    subServer.URL,
			APIKey:        "sk-fixed-billing",
			StubAPIKey:    "stub-secret",
			Models:        billingModels(),
			RetryInterval: 200 * time.Millisecond,
		}
	})
	engine = builtEngine
	sub.mu.Lock()
	sub.engine = engine
	sub.mu.Unlock()

	// In fixed-key mode the caller does not need to send a sub2api bearer;
	// AgentGear uses billing.api_key for its own settlement calls.
	recorder := doAudioRequest(engine, http.MethodPost, "/seedaudio/api/v3/contents/generations",
		`{"model":"m","content":[{"type":"text","text":"hi"}]}`, nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	taskID := handler.taskID("cg-retry")
	task, found, err := handler.store.Get(taskID)
	if err != nil || !found {
		t.Fatalf("billing task not stored: found=%v err=%v", found, err)
	}
	if task.Status != BillingStatusPending || task.Attempts != 1 || !strings.Contains(task.LastError, "HTTP 500") {
		t.Fatalf("inline failure state is wrong: %#v", task)
	}

	if !waitFor(t, 5*time.Second, func() bool {
		current, found, err := handler.store.Get(taskID)
		return err == nil && found && current.Status == BillingStatusSettled
	}) {
		current, _, _ := handler.store.Get(taskID)
		t.Fatalf("billing task did not settle by retry: %#v", current)
	}
	task, _, _ = handler.store.Get(taskID)
	if task.Attempts != 2 || task.LastError != "" || task.SettledAt == 0 {
		t.Fatalf("unexpected retried task state: %#v", task)
	}
	sub.mu.Lock()
	preflight, creates, gets, billed, tokens := sub.preflightCalls, sub.createCalls, sub.getCalls, sub.billed, append([]int64(nil), sub.billedTokens...)
	sub.mu.Unlock()
	if preflight != 0 || creates != 2 || gets != 1 || billed != 1 || len(tokens) != 1 || tokens[0] != 5000 {
		t.Fatalf("unexpected sub2api calls after retry: preflight=%d create=%d get=%d billed=%d tokens=%v",
			preflight, creates, gets, billed, tokens)
	}
}

func TestRequestCredentialRetryAfterStatusFailure(t *testing.T) {
	ark := &fakeArk{response: []byte(`{"id":"cg-retry-get","usage":{"duration_ms":900}}`)}
	arkServer := httptest.NewServer(ark)
	defer arkServer.Close()
	sub := &fakeSub2API{
		stubKey:     "stub-secret",
		expectedKey: "sk-user-key",
		stubPrefix:  "/seedaudio/stub",
		failGet:     1,
	}
	subServer := httptest.NewServer(sub)
	defer subServer.Close()

	var engine *gin.Engine
	handler, builtEngine := newTestHandler(t, arkServer.URL, func(cfg *Config) {
		cfg.APIKey = "ark-test-key"
		cfg.Billing = &BillingConfig{
			Sub2APIURL:    subServer.URL,
			StubAPIKey:    "stub-secret",
			Models:        billingModels(),
			RetryInterval: 200 * time.Millisecond,
		}
	})
	engine = builtEngine
	sub.mu.Lock()
	sub.engine = engine
	sub.mu.Unlock()

	recorder := doAudioRequest(engine, http.MethodPost, "/seedaudio/api/v3/contents/generations",
		`{"model":"m","content":[{"type":"text","text":"hi"}]}`,
		map[string]string{"Authorization": "Bearer sk-user-key", "Content-Type": "application/json"})
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	taskID := handler.taskID("cg-retry-get")
	task, found, err := handler.store.Get(taskID)
	if err != nil || !found {
		t.Fatalf("billing task missing: found=%v err=%v", found, err)
	}
	if task.Status != BillingStatusPending || task.Attempts != 1 || !strings.Contains(task.LastError, "HTTP 500") {
		t.Fatalf("expected pending status failure, got %#v", task)
	}
	if !waitFor(t, 5*time.Second, func() bool {
		current, found, err := handler.store.Get(taskID)
		return err == nil && found && current.Status == BillingStatusSettled
	}) {
		current, _, _ := handler.store.Get(taskID)
		t.Fatalf("request-credential task did not settle by retry: %#v", current)
	}
	sub.mu.Lock()
	preflight, creates, gets, billed, tokens := sub.preflightCalls, sub.createCalls, sub.getCalls, sub.billed, append([]int64(nil), sub.billedTokens...)
	sub.mu.Unlock()
	if preflight != 1 || creates != 2 || gets != 2 || billed != 1 || len(tokens) != 1 || tokens[0] != 1000 {
		t.Fatalf("unexpected calls after retry: preflight=%d create=%d get=%d billed=%d tokens=%v",
			preflight, creates, gets, billed, tokens)
	}
}

func TestUpstreamErrorIsRelayedAndNotBilled(t *testing.T) {
	arkError := `{"error":{"code":"InvalidParameter","message":"bad audio"}}`
	ark := &fakeArk{status: http.StatusBadRequest, response: []byte(arkError)}
	arkServer := httptest.NewServer(ark)
	defer arkServer.Close()
	sub := &fakeSub2API{stubKey: "stub-secret", expectedKey: "sk-fixed", stubPrefix: "/seedaudio/stub"}
	subServer := httptest.NewServer(sub)
	defer subServer.Close()
	var engine *gin.Engine
	handler, builtEngine := newTestHandler(t, arkServer.URL, func(cfg *Config) {
		cfg.Billing = &BillingConfig{
			Sub2APIURL:    subServer.URL,
			APIKey:        "sk-fixed",
			StubAPIKey:    "stub-secret",
			Models:        billingModels(),
			RetryInterval: time.Hour,
		}
	})
	engine = builtEngine
	sub.mu.Lock()
	sub.engine = engine
	sub.mu.Unlock()

	recorder := doAudioRequest(engine, http.MethodPost, "/seedaudio/api/v3/contents/generations",
		`{"model":"m","content":[{"type":"text","text":"hi"}]}`, nil)
	if recorder.Code != http.StatusBadRequest || recorder.Body.String() != arkError {
		t.Fatalf("upstream error not relayed: status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	sub.mu.Lock()
	creates := sub.createCalls
	sub.mu.Unlock()
	if creates != 0 {
		t.Fatalf("billing create was called %d times for a failed generation", creates)
	}
	pending, err := handler.store.ListPending()
	if err != nil || len(pending) != 0 {
		t.Fatalf("unexpected pending tasks after upstream error: %#v err=%v", pending, err)
	}
}

func TestSuccessfulResponseWithoutUsageIsNotBilled(t *testing.T) {
	arkResponse := `{"id":"cg-no-usage","content":{"audios":[]}}`
	ark := &fakeArk{response: []byte(arkResponse)}
	arkServer := httptest.NewServer(ark)
	defer arkServer.Close()
	sub := &fakeSub2API{stubKey: "stub-secret", expectedKey: "sk-fixed", stubPrefix: "/seedaudio/stub"}
	subServer := httptest.NewServer(sub)
	defer subServer.Close()
	var engine *gin.Engine
	handler, builtEngine := newTestHandler(t, arkServer.URL, func(cfg *Config) {
		cfg.Billing = &BillingConfig{
			Sub2APIURL:    subServer.URL,
			APIKey:        "sk-fixed",
			StubAPIKey:    "stub-secret",
			Models:        billingModels(),
			RetryInterval: time.Hour,
		}
	})
	engine = builtEngine
	sub.mu.Lock()
	sub.engine = engine
	sub.mu.Unlock()

	recorder := doAudioRequest(engine, http.MethodPost, "/seedaudio/api/v3/contents/generations",
		`{"model":"m","content":[{"type":"text","text":"hi"}]}`, nil)
	if recorder.Code != http.StatusOK || recorder.Body.String() != arkResponse {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	sub.mu.Lock()
	creates := sub.createCalls
	sub.mu.Unlock()
	if creates != 0 {
		t.Fatalf("billing create was called %d times without usage.duration_ms", creates)
	}
	pending, _ := handler.store.ListPending()
	if len(pending) != 0 {
		t.Fatalf("unexpected pending tasks: %#v", pending)
	}
}

func TestStubCreateAndStatus(t *testing.T) {
	var engine *gin.Engine
	handler, builtEngine := newTestHandler(t, "http://127.0.0.1:1", func(cfg *Config) {
		cfg.RequestTimeout = time.Second
		cfg.Billing = &BillingConfig{
			Sub2APIURL:    "http://127.0.0.1:1",
			StubAPIKey:    "stub-secret",
			Models:        billingModels(),
			RetryInterval: time.Hour,
		}
	})
	engine = builtEngine
	now := time.Now().Unix()
	if err := handler.store.Put(&BillingTask{
		ID:           "sa_manual_1",
		UpstreamID:   "cg-manual",
		Tier:         TierText,
		BillingModel: "seed-audio-text",
		DurationMs:   1234,
		Status:       BillingStatusPending,
		CreatedAt:    now,
		UpdatedAt:    now,
	}); err != nil {
		t.Fatalf("seed billing record: %v", err)
	}

	createBody := `{"model":"seed-audio-text","content":[{"type":"text","text":"seedaudio billing settlement"}],"agentgear_billing_task_id":"sa_manual_1"}`
	auth := map[string]string{"Authorization": "Bearer stub-secret", "Content-Type": "application/json"}

	recorder := doAudioRequest(engine, http.MethodPost, "/seedaudio/stub/api/v3/contents/generations/tasks", createBody, auth)
	if recorder.Code != http.StatusOK {
		t.Fatalf("stub create status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &created); err != nil || created.ID != "sa_manual_1" {
		t.Fatalf("stub create response = %s", recorder.Body.String())
	}
	// Create is idempotent: retries return the same id.
	again := doAudioRequest(engine, http.MethodPost, "/seedaudio/stub/api/v3/contents/generations/tasks", createBody, auth)
	if again.Code != http.StatusOK || again.Body.String() != recorder.Body.String() {
		t.Fatalf("idempotent create differs: status=%d body=%s", again.Code, again.Body.String())
	}

	status := doAudioRequest(engine, http.MethodGet, "/seedaudio/stub/api/v3/contents/generations/tasks/sa_manual_1", "", map[string]string{
		"Authorization": "Bearer stub-secret",
	})
	if status.Code != http.StatusOK {
		t.Fatalf("stub status = %d, body = %s", status.Code, status.Body.String())
	}
	var statusBody struct {
		ID     string `json:"id"`
		Model  string `json:"model"`
		Status string `json:"status"`
		Usage  struct {
			CompletionTokens int64 `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(status.Body.Bytes(), &statusBody); err != nil {
		t.Fatalf("decode stub status: %v", err)
	}
	if statusBody.ID != "sa_manual_1" || statusBody.Model != "seed-audio-text" || statusBody.Status != "succeeded" || statusBody.Usage.CompletionTokens != 2000 {
		t.Fatalf("unexpected stub status: %s", status.Body.String())
	}

	// Auth and validation failures.
	if rec := doAudioRequest(engine, http.MethodPost, "/seedaudio/stub/api/v3/contents/generations/tasks", createBody,
		map[string]string{"Authorization": "Bearer wrong", "Content-Type": "application/json"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong stub key status = %d", rec.Code)
	}
	if rec := doAudioRequest(engine, http.MethodGet, "/seedaudio/stub/api/v3/contents/generations/tasks/sa_manual_1", "",
		map[string]string{"Authorization": "Bearer wrong"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong stub key GET status = %d", rec.Code)
	}
	if rec := doAudioRequest(engine, http.MethodPost, "/seedaudio/stub/api/v3/contents/generations/tasks",
		`{"model":"seed-audio-text","content":[{"type":"text","text":"x"}]}`, auth); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing marker status = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doAudioRequest(engine, http.MethodPost, "/seedaudio/stub/api/v3/contents/generations/tasks",
		`{"agentgear_billing_task_id":"sa_unknown"}`, auth); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown marker status = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doAudioRequest(engine, http.MethodGet, "/seedaudio/stub/api/v3/contents/generations/tasks/sa_unknown", "",
		map[string]string{"Authorization": "Bearer stub-secret"}); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown GET status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestStubUnavailableWhenBillingDisabled(t *testing.T) {
	_, engine := newTestHandler(t, "http://127.0.0.1:1", nil)
	rec := doAudioRequest(engine, http.MethodPost, "/seedaudio/stub/api/v3/contents/generations/tasks",
		`{"agentgear_billing_task_id":"sa_manual_1"}`, map[string]string{"Authorization": "Bearer any"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("stub status = %d, want 404", rec.Code)
	}
}

func TestGenerateRequestValidation(t *testing.T) {
	ark := &fakeArk{response: []byte(`{"id":"cg-1","usage":{"duration_ms":10}}`)}
	arkServer := httptest.NewServer(ark)
	defer arkServer.Close()
	_, engine := newTestHandler(t, arkServer.URL, func(cfg *Config) { cfg.APIKey = "" })
	validType := map[string]string{"Content-Type": "application/json"}
	cases := []struct {
		body        string
		contentType string
		wantStatus  int
	}{
		{body: "", contentType: "application/json", wantStatus: http.StatusBadRequest},
		{body: `[]`, contentType: "application/json", wantStatus: http.StatusBadRequest},
		{body: `{`, contentType: "application/json", wantStatus: http.StatusBadRequest},
		{body: `{"content":[{"type":"text","text":"x"}]}`, contentType: "application/json", wantStatus: http.StatusBadRequest},
		{body: `{"model":"m"}`, contentType: "application/json", wantStatus: http.StatusBadRequest},
		{body: `{"model":"m","content":[]}`, contentType: "application/json", wantStatus: http.StatusBadRequest},
		{body: `{"model":"m","content":["x"]}`, contentType: "application/json", wantStatus: http.StatusBadRequest},
		{body: `{"model":"m","content":[{"type":"text","text":"x"}]}`, contentType: "multipart/form-data; boundary=x", wantStatus: http.StatusUnsupportedMediaType},
	}
	for index, tc := range cases {
		headers := map[string]string{"Authorization": "Bearer ark-test-key", "Content-Type": tc.contentType}
		recorder := doAudioRequest(engine, http.MethodPost, "/seedaudio/api/v3/contents/generations", tc.body, headers)
		if recorder.Code != tc.wantStatus {
			t.Fatalf("case %d: status = %d, want %d, body = %s", index, recorder.Code, tc.wantStatus, recorder.Body.String())
		}
	}
	if rec := doAudioRequest(engine, http.MethodPost, "/seedaudio/api/v3/contents/generations",
		`{"model":"m","content":[{"type":"text","text":"x"}]}`, validType); rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing auth status = %d, want 401", rec.Code)
	}
	calls, _, _, _, _ := ark.snapshot()
	if calls != 0 {
		t.Fatalf("upstream called %d times for invalid requests", calls)
	}
	if rec := doAudioRequest(engine, http.MethodGet, "/seedaudio/api/v3/contents/generations", "", validType); rec.Code != http.StatusNotFound {
		t.Fatalf("GET generate status = %d, want 404", rec.Code)
	}
}

func TestGenerateRequestSizeLimit(t *testing.T) {
	ark := &fakeArk{response: []byte(`{"id":"cg-1","usage":{"duration_ms":10}}`)}
	arkServer := httptest.NewServer(ark)
	defer arkServer.Close()
	_, engine := newTestHandler(t, arkServer.URL, func(cfg *Config) {
		cfg.MaxRequestBytes = 32
	})
	body := `{"model":"m","content":[{"type":"text","text":"` + strings.Repeat("x", 100) + `"}]}`
	rec := doAudioRequest(engine, http.MethodPost, "/seedaudio/api/v3/contents/generations", body,
		map[string]string{"Authorization": "Bearer ark-test-key", "Content-Type": "application/json"})
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413, body = %s", rec.Code, rec.Body.String())
	}
	calls, _, _, _, _ := ark.snapshot()
	if calls != 0 {
		t.Fatalf("upstream called %d times for oversized request", calls)
	}
}

func TestNewHandlerValidatesBillingConfig(t *testing.T) {
	base := Config{Prefix: "/seedaudio", StorePath: filepath.Join(t.TempDir(), "audio.db")}
	if _, err := newHandler(Config{Prefix: ""}, nil); err == nil {
		t.Fatalf("expected prefix error")
	}
	cfg := base
	cfg.Billing = &BillingConfig{Models: billingModels()}
	if _, err := newHandler(cfg, nil); err == nil || !strings.Contains(err.Error(), "sub2api_url") {
		t.Fatalf("expected sub2api_url error, got %v", err)
	}
	cfg.Billing = &BillingConfig{Sub2APIURL: "http://127.0.0.1:1", Models: BillingModels{Text: "only-text"}}
	if _, err := newHandler(cfg, nil); err == nil || !strings.Contains(err.Error(), "video_reference") {
		t.Fatalf("expected missing billing aliases error, got %v", err)
	}
	cfg.Billing = &BillingConfig{Sub2APIURL: "http://127.0.0.1:1", Models: billingModels()}
	if _, err := newHandler(cfg, nil); err == nil || !strings.Contains(err.Error(), "audio.api_key") {
		t.Fatalf("expected audio.api_key error, got %v", err)
	}
	cfg.APIKey = "ark-test-key"
	missingReference := billingModels()
	missingReference.Reference = ""
	cfg.Billing = &BillingConfig{Sub2APIURL: "http://127.0.0.1:1", Models: missingReference}
	if _, err := newHandler(cfg, nil); err == nil || !strings.Contains(err.Error(), "reference") {
		t.Fatalf("expected missing reference alias error, got %v", err)
	}
}
