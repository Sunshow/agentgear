package routing

import (
	"net/http"
	"strings"
)

type ActionType string

const (
	ActionRoute ActionType = "route"
	ActionBlock ActionType = "block"
)

type StrategyType string

const (
	StrategyFailover   StrategyType = "failover"
	StrategyRoundRobin StrategyType = "round_robin"
)

type AuthHeaderMode string

const (
	AuthHeaderAuto          AuthHeaderMode = "auto"
	AuthHeaderAuthorization AuthHeaderMode = "authorization"
	AuthHeaderXAPIKey       AuthHeaderMode = "x-api-key"
	AuthHeaderBoth          AuthHeaderMode = "both"
)

const RouteTagPrefix = "$r_"

func GetRouteTag(ruleName string) string {
	trimmed := strings.TrimSpace(ruleName)
	if trimmed == "" {
		return ""
	}
	return RouteTagPrefix + strings.ToLower(trimmed)
}

type Target struct {
	Name       string            `mapstructure:"name" json:"name,omitempty" yaml:"name,omitempty"`
	Upstream   string            `mapstructure:"upstream" json:"upstream,omitempty" yaml:"upstream,omitempty"`
	APIKey     string            `mapstructure:"api_key" json:"api_key,omitempty" yaml:"api_key,omitempty"`
	AuthHeader AuthHeaderMode    `mapstructure:"auth_header" json:"auth_header,omitempty" yaml:"auth_header,omitempty"`
	Headers    map[string]string `mapstructure:"headers" json:"headers,omitempty" yaml:"headers,omitempty"`
	Enabled    *bool             `mapstructure:"enabled" json:"enabled,omitempty" yaml:"enabled,omitempty"`
}

func (t Target) IsEnabled() bool {
	if t.Enabled == nil {
		return true
	}
	return *t.Enabled
}

type Rule struct {
	Name          string       `mapstructure:"name" json:"name" yaml:"name"`
	Description   string       `mapstructure:"description" json:"description,omitempty" yaml:"description,omitempty"`
	Priority      int          `mapstructure:"priority" json:"priority" yaml:"priority"`
	Enabled       *bool        `mapstructure:"enabled" json:"enabled" yaml:"enabled"`
	Gateways      []string     `mapstructure:"gateways" json:"gateways,omitempty" yaml:"gateways,omitempty"`
	Tags          []string     `mapstructure:"tags" json:"tags,omitempty" yaml:"tags,omitempty"`
	TagOp         string       `mapstructure:"tag_op" json:"tag_op,omitempty" yaml:"tag_op,omitempty"` // "all" (default) or "any"
	ExcludeTags   []string     `mapstructure:"exclude_tags" json:"exclude_tags,omitempty" yaml:"exclude_tags,omitempty"`
	Action        ActionType   `mapstructure:"action" json:"action" yaml:"action"`
	Strategy      StrategyType `mapstructure:"strategy" json:"strategy,omitempty" yaml:"strategy,omitempty"`
	RetryStatuses []int        `mapstructure:"retry_statuses" json:"retry_statuses,omitempty" yaml:"retry_statuses,omitempty"`
	Targets       []Target     `mapstructure:"targets" json:"targets,omitempty" yaml:"targets,omitempty"`
	BlockStatus   int          `mapstructure:"block_status" json:"block_status,omitempty" yaml:"block_status,omitempty"`
	BlockMessage  string       `mapstructure:"block_message" json:"block_message,omitempty" yaml:"block_message,omitempty"`
}

func (r Rule) IsEnabled() bool {
	if r.Enabled == nil {
		return true
	}
	return *r.Enabled
}

type Config struct {
	Rules []Rule `mapstructure:"rules" json:"rules" yaml:"rules"`
}

type Decision struct {
	Matched       bool
	RuleName      string
	Action        ActionType
	Strategy      StrategyType
	Targets       []Target
	RetryStatuses map[int]bool
	BlockStatus   int
	BlockMessage  string
}

var defaultRetryStatuses = []int{
	http.StatusTooManyRequests,
	http.StatusInternalServerError,
	http.StatusBadGateway,
	http.StatusServiceUnavailable,
	http.StatusGatewayTimeout,
}

func DefaultRetryStatusSet(custom []int) map[int]bool {
	statuses := custom
	if len(statuses) == 0 {
		statuses = defaultRetryStatuses
	}
	set := make(map[int]bool, len(statuses))
	for _, code := range statuses {
		if code >= 400 && code <= 599 {
			set[code] = true
		}
	}
	return set
}

// JoinUpstreamURL joins baseUpstream with suffixPath and optional rawQuery cleanly.
func JoinUpstreamURL(baseUpstream, suffixPath, rawQuery string) string {
	base := strings.TrimRight(strings.TrimSpace(baseUpstream), "/")
	path := suffixPath
	if path != "" && !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	full := base + path
	if rawQuery != "" {
		full += "?" + rawQuery
	}
	return full
}

// ApplyAuthHeader overwrites outbound authentication header(s) when apiKey is non-empty.
func ApplyAuthHeader(header http.Header, apiKey string, mode AuthHeaderMode) {
	key := strings.TrimSpace(apiKey)
	if key == "" || header == nil {
		return
	}

	bearerValue := key
	if !strings.HasPrefix(strings.ToLower(key), "bearer ") {
		bearerValue = "Bearer " + key
	}
	rawKey := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(key, "Bearer "), "bearer "))

	switch mode {
	case AuthHeaderAuthorization:
		header.Del("X-Api-Key")
		header.Del("Anthropic-Api-Key")
		header.Set("Authorization", bearerValue)
	case AuthHeaderXAPIKey:
		header.Del("Authorization")
		header.Set("X-Api-Key", rawKey)
	case AuthHeaderBoth:
		header.Set("Authorization", bearerValue)
		header.Set("X-Api-Key", rawKey)
	default: // AuthHeaderAuto
		hasAuth := header.Get("Authorization") != ""
		hasXAPIKey := header.Get("X-Api-Key") != ""
		hasAnthropicKey := header.Get("Anthropic-Api-Key") != ""

		if !hasAuth && !hasXAPIKey && !hasAnthropicKey {
			header.Set("Authorization", bearerValue)
			return
		}
		if hasAuth {
			header.Set("Authorization", bearerValue)
		}
		if hasXAPIKey {
			header.Set("X-Api-Key", rawKey)
		}
		if hasAnthropicKey {
			header.Set("Anthropic-Api-Key", rawKey)
		}
	}
}
