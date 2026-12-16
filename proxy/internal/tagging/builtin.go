package tagging

import (
	"regexp"
	"strings"
)

// openCodeVariantRegex extracts the variant identifier from opencode User-Agent.
// e.g. "opencode/1.2.6.c0nr+72b210f" → captures "c0nr"
var openCodeVariantRegex = regexp.MustCompile(`^opencode/\d+\.\d+\.\d+\.([a-zA-Z0-9]+)`)

var nonAlnumRunRegex = regexp.MustCompile(`[^a-z0-9]+`)

var genericBrowserProducts = map[string]bool{
	"mozilla":     true,
	"applewebkit": true,
	"chrome":      true,
	"chromium":    true,
	"safari":      true,
	"gecko":       true,
	"electron":    true,
	"firefox":     true,
	"edg":         true,
	"edge":        true,
	"opr":         true,
	"mobile":      true,
	"version":     true,
}

func sanitizeTagIdent(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = nonAlnumRunRegex.ReplaceAllString(s, "_")
	s = strings.Trim(s, "_")
	if len(s) > 40 {
		s = strings.Trim(s[:40], "_")
	}
	return s
}

func isVersionLikeSegment(seg string) bool {
	s := strings.ToLower(strings.TrimSpace(seg))
	if s == "" {
		return true
	}
	if s[0] >= '0' && s[0] <= '9' {
		return true
	}
	if len(s) > 1 && s[0] == 'v' && s[1] >= '0' && s[1] <= '9' {
		return true
	}
	return false
}

// ExtractFallbackAgentTag derives an automatic "$a_<product>" tag from User-Agent
// when no explicit builtin "$a_*" rule matched.
// Examples:
//   - "google-genai-sdk/1.82.0 gl-go/..." -> "$a_google_genai_sdk"
//   - "WorkBuddy/5.9.3 WorkBuddy/5.9.3 CLI/2.165.0" -> "$a_workbuddy"
//   - "OpenAI/Python 1.60.0" -> "$a_openai_python"
//   - "Mozilla/5.0 (...) Cursor/0.48.6 Chrome/..." -> "$a_cursor"
func ExtractFallbackAgentTag(ua string) string {
	trimmed := strings.TrimSpace(ua)
	if trimmed == "" {
		return ""
	}

	// Browser / Electron wrapper UA: scan product/version tokens outside parentheses first
	if strings.HasPrefix(strings.ToLower(trimmed), "mozilla/") {
		cleaned := removeParentheticalComments(trimmed)
		for _, tok := range strings.Fields(cleaned) {
			prod, _, hasSlash := strings.Cut(tok, "/")
			if !hasSlash {
				continue
			}
			ident := sanitizeTagIdent(prod)
			if ident == "" || genericBrowserProducts[ident] {
				continue
			}
			return "$a_" + ident
		}
		return "$a_browser"
	}

	firstToken := strings.Fields(trimmed)[0]
	prod, sub, hasSlash := strings.Cut(firstToken, "/")
	ident := sanitizeTagIdent(prod)
	if ident == "" {
		return ""
	}
	if hasSlash && !isVersionLikeSegment(sub) {
		if subIdent := sanitizeTagIdent(sub); subIdent != "" {
			ident = ident + "_" + subIdent
		}
	}
	return "$a_" + ident
}

func removeParentheticalComments(ua string) string {
	var b strings.Builder
	depth := 0
	for _, r := range ua {
		switch r {
		case '(':
			depth++
			b.WriteByte(' ')
		case ')':
			if depth > 0 {
				depth--
			}
			b.WriteByte(' ')
		default:
			if depth == 0 {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

// extractOpenCodeTags generates dynamic variant tags from the opencode User-Agent.
// Returns ["$a_opencode_<variant>"] if a variant suffix exists, nil otherwise.
func extractOpenCodeTags(ctx *RequestContext) []string {
	ua := ctx.Headers.Get("User-Agent")
	matches := openCodeVariantRegex.FindStringSubmatch(ua)
	if len(matches) > 1 {
		variant := strings.ToLower(matches[1])
		return []string{"$a_opencode_" + variant}
	}
	return nil
}

var BuiltinRules = []Rule{
	{
		Name:     "$A_Droid",
		Priority: -1000,
		Builtin:  true,
		Matchers: []Matcher{
			{
				Type: MatcherTypeHeader,
				Key:  "User-Agent",
				Match: ValueMatcher{
					Op:    MatchOpRegex,
					Value: `^factory-cli/\d+\.\d+\.\d+`,
				},
			},
		},
		Tags: []string{"$a_droid"},
	},
	{
		Name:     "$A_OpenCode",
		Priority: -1000,
		Builtin:  true,
		Matchers: []Matcher{
			{
				Type: MatcherTypeHeader,
				Key:  "User-Agent",
				Match: ValueMatcher{
					Op:    MatchOpRegex,
					Value: `^opencode/\d+\.\d+\.\d+`,
				},
			},
		},
		Tags:            []string{"$a_opencode"},
		DynamicTagsFunc: extractOpenCodeTags,
	},
	{
		Name:     "$A_ClaudeCode",
		Priority: -1000,
		Builtin:  true,
		Matchers: []Matcher{
			{
				Type: MatcherTypeHeader,
				Key:  "User-Agent",
				Match: ValueMatcher{
					Op:    MatchOpRegex,
					Value: `^claude-cli/\d+\.\d+\.\d+`,
				},
			},
		},
		Tags: []string{"$a_claudecode"},
	},
	{
		Name:     "$A_Codex",
		Priority: -1000,
		Builtin:  true,
		Matchers: []Matcher{
			{
				Type: MatcherTypeHeader,
				Key:  "User-Agent",
				Match: ValueMatcher{
					Op:    MatchOpRegex,
					Value: `^(codex_cli_rs|codex-cli|Codex Desktop)/\d+\.\d+\.\d+`,
				},
			},
		},
		Tags: []string{"$a_codex"},
	},
	{
		Name:     "$P_Anthropic",
		Priority: -1000,
		Builtin:  true,
		Matchers: []Matcher{
			{
				Type: MatcherTypeHeader,
				Key:  "Anthropic-Version",
				Match: ValueMatcher{
					Op: MatchOpExists,
				},
			},
		},
		Tags: []string{"$p_anthropic"},
	},
}
