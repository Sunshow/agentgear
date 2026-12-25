package audio

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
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

type fakeASRAUCUpstream struct {
	mu sync.Mutex

	submitCalls int
	queryCalls  int

	submitHeader http.Header
	queryHeader  http.Header
	submitBody   []byte
	queryBody    []byte

	submitStatus string
	queryStatus  string
	queryBodyOut []byte
	queryLogID   string
}

func (f *fakeASRAUCUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	isSubmit := strings.HasSuffix(r.URL.Path, "/submit")
	if isSubmit {
		f.submitCalls++
		f.submitHeader = r.Header.Clone()
		f.submitBody = append([]byte(nil), body...)
		status := f.submitStatus
		if status == "" {
			status = asrAUCStatusSuccess
		}
		f.mu.Unlock()
		w.Header().Set("X-Api-Status-Code", status)
		w.Header().Set("X-Api-Message", "OK")
		w.Header().Set("X-Tt-Logid", "log-submit")
		w.Header().Set("X-Api-Request-Id", r.Header.Get("X-Api-Request-Id"))
		w.Header().Set("Content-Type", "application/json")
		return
	}
	if !strings.HasSuffix(r.URL.Path, "/query") {
		f.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	f.queryCalls++
	f.queryHeader = r.Header.Clone()
	f.queryBody = append([]byte(nil), body...)
	status := f.queryStatus
	if status == "" {
		status = asrAUCStatusSuccess
	}
	out := append([]byte(nil), f.queryBodyOut...)
	logID := f.queryLogID
	f.mu.Unlock()
	w.Header().Set("X-Api-Status-Code", status)
	w.Header().Set("X-Api-Message", "OK")
	w.Header().Set("X-Tt-Logid", logID)
	w.Header().Set("X-Api-Request-Id", r.Header.Get("X-Api-Request-Id"))
	w.Header().Set("Content-Type", "application/json")
	if status == asrAUCStatusSuccess {
		if len(out) == 0 {
			out = []byte(`{"audio_info":{"duration":6360},"result":{"text":"hello"}}`)
		}
		_, _ = w.Write(out)
	}
}

func newTestASRAUCHandler(t *testing.T, upstream string, uploader *ASRAudioUploader, mutate func(*ASRConfig)) (*ASRHandler, *gin.Engine) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	cfg := ASRConfig{
		Prefix:          "/volc/asr-auc",
		Upstream:        upstream,
		APIKey:          "speech-test-key",
		ResourceID:      defaultASRAUCResourceID,
		RequestTimeout:  5 * time.Second,
		MaxRequestBytes: 8 << 20,
		StorePath:       filepath.Join(t.TempDir(), "audio_tasks.db"),
		TaskTTL:         time.Hour,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	adapter, err := NewASRAUCAdapter(cfg, uploader, zap.NewNop())
	if err != nil {
		t.Fatalf("NewASRAUCAdapter: %v", err)
	}
	handler, ok := adapter.(*ASRHandler)
	if !ok {
		t.Fatalf("NewASRAUCAdapter returned %T", adapter)
	}
	t.Cleanup(func() {
		if err := adapter.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	engine := gin.New()
	adapter.Register(engine)
	return handler, engine
}

func TestASRAUCURLBuilder(t *testing.T) {
	wantSubmit := "https://openspeech.bytedance.com/api/v3/auc/bigmodel/submit"
	wantQuery := "https://openspeech.bytedance.com/api/v3/auc/bigmodel/query"
	inputs := []string{
		"",
		"https://openspeech.bytedance.com",
		"https://openspeech.bytedance.com/api/v3",
		"https://openspeech.bytedance.com/api/v3/auc",
		"https://openspeech.bytedance.com/api/v3/auc/bigmodel",
		wantSubmit,
		wantQuery,
	}
	for _, input := range inputs {
		submit, query, err := buildASRAUCURLs(input)
		if err != nil || submit != wantSubmit || query != wantQuery {
			t.Errorf("buildASRAUCURLs(%q) = %q, %q, %v", input, submit, query, err)
		}
	}
	if _, _, err := buildASRAUCURLs("ftp://example.test/api/v3"); err == nil {
		t.Error("buildASRAUCURLs accepted ftp")
	}
}

func TestASRAUCFormatHelpers(t *testing.T) {
	cases := []struct {
		raw  string
		data []byte
		want string
	}{
		{raw: "wav", want: "wav"},
		{raw: "mpeg", want: "mp3"},
		{raw: "x-m4a", want: "m4a"},
		{data: []byte("RIFFxxxxWAVEdata"), want: "wav"},
		{data: []byte("OggSdata"), want: "ogg"},
		{data: []byte("#!AMR\ndata"), want: "amr"},
		{data: append([]byte{0, 0, 0, 0}, []byte("ftypM4A ")...), want: "m4a"},
		{data: []byte{0xff, 0xf1, 0x50, 0x80}, want: "aac"},
		{data: []byte("ID3data"), want: "mp3"},
	}
	for _, tc := range cases {
		got, err := canonicalASRAUCFormat(tc.raw, "", tc.data)
		if err != nil || got != tc.want {
			t.Errorf("canonicalASRAUCFormat(%q, %q) = %q, %v; want %q", tc.raw, "", got, err, tc.want)
		}
	}
	data, hint, err := decodeASRAUCDataURL("data:audio/mp4;base64," + base64.StdEncoding.EncodeToString([]byte("audio")))
	if err != nil || hint != "m4a" || string(data) != "audio" {
		t.Fatalf("decodeASRAUCDataURL = %q, %q, %v", data, hint, err)
	}
}

func TestASRAUCDefaults(t *testing.T) {
	handler, _ := newTestASRAUCHandler(t, "", nil, func(cfg *ASRConfig) {
		cfg.ResourceID = ""
		cfg.Upstream = ""
	})
	if handler.cfg.ResourceID != defaultASRAUCResourceID ||
		handler.aucSubmitURL != "https://openspeech.bytedance.com/api/v3/auc/bigmodel/submit" ||
		handler.aucQueryURL != "https://openspeech.bytedance.com/api/v3/auc/bigmodel/query" {
		t.Fatalf("AUC defaults: resource=%q submit=%q query=%q",
			handler.cfg.ResourceID, handler.aucSubmitURL, handler.aucQueryURL)
	}
}

func TestASRAUCBillingFlow(t *testing.T) {
	upstream := &fakeASRAUCUpstream{queryLogID: "log-query-1"}
	upServer := httptest.NewServer(upstream)
	defer upServer.Close()
	sub := &fakeSub2API{stubKey: "stub-secret", expectedKey: "sk-user-key", stubPrefix: "/volc/asr-auc/stub"}
	subServer := httptest.NewServer(sub)
	defer subServer.Close()
	handler, engine := newTestASRAUCHandler(t, upServer.URL, nil, func(cfg *ASRConfig) {
		cfg.Billing = &ASRBillingConfig{
			Sub2APIURL:    subServer.URL,
			Model:         "seed-asr-auc",
			StubAPIKey:    "stub-secret",
			RetryInterval: time.Hour,
		}
	})
	sub.mu.Lock()
	sub.engine = engine
	sub.mu.Unlock()

	headers := map[string]string{
		"Authorization":    "Bearer sk-user-key",
		"X-Api-Request-Id": "req-1",
		"Content-Type":     "application/json",
	}
	submitBody := `{"audio":{"url":"https://audio.example/a.mp3","format":"mp3","language":"zh-CN"},"request":{"model_name":"bigmodel","enable_itn":true,"show_utterances":true}}`
	rec := doAudioRequest(engine, http.MethodPost, "/volc/asr-auc/api/v3/auc/bigmodel/submit", submitBody, headers)
	if rec.Code != http.StatusOK || rec.Header().Get("X-Api-Status-Code") != asrAUCStatusSuccess ||
		rec.Header().Get("X-Api-Request-Id") != "req-1" {
		t.Fatalf("submit response = %d headers=%v body=%s", rec.Code, rec.Header(), rec.Body.String())
	}

	upstream.mu.Lock()
	if upstream.submitCalls != 1 || upstream.queryCalls != 0 ||
		upstream.submitHeader.Get("X-Api-Key") != "speech-test-key" ||
		upstream.submitHeader.Get("X-Api-Resource-Id") != defaultASRAUCResourceID ||
		upstream.submitHeader.Get("X-Api-Request-Id") != "req-1" ||
		upstream.submitHeader.Get("X-Api-Sequence") != "-1" ||
		upstream.submitHeader.Get("Authorization") != "" {
		t.Fatalf("submit upstream calls=%d query=%d headers=%v", upstream.submitCalls, upstream.queryCalls, upstream.submitHeader)
	}
	var submitted struct {
		Audio struct {
			URL string `json:"url"`
		} `json:"audio"`
	}
	if err := json.Unmarshal(upstream.submitBody, &submitted); err != nil || submitted.Audio.URL != "https://audio.example/a.mp3" {
		t.Fatalf("upstream submit body = %s (%v)", upstream.submitBody, err)
	}
	upstream.mu.Unlock()

	task, found, err := handler.store.Get(handler.taskID("req-1"))
	if err != nil || !found {
		t.Fatalf("submitted task found=%v err=%v", found, err)
	}
	if task.Status != BillingStatusSubmitted || task.CredentialSource != CredentialSourceRequest ||
		task.CredentialHash == "" || task.BillingModel != "seed-asr-auc" ||
		task.UpstreamModel != defaultASRAUCResourceID || task.GatewayPrefix != "/volc/asr-auc" ||
		task.Model != asrAUCModelName || task.UpstreamID != "req-1" {
		t.Fatalf("submitted task = %#v", task)
	}
	sub.mu.Lock()
	if sub.preflightCalls != 1 || sub.createCalls != 0 || sub.billed != 0 {
		t.Fatalf("billing after submit: preflight=%d create=%d billed=%d", sub.preflightCalls, sub.createCalls, sub.billed)
	}
	sub.mu.Unlock()

	// Query says still processing: return upstream status, do not bill.
	upstream.mu.Lock()
	upstream.queryStatus = "20000001"
	upstream.mu.Unlock()
	rec = doAudioRequest(engine, http.MethodPost, "/volc/asr-auc/api/v3/auc/bigmodel/query", `{}`, headers)
	if rec.Code != http.StatusOK || rec.Header().Get("X-Api-Status-Code") != "20000001" {
		t.Fatalf("processing query = %d %v", rec.Code, rec.Header())
	}
	sub.mu.Lock()
	if sub.createCalls != 0 || sub.billed != 0 {
		t.Fatalf("processing query billed: create=%d billed=%d", sub.createCalls, sub.billed)
	}
	sub.mu.Unlock()

	// Query says success: bill duration once.
	upstream.mu.Lock()
	upstream.queryStatus = asrAUCStatusSuccess
	upstream.mu.Unlock()
	rec = doAudioRequest(engine, http.MethodPost, "/volc/asr-auc/api/v3/auc/bigmodel/query", `{}`, headers)
	if rec.Code != http.StatusOK || rec.Header().Get("X-Api-Status-Code") != asrAUCStatusSuccess {
		t.Fatalf("success query = %d %v %s", rec.Code, rec.Header(), rec.Body.String())
	}
	upstream.mu.Lock()
	if upstream.queryHeader.Get("X-Api-Key") != "speech-test-key" ||
		upstream.queryHeader.Get("X-Api-Resource-Id") != defaultASRAUCResourceID ||
		upstream.queryHeader.Get("X-Api-Request-Id") != "req-1" ||
		upstream.queryHeader.Get("X-Api-Sequence") != "" || string(upstream.queryBody) != "{}" {
		t.Fatalf("query upstream header/body: headers=%v body=%q", upstream.queryHeader, upstream.queryBody)
	}
	upstream.mu.Unlock()

	sub.mu.Lock()
	if sub.createCalls != 1 || sub.getCalls != 1 || sub.billed != 1 || len(sub.billedTokens) != 1 || sub.billedTokens[0] != 6360 || sub.lastCreateModel != "seed-asr-auc" {
		t.Fatalf("billing after success: create=%d get=%d billed=%d tokens=%v model=%q", sub.createCalls, sub.getCalls, sub.billed, sub.billedTokens, sub.lastCreateModel)
	}
	sub.mu.Unlock()
	task, found, err = handler.store.Get(handler.taskID("req-1"))
	if err != nil || !found || task.Status != BillingStatusSettled || task.DurationMs != 6360 ||
		task.BilledTokens != 6360 || task.Attempts != 1 || task.BillingModel != "seed-asr-auc" {
		t.Fatalf("settled task found=%v err=%v task=%#v", found, err, task)
	}

	// Querying again is idempotent and must not create another charge.
	rec = doAudioRequest(engine, http.MethodPost, "/volc/asr-auc/api/v3/auc/bigmodel/query", `{}`, headers)
	if rec.Code != http.StatusOK {
		t.Fatalf("repeat query = %d", rec.Code)
	}
	sub.mu.Lock()
	if sub.createCalls != 1 || sub.billed != 1 {
		t.Fatalf("repeat query re-billed: create=%d billed=%d", sub.createCalls, sub.billed)
	}
	sub.mu.Unlock()
}

type fakeASRAudioStore struct {
	mu          sync.Mutex
	calls       int
	key         string
	contentType string
	data        []byte
	url         string
	err         error
}

func (f *fakeASRAudioStore) Save(_ context.Context, key, contentType string, data []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.key = key
	f.contentType = contentType
	f.data = append([]byte(nil), data...)
	if f.err != nil {
		return "", f.err
	}
	if f.url != "" {
		return f.url, nil
	}
	return "https://cdn.example/" + key, nil
}

func TestASRAUCBase64Upload(t *testing.T) {
	upstream := &fakeASRAUCUpstream{}
	upServer := httptest.NewServer(upstream)
	defer upServer.Close()
	store := &fakeASRAudioStore{url: "https://cdn.example/uploaded.wav"}
	uploader := NewASRAudioUploader(store, "images/asr/", 8<<20)
	handler, engine := newTestASRAUCHandler(t, upServer.URL, uploader, nil)
	_ = handler

	wav := []byte("RIFFxxxxWAVEaudio-bytes")
	body := fmt.Sprintf(`{"audio":{"data":%q,"format":"wav"},"request":{"model_name":"bigmodel"}}`, base64.StdEncoding.EncodeToString(wav))
	rec := doAudioRequest(engine, http.MethodPost, "/volc/asr-auc/api/v3/auc/bigmodel/submit", body, map[string]string{"Content-Type": "application/json"})
	if rec.Code != http.StatusOK {
		t.Fatalf("base64 submit = %d %s", rec.Code, rec.Body.String())
	}
	upstream.mu.Lock()
	var sent struct {
		Audio map[string]any `json:"audio"`
	}
	if err := json.Unmarshal(upstream.submitBody, &sent); err != nil {
		t.Fatalf("decode upstream body: %v", err)
	}
	upstream.mu.Unlock()
	if sent.Audio["url"] != "https://cdn.example/uploaded.wav" || sent.Audio["format"] != "wav" {
		t.Fatalf("upstream audio = %#v", sent.Audio)
	}
	if _, exists := sent.Audio["data"]; exists {
		t.Fatalf("audio.data was not removed: %#v", sent.Audio)
	}
	store.mu.Lock()
	if store.calls != 1 || store.contentType != "audio/wav" || string(store.data) != string(wav) || !strings.Contains(store.key, "images/asr/") || !strings.HasSuffix(store.key, ".wav") {
		t.Fatalf("uploaded store: calls=%d key=%q contentType=%q data=%q", store.calls, store.key, store.contentType, store.data)
	}
	store.mu.Unlock()

	// audio.url may also be a data URL. The format hint comes from its media type.
	body = fmt.Sprintf(`{"audio":{"url":"data:audio/mpeg;base64,%s"},"request":{"model_name":"bigmodel"}}`,
		base64.StdEncoding.EncodeToString([]byte("ID3fake-mp3")))
	rec = doAudioRequest(engine, http.MethodPost, "/volc/asr-auc/api/v3/auc/bigmodel/submit", body, map[string]string{"Content-Type": "application/json"})
	if rec.Code != http.StatusOK {
		t.Fatalf("data URL submit = %d %s", rec.Code, rec.Body.String())
	}
	upstream.mu.Lock()
	if err := json.Unmarshal(upstream.submitBody, &sent); err != nil {
		t.Fatalf("decode data URL upstream body: %v", err)
	}
	upstream.mu.Unlock()
	if sent.Audio["url"] != "https://cdn.example/uploaded.wav" || sent.Audio["format"] != "mp3" {
		t.Fatalf("data URL upstream audio = %#v", sent.Audio)
	}
	store.mu.Lock()
	if store.calls != 2 || store.contentType != "audio/mpeg" {
		t.Fatalf("data URL upload: calls=%d contentType=%q", store.calls, store.contentType)
	}
	store.mu.Unlock()
}

func TestASRAUCConcurrentQueriesBillOnce(t *testing.T) {
	upstream := &fakeASRAUCUpstream{}
	upServer := httptest.NewServer(upstream)
	defer upServer.Close()
	sub := &fakeSub2API{stubKey: "stub-secret", expectedKey: "sk-user-key", stubPrefix: "/volc/asr-auc/stub"}
	subServer := httptest.NewServer(sub)
	defer subServer.Close()
	_, engine := newTestASRAUCHandler(t, upServer.URL, nil, func(cfg *ASRConfig) {
		cfg.Billing = &ASRBillingConfig{Sub2APIURL: subServer.URL, Model: "seed-asr-auc", StubAPIKey: "stub-secret", RetryInterval: time.Hour}
	})
	sub.mu.Lock()
	sub.engine = engine
	sub.mu.Unlock()
	headers := map[string]string{"Authorization": "Bearer sk-user-key", "X-Api-Request-Id": "req-concurrent", "Content-Type": "application/json"}
	rec := doAudioRequest(engine, http.MethodPost, "/volc/asr-auc/api/v3/auc/bigmodel/submit", `{"audio":{"url":"https://audio.example/a.mp3","format":"mp3"}}`, headers)
	if rec.Code != http.StatusOK {
		t.Fatalf("submit = %d %s", rec.Code, rec.Body.String())
	}
	const queries = 8
	codes := make(chan int, queries)
	var wg sync.WaitGroup
	for i := 0; i < queries; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := doAudioRequest(engine, http.MethodPost, "/volc/asr-auc/api/v3/auc/bigmodel/query", `{}`, headers)
			codes <- r.Code
		}()
	}
	wg.Wait()
	close(codes)
	for code := range codes {
		if code != http.StatusOK {
			t.Fatalf("concurrent query status = %d", code)
		}
	}
	sub.mu.Lock()
	defer sub.mu.Unlock()
	if sub.createCalls != 1 || sub.billed != 1 {
		t.Fatalf("concurrent queries billed more than once: create=%d billed=%d", sub.createCalls, sub.billed)
	}
}

func TestASRAUCBase64RequiresUploader(t *testing.T) {
	upstream := &fakeASRAUCUpstream{}
	upServer := httptest.NewServer(upstream)
	defer upServer.Close()
	_, engine := newTestASRAUCHandler(t, upServer.URL, nil, nil)
	body := fmt.Sprintf(`{"audio":{"data":%q,"format":"wav"}}`, base64.StdEncoding.EncodeToString([]byte("audio")))
	rec := doAudioRequest(engine, http.MethodPost, "/volc/asr-auc/api/v3/auc/bigmodel/submit", body, map[string]string{"Content-Type": "application/json"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing uploader status = %d body=%s", rec.Code, rec.Body.String())
	}
	upstream.mu.Lock()
	defer upstream.mu.Unlock()
	if upstream.submitCalls != 0 {
		t.Fatalf("upstream submit called without uploader: %d", upstream.submitCalls)
	}
}

func asrAUCMultipartBody(t *testing.T, filename string, data []byte, fields map[string]string) (string, []byte) {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	for name, value := range fields {
		if err := writer.WriteField(name, value); err != nil {
			t.Fatal(err)
		}
	}
	if filename != "" {
		part, err := writer.CreateFormFile("file", filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return writer.FormDataContentType(), buf.Bytes()
}

func TestASRAUCFileUpload(t *testing.T) {
	upstream := &fakeASRAUCUpstream{}
	upServer := httptest.NewServer(upstream)
	defer upServer.Close()
	store := &fakeASRAudioStore{url: "https://cdn.example/uploaded-file.wav"}
	uploader := NewASRAudioUploader(store, "images/asr/", 8<<20)
	_, engine := newTestASRAUCHandler(t, upServer.URL, uploader, nil)

	wav := []byte("RIFFxxxxWAVEuploaded-file-audio")
	contentType, body := asrAUCMultipartBody(t, "meeting.wav", wav, map[string]string{
		"request":  `{"enable_itn":true,"show_utterances":true}`,
		"language": "zh-CN",
	})
	rec := doAudioRequest(engine, http.MethodPost, "/volc/asr-auc/api/v3/auc/bigmodel/submit", string(body), map[string]string{
		"Content-Type": contentType,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("multipart submit = %d %s", rec.Code, rec.Body.String())
	}
	upstream.mu.Lock()
	var sent struct {
		Audio   map[string]any `json:"audio"`
		Request map[string]any `json:"request"`
	}
	if err := json.Unmarshal(upstream.submitBody, &sent); err != nil {
		upstream.mu.Unlock()
		t.Fatalf("decode multipart upstream body: %v", err)
	}
	upstream.mu.Unlock()
	if sent.Audio["url"] != "https://cdn.example/uploaded-file.wav" ||
		sent.Audio["format"] != "wav" || sent.Audio["language"] != "zh-CN" {
		t.Fatalf("multipart upstream audio = %#v", sent.Audio)
	}
	if sent.Request["model_name"] != "bigmodel" || sent.Request["enable_itn"] != true || sent.Request["show_utterances"] != true {
		t.Fatalf("multipart upstream request = %#v", sent.Request)
	}
	store.mu.Lock()
	if store.calls != 1 || store.contentType != "audio/wav" || string(store.data) != string(wav) ||
		!strings.Contains(store.key, "images/asr/") || !strings.HasSuffix(store.key, ".wav") {
		store.mu.Unlock()
		t.Fatalf("multipart uploaded store: calls=%d key=%q contentType=%q data=%q",
			store.calls, store.key, store.contentType, store.data)
	}
	store.mu.Unlock()
}

func TestASRAUCFileUploadRequiresFile(t *testing.T) {
	upstream := &fakeASRAUCUpstream{}
	upServer := httptest.NewServer(upstream)
	defer upServer.Close()
	store := &fakeASRAudioStore{}
	_, engine := newTestASRAUCHandler(t, upServer.URL, NewASRAudioUploader(store, "asr/", 8<<20), nil)
	contentType, body := asrAUCMultipartBody(t, "", nil, map[string]string{"request": `{"enable_itn":true}`})
	rec := doAudioRequest(engine, http.MethodPost, "/volc/asr-auc/api/v3/auc/bigmodel/submit", string(body), map[string]string{
		"Content-Type": contentType,
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("multipart without file = %d %s", rec.Code, rec.Body.String())
	}
	upstream.mu.Lock()
	defer upstream.mu.Unlock()
	if upstream.submitCalls != 0 {
		t.Fatalf("multipart without file reached upstream: %d", upstream.submitCalls)
	}
}

func TestASRAUCFileUploadTooLarge(t *testing.T) {
	upstream := &fakeASRAUCUpstream{}
	upServer := httptest.NewServer(upstream)
	defer upServer.Close()
	store := &fakeASRAudioStore{}
	_, engine := newTestASRAUCHandler(t, upServer.URL, NewASRAudioUploader(store, "asr/", 8<<20), func(cfg *ASRConfig) {
		cfg.MaxRequestBytes = 512
	})
	contentType, body := asrAUCMultipartBody(t, "meeting.wav", bytes.Repeat([]byte("RIFFxxxxWAVE"), 100), map[string]string{"request": `{}`})
	rec := doAudioRequest(engine, http.MethodPost, "/volc/asr-auc/api/v3/auc/bigmodel/submit", string(body), map[string]string{
		"Content-Type": contentType,
	})
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized multipart = %d %s", rec.Code, rec.Body.String())
	}
	upstream.mu.Lock()
	defer upstream.mu.Unlock()
	if upstream.submitCalls != 0 {
		t.Fatalf("oversized multipart reached upstream: %d", upstream.submitCalls)
	}
}

func TestASRAUCOwnership(t *testing.T) {
	upstream := &fakeASRAUCUpstream{}
	upServer := httptest.NewServer(upstream)
	defer upServer.Close()
	sub := &fakeSub2API{stubKey: "stub-secret", expectedKey: "sk-user-key", stubPrefix: "/volc/asr-auc/stub"}
	subServer := httptest.NewServer(sub)
	defer subServer.Close()
	_, engine := newTestASRAUCHandler(t, upServer.URL, nil, func(cfg *ASRConfig) {
		cfg.Billing = &ASRBillingConfig{Sub2APIURL: subServer.URL, Model: "seed-asr-auc", StubAPIKey: "stub-secret", RetryInterval: time.Hour}
	})
	sub.mu.Lock()
	sub.engine = engine
	sub.mu.Unlock()
	submitHeaders := map[string]string{"Authorization": "Bearer sk-user-key", "X-Api-Request-Id": "req-owner", "Content-Type": "application/json"}
	rec := doAudioRequest(engine, http.MethodPost, "/volc/asr-auc/api/v3/auc/bigmodel/submit", `{"audio":{"url":"https://audio.example/a.mp3","format":"mp3"}}`, submitHeaders)
	if rec.Code != http.StatusOK {
		t.Fatalf("submit = %d %s", rec.Code, rec.Body.String())
	}
	sub.mu.Lock()
	sub.expectedKey = "sk-other-key"
	sub.mu.Unlock()
	rec = doAudioRequest(engine, http.MethodPost, "/volc/asr-auc/api/v3/auc/bigmodel/query", `{}`, map[string]string{
		"Authorization": "Bearer sk-other-key", "X-Api-Request-Id": "req-owner", "Content-Type": "application/json",
	})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("other key query = %d %s", rec.Code, rec.Body.String())
	}
	upstream.mu.Lock()
	if upstream.queryCalls != 0 {
		t.Fatalf("other key reached upstream query: %d", upstream.queryCalls)
	}
	upstream.mu.Unlock()
}
