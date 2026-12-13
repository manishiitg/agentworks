package knowledgebase

import (
	"fmt"
	"regexp"
	"strings"
)

type secretRule struct {
	kind    string
	pattern *regexp.Regexp
}

var brainSecretRules = []secretRule{
	{kind: "private key", pattern: regexp.MustCompile(`-----BEGIN (?:RSA |EC |DSA |OPENSSH |PGP |ENCRYPTED )?PRIVATE KEY-----`)},
	{kind: "AWS access key", pattern: regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)},
	{kind: "GitHub token", pattern: regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs)_[A-Za-z0-9]{36}\b|\bgithub_pat_[A-Za-z0-9_]{22,}\b`)},
	{kind: "Slack token", pattern: regexp.MustCompile(`\bxox[baprs]-[0-9A-Za-z-]{10,}\b`)},
	{kind: "Anthropic API key", pattern: regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}\b`)},
	{kind: "OpenAI API key", pattern: regexp.MustCompile(`\bsk-(?:proj-[A-Za-z0-9_-]{20,}|[A-Za-z0-9]{32,})\b`)},
	{kind: "Stripe live key", pattern: regexp.MustCompile(`\b(?:sk|rk)_live_[A-Za-z0-9]{20,}\b`)},
	{kind: "Google API key", pattern: regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`)},
}

func isPlaceholderSecret(match string) bool {
	lower := strings.ToLower(match)
	for _, marker := range []string{"example", "placeholder", "your_", "redacted", "dummy", "fake", "xxxx", "00000000"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// checkContentSecrets rejects text payloads containing high-confidence credential patterns.
// It never echoes the matched secret value in the returned error.
func checkContentSecrets(content string) error {
	if strings.TrimSpace(content) == "" {
		return nil
	}
	for _, rule := range brainSecretRules {
		matches := rule.pattern.FindAllString(content, -1)
		for _, m := range matches {
			if rule.kind != "private key" && isPlaceholderSecret(m) {
				continue
			}
			return kbErr("SECRET_DETECTED", fmt.Sprintf("Refused to save: content appears to contain a %s. Store secrets in Vault and reference them by name instead.", rule.kind))
		}
	}
	return nil
}

// ContainsCredential applies the same content gate to local skill imports
// without exposing a match, the original text, or a credential in logs.
func ContainsCredential(data []byte) bool { return checkContentSecrets(string(data)) != nil }
