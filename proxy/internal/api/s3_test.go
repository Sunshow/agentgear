package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sunshow/agentgear/proxy/internal/config"
	"github.com/sunshow/agentgear/proxy/internal/memory"
	"github.com/sunshow/agentgear/proxy/internal/tagging"
	"github.com/sunshow/agentgear/proxy/internal/transformer"
	"go.uber.org/zap"
)

func TestS3SettingsGetUpdateRedactionAndTestConnection(t *testing.T) {
	var headBucketCalls int
	mockS3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead && r.URL.Path == "/my-bucket" {
			headBucketCalls++
			w.WriteHeader(http.StatusOK)
			return
		}
		http.NotFound(w, r)
	}))
	defer mockS3.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	initialCfg := &config.Config{}
	writer := config.NewConfigWriter(cfgPath, initialCfg)
	defer writer.Close()

	var reloadCalls int
	srv := NewServer(Config{
		Host:         "127.0.0.1",
		Port:         0,
		Store:        memory.NewConnectionStore(memory.StoreConfig{MaxConnections: 10, RetentionMinutes: 5}),
		Tagging:      tagging.NewEngine(tagging.Config{}),
		Transformer:  transformer.NewRegistry(transformer.Config{}),
		ConfigWriter: writer,
		Logger:       zap.NewNop(),
		OnGatewaysChanged: func() error {
			reloadCalls++
			return nil
		},
	})
	router := srv.Router()

	// 1. Enabling without credentials fails with 400.
	recBad := httptest.NewRecorder()
	router.ServeHTTP(recBad, httptest.NewRequest(http.MethodPut, "/api/s3/settings", strings.NewReader(`{"enabled":true,"bucket":"my-bucket"}`)))
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing S3 keys, got %d: %s", recBad.Code, recBad.Body.String())
	}

	// 2. Save complete S3 config -> hot-reloads and redacts secret in response.
	putBody, _ := json.Marshal(map[string]any{
		"enabled":           true,
		"endpoint":          mockS3.URL,
		"region":            "auto",
		"bucket":            "my-bucket",
		"access_key_id":     "ak-123",
		"secret_access_key": "sk-super-secret",
		"prefix":            "seedance",
		"force_path_style":  true,
	})
	recPut := httptest.NewRecorder()
	router.ServeHTTP(recPut, httptest.NewRequest(http.MethodPut, "/api/s3/settings", bytes.NewReader(putBody)))
	if recPut.Code != http.StatusOK {
		t.Fatalf("PUT /api/s3/settings = %d: %s", recPut.Code, recPut.Body.String())
	}
	if strings.Contains(recPut.Body.String(), "sk-super-secret") {
		t.Fatalf("secret leaked in PUT response: %s", recPut.Body.String())
	}
	if reloadCalls != 1 {
		t.Fatalf("reloadCalls = %d, want 1", reloadCalls)
	}

	// 3. GET /api/s3/settings reports has_secret_access_key=true without leaking secret.
	recGet := httptest.NewRecorder()
	router.ServeHTTP(recGet, httptest.NewRequest(http.MethodGet, "/api/s3/settings", nil))
	if recGet.Code != http.StatusOK || strings.Contains(recGet.Body.String(), "sk-super-secret") {
		t.Fatalf("GET /api/s3/settings = %d: %s", recGet.Code, recGet.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(recGet.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["has_secret_access_key"] != true || got["active"] != true || got["prefix"] != "seedance/" {
		t.Fatalf("unexpected GET body: %#v", got)
	}

	// 4. Subsequent PUT with empty secret_access_key keeps existing secret; POST /api/s3/test reuses it too.
	updatePrefix, _ := json.Marshal(map[string]any{
		"enabled":          true,
		"endpoint":         mockS3.URL,
		"bucket":           "my-bucket",
		"access_key_id":    "ak-123",
		"prefix":           "seedance/v2",
		"force_path_style": true,
	})
	recPut2 := httptest.NewRecorder()
	router.ServeHTTP(recPut2, httptest.NewRequest(http.MethodPut, "/api/s3/settings", bytes.NewReader(updatePrefix)))
	if recPut2.Code != http.StatusOK {
		t.Fatalf("second PUT failed: %d %s", recPut2.Code, recPut2.Body.String())
	}
	if writer.GetS3Config().SecretAccessKey != "sk-super-secret" {
		t.Fatalf("saved secret lost after partial update")
	}

	recTest := httptest.NewRecorder()
	router.ServeHTTP(recTest, httptest.NewRequest(http.MethodPost, "/api/s3/test", bytes.NewReader(updatePrefix)))
	if recTest.Code != http.StatusOK || headBucketCalls != 1 {
		t.Fatalf("POST /api/s3/test = %d (headCalls=%d): %s", recTest.Code, headBucketCalls, recTest.Body.String())
	}
}
