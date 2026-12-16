package api

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/sunshow/agentgear/proxy/internal/config"
)

const (
	sessionCookieName     = "agentgear_session"
	defaultSessionTTL     = 7 * 24 * time.Hour
	maxLoginAttemptsPerIP = 10
	loginAttemptWindow    = time.Minute
)

type authSession struct {
	username  string
	expiresAt time.Time
}

type loginAttemptEntry struct {
	failures    int
	windowStart time.Time
}

type AuthManager struct {
	mu       sync.RWMutex
	cfg      config.AuthConfig
	sessions map[string]authSession
	attempts map[string]loginAttemptEntry
}

func NewAuthManager(cfg config.AuthConfig) *AuthManager {
	normalized := normalizeAuthConfig(cfg, true)
	return &AuthManager{
		cfg:      normalized,
		sessions: make(map[string]authSession),
		attempts: make(map[string]loginAttemptEntry),
	}
}

func normalizeAuthConfig(cfg config.AuthConfig, logGenerated bool) config.AuthConfig {
	cfg.Username = strings.TrimSpace(cfg.Username)
	if cfg.Username == "" {
		cfg.Username = "admin"
	}
	cfg.Password = strings.TrimSpace(cfg.Password)
	cfg.Token = strings.TrimSpace(cfg.Token)
	if cfg.SessionTTLHours <= 0 {
		cfg.SessionTTLHours = 168
	}

	// Safety guard: if enabled=true explicitly, but neither password nor token is set,
	// generate an ephemeral startup password so the management API is never left wide open.
	if cfg.IsEnabled() && cfg.Password == "" && cfg.Token == "" {
		generated := generateRandomHex(12)
		cfg.Password = generated
		if logGenerated {
			log.Printf("[auth] server.auth.enabled=true with empty password/token; generated temporary WebUI password for user %q: %s", cfg.Username, generated)
		}
	}
	return cfg
}

func generateRandomHex(numBytes int) string {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	return hex.EncodeToString(b)
}

func constantTimeEquals(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if len(a) != len(b) {
		// Compare dummy slice of equal length to reduce timing leakage before returning false
		_ = subtle.ConstantTimeCompare([]byte(a), []byte(a))
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func (m *AuthManager) IsEnabled() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg.IsEnabled()
}

func (m *AuthManager) sessionTTL() time.Duration {
	if m.cfg.SessionTTLHours <= 0 {
		return defaultSessionTTL
	}
	return time.Duration(m.cfg.SessionTTLHours) * time.Hour
}

func (m *AuthManager) checkRateLimitLocked(ip string, now time.Time) bool {
	entry, exists := m.attempts[ip]
	if !exists {
		return true
	}
	if now.Sub(entry.windowStart) > loginAttemptWindow {
		delete(m.attempts, ip)
		return true
	}
	return entry.failures < maxLoginAttemptsPerIP
}

func (m *AuthManager) recordFailureLocked(ip string, now time.Time) {
	entry, exists := m.attempts[ip]
	if !exists || now.Sub(entry.windowStart) > loginAttemptWindow {
		m.attempts[ip] = loginAttemptEntry{failures: 1, windowStart: now}
		return
	}
	entry.failures++
	m.attempts[ip] = entry
}

func (m *AuthManager) VerifyCredentials(username, password, token string) (string, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if !m.cfg.IsEnabled() {
		return m.cfg.Username, true
	}

	if trimmedToken := strings.TrimSpace(token); trimmedToken != "" && m.cfg.Token != "" {
		if constantTimeEquals(trimmedToken, m.cfg.Token) {
			return m.cfg.Username, true
		}
	}

	if m.cfg.Password != "" {
		userOK := constantTimeEquals(strings.TrimSpace(username), m.cfg.Username)
		passOK := constantTimeEquals(password, m.cfg.Password)
		if userOK && passOK {
			return m.cfg.Username, true
		}
	}

	return "", false
}

var (
	errRateLimited        = errors.New("too many failed login attempts, please try again later")
	errInvalidCredentials = errors.New("invalid credentials")
)

func (m *AuthManager) Login(clientIP, username, password, token string) (string, string, time.Time, error) {
	now := time.Now()

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.checkRateLimitLocked(clientIP, now) {
		return "", "", time.Time{}, errRateLimited
	}

	if !m.cfg.IsEnabled() {
		return "", m.cfg.Username, now.Add(defaultSessionTTL), nil
	}

	matched := false
	if trimmedToken := strings.TrimSpace(token); trimmedToken != "" && m.cfg.Token != "" {
		if constantTimeEquals(trimmedToken, m.cfg.Token) {
			matched = true
		}
	}
	if !matched && m.cfg.Password != "" {
		userOK := constantTimeEquals(strings.TrimSpace(username), m.cfg.Username)
		passOK := constantTimeEquals(password, m.cfg.Password)
		if userOK && passOK {
			matched = true
		}
	}

	if !matched {
		m.recordFailureLocked(clientIP, now)
		return "", "", time.Time{}, errInvalidCredentials
	}

	delete(m.attempts, clientIP)
	m.cleanupExpiredSessionsLocked(now)

	sessionToken := generateRandomHex(32)
	expiresAt := now.Add(m.sessionTTL())
	m.sessions[sessionToken] = authSession{
		username:  m.cfg.Username,
		expiresAt: expiresAt,
	}

	return sessionToken, m.cfg.Username, expiresAt, nil
}

func (m *AuthManager) cleanupExpiredSessionsLocked(now time.Time) {
	for tok, sess := range m.sessions {
		if now.After(sess.expiresAt) {
			delete(m.sessions, tok)
		}
	}
}

func (m *AuthManager) ValidateToken(candidate string) (string, bool) {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" {
		return "", false
	}

	now := time.Now()
	m.mu.RLock()
	if !m.cfg.IsEnabled() {
		user := m.cfg.Username
		m.mu.RUnlock()
		return user, true
	}
	if m.cfg.Token != "" && constantTimeEquals(candidate, m.cfg.Token) {
		user := m.cfg.Username
		m.mu.RUnlock()
		return user, true
	}
	sess, ok := m.sessions[candidate]
	m.mu.RUnlock()

	if !ok {
		return "", false
	}
	if now.After(sess.expiresAt) {
		m.mu.Lock()
		delete(m.sessions, candidate)
		m.mu.Unlock()
		return "", false
	}
	return sess.username, true
}

func (m *AuthManager) RevokeSession(token string) {
	if token == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, token)
}

func (m *AuthManager) GetPublicSummary() map[string]interface{} {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return map[string]interface{}{
		"enabled":           m.cfg.IsEnabled(),
		"username":          m.cfg.Username,
		"has_password":      m.cfg.Password != "",
		"has_token":         m.cfg.Token != "",
		"session_ttl_hours": m.cfg.SessionTTLHours,
	}
}

func (m *AuthManager) UpdateConfig(
	currentPasswordOrToken string,
	enabled bool,
	username string,
	newPassword string,
	clearPassword bool,
	newToken string,
	clearToken bool,
	sessionTTLHours int,
) (config.AuthConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	// When auth is currently active, require verifying existing password or static token before modifying auth settings.
	if m.cfg.IsEnabled() {
		verified := false
		if m.cfg.Password != "" && constantTimeEquals(currentPasswordOrToken, m.cfg.Password) {
			verified = true
		}
		if !verified && m.cfg.Token != "" && constantTimeEquals(strings.TrimSpace(currentPasswordOrToken), m.cfg.Token) {
			verified = true
		}
		if !verified {
			return config.AuthConfig{}, errors.New("current password or API token is required to change security settings")
		}
	}

	next := m.cfg
	en := enabled
	next.Enabled = &en
	if trimmedUser := strings.TrimSpace(username); trimmedUser != "" {
		next.Username = trimmedUser
	}
	if clearPassword {
		next.Password = ""
	} else if strings.TrimSpace(newPassword) != "" {
		next.Password = strings.TrimSpace(newPassword)
	}
	if clearToken {
		next.Token = ""
	} else if strings.TrimSpace(newToken) != "" {
		next.Token = strings.TrimSpace(newToken)
	}
	if sessionTTLHours > 0 {
		next.SessionTTLHours = sessionTTLHours
	}

	if enabled && next.Password == "" && next.Token == "" {
		return config.AuthConfig{}, errors.New("at least a password or an API token must be set when enabling authentication")
	}

	next = normalizeAuthConfig(next, false)
	m.cfg = next
	// Invalidate all existing sessions on security config update
	m.sessions = make(map[string]authSession)
	return next, nil
}

// ExtractRequestToken reads Bearer header, session cookie, or (when allowQuery=true) ?token= query param.
func ExtractRequestToken(c *gin.Context, allowQuery bool) string {
	authHeader := strings.TrimSpace(c.GetHeader("Authorization"))
	if strings.HasPrefix(strings.ToLower(authHeader), "bearer ") {
		if tok := strings.TrimSpace(authHeader[7:]); tok != "" {
			return tok
		}
	}
	if cookie, err := c.Cookie(sessionCookieName); err == nil && strings.TrimSpace(cookie) != "" {
		return strings.TrimSpace(cookie)
	}
	if allowQuery {
		if q := strings.TrimSpace(c.Query("token")); q != "" {
			return q
		}
	}
	return ""
}

func isHTTPSRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func setSessionCookie(c *gin.Context, token string, maxAgeSeconds int) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   maxAgeSeconds,
		HttpOnly: true,
		Secure:   isHTTPSRequest(c.Request),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) authMiddleware(allowQueryToken bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if s.auth == nil || !s.auth.IsEnabled() {
			c.Next()
			return
		}
		tok := ExtractRequestToken(c, allowQueryToken)
		username, ok := s.auth.ValidateToken(tok)
		if !ok {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error":         "unauthorized",
				"auth_required": true,
			})
			return
		}
		c.Set("auth_username", username)
		c.Next()
	}
}

func (s *Server) getAuthStatus(c *gin.Context) {
	if s.auth == nil || !s.auth.IsEnabled() {
		c.JSON(http.StatusOK, gin.H{
			"auth_enabled":  false,
			"authenticated": true,
			"username":      "admin",
			"has_password":  false,
			"has_token":     false,
		})
		return
	}
	summary := s.auth.GetPublicSummary()
	tok := ExtractRequestToken(c, false)
	username, ok := s.auth.ValidateToken(tok)
	c.JSON(http.StatusOK, gin.H{
		"auth_enabled":  true,
		"authenticated": ok,
		"username":      username,
		"has_password":  summary["has_password"],
		"has_token":     summary["has_token"],
	})
}

func (s *Server) loginAuth(c *gin.Context) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Token    string `json:"token"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request payload"})
		return
	}

	if s.auth == nil || !s.auth.IsEnabled() {
		c.JSON(http.StatusOK, gin.H{
			"authenticated": true,
			"username":      "admin",
		})
		return
	}

	sessionToken, username, expiresAt, err := s.auth.Login(c.ClientIP(), req.Username, req.Password, req.Token)
	if err != nil {
		if errors.Is(err, errRateLimited) {
			c.JSON(http.StatusTooManyRequests, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid username, password, or token"})
		return
	}

	maxAge := int(time.Until(expiresAt).Seconds())
	if maxAge < 60 {
		maxAge = 60
	}
	setSessionCookie(c, sessionToken, maxAge)

	c.JSON(http.StatusOK, gin.H{
		"authenticated": true,
		"token":         sessionToken,
		"username":      username,
		"expires_at":    expiresAt.Format(time.RFC3339),
	})
}

func (s *Server) logoutAuth(c *gin.Context) {
	if s.auth != nil {
		tok := ExtractRequestToken(c, false)
		s.auth.RevokeSession(tok)
	}
	setSessionCookie(c, "", -1)
	c.JSON(http.StatusOK, gin.H{"status": "logged_out"})
}

func (s *Server) getAuthSettings(c *gin.Context) {
	if s.auth == nil {
		c.JSON(http.StatusOK, gin.H{"enabled": false, "username": "admin"})
		return
	}
	c.JSON(http.StatusOK, s.auth.GetPublicSummary())
}

func (s *Server) updateAuthSettings(c *gin.Context) {
	if s.auth == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "auth manager not initialized"})
		return
	}

	var req struct {
		CurrentPassword string `json:"current_password"`
		Enabled         bool   `json:"enabled"`
		Username        string `json:"username"`
		NewPassword     string `json:"new_password"`
		ClearPassword   bool   `json:"clear_password"`
		NewToken        string `json:"new_token"`
		ClearToken      bool   `json:"clear_token"`
		SessionTTLHours int    `json:"session_ttl_hours"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	nextCfg, err := s.auth.UpdateConfig(
		req.CurrentPassword,
		req.Enabled,
		req.Username,
		req.NewPassword,
		req.ClearPassword,
		req.NewToken,
		req.ClearToken,
		req.SessionTTLHours,
	)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if s.configWriter != nil {
		if err := s.configWriter.UpdateAuthConfig(nextCfg); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
	}

	// If auth remains enabled, immediately issue a fresh session for the admin who just changed settings
	if nextCfg.IsEnabled() {
		sessionToken, username, expiresAt, loginErr := s.auth.Login(c.ClientIP(), nextCfg.Username, nextCfg.Password, nextCfg.Token)
		if loginErr == nil && sessionToken != "" {
			maxAge := int(time.Until(expiresAt).Seconds())
			setSessionCookie(c, sessionToken, maxAge)
			c.JSON(http.StatusOK, gin.H{
				"status":   "updated",
				"token":    sessionToken,
				"username": username,
				"settings": s.auth.GetPublicSummary(),
			})
			return
		}
	} else {
		setSessionCookie(c, "", -1)
	}

	c.JSON(http.StatusOK, gin.H{
		"status":   "updated",
		"settings": s.auth.GetPublicSummary(),
	})
}
