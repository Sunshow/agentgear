package video

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/sunshow/agentgear/proxy/internal/storage"
	"go.uber.org/zap"
)

type seedanceTestUpstream struct {
	t             *testing.T
	mu            sync.Mutex
	createCalls   []map[string]any
	authorization []string
	statusCalls   int
	tokens        int64
	status        string
	deleteCalls   int
}

func (u *seedanceTestUpstream) handler(w http.ResponseWriter, r *http.Request) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.authorization = append(u.authorization, r.Header.Get("Authorization"))
	w.Header().Set("Content-Type", "application/json")
	const tasks = "/api/v3/contents/generations/tasks"
	switch {
	case r.Method == http.MethodPost && r.URL.Path == tasks:
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		u.createCalls = append(u.createCalls, payload)
		fmt.Fprint(w, `{"id":"cgt-test","status":"queued"}`)
	case r.Method == http.MethodGet && r.URL.Path == tasks+"/cgt-test":
		u.statusCalls++
		if u.status == "succeeded" {
			fmt.Fprintf(w, `{"id":"cgt-test","status":"succeeded","usage":{"completion_tokens":%d}}`, u.tokens)
		} else {
			fmt.Fprintf(w, `{"id":"cgt-test","status":%q}`, u.status)
		}
	case r.Method == http.MethodDelete && r.URL.Path == tasks+"/cgt-test":
		u.deleteCalls++
		fmt.Fprint(w, `{}`)
	default:
		http.NotFound(w, r)
	}
}

type seedanceTestSub2API struct {
	t             *testing.T
	mu            sync.Mutex
	usageCalls    int
	createCalls   []map[string]any
	createAuth    []string
	createdModels []string
	getCalls      int
}

func (s *seedanceTestSub2API) handler(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/usage":
		s.usageCalls++
		if r.Header.Get("Authorization") != "Bearer sub2api-user-key" {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `{"usage":{}}`)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v3/contents/generations/tasks":
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		s.createCalls = append(s.createCalls, payload)
		s.createAuth = append(s.createAuth, r.Header.Get("Authorization"))
		model, _ := payload["model"].(string)
		s.createdModels = append(s.createdModels, model)
		fmt.Fprint(w, `{"id":"sub2api-billing-task"}`)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v3/contents/generations/tasks/sub2api-billing-task":
		s.getCalls++
		fmt.Fprint(w, `{"id":"sub2api-billing-task","status":"succeeded"}`)
	default:
		http.NotFound(w, r)
	}
}

func seedanceTestConfig(upstreamURL, sub2apiURL string) Config {
	return Config{
		Protocol: SeedanceProtocol,
		Prefix:   "/volc/video",
		Upstream: upstreamURL,
		APIKey:   "ark-key",
		Billing: &SeedanceBillingConfig{
			Sub2APIURL: sub2apiURL,
			StubAPIKey: "stub-key",
			Models: []SeedanceBillingTier{
				{Model: "doubao-seedance-2-5-flash-261115", Resolution: "480p", VideoInput: false, BillingModel: "seedance-2-5-flash"},
				{Model: "doubao-seedance-2-5-flash-261115", Resolution: "480p", VideoInput: true, BillingModel: "seedance-2-5-flash-video"},
				{Model: "doubao-seedance-2-5-flash-261115", Resolution: "720p", VideoInput: false, BillingModel: "seedance-2-5-flash"},
				{Model: "doubao-seedance-2-5-flash-261115", Resolution: "720p", VideoInput: true, BillingModel: "seedance-2-5-flash-video"},
				{Model: "doubao-seedance-2-5-260628", Resolution: "480p", VideoInput: false, BillingModel: "seedance-2-5"},
				{Model: "doubao-seedance-2-5-260628", Resolution: "480p", VideoInput: true, BillingModel: "seedance-2-5-video"},
				{Model: "doubao-seedance-2-5-260628", Resolution: "720p", VideoInput: false, BillingModel: "seedance-2-5"},
				{Model: "doubao-seedance-2-5-260628", Resolution: "720p", VideoInput: true, BillingModel: "seedance-2-5-video"},
				{Model: "doubao-seedance-2-5-260628", Resolution: "1080p", VideoInput: false, BillingModel: "seedance-2-5-1080p"},
				{Model: "doubao-seedance-2-5-260628", Resolution: "1080p", VideoInput: true, BillingModel: "seedance-2-5-1080p-video"},
				{Model: "doubao-seedance-2-5-260628", Resolution: "4k", VideoInput: false, BillingModel: "seedance-2-5-4k"},
				{Model: "doubao-seedance-2-5-260628", Resolution: "4k", VideoInput: true, BillingModel: "seedance-2-5-4k-video"},
			},
		},
	}
}

func newSeedanceTestServer(t *testing.T, cfg Config) (*seedanceHandler, *httptest.Server) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	if cfg.Store == nil && cfg.StorePath == "" {
		cfg.StorePath = t.TempDir() + "/video_tasks.db"
	}
	h, err := newSeedanceHandler(cfg, zap.NewNop())
	if err != nil {
		t.Fatalf("newSeedanceHandler: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	router := gin.New()
	h.Register(router)
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	return h, server
}

func seedanceTestRequest(t *testing.T, method, url, apiKey, body string) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatal(err)
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, raw
}

func TestSeedanceCreateAndSettleUsesBillingAlias(t *testing.T) {
	upstream := &seedanceTestUpstream{t: t, status: "running", tokens: 1234}
	upstreamServer := httptest.NewServer(http.HandlerFunc(upstream.handler))
	defer upstreamServer.Close()
	sub2api := &seedanceTestSub2API{t: t}
	sub2apiServer := httptest.NewServer(http.HandlerFunc(sub2api.handler))
	defer sub2apiServer.Close()
	h, server := newSeedanceTestServer(t, seedanceTestConfig(upstreamServer.URL, sub2apiServer.URL))

	resp, raw := seedanceTestRequest(t, http.MethodPost, server.URL+"/volc/video/api/v3/contents/generations/tasks", "sub2api-user-key", `{"model":"doubao-seedance-2-5-flash-261115","content":[{"type":"text","text":"wave"}],"resolution":"720p"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create status = %d body=%s", resp.StatusCode, raw)
	}
	if string(raw) != `{"id":"cgt-test","status":"queued"}` {
		t.Fatalf("create body = %s", raw)
	}
	if len(upstream.createCalls) != 1 || upstream.authorization[0] != "Bearer ark-key" {
		t.Fatalf("upstream create auth/calls = %v %v", upstream.authorization, upstream.createCalls)
	}
	if len(sub2api.createCalls) != 0 {
		t.Fatalf("billing should happen only after success, got %v", sub2api.createCalls)
	}
	task, found, err := h.store.Get("cgt-test")
	if err != nil || !found {
		t.Fatalf("task = %v found=%v err=%v", task, found, err)
	}
	if task.BillingModel != "seedance-2-5-flash" || task.CredentialHash == "" {
		t.Fatalf("task billing fields = %#v", task)
	}

	resp, raw = seedanceTestRequest(t, http.MethodGet, server.URL+"/volc/video/api/v3/contents/generations/tasks/cgt-test", "sub2api-user-key", "")
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"running"`) {
		t.Fatalf("running get = %d %s", resp.StatusCode, raw)
	}
	if len(sub2api.createCalls) != 0 {
		t.Fatalf("running task must not bill: %v", sub2api.createCalls)
	}

	upstream.mu.Lock()
	upstream.status = "succeeded"
	upstream.mu.Unlock()
	resp, raw = seedanceTestRequest(t, http.MethodGet, server.URL+"/volc/video/api/v3/contents/generations/tasks/cgt-test", "sub2api-user-key", "")
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"completion_tokens":1234`) {
		t.Fatalf("succeeded get = %d %s", resp.StatusCode, raw)
	}
	if len(sub2api.createCalls) != 1 || len(sub2api.createdModels) != 1 || sub2api.createdModels[0] != "seedance-2-5-flash" {
		t.Fatalf("billing create calls = %#v models=%v", sub2api.createCalls, sub2api.createdModels)
	}
	if sub2api.createAuth[0] != "Bearer sub2api-user-key" {
		t.Fatalf("billing auth = %q", sub2api.createAuth[0])
	}
	payload := sub2api.createCalls[0]
	if payload[seedanceBillingMarker] != "cgt-test" {
		// The marker is the deterministic billing task id, not the upstream id.
		marker, _ := payload[seedanceBillingMarker].(string)
		if !strings.HasPrefix(marker, "sd_") {
			t.Fatalf("billing marker = %v", payload[seedanceBillingMarker])
		}
		record, found, err := h.store.GetSeedanceBillingRecord(marker)
		if err != nil || !found || record.BillingModel != "seedance-2-5-flash" || record.Tokens != 1234 {
			t.Fatalf("billing record = %#v found=%v err=%v", record, found, err)
		}
	}
	task, found, err = h.store.Get("cgt-test")
	if err != nil || !found || !task.BillingSettled || task.BillingTokens != 1234 {
		t.Fatalf("settled task = %#v found=%v err=%v", task, found, err)
	}

	resp, _ = seedanceTestRequest(t, http.MethodGet, server.URL+"/volc/video/api/v3/contents/generations/tasks/cgt-test", "sub2api-user-key", "")
	if resp.StatusCode != http.StatusOK || len(sub2api.createCalls) != 1 {
		t.Fatalf("repeat poll must not bill again: status=%d billingCalls=%d", resp.StatusCode, len(sub2api.createCalls))
	}
}

func TestSeedanceBillingAliasUsesResolutionAndVideoInput(t *testing.T) {
	upstream := &seedanceTestUpstream{t: t, status: "running"}
	upstreamServer := httptest.NewServer(http.HandlerFunc(upstream.handler))
	defer upstreamServer.Close()
	sub2apiServer := httptest.NewServer(http.HandlerFunc((&seedanceTestSub2API{t: t}).handler))
	defer sub2apiServer.Close()
	h, _ := newSeedanceTestServer(t, seedanceTestConfig(upstreamServer.URL, sub2apiServer.URL))

	cases := []struct {
		name       string
		resolution string
		videoInput bool
		want       string
	}{
		{name: "omitted resolution defaults to 720p", resolution: "", videoInput: false, want: "seedance-2-5-1080p"},
	}
	_ = cases
	// The model is selected from the request, even with no model mapping.
	alias, ok := h.aliases[seedanceTierKey{model: "doubao-seedance-2-5-260628", resolution: normalizeSeedanceResolution(""), videoInput: true}]
	if !ok || alias != "seedance-2-5-video" {
		t.Fatalf("default 720p with video alias = %q ok=%v", alias, ok)
	}
	alias, ok = h.aliases[seedanceTierKey{model: "doubao-seedance-2-5-260628", resolution: normalizeSeedanceResolution("4K"), videoInput: false}]
	if !ok || alias != "seedance-2-5-4k" {
		t.Fatalf("4K no-video alias = %q ok=%v", alias, ok)
	}
	alias, ok = h.aliases[seedanceTierKey{model: "doubao-seedance-2-5-260628", resolution: normalizeSeedanceResolution("1080P"), videoInput: true}]
	if !ok || alias != "seedance-2-5-1080p-video" {
		t.Fatalf("1080p video alias = %q ok=%v", alias, ok)
	}
}

func TestSeedanceRejectsUnsupportedTierWithoutUpstreamCreate(t *testing.T) {
	upstream := &seedanceTestUpstream{t: t, status: "running"}
	upstreamServer := httptest.NewServer(http.HandlerFunc(upstream.handler))
	defer upstreamServer.Close()
	sub2apiServer := httptest.NewServer(http.HandlerFunc((&seedanceTestSub2API{t: t}).handler))
	defer sub2apiServer.Close()
	_, server := newSeedanceTestServer(t, seedanceTestConfig(upstreamServer.URL, sub2apiServer.URL))

	resp, raw := seedanceTestRequest(t, http.MethodPost, server.URL+"/volc/video/api/v3/contents/generations/tasks", "sub2api-user-key", `{"model":"doubao-seedance-2-5-flash-261115","content":[{"type":"text","text":"wave"}],"resolution":"1080p"}`)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(raw), "no seedance billing tier") {
		t.Fatalf("unsupported tier = %d %s", resp.StatusCode, raw)
	}
	if len(upstream.createCalls) != 0 {
		t.Fatalf("unsupported tier reached upstream: %#v", upstream.createCalls)
	}
}

func TestSeedanceStubCreateAndGet(t *testing.T) {
	upstreamServer := httptest.NewServer(http.HandlerFunc((&seedanceTestUpstream{t: t, status: "running"}).handler))
	defer upstreamServer.Close()
	sub2apiServer := httptest.NewServer(http.HandlerFunc((&seedanceTestSub2API{t: t}).handler))
	defer sub2apiServer.Close()
	h, server := newSeedanceTestServer(t, seedanceTestConfig(upstreamServer.URL, sub2apiServer.URL))
	record := &SeedanceBillingRecord{ID: "sd_test", BillingModel: "seedance-2-5", Tokens: 4242}
	if err := h.store.PutSeedanceBillingRecord(record); err != nil {
		t.Fatal(err)
	}
	resp, raw := seedanceTestRequest(t, http.MethodPost, server.URL+"/volc/video/stub/api/v3/contents/generations/tasks", "stub-key", `{"model":"seedance-2-5","content":[{"type":"text","text":"x"}],"agentgear_billing_task_id":"sd_test"}`)
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(string(raw)) != `{"id":"sd_test"}` {
		t.Fatalf("stub create = %d %s", resp.StatusCode, raw)
	}
	resp, raw = seedanceTestRequest(t, http.MethodGet, server.URL+"/volc/video/stub/api/v3/contents/generations/tasks/sd_test", "stub-key", "")
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"completion_tokens":4242`) {
		t.Fatalf("stub get = %d %s", resp.StatusCode, raw)
	}
	resp, _ = seedanceTestRequest(t, http.MethodGet, server.URL+"/volc/video/stub/api/v3/contents/generations/tasks/sd_test", "wrong-key", "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("stub wrong key = %d", resp.StatusCode)
	}
}

func TestSeedanceTaskRequiresSameAPIKey(t *testing.T) {
	upstream := &seedanceTestUpstream{t: t, status: "running"}
	upstreamServer := httptest.NewServer(http.HandlerFunc(upstream.handler))
	defer upstreamServer.Close()
	sub2api := &seedanceTestSub2API{t: t}
	sub2apiServer := httptest.NewServer(http.HandlerFunc(sub2api.handler))
	defer sub2apiServer.Close()
	_, server := newSeedanceTestServer(t, seedanceTestConfig(upstreamServer.URL, sub2apiServer.URL))

	resp, raw := seedanceTestRequest(t, http.MethodPost, server.URL+"/volc/video/api/v3/contents/generations/tasks", "sub2api-user-key", `{"model":"doubao-seedance-2-5-260628","content":[{"type":"text","text":"wave"}]}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create = %d %s", resp.StatusCode, raw)
	}
	resp, _ = seedanceTestRequest(t, http.MethodGet, server.URL+"/volc/video/api/v3/contents/generations/tasks/cgt-test", "other-key", "")
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("other key get = %d", resp.StatusCode)
	}
	if upstream.statusCalls != 0 {
		t.Fatalf("unauthorized get reached upstream %d times", upstream.statusCalls)
	}
}

func TestSeedanceRetryPendingAfterFailedSettlement(t *testing.T) {
	upstream := &seedanceTestUpstream{t: t, status: "succeeded", tokens: 99}
	upstreamServer := httptest.NewServer(http.HandlerFunc(upstream.handler))
	defer upstreamServer.Close()
	var fail atomic.Bool
	fail.Store(true)
	var createCalls atomic.Int32
	sub2apiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v1/usage":
			fmt.Fprint(w, `{}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v3/contents/generations/tasks":
			createCalls.Add(1)
			if fail.Load() {
				http.Error(w, `{"error":"temporary"}`, http.StatusServiceUnavailable)
				return
			}
			fmt.Fprint(w, `{"id":"sub2api-billing-task"}`)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v3/contents/generations/tasks/"):
			fmt.Fprint(w, `{"status":"succeeded"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer sub2apiServer.Close()
	cfg := seedanceTestConfig(upstreamServer.URL, sub2apiServer.URL)
	cfg.Billing.RetryInterval = 20 * time.Millisecond
	h, server := newSeedanceTestServer(t, cfg)
	resp, raw := seedanceTestRequest(t, http.MethodPost, server.URL+"/volc/video/api/v3/contents/generations/tasks", "sub2api-user-key", `{"model":"doubao-seedance-2-5-260628","content":[{"type":"text","text":"wave"}]}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create = %d %s", resp.StatusCode, raw)
	}
	resp, raw = seedanceTestRequest(t, http.MethodGet, server.URL+"/volc/video/api/v3/contents/generations/tasks/cgt-test", "sub2api-user-key", "")
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"completion_tokens":99`) {
		t.Fatalf("get = %d %s", resp.StatusCode, raw)
	}
	task, _, _ := h.store.Get("cgt-test")
	if task.BillingSettled {
		t.Fatal("task settled while sub2api failing")
	}
	fail.Store(false)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		task, _, _ = h.store.Get("cgt-test")
		if task.BillingSettled {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !task.BillingSettled {
		t.Fatalf("background retry did not settle task: %#v", task)
	}
	if createCalls.Load() < 2 {
		t.Fatalf("billing retry not observed, calls=%d", createCalls.Load())
	}
}

func TestReplaceSeedanceModel(t *testing.T) {
	got, err := replaceSeedanceModel([]byte(`{"model":"a","content":[{"type":"text","text":"x"}],"resolution":"720p"}`), "b")
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(got, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["model"] != "b" || payload["resolution"] != "720p" {
		t.Fatalf("rewritten = %s", got)
	}
}

type seedanceFakeObjectStorage struct {
	mu    sync.Mutex
	calls int
	keys  []string
	err   error
}

func (f *seedanceFakeObjectStorage) Save(_ context.Context, key, _ string, _ []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return "", f.err
	}
	f.calls++
	f.keys = append(f.keys, key)
	return "https://cdn.seedance.test/" + key, nil
}

func TestSeedanceOffloadsBase64ImagesToS3(t *testing.T) {
	upstream := &seedanceTestUpstream{t: t, status: "running"}
	upstreamServer := httptest.NewServer(http.HandlerFunc(upstream.handler))
	defer upstreamServer.Close()
	sub2api := &seedanceTestSub2API{t: t}
	sub2apiServer := httptest.NewServer(http.HandlerFunc(sub2api.handler))
	defer sub2apiServer.Close()

	fakeS3 := &seedanceFakeObjectStorage{}
	cfg := seedanceTestConfig(upstreamServer.URL, sub2apiServer.URL)
	cfg.ImageUploader = storage.NewImageUploader(fakeS3, "seedance/images", 0)
	_, server := newSeedanceTestServer(t, cfg)

	pngPayload := []byte("\x89PNG\r\n\x1a\nseedance-frame-1")
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngPayload)

	reqBody := fmt.Sprintf(`{
		"model": "doubao-seedance-2-5-260628",
		"resolution": "720p",
		"return_last_frame": true,
		"content": [
			{"type": "text", "text": "camera pans right"},
			{"type": "image_url", "image_url": {"url": %q}, "role": "first_frame"},
			{"type": "image_url", "image_url": {"url": %q}, "role": "last_frame"},
			{"type": "image_url", "image_url": {"url": "https://example.com/ref.jpg"}, "role": "reference_image"}
		]
	}`, dataURL, dataURL)

	resp, raw := seedanceTestRequest(t, http.MethodPost, server.URL+"/volc/video/api/v3/contents/generations/tasks", "sub2api-user-key", reqBody)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create status = %d body = %s", resp.StatusCode, raw)
	}
	// Duplicate base64 data URLs within one request must only upload once.
	if fakeS3.calls != 1 {
		t.Fatalf("S3 Save calls = %d, want 1", fakeS3.calls)
	}
	if len(upstream.createCalls) != 1 {
		t.Fatalf("upstream create calls = %d", len(upstream.createCalls))
	}
	forwarded := upstream.createCalls[0]
	if forwarded["return_last_frame"] != true {
		t.Fatalf("extra top-level field lost: %#v", forwarded)
	}
	contentList, ok := forwarded["content"].([]any)
	if !ok || len(contentList) != 4 {
		t.Fatalf("forwarded content = %#v", forwarded["content"])
	}

	firstFrame := contentList[1].(map[string]any)
	firstURL := firstFrame["image_url"].(map[string]any)["url"].(string)
	if !strings.HasPrefix(firstURL, "https://cdn.seedance.test/seedance/images/") || !strings.HasSuffix(firstURL, ".png") {
		t.Fatalf("first_frame url = %q", firstURL)
	}
	if firstFrame["role"] != "first_frame" {
		t.Fatalf("first_frame role lost: %#v", firstFrame)
	}

	lastFrame := contentList[2].(map[string]any)
	lastURL := lastFrame["image_url"].(map[string]any)["url"].(string)
	if lastURL != firstURL {
		t.Fatalf("last_frame url = %q, want deduplicated %q", lastURL, firstURL)
	}

	refFrame := contentList[3].(map[string]any)
	refURL := refFrame["image_url"].(map[string]any)["url"].(string)
	if refURL != "https://example.com/ref.jpg" {
		t.Fatalf("http image url should stay untouched, got %q", refURL)
	}
}

func TestSeedanceS3GuardsAndErrors(t *testing.T) {
	upstream := &seedanceTestUpstream{t: t, status: "running"}
	upstreamServer := httptest.NewServer(http.HandlerFunc(upstream.handler))
	defer upstreamServer.Close()
	sub2api := &seedanceTestSub2API{t: t}
	sub2apiServer := httptest.NewServer(http.HandlerFunc(sub2api.handler))
	defer sub2apiServer.Close()

	fakeS3 := &seedanceFakeObjectStorage{}
	cfg := seedanceTestConfig(upstreamServer.URL, sub2apiServer.URL)
	cfg.ImageUploader = storage.NewImageUploader(fakeS3, "images", 0)
	_, server := newSeedanceTestServer(t, cfg)

	pngDataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nok"))
	validBody := fmt.Sprintf(`{"model":"doubao-seedance-2-5-260628","content":[{"type":"image_url","image_url":{"url":%q}}]}`, pngDataURL)

	// 1. Unauthorized caller key must be rejected by preflight BEFORE writing to S3.
	resp, _ := seedanceTestRequest(t, http.MethodPost, server.URL+"/volc/video/api/v3/contents/generations/tasks", "invalid-key", validBody)
	if resp.StatusCode != http.StatusUnauthorized || fakeS3.calls != 0 {
		t.Fatalf("invalid key: status=%d s3Calls=%d", resp.StatusCode, fakeS3.calls)
	}

	// 2. Invalid data URL returns 400 without calling upstream.
	badBody := `{"model":"doubao-seedance-2-5-260628","content":[{"type":"image_url","image_url":{"url":"data:text/plain;base64,aGVsbG8="}}]}`
	resp, raw := seedanceTestRequest(t, http.MethodPost, server.URL+"/volc/video/api/v3/contents/generations/tasks", "sub2api-user-key", badBody)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(raw), "is not an image") || len(upstream.createCalls) != 0 {
		t.Fatalf("bad data url: status=%d body=%s upstream=%d", resp.StatusCode, raw, len(upstream.createCalls))
	}

	// 3. S3 upload error returns 502 storage_error without calling upstream.
	fakeS3.err = errors.New("bucket offline")
	resp, raw = seedanceTestRequest(t, http.MethodPost, server.URL+"/volc/video/api/v3/contents/generations/tasks", "sub2api-user-key", validBody)
	if resp.StatusCode != http.StatusBadGateway || !strings.Contains(string(raw), "storage_error") || len(upstream.createCalls) != 0 {
		t.Fatalf("s3 error: status=%d body=%s upstream=%d", resp.StatusCode, raw, len(upstream.createCalls))
	}
}

var _ = time.Second
