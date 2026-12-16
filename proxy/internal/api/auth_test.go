package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/sunshow/agentgear/proxy/internal/config"
	"github.com/sunshow/agentgear/proxy/internal/memory"
	"github.com/sunshow/agentgear/proxy/internal/routing"
	"github.com/sunshow/agentgear/proxy/internal/tagging"
	"github.com/sunshow/agentgear/proxy/internal/transformer"
	"go.uber.org/zap"
)

func TestAPIAuthenticationFlowAndRateLimiting(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	en := true
	authCfg := config.AuthConfig{
		Enabled:  &en,
		Username: "admin",
		Password: "s3cret-password",
		Token:    "ag-static-api-token",
	}
	cfg := &config.Config{
		Server: config.ServerConfig{Auth: authCfg},
	}
	cw := config.NewConfigWriter(cfgPath, cfg)
	defer cw.Close()

	mem := memory.NewConnectionStore(memory.DefaultStoreConfig())
	defer mem.Close()

	srv := NewServer(Config{
		Host:         "127.0.0.1",
		Port:         9001,
		Store:        mem,
		Tagging:      tagging.NewEngine(tagging.Config{}),
		Routing:      routing.NewEngine(routing.Config{}),
		Transformer:  transformer.NewRegistry(transformer.Config{}),
		ConfigWriter: cw,
		Auth:         authCfg,
		Logger:       zap.NewNop(),
	})
	hub := NewWSHub(zap.NewNop())
	srv.SetWSHub(hub)

	router := srv.Router()

	// 1. WebUI root and /api/health remain public
	recRoot := httptest.NewRecorder()
	router.ServeHTTP(recRoot, httptest.NewRequest(http.MethodGet, "/", nil))
	if recRoot.Code != http.StatusOK {
		t.Fatalf("expected WebUI root 200, got %d", recRoot.Code)
	}

	recHealth := httptest.NewRecorder()
	router.ServeHTTP(recHealth, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if recHealth.Code != http.StatusOK {
		t.Fatalf("expected /api/health 200, got %d", recHealth.Code)
	}

	// 2. Protected REST and WebSocket endpoints return 401 without token
	recUnauth := httptest.NewRecorder()
	router.ServeHTTP(recUnauth, httptest.NewRequest(http.MethodGet, "/api/gateways", nil))
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /api/gateways, got %d", recUnauth.Code)
	}

	recWSUnauth := httptest.NewRecorder()
	router.ServeHTTP(recWSUnauth, httptest.NewRequest(http.MethodGet, "/api/ws", nil))
	if recWSUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /api/ws, got %d", recWSUnauth.Code)
	}

	// 3. Static token works via Authorization: Bearer
	reqStatic := httptest.NewRequest(http.MethodGet, "/api/gateways", nil)
	reqStatic.Header.Set("Authorization", "Bearer ag-static-api-token")
	recStatic := httptest.NewRecorder()
	router.ServeHTTP(recStatic, reqStatic)
	if recStatic.Code != http.StatusOK {
		t.Fatalf("expected 200 with static Bearer token, got %d", recStatic.Code)
	}

	// 4. Login with username + password returns session token & HttpOnly cookie
	loginBody := `{"username":"admin","password":"s3cret-password"}`
	reqLogin := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewBufferString(loginBody))
	reqLogin.Header.Set("Content-Type", "application/json")
	recLogin := httptest.NewRecorder()
	router.ServeHTTP(recLogin, reqLogin)
	if recLogin.Code != http.StatusOK {
		t.Fatalf("expected 200 login, got %d: %s", recLogin.Code, recLogin.Body.String())
	}

	var loginResp struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(recLogin.Body.Bytes(), &loginResp); err != nil || loginResp.Token == "" {
		t.Fatalf("expected non-empty session token, got %s", recLogin.Body.String())
	}
	cookies := recLogin.Result().Cookies()
	if len(cookies) == 0 || !cookies[0].HttpOnly {
		t.Fatalf("expected HttpOnly session cookie, got %+v", cookies)
	}

	// 5. Session cookie authenticates protected endpoint
	reqCookie := httptest.NewRequest(http.MethodGet, "/api/routing/rules", nil)
	reqCookie.AddCookie(cookies[0])
	recCookie := httptest.NewRecorder()
	router.ServeHTTP(recCookie, reqCookie)
	if recCookie.Code != http.StatusOK {
		t.Fatalf("expected 200 with session cookie, got %d", recCookie.Code)
	}

	// 6. Logout revokes the session token immediately
	reqLogout := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	reqLogout.Header.Set("Authorization", "Bearer "+loginResp.Token)
	recLogout := httptest.NewRecorder()
	router.ServeHTTP(recLogout, reqLogout)
	if recLogout.Code != http.StatusOK {
		t.Fatalf("expected 200 logout, got %d", recLogout.Code)
	}

	reqRevoked := httptest.NewRequest(http.MethodGet, "/api/routing/rules", nil)
	reqRevoked.Header.Set("Authorization", "Bearer "+loginResp.Token)
	recRevoked := httptest.NewRecorder()
	router.ServeHTTP(recRevoked, reqRevoked)
	if recRevoked.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after logout revocation, got %d", recRevoked.Code)
	}

	// 7. Brute-force rate limit triggers 429 after maxLoginAttemptsPerIP wrong passwords
	for i := 0; i < maxLoginAttemptsPerIP; i++ {
		badReq := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewBufferString(`{"username":"admin","password":"wrong"}`))
		badReq.RemoteAddr = "10.20.30.40:12345"
		badRec := httptest.NewRecorder()
		router.ServeHTTP(badRec, badReq)
		if badRec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: expected 401, got %d", i+1, badRec.Code)
		}
	}
	rateLimitedReq := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewBufferString(loginBody))
	rateLimitedReq.RemoteAddr = "10.20.30.40:12345"
	rateLimitedRec := httptest.NewRecorder()
	router.ServeHTTP(rateLimitedRec, rateLimitedReq)
	if rateLimitedRec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after brute-force attempts, got %d", rateLimitedRec.Code)
	}
}
