package redaction

import (
	"regexp"
	"strings"
)

type credentialRule struct {
	kind    string
	pattern *regexp.Regexp
}

var credentialRules = []credentialRule{
	{kind: "private key", pattern: regexp.MustCompile(`-----BEGIN (?:RSA |EC |DSA |OPENSSH |PGP |ENCRYPTED )?PRIVATE KEY-----`)},
	{kind: "AWS access key", pattern: regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)},
	{kind: "GitHub token", pattern: regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs)_[A-Za-z0-9]{36}\b|\bgithub_pat_[A-Za-z0-9_]{22,}\b`)},
	{kind: "Slack token", pattern: regexp.MustCompile(`\bxox[baprs]-[0-9A-Za-z-]{10,}\b`)},
	{kind: "Anthropic API key", pattern: regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}\b`)},
	{kind: "OpenAI API key", pattern: regexp.MustCompile(`\bsk-(?:proj-[A-Za-z0-9_-]{20,}|[A-Za-z0-9]{32,})\b`)},
	{kind: "Stripe live key", pattern: regexp.MustCompile(`\b(?:sk|rk)_live_[A-Za-z0-9]{20,}\b`)},
	{kind: "Google API key", pattern: regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`)},
}

func isPlaceholderCredential(match string) bool {
	lower := strings.ToLower(match)
	for _, marker := range []string{"example", "placeholder", "your_", "redacted", "dummy", "fake", "xxxx", "00000000"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// ContainsCredential checks whether data appears to contain a high-confidence
// credential pattern without exposing the matched value or original text.
func ContainsCredential(data []byte) bool {
	content := string(data)
	if strings.TrimSpace(content) == "" {
		return false
	}
	for _, rule := range credentialRules {
		matches := rule.pattern.FindAllString(content, -1)
		for _, m := range matches {
			if rule.kind != "private key" && isPlaceholderCredential(m) {
				continue
			}
			return true
		}
	}
	return false
}
