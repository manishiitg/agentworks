// Package redaction shares the persisted chat/terminal secret policy.
package redaction

import (
	"regexp"
	"strings"
)

const sensitiveAssignment = `(?i)\b((?:[A-Z0-9_]*(?:API[_-]?KEY|TOKEN|SECRET|PASSWORD|PASSWD)|SECRET_[A-Z0-9_]+)\s*[=:]\s*)`

var (
	// These are necessary substrings of the existing policies, not new secret
	// rules. Native journal exports redact every string, most of which cannot
	// contain an assignment; avoid three broad identifier scans for those.
	assignmentMarker = regexp.MustCompile(`(?i)(?:API[_-]?KEY|TOKEN|SECRET|PASSWORD|PASSWD|SECRET_[A-Z0-9_]+)\s*[=:]`)
	bearerMarker     = regexp.MustCompile(`(?i)Bearer\s`)
	quotedDouble     = regexp.MustCompile(sensitiveAssignment + `"(?:\\.|[^"\\\r\n])*"`)
	quotedSingle     = regexp.MustCompile(sensitiveAssignment + `'(?:\\.|[^'\\\r\n])*'`)
	mcpToken         = regexp.MustCompile(`(?i)(MCP_API_TOKEN=)[^\s"'\\]+`)
	sensitiveEnv     = regexp.MustCompile(`(?i)\b([A-Z0-9_]*(?:API[_-]?KEY|TOKEN|SECRET|PASSWORD|PASSWD)\s*[=:]\s*)[^\s"'\\]+`)
	bearerToken      = regexp.MustCompile(`(?i)(\bBearer\s+)[^\s"'\\]+`)
	secretEnv        = regexp.MustCompile(`(?m)(SECRET_[A-Z0-9_]+=)[^\s"'\\]+`)
	providerSKKey    = regexp.MustCompile(`\bsk-[A-Za-z0-9][A-Za-z0-9_-]{10,}\b`)
	googleAPIKey     = regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{20,}\b`)
	jsonSecret       = regexp.MustCompile(`(?i)("(?:[a-z0-9_-]*(?:api[_-]?key|token|secret|password|passwd)|authorization|cookie|set-cookie)"\s*:\s*)"(?:\\.|[^"\\])*"`)
)

// Text removes common credential forms, including quoted JSON tool fields,
// without parsing or changing ordinary prose, ANSI sequences or tool structure.
func Text(value string) string {
	if value == "" {
		return value
	}
	hasColon := strings.IndexByte(value, ':') >= 0
	hasEq := strings.IndexByte(value, '=') >= 0
	hasAssignment := false
	if hasColon || hasEq {
		// Go regexp (?i) uses Unicode simple case folding; only U+017F ('ſ' -> 's')
		// and U+212A ('K' -> 'k') fold from non-ASCII runes into ASCII letters.
		hasUnicodeFold := strings.Contains(value, "\u017f") || strings.Contains(value, "\u212a")
		if hasColon && strings.IndexByte(value, '"') >= 0 && (hasUnicodeFold || hasJSONSecretKeyword(value)) {
			value = jsonSecret.ReplaceAllString(value, `${1}"[redacted]"`)
		}
		if hasUnicodeFold || hasAssignSecretKeyword(value) {
			hasAssignment = assignmentMarker.MatchString(value)
		}
		if hasAssignment {
			value = quotedDouble.ReplaceAllString(value, `${1}"[redacted]"`)
			value = quotedSingle.ReplaceAllString(value, `${1}'[redacted]'`)
			value = mcpToken.ReplaceAllString(value, "$1[redacted]")
			value = sensitiveEnv.ReplaceAllString(value, "$1[redacted]")
		}
	}
	if containsASCIIFold(value, "bearer") && bearerMarker.MatchString(value) {
		value = bearerToken.ReplaceAllString(value, "$1[redacted]")
	}
	if hasAssignment {
		value = secretEnv.ReplaceAllString(value, "$1[redacted]")
	}
	if strings.Contains(value, "sk-") {
		value = providerSKKey.ReplaceAllString(value, "sk-[redacted]")
	}
	if strings.Contains(value, "AIza") {
		value = googleAPIKey.ReplaceAllString(value, "AIza[redacted]")
	}
	return value
}

func hasAssignSecretKeyword(s string) bool {
	return containsASCIIFold(s, "api") ||
		containsASCIIFold(s, "token") ||
		containsASCIIFold(s, "secret") ||
		containsASCIIFold(s, "passw")
}

func hasJSONSecretKeyword(s string) bool {
	return hasAssignSecretKeyword(s) ||
		containsASCIIFold(s, "authorization") ||
		containsASCIIFold(s, "cookie")
}

// containsASCIIFold reports whether s contains lowerNeedle (all lowercase ASCII
// letters 'a'..'z') using zero-allocation ASCII case folding.
func containsASCIIFold(s, lowerNeedle string) bool {
	n := len(lowerNeedle)
	if n == 0 {
		return true
	}
	if len(s) < n {
		return false
	}
	firstLo := lowerNeedle[0]
	firstHi := firstLo - ('a' - 'A')
	limit := len(s) - n
	for i := 0; i <= limit; i++ {
		c := s[i]
		if c != firstLo && c != firstHi {
			continue
		}
		match := true
		for j := 1; j < n; j++ {
			if (s[i+j] | 0x20) != lowerNeedle[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
