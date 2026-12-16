package routing

import (
	"net/http"
	"testing"
)

func TestEngineResolve_PriorityAndTagConditions(t *testing.T) {
	en := true
	engine := NewEngine(Config{
		Rules: []Rule{
			{
				Name:     "block_curl",
				Priority: 10,
				Enabled:  &en,
				Tags:     []string{"ua_curl"},
				Action:   ActionBlock,
			},
			{
				Name:        "claude_or_opencode",
				Priority:    100,
				Enabled:     &en,
				Gateways:    []string{"sub2api-router"},
				Tags:        []string{"$a_claudecode", "$a_opencode"},
				TagOp:       "any",
				ExcludeTags: []string{"vip_bypass"},
				Action:      ActionRoute,
				Strategy:    StrategyRoundRobin,
				Targets: []Target{
					{Name: "pool-a-1", Upstream: "https://a1.example.com", APIKey: "sk-1"},
					{Name: "pool-a-2", Upstream: "https://a2.example.com", APIKey: "sk-2"},
				},
			},
		},
	})

	// 1. Block rule wins by priority
	dec := engine.Resolve("sub2api-router", []string{"ua_curl", "$a_claudecode"})
	if !dec.Matched || dec.Action != ActionBlock || dec.BlockStatus != http.StatusForbidden {
		t.Fatalf("expected block 403, got %+v", dec)
	}

	// 2. Any tag match + round robin rotation
	dec1 := engine.Resolve("sub2api-router", []string{"$a_opencode"})
	if !dec1.Matched || dec1.Action != ActionRoute || len(dec1.Targets) != 2 {
		t.Fatalf("expected route with 2 targets, got %+v", dec1)
	}
	if dec1.Targets[0].Name != "pool-a-1" || dec1.Targets[1].Name != "pool-a-2" {
		t.Fatalf("unexpected first round-robin order: %+v", dec1.Targets)
	}

	dec2 := engine.Resolve("sub2api-router", []string{"$a_claudecode"})
	if dec2.Targets[0].Name != "pool-a-2" || dec2.Targets[1].Name != "pool-a-1" {
		t.Fatalf("unexpected second round-robin order: %+v", dec2.Targets)
	}

	// 3. Excluded tag skips rule
	decEx := engine.Resolve("sub2api-router", []string{"$a_claudecode", "vip_bypass"})
	if decEx.Matched {
		t.Fatalf("expected excluded tag to prevent match, got %+v", decEx)
	}

	// 4. Different gateway skips rule
	decGw := engine.Resolve("other-gw", []string{"$a_claudecode"})
	if decGw.Matched {
		t.Fatalf("expected gateway mismatch, got %+v", decGw)
	}
}

func TestApplyAuthHeader(t *testing.T) {
	// Auto mode replaces X-Api-Key when only X-Api-Key exists
	h1 := make(http.Header)
	h1.Set("X-Api-Key", "old-key")
	ApplyAuthHeader(h1, "new-key", AuthHeaderAuto)
	if h1.Get("X-Api-Key") != "new-key" || h1.Get("Authorization") != "" {
		t.Fatalf("auto X-Api-Key failed: %v", h1)
	}

	// Auto mode replaces Authorization Bearer when Authorization exists
	h2 := make(http.Header)
	h2.Set("Authorization", "Bearer old-token")
	ApplyAuthHeader(h2, "new-token", AuthHeaderAuto)
	if h2.Get("Authorization") != "Bearer new-token" {
		t.Fatalf("auto Authorization failed: %v", h2)
	}

	// Explicit x-api-key removes Authorization
	h3 := make(http.Header)
	h3.Set("Authorization", "Bearer old-token")
	ApplyAuthHeader(h3, "Bearer anthropic-secret", AuthHeaderXAPIKey)
	if h3.Get("Authorization") != "" || h3.Get("X-Api-Key") != "anthropic-secret" {
		t.Fatalf("explicit x-api-key failed: %v", h3)
	}
}
