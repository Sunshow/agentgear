package routing

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/sunshow/agentgear/proxy/internal/tagging"
)

var (
	ErrRuleExists   = errors.New("routing rule already exists")
	ErrRuleNotFound = errors.New("routing rule not found")
)

type Engine struct {
	mu         sync.RWMutex
	rules      []Rule
	rrCounters map[string]*atomic.Uint64
}

func NewEngine(cfg Config) *Engine {
	e := &Engine{
		rules:      make([]Rule, 0, len(cfg.Rules)),
		rrCounters: make(map[string]*atomic.Uint64),
	}
	for _, rule := range cfg.Rules {
		normalized, err := NormalizeAndValidateRule(rule)
		if err != nil {
			log.Printf("[routing] skip invalid rule %q: %v", rule.Name, err)
			continue
		}
		e.rules = append(e.rules, normalized)
		e.rrCounters[normalized.Name] = &atomic.Uint64{}
	}
	e.sortRulesLocked()
	return e
}

func NormalizeAndValidateRule(rule Rule) (Rule, error) {
	rule.Name = strings.TrimSpace(rule.Name)
	if rule.Name == "" {
		return rule, errors.New("rule name is required")
	}

	if rule.Enabled == nil {
		enabled := true
		rule.Enabled = &enabled
	}

	if rule.TagOp == "" {
		rule.TagOp = "all"
	}
	if rule.TagOp != "all" && rule.TagOp != "any" {
		return rule, fmt.Errorf("invalid tag_op %q: must be 'all' or 'any'", rule.TagOp)
	}

	if rule.Action == "" {
		rule.Action = ActionRoute
	}

	switch rule.Action {
	case ActionRoute:
		if rule.Strategy == "" {
			rule.Strategy = StrategyFailover
		}
		if rule.Strategy != StrategyFailover && rule.Strategy != StrategyRoundRobin {
			return rule, fmt.Errorf("invalid strategy %q: must be 'failover' or 'round_robin'", rule.Strategy)
		}
		if len(rule.Targets) == 0 {
			return rule, errors.New("at least one target is required when action is 'route'")
		}
		enabledCount := 0
		for i := range rule.Targets {
			t := &rule.Targets[i]
			t.Name = strings.TrimSpace(t.Name)
			t.Upstream = strings.TrimSpace(t.Upstream)
			t.APIKey = strings.TrimSpace(t.APIKey)
			if t.AuthHeader == "" {
				t.AuthHeader = AuthHeaderAuto
			}
			switch t.AuthHeader {
			case AuthHeaderAuto, AuthHeaderAuthorization, AuthHeaderXAPIKey, AuthHeaderBoth:
			default:
				return rule, fmt.Errorf("target[%d]: invalid auth_header %q", i, t.AuthHeader)
			}
			if t.Enabled == nil {
				en := true
				t.Enabled = &en
			}
			if t.IsEnabled() {
				enabledCount++
			}
		}
		if enabledCount == 0 {
			return rule, errors.New("at least one target must be enabled when action is 'route'")
		}
	case ActionBlock:
		if rule.BlockStatus == 0 {
			rule.BlockStatus = http.StatusForbidden
		}
		if rule.BlockStatus < 400 || rule.BlockStatus > 599 {
			return rule, fmt.Errorf("invalid block_status %d: must be between 400 and 599", rule.BlockStatus)
		}
		if strings.TrimSpace(rule.BlockMessage) == "" {
			rule.BlockMessage = "Request blocked by AgentGear routing policy"
		}
	default:
		return rule, fmt.Errorf("invalid action %q: must be 'route' or 'block'", rule.Action)
	}

	return rule, nil
}

func (e *Engine) sortRulesLocked() {
	sort.SliceStable(e.rules, func(i, j int) bool {
		return e.rules[i].Priority < e.rules[j].Priority
	})
}

func cloneRule(r Rule) Rule {
	cp := r
	if r.Enabled != nil {
		en := *r.Enabled
		cp.Enabled = &en
	}
	if len(r.Gateways) > 0 {
		cp.Gateways = append([]string(nil), r.Gateways...)
	}
	if len(r.Tags) > 0 {
		cp.Tags = append([]string(nil), r.Tags...)
	}
	if len(r.ExcludeTags) > 0 {
		cp.ExcludeTags = append([]string(nil), r.ExcludeTags...)
	}
	if len(r.RetryStatuses) > 0 {
		cp.RetryStatuses = append([]int(nil), r.RetryStatuses...)
	}
	if len(r.Targets) > 0 {
		cp.Targets = make([]Target, len(r.Targets))
		for i, t := range r.Targets {
			tcp := t
			if t.Enabled != nil {
				ten := *t.Enabled
				tcp.Enabled = &ten
			}
			if len(t.Headers) > 0 {
				tcp.Headers = make(map[string]string, len(t.Headers))
				for k, v := range t.Headers {
					tcp.Headers[k] = v
				}
			}
			cp.Targets[i] = tcp
		}
	}
	return cp
}

func (e *Engine) GetRules() []Rule {
	e.mu.RLock()
	defer e.mu.RUnlock()

	result := make([]Rule, len(e.rules))
	for i, r := range e.rules {
		result[i] = cloneRule(r)
	}
	return result
}

func (e *Engine) AddRule(rule Rule) error {
	normalized, err := NormalizeAndValidateRule(rule)
	if err != nil {
		return err
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	for _, existing := range e.rules {
		if existing.Name == normalized.Name {
			return ErrRuleExists
		}
	}

	e.rules = append(e.rules, cloneRule(normalized))
	e.rrCounters[normalized.Name] = &atomic.Uint64{}
	e.sortRulesLocked()
	return nil
}

func (e *Engine) UpdateRule(name string, rule Rule) error {
	if strings.TrimSpace(rule.Name) == "" {
		rule.Name = name
	}
	normalized, err := NormalizeAndValidateRule(rule)
	if err != nil {
		return err
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	idx := -1
	for i, existing := range e.rules {
		if existing.Name == name {
			idx = i
		} else if existing.Name == normalized.Name {
			return ErrRuleExists
		}
	}
	if idx < 0 {
		return ErrRuleNotFound
	}

	if name != normalized.Name {
		delete(e.rrCounters, name)
	}
	if _, ok := e.rrCounters[normalized.Name]; !ok {
		e.rrCounters[normalized.Name] = &atomic.Uint64{}
	}

	e.rules[idx] = cloneRule(normalized)
	e.sortRulesLocked()
	return nil
}

func (e *Engine) DeleteRule(name string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	for i, existing := range e.rules {
		if existing.Name == name {
			e.rules = append(e.rules[:i], e.rules[i+1:]...)
			delete(e.rrCounters, name)
			return nil
		}
	}
	return ErrRuleNotFound
}

func (e *Engine) Resolve(gatewayName string, tags []string) Decision {
	e.mu.RLock()
	defer e.mu.RUnlock()

	tagSet := make(map[string]bool, len(tags))
	for _, t := range tags {
		tagSet[tagging.NormalizeTag(t)] = true
	}

	for _, rule := range e.rules {
		if !rule.IsEnabled() {
			continue
		}
		if !matchRuleConditions(rule, gatewayName, tagSet) {
			continue
		}

		if rule.Action == ActionBlock {
			status := rule.BlockStatus
			if status == 0 {
				status = http.StatusForbidden
			}
			msg := rule.BlockMessage
			if msg == "" {
				msg = "Request blocked by AgentGear routing policy"
			}
			return Decision{
				Matched:      true,
				RuleName:     rule.Name,
				Action:       ActionBlock,
				BlockStatus:  status,
				BlockMessage: msg,
			}
		}

		enabledTargets := make([]Target, 0, len(rule.Targets))
		for _, t := range rule.Targets {
			if t.IsEnabled() {
				enabledTargets = append(enabledTargets, t)
			}
		}
		if len(enabledTargets) == 0 {
			continue
		}

		ordered := make([]Target, len(enabledTargets))
		if rule.Strategy == StrategyRoundRobin && len(enabledTargets) > 1 {
			counter := e.rrCounters[rule.Name]
			var offset uint64
			if counter != nil {
				offset = (counter.Add(1) - 1) % uint64(len(enabledTargets))
			}
			for i := 0; i < len(enabledTargets); i++ {
				ordered[i] = enabledTargets[(int(offset)+i)%len(enabledTargets)]
			}
		} else {
			copy(ordered, enabledTargets)
		}

		return Decision{
			Matched:       true,
			RuleName:      rule.Name,
			Action:        ActionRoute,
			Strategy:      rule.Strategy,
			Targets:       ordered,
			RetryStatuses: DefaultRetryStatusSet(rule.RetryStatuses),
		}
	}

	return Decision{Matched: false}
}

func matchRuleConditions(rule Rule, gatewayName string, tagSet map[string]bool) bool {
	if len(rule.Gateways) > 0 {
		gwMatched := false
		for _, gw := range rule.Gateways {
			if strings.EqualFold(strings.TrimSpace(gw), strings.TrimSpace(gatewayName)) {
				gwMatched = true
				break
			}
		}
		if !gwMatched {
			return false
		}
	}

	for _, ex := range rule.ExcludeTags {
		if tagSet[tagging.NormalizeTag(ex)] {
			return false
		}
	}

	if len(rule.Tags) == 0 {
		return true
	}

	if rule.TagOp == "any" {
		for _, reqTag := range rule.Tags {
			if tagSet[tagging.NormalizeTag(reqTag)] {
				return true
			}
		}
		return false
	}

	for _, reqTag := range rule.Tags {
		if !tagSet[tagging.NormalizeTag(reqTag)] {
			return false
		}
	}
	return true
}

type RedactedTargetPreview struct {
	Name        string            `json:"name,omitempty"`
	Upstream    string            `json:"upstream"`
	HasAPIKey   bool              `json:"has_api_key"`
	AuthHeader  AuthHeaderMode    `json:"auth_header"`
	ExtraHeader map[string]string `json:"headers,omitempty"`
}

// TestPreview simulates routing without advancing round-robin counters or exposing API keys.
func (e *Engine) TestPreview(
	gatewayName string,
	tags []string,
	defaultUpstream string,
	defaultAction string,
	defaultHasAPIKey bool,
	defaultBlockStatus int,
	defaultBlockMessage string,
) map[string]interface{} {
	e.mu.RLock()
	defer e.mu.RUnlock()

	tagSet := make(map[string]bool, len(tags))
	for _, t := range tags {
		tagSet[tagging.NormalizeTag(t)] = true
	}

	for _, rule := range e.rules {
		if !rule.IsEnabled() {
			continue
		}
		if !matchRuleConditions(rule, gatewayName, tagSet) {
			continue
		}

		if rule.Action == ActionBlock {
			status := rule.BlockStatus
			if status == 0 {
				status = http.StatusForbidden
			}
			msg := rule.BlockMessage
			if msg == "" {
				msg = "Request blocked by AgentGear routing policy"
			}
			return map[string]interface{}{
				"matched":       true,
				"rule_name":     rule.Name,
				"action":        string(ActionBlock),
				"block_status":  status,
				"block_message": msg,
			}
		}

		previews := make([]RedactedTargetPreview, 0, len(rule.Targets))
		for _, t := range rule.Targets {
			if !t.IsEnabled() {
				continue
			}
			effUpstream := t.Upstream
			if effUpstream == "" {
				effUpstream = defaultUpstream
			}
			previews = append(previews, RedactedTargetPreview{
				Name:        t.Name,
				Upstream:    effUpstream,
				HasAPIKey:   t.APIKey != "",
				AuthHeader:  t.AuthHeader,
				ExtraHeader: t.Headers,
			})
		}
		if len(previews) == 0 {
			continue
		}

		return map[string]interface{}{
			"matched":   true,
			"rule_name": rule.Name,
			"action":    string(ActionRoute),
			"strategy":  string(rule.Strategy),
			"targets":   previews,
		}
	}

	if defaultAction == "block" {
		status := defaultBlockStatus
		if status == 0 {
			status = http.StatusForbidden
		}
		msg := defaultBlockMessage
		if msg == "" {
			msg = "No routing rule matched request"
		}
		return map[string]interface{}{
			"matched":       false,
			"action":        "default_block",
			"block_status":  status,
			"block_message": msg,
		}
	}

	return map[string]interface{}{
		"matched": false,
		"action":  "fallback",
		"targets": []RedactedTargetPreview{
			{
				Name:       "gateway_default",
				Upstream:   defaultUpstream,
				HasAPIKey:  defaultHasAPIKey,
				AuthHeader: AuthHeaderAuto,
			},
		},
	}
}
