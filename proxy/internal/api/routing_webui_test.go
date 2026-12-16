package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/sunshow/agentgear/proxy/internal/config"
	"github.com/sunshow/agentgear/proxy/internal/memory"
	"github.com/sunshow/agentgear/proxy/internal/routing"
	"github.com/sunshow/agentgear/proxy/internal/tagging"
	"github.com/sunshow/agentgear/proxy/internal/transformer"
	"go.uber.org/zap"
)

func TestAPIRoutingAndWebUIServing(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	cfg := &config.Config{
		Gateways: []config.GatewayConfig{
			{
				Name:          "sub2api-router",
				Path:          "/router",
				Upstream:      "http://127.0.0.1:8080",
				Passthrough:   true,
				DefaultAction: "block",
				Timeout:       300,
				Enabled:       true,
			},
		},
	}
	cw := config.NewConfigWriter(cfgPath, cfg)
	defer cw.Close()

	mem := memory.NewConnectionStore(memory.DefaultStoreConfig())
	defer mem.Close()

	var gwReloads atomic.Int32
	srv := NewServer(Config{
		Host:         "127.0.0.1",
		Port:         9001,
		Store:        mem,
		Tagging:      tagging.NewEngine(tagging.Config{}),
		Routing:      routing.NewEngine(routing.Config{}),
		Transformer:  transformer.NewRegistry(transformer.Config{}),
		ConfigWriter: cw,
		Logger:       zap.NewNop(),
		OnGatewaysChanged: func() error {
			gwReloads.Add(1)
			return nil
		},
	})

	router := srv.Router()

	// 1. Create a routing rule via POST /api/routing/rules
	createBody := `{
		"name": "codex_to_pool_a",
		"priority": 10,
		"enabled": true,
		"gateways": ["sub2api-router"],
		"tags": ["$a_codex"],
		"action": "route",
		"strategy": "round_robin",
		"targets": [
			{"name": "pool-a", "upstream": "", "api_key": "sk-secret-a", "auth_header": "authorization"}
		]
	}`
	reqCreate := httptest.NewRequest(http.MethodPost, "/api/routing/rules", bytes.NewBufferString(createBody))
	reqCreate.Header.Set("Content-Type", "application/json")
	recCreate := httptest.NewRecorder()
	router.ServeHTTP(recCreate, reqCreate)
	if recCreate.Code != http.StatusOK {
		t.Fatalf("create routing rule failed: %d %s", recCreate.Code, recCreate.Body.String())
	}

	// 2. Test UA simulation via POST /api/routing/test
	testBody := `{
		"gateway": "sub2api-router",
		"method": "POST",
		"path": "/router/v1/responses",
		"headers": {"User-Agent": "codex_cli_rs/0.177.3"}
	}`
	reqTest := httptest.NewRequest(http.MethodPost, "/api/routing/test", bytes.NewBufferString(testBody))
	reqTest.Header.Set("Content-Type", "application/json")
	recTest := httptest.NewRecorder()
	router.ServeHTTP(recTest, reqTest)
	if recTest.Code != http.StatusOK {
		t.Fatalf("test routing failed: %d %s", recTest.Code, recTest.Body.String())
	}
	if bytes.Contains(recTest.Body.Bytes(), []byte("sk-secret-a")) {
		t.Fatalf("test preview must not leak raw api_key: %s", recTest.Body.String())
	}
	var simResp map[string]interface{}
	if err := json.Unmarshal(recTest.Body.Bytes(), &simResp); err != nil {
		t.Fatalf("unmarshal testResp: %v", err)
	}
	routingMap, _ := simResp["routing"].(map[string]interface{})
	if routingMap["rule_name"] != "codex_to_pool_a" {
		t.Fatalf("expected matched rule codex_to_pool_a, got %v", routingMap)
	}

	// 3. Gateway creation with default_action=block and empty upstream triggers hot-reload
	gwBody := `{"name":"strict-gw","path":"strict","upstream":"","passthrough":true,"default_action":"block","enabled":true}`
	reqGw := httptest.NewRequest(http.MethodPost, "/api/gateways", bytes.NewBufferString(gwBody))
	reqGw.Header.Set("Content-Type", "application/json")
	recGw := httptest.NewRecorder()
	router.ServeHTTP(recGw, reqGw)
	if recGw.Code != http.StatusOK {
		t.Fatalf("create strict gateway failed: %d %s", recGw.Code, recGw.Body.String())
	}
	if gwReloads.Load() != 1 {
		t.Fatalf("expected gateway hot-reload callback, got %d", gwReloads.Load())
	}

	// 4. WebUI SPA serving on "/" and JSON 404 on unknown "/api/*"
	reqRoot := httptest.NewRequest(http.MethodGet, "/", nil)
	recRoot := httptest.NewRecorder()
	router.ServeHTTP(recRoot, reqRoot)
	if recRoot.Code != http.StatusOK {
		t.Fatalf("expected 200 for WebUI root, got %d", recRoot.Code)
	}

	reqUnknownAPI := httptest.NewRequest(http.MethodGet, "/api/nonexistent", nil)
	recUnknownAPI := httptest.NewRecorder()
	router.ServeHTTP(recUnknownAPI, reqUnknownAPI)
	if recUnknownAPI.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown /api route, got %d", recUnknownAPI.Code)
	}
}
