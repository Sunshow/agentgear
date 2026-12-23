package audio

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"go.uber.org/zap"
)

// decodeASRTestClientFrame unpacks a client binary frame using the layout
// documented by the Doubao Speech one-sentence ASR WebSocket protocol.
func decodeASRTestClientFrame(raw []byte) (messageType, flags byte, sequence int32, payload []byte, err error) {
	if len(raw) < 8 {
		return 0, 0, 0, nil, fmt.Errorf("frame too short")
	}
	headerBytes := int(raw[0]&0x0f) * 4
	if headerBytes < 4 || headerBytes > len(raw) {
		return 0, 0, 0, nil, fmt.Errorf("invalid header size")
	}
	messageType = raw[1] >> 4
	flags = raw[1] & 0x0f
	pose := headerBytes
	if flags&0x01 != 0 {
		sequence = int32(binary.BigEndian.Uint32(raw[pose : pose+4]))
		pose += 4
	}
	if len(raw) < pose+4 {
		return 0, 0, 0, nil, fmt.Errorf("missing payload size")
	}
	size := int(binary.BigEndian.Uint32(raw[pose : pose+4]))
	pose += 4
	if size < 0 || pose+size > len(raw) {
		return 0, 0, 0, nil, fmt.Errorf("invalid payload size")
	}
	payload = raw[pose : pose+size]
	if raw[2]&0x0f == asrWireGZIPCompressed {
		reader, gzErr := gzip.NewReader(bytes.NewReader(payload))
		if gzErr != nil {
			return 0, 0, 0, nil, gzErr
		}
		payload, err = io.ReadAll(reader)
		_ = reader.Close()
		if err != nil {
			return 0, 0, 0, nil, err
		}
	}
	return messageType, flags, sequence, payload, nil
}

func encodeASRTestServerFrame(messageType, flags byte, payload []byte) []byte {
	compressed, err := asrGZIP(payload)
	if err != nil {
		panic(err)
	}
	frame := append([]byte{}, asrWireHeader(messageType, flags, asrWireGZIPCompressed)...)
	if messageType == asrWireServerError {
		var code [4]byte
		binary.BigEndian.PutUint32(code[:], 45000001)
		frame = append(frame, code[:]...)
	}
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], uint32(len(compressed)))
	frame = append(frame, size[:]...)
	frame = append(frame, compressed...)
	return frame
}

type fakeASRUpstream struct {
	mu sync.Mutex

	connections int
	headers     http.Header
	request     volcASRRequestPayload
	audio       bytes.Buffer
	sequences   []int32

	text       string
	logID      string
	durationMs int64
	failCode   int
	failMsg    string
	err        error
}

func (f *fakeASRUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		f.setError(err)
		return
	}
	defer conn.Close()
	f.mu.Lock()
	f.connections++
	f.headers = r.Header.Clone()
	f.mu.Unlock()

	send := func(frame []byte) {
		if err := conn.WriteMessage(websocket.BinaryMessage, frame); err != nil {
			f.setError(err)
		}
	}

	// Initial empty success acknowledgement.
	send(encodeASRTestServerFrame(asrWireServerFullResponse, 0, nil))
	lastSeen := false
	for !lastSeen {
		messageType, payload, err := conn.ReadMessage()
		if err != nil {
			f.setError(err)
			return
		}
		if messageType != websocket.BinaryMessage {
			f.setError(fmt.Errorf("unexpected websocket message type %d", messageType))
			return
		}
		typ, flags, seq, body, err := decodeASRTestClientFrame(payload)
		if err != nil {
			f.setError(err)
			return
		}
		switch typ {
		case asrWireFullClientRequest:
			var parsed volcASRRequestPayload
			if err := json.Unmarshal(body, &parsed); err != nil {
				f.setError(err)
				return
			}
			f.mu.Lock()
			f.request = parsed
			f.mu.Unlock()
		case asrWireAudioOnlyRequest:
			f.mu.Lock()
			f.audio.Write(body)
			f.sequences = append(f.sequences, seq)
			f.mu.Unlock()
			if flags == asrWireLastSequence {
				lastSeen = true
			}
		default:
			f.setError(fmt.Errorf("unexpected client message type %d", typ))
			return
		}
	}

	f.mu.Lock()
	failCode, failMsg := f.failCode, f.failMsg
	text, logID, duration := f.text, f.logID, f.durationMs
	f.mu.Unlock()
	if failCode != 0 || failMsg != "" {
		payload, _ := json.Marshal(map[string]any{"message": failMsg})
		frame := encodeASRTestServerFrame(asrWireServerError, 0, payload)
		if failCode != 0 {
			binary.BigEndian.PutUint32(frame[len(asrWireHeader(asrWireServerError, 0, 1)):], uint32(failCode))
		}
		send(frame)
		return
	}
	result := volcASRResultPayload{}
	result.AudioInfo.Duration = duration
	result.Result.Text = text
	result.Result.Additions.LogID = logID
	result.Result.Utterances = []volcASRUtterance{{Definite: true, StartTime: 100, EndTime: 900, Text: text}}
	rawResult, _ := json.Marshal(result)
	send(encodeASRTestServerFrame(asrWireServerFullResponse, 0x02, rawResult))
}

func (f *fakeASRUpstream) setError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err == nil {
		f.err = err
	}
}

func (f *fakeASRUpstream) snapshot() (connections int, headers http.Header, request volcASRRequestPayload, audio []byte, sequences []int32, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.connections, f.headers.Clone(), f.request, append([]byte(nil), f.audio.Bytes()...), append([]int32(nil), f.sequences...), f.err
}

func newTestASRHandler(t *testing.T, upstream string, mutate func(*ASRConfig)) (*ASRHandler, *gin.Engine) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	cfg := ASRConfig{
		Prefix:          "/volc/asr",
		Upstream:        upstream,
		APIKey:          "speech-test-key",
		ResourceID:      defaultASRResourceID,
		RequestTimeout:  5 * time.Second,
		MaxRequestBytes: 8 << 20,
		StorePath:       filepath.Join(t.TempDir(), "audio_tasks.db"),
		TaskTTL:         time.Hour,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	handler, err := newASRHandler(cfg, zap.NewNop())
	if err != nil {
		t.Fatalf("newASRHandler: %v", err)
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

func testASRInputAudioBody(model string, audio []byte, format string) string {
	return fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":[{"type":"text","text":"请逐字转写音频"},{"type":"input_audio","input_audio":{"data":%q,"format":%q}}]}]}`,
		model, base64.StdEncoding.EncodeToString(audio), format)
}

func TestParseASRChatRequestFormats(t *testing.T) {
	audio := []byte("RIFF....WAVEfake-audio")
	b64 := base64.StdEncoding.EncodeToString(audio)
	base := fmt.Sprintf(`{"model":"doubao-seedasr-2.0","messages":[{"role":"user","content":[{"type":"text","text":"transcribe"},{"type":"input_audio","input_audio":{"data":"%s","format":"wav"}}]}]}`, b64)
	cases := []struct {
		name     string
		body     string
		wantURL  string
		wantData []byte
		wantFmt  string
	}{
		{name: "standard input_audio", body: base, wantData: audio, wantFmt: "wav"},
		{name: "audio_url content part", body: `{"model":"doubao-seedasr-2.0","messages":[{"role":"user","content":[{"type":"audio_url","audio_url":{"url":"https://example.test/a.mp3?token=1"}}]}]}`, wantURL: "https://example.test/a.mp3?token=1"},
		{name: "audio_url string content part", body: `{"model":"doubao-seedasr-2.0","messages":[{"role":"user","content":[{"type":"audio_url","audio_url":"https://example.test/a.ogg"}]}]}`, wantURL: "https://example.test/a.ogg"},
		{name: "input_audio url", body: `{"model":"doubao-seedasr-2.0","messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"url":"https://example.test/a.wav"}}]}]}`, wantURL: "https://example.test/a.wav"},
		{name: "top-level audio_url", body: `{"model":"doubao-seedasr-2.0","messages":[{"role":"user","content":"transcribe"}],"audio_url":"https://example.test/a.mp3"}`, wantURL: "https://example.test/a.mp3"},
		{name: "data URL", body: `{"model":"doubao-seedasr-2.0","messages":[{"role":"user","content":[{"type":"audio_url","audio_url":{"url":"data:audio/wav;base64,` + b64 + `"}}]}]}`, wantURL: "data:audio/wav;base64," + b64},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseASRChatRequest([]byte(tc.body))
			if err != nil {
				t.Fatalf("parseASRChatRequest: %v", err)
			}
			if got.Model != "doubao-seedasr-2.0" || got.Audio.Format != tc.wantFmt {
				t.Fatalf("model/format = %q/%q", got.Model, got.Audio.Format)
			}
			if tc.wantURL != "" && got.Audio.URL != tc.wantURL {
				t.Fatalf("url = %q, want %q", got.Audio.URL, tc.wantURL)
			}
			if tc.wantData != nil && !bytes.Equal(got.Audio.Data, tc.wantData) {
				t.Fatalf("data mismatch: %q", got.Audio.Data)
			}
		})
	}
}

func TestParseASRChatRequestValidation(t *testing.T) {
	bad := []string{
		`{"model":"m","messages":[]}`,
		`{"model":"m","messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]}`,
		`{"model":"","messages":[{"role":"user","content":[{"type":"audio_url","audio_url":"https://x.test/a.wav"}]}]}`,
		`{"model":"m","messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"not base64","format":"wav"}}]}]}`,
		`{"model":"m","messages":[{"role":"user","content":[{"type":"audio_url","audio_url":{"url":"https://x.test/a.wav"}},{"type":"audio_url","audio_url":"https://x.test/b.wav"}]}]}`,
		`{"model":"m","messages":[{"role":"user","content":"hi"}],"audio_url":42}`,
	}
	for i, body := range bad {
		if _, err := parseASRChatRequest([]byte(body)); err == nil {
			t.Errorf("case %d accepted invalid request: %s", i, body)
		}
	}
}

func TestASRWebSocketURLBuilder(t *testing.T) {
	plan := "wss://openspeech.bytedance.com/api/v3/plan/sauc/bigmodel_nostream"
	speech := "wss://openspeech.bytedance.com/api/v3/sauc/bigmodel_nostream"
	cases := map[string]string{
		"": speech,
		"https://openspeech.bytedance.com/api/v3":                           speech,
		"https://openspeech.bytedance.com":                                  speech,
		"https://openspeech.bytedance.com/api/v3/plan":                      plan,
		"wss://openspeech.bytedance.com/api/v3/plan/sauc/bigmodel_nostream": plan,
		"wss://openspeech.bytedance.com/api/v3/sauc/bigmodel_nostream":      speech,
		"http://127.0.0.1:1234/api/v3":                                      "ws://127.0.0.1:1234/api/v3/sauc/bigmodel_nostream",
		"wss://example.test/sauc":                                           "wss://example.test/sauc/bigmodel_nostream",
	}
	for input, expected := range cases {
		got, err := buildASRWebSocketURL(input)
		if err != nil || got != expected {
			t.Errorf("buildASRWebSocketURL(%q) = %q, %v; want %q", input, got, err, expected)
		}
	}
	if _, err := buildASRWebSocketURL("ftp://example.test/x"); err == nil {
		t.Error("buildASRWebSocketURL accepted ftp")
	}
}

func TestASRWireFrames(t *testing.T) {
	payload := volcASRRequestPayload{
		Audio:   volcASRRequestAudio{Format: "wav", Rate: 16000, Bits: 16, Channel: 1, Language: "zh-CN"},
		Request: volcASRRequestOptions{ModelName: "bigmodel", EnableITN: true, EnablePUNC: true, EnableDDC: true, ShowUtterances: true},
	}
	full, err := buildASRFullRequest(1, payload)
	if err != nil {
		t.Fatalf("buildASRFullRequest: %v", err)
	}
	typ, flags, seq, body, err := decodeASRTestClientFrame(full)
	if err != nil || typ != asrWireFullClientRequest || flags != asrWirePositiveSeq || seq != 1 {
		t.Fatalf("full frame header = type %d flags %d seq %d err %v", typ, flags, seq, err)
	}
	var decoded volcASRRequestPayload
	if err := json.Unmarshal(body, &decoded); err != nil || !reflect.DeepEqual(decoded, payload) {
		t.Fatalf("full frame payload = %#v (%v)", decoded, err)
	}
	audio := bytes.Repeat([]byte{1, 2, 3}, asrAudioFrameBytes)
	last, err := buildASRAudioFrame(4, true, audio[:asrAudioFrameBytes])
	if err != nil {
		t.Fatalf("buildASRAudioFrame: %v", err)
	}
	typ, flags, seq, body, err = decodeASRTestClientFrame(last)
	if err != nil || typ != asrWireAudioOnlyRequest || flags != asrWireLastSequence || seq != -4 {
		t.Fatalf("last audio frame = type %d flags %d seq %d err %v", typ, flags, seq, err)
	}
	if !bytes.Equal(body, audio[:asrAudioFrameBytes]) {
		t.Fatal("audio frame payload changed")
	}

	response := volcASRResultPayload{}
	response.AudioInfo.Duration = 8040
	response.Result.Text = "您好，我是您的 AI 助手。"
	response.Result.Additions.LogID = "log-1"
	raw, _ := json.Marshal(response)
	msg := encodeASRTestServerFrame(asrWireServerFullResponse, 0x02, raw)
	parsed, err := parseASRWireResponse(msg)
	if err != nil || !parsed.IsLastPackage || parsed.Code != 0 || parsed.Payload == nil ||
		parsed.Payload.AudioInfo.Duration != 8040 || parsed.Payload.Result.Text != "您好，我是您的 AI 助手。" {
		t.Fatalf("parsed response = %#v (%v)", parsed, err)
	}
	errFrame := encodeASRTestServerFrame(asrWireServerError, 0, []byte(`{"message":"bad audio"}`))
	errResponse, err := parseASRWireResponse(errFrame)
	if err != nil {
		t.Fatalf("parse error frame: %v", err)
	}
	if err := asrWireError(errResponse); err == nil {
		t.Fatal("server error frame parsed without error")
	}
}

func TestASRChatBillingFlow(t *testing.T) {
	audio := bytes.Repeat([]byte{0x7f}, asrAudioFrameBytes*2+123)
	upstream := &fakeASRUpstream{text: "您好，我是您的 AI 助手。", logID: "log-asr-1", durationMs: 8040}
	upServer := httptest.NewServer(upstream)
	defer upServer.Close()
	sub := &fakeSub2API{stubKey: "stub-secret", expectedKey: "sk-user-key", stubPrefix: "/volc/asr/stub"}
	subServer := httptest.NewServer(sub)
	defer subServer.Close()
	handler, engine := newTestASRHandler(t, upServer.URL, func(cfg *ASRConfig) {
		cfg.Billing = &ASRBillingConfig{
			Sub2APIURL:    subServer.URL,
			Model:         "seed-asr-2",
			StubAPIKey:    "stub-secret",
			RetryInterval: time.Hour,
		}
	})
	sub.mu.Lock()
	sub.engine = engine
	sub.mu.Unlock()

	recorder := doAudioRequest(engine, http.MethodPost, "/volc/asr/v1/chat/completions",
		testASRInputAudioBody("doubao-seedasr-2.0", audio, "wav"),
		map[string]string{"Authorization": "Bearer sk-user-key", "Content-Type": "application/json"})
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	var response struct {
		Object  string `json:"object"`
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int64 `json:"prompt_tokens"`
			CompletionTokens int64 `json:"completion_tokens"`
			TotalTokens      int64 `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v; body=%s", err, recorder.Body.String())
	}
	if response.Object != "chat.completion" || response.Model != "doubao-seedasr-2.0" ||
		len(response.Choices) != 1 || response.Choices[0].Message.Role != "assistant" ||
		response.Choices[0].Message.Content != "您好，我是您的 AI 助手。" ||
		response.Choices[0].FinishReason != "stop" ||
		response.Usage.PromptTokens != 0 || response.Usage.CompletionTokens != 8040 ||
		response.Usage.TotalTokens != 8040 {
		t.Fatalf("unexpected OpenAI response: %#v", response)
	}

	connections, headers, requestPayload, gotAudio, sequences, upErr := upstream.snapshot()
	if upErr != nil {
		t.Fatalf("fake upstream error: %v", upErr)
	}
	if connections != 1 || headers.Get("X-Api-Key") != "speech-test-key" ||
		headers.Get("X-Api-Resource-Id") != defaultASRResourceID ||
		headers.Get("X-Api-Request-Id") == "" ||
		headers.Get("X-Api-Connect-Id") != headers.Get("X-Api-Request-Id") ||
		headers.Get("X-Api-Sequence") != "-1" || headers.Get("Authorization") != "" {
		t.Fatalf("upstream headers = %#v", headers)
	}
	if requestPayload.Request.ModelName != "bigmodel" || requestPayload.Audio.Format != "wav" ||
		requestPayload.Audio.Rate != 16000 || requestPayload.Audio.Bits != 16 ||
		requestPayload.Audio.Channel != 1 || !requestPayload.Request.EnableITN ||
		!requestPayload.Request.EnablePUNC || !requestPayload.Request.EnableDDC ||
		!requestPayload.Request.ShowUtterances {
		t.Fatalf("upstream request payload = %#v", requestPayload)
	}
	if !bytes.Equal(gotAudio, audio) {
		t.Fatalf("upstream audio mismatch: got %d bytes, want %d", len(gotAudio), len(audio))
	}
	wantSequences := []int32{2, 3, -4}
	if !reflect.DeepEqual(sequences, wantSequences) {
		t.Fatalf("audio frame sequences = %v, want %v", sequences, wantSequences)
	}

	sub.mu.Lock()
	preflight, creates, gets, billed := sub.preflightCalls, sub.createCalls, sub.getCalls, sub.billed
	lastModel, lastMarker := sub.lastCreateModel, sub.lastMarker
	tokens := append([]int64(nil), sub.billedTokens...)
	sub.mu.Unlock()
	if preflight != 1 || creates != 1 || gets != 1 || billed != 1 {
		t.Fatalf("billing calls: preflight=%d creates=%d gets=%d billed=%d", preflight, creates, gets, billed)
	}
	if lastModel != "seed-asr-2" {
		t.Fatalf("billing model = %q", lastModel)
	}
	requestID := headers.Get("X-Api-Request-Id")
	if lastMarker != handler.taskID(requestID) || !strings.HasPrefix(lastMarker, "asr_") {
		t.Fatalf("billing marker = %q, want %q", lastMarker, handler.taskID(requestID))
	}
	if len(tokens) != 1 || tokens[0] != 8040 {
		t.Fatalf("billed tokens = %v, want [8040]", tokens)
	}
	task, found, err := handler.store.Get(lastMarker)
	if err != nil || !found {
		t.Fatalf("stored asr task found=%v err=%v", found, err)
	}
	if task.Status != BillingStatusSettled || task.Tier != asrBillingTier ||
		task.BillingModel != "seed-asr-2" || task.BilledTokens != 8040 ||
		task.billingTokens() != 8040 || task.DurationMs != 8040 ||
		task.UpstreamModel != defaultASRResourceID ||
		task.GatewayPrefix != "/volc/asr" ||
		task.CredentialSource != CredentialSourceRequest ||
		task.UpstreamID != requestID || task.Attempts != 1 {
		t.Fatalf("unexpected asr billing task: %#v", task)
	}
}

func TestASRChatAudioURLStreaming(t *testing.T) {
	audio := []byte("fake-mp3-audio-data")
	audioServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write(audio)
	}))
	defer audioServer.Close()
	upstream := &fakeASRUpstream{text: "来自链接的录音", logID: "log-url", durationMs: 2500}
	upServer := httptest.NewServer(upstream)
	defer upServer.Close()
	_, engine := newTestASRHandler(t, upServer.URL, nil)
	body := fmt.Sprintf(`{"model":"doubao-seedasr-2.0","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":[{"type":"audio_url","audio_url":{"url":%q}}]}]}`, audioServer.URL+"/clip.mp3")
	recorder := doAudioRequest(engine, http.MethodPost, "/volc/asr/v1/chat/completions", body,
		map[string]string{"Content-Type": "application/json"})
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/event-stream") {
		t.Fatalf("content-type = %q", got)
	}
	events := strings.Split(strings.TrimSpace(recorder.Body.String()), "\n\n")
	if len(events) < 4 || events[len(events)-1] != "data: [DONE]" {
		t.Fatalf("unexpected SSE events: %q", recorder.Body.String())
	}
	var sawText, sawStop, sawUsage bool
	for _, event := range events[:len(events)-1] {
		if !strings.HasPrefix(event, "data: ") {
			t.Fatalf("bad SSE event %q", event)
		}
		var chunk struct {
			Object  string `json:"object"`
			Choices []struct {
				Delta struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"delta"`
				FinishReason *string `json:"finish_reason"`
			} `json:"choices"`
			Usage *struct {
				CompletionTokens int64 `json:"completion_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(event, "data: ")), &chunk); err != nil {
			t.Fatalf("decode SSE chunk: %v", err)
		}
		if chunk.Object != "chat.completion.chunk" {
			t.Fatalf("chunk object = %q", chunk.Object)
		}
		if len(chunk.Choices) > 0 {
			if chunk.Choices[0].Delta.Content == "来自链接的录音" {
				sawText = true
			}
			if chunk.Choices[0].FinishReason != nil && *chunk.Choices[0].FinishReason == "stop" {
				sawStop = true
			}
		}
		if chunk.Usage != nil && chunk.Usage.CompletionTokens == 2500 {
			sawUsage = true
		}
	}
	if !sawText || !sawStop || !sawUsage {
		t.Fatalf("SSE missing fragment: text=%v stop=%v usage=%v body=%s", sawText, sawStop, sawUsage, recorder.Body.String())
	}
	_, _, payload, gotAudio, _, err := upstream.snapshot()
	if err != nil {
		t.Fatalf("upstream error: %v", err)
	}
	if payload.Audio.Format != "mp3" || !bytes.Equal(gotAudio, audio) {
		t.Fatalf("upstream payload format=%q audio=%q", payload.Audio.Format, gotAudio)
	}
}

func TestASRChatPreflightFailureSkipsUpstream(t *testing.T) {
	upstream := &fakeASRUpstream{text: "should not be called", durationMs: 1000}
	upServer := httptest.NewServer(upstream)
	defer upServer.Close()
	sub := &fakeSub2API{expectedKey: "sk-good", stubKey: "stub", stubPrefix: "/volc/asr/stub"}
	subServer := httptest.NewServer(sub)
	defer subServer.Close()
	_, engine := newTestASRHandler(t, upServer.URL, func(cfg *ASRConfig) {
		cfg.Billing = &ASRBillingConfig{Sub2APIURL: subServer.URL, Model: "seed-asr-2", StubAPIKey: "stub", RetryInterval: time.Hour}
	})
	recorder := doAudioRequest(engine, http.MethodPost, "/volc/asr/v1/chat/completions",
		testASRInputAudioBody("doubao-seedasr-2.0", []byte("wav"), "wav"),
		map[string]string{"Authorization": "Bearer sk-bad", "Content-Type": "application/json"})
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if strings.Contains(recorder.Body.String(), "message") == false {
		t.Fatalf("expected OpenAI error body: %s", recorder.Body.String())
	}
	connections, _, _, _, _, _ := upstream.snapshot()
	if connections != 0 {
		t.Fatalf("upstream was called %d times after failed preflight", connections)
	}
}

func TestASRChatRejectsUnsupportedFormat(t *testing.T) {
	_, engine := newTestASRHandler(t, "http://127.0.0.1:1", nil)
	body := `{"model":"doubao-seedasr-2.0","messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"YQ==","format":"flac"}}]}]}`
	recorder := doAudioRequest(engine, http.MethodPost, "/volc/asr/v1/chat/completions", body,
		map[string]string{"Content-Type": "application/json"})
	if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), "unsupported audio format") {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}
