package claudecode

import (
	_ "embed"
	"fmt"
	"sort"
	"strings"
)

// claudeAILinkHelper is the claude.ai link helper (#8241), written beside the bridge for each launch and run under Bun.
//
//go:embed claude_ai_link.mjs
var claudeAILinkHelper []byte

// claudeAILinkLogLine formats one link record from the bridge as `[CLAUDE_AI_LINK] event=<name> chat=<owner> k=v`.
// The bridge sends only ids, codes, counts and reasons; values are still cut to one short token each.
func claudeAILinkLogLine(owner string, link map[string]any) string {
	event, _ := link["event"].(string)
	if event == "" {
		event = "unknown"
	}
	keys := make([]string, 0, len(link))
	for key := range link {
		if key != "event" {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	var b strings.Builder
	fmt.Fprintf(&b, "[CLAUDE_AI_LINK] event=%s chat=%s", claudeAILinkValue(event), owner)
	for _, key := range keys {
		fmt.Fprintf(&b, " %s=%s", claudeAILinkValue(key), claudeAILinkValue(fmt.Sprint(link[key])))
	}
	return b.String()
}

func claudeAILinkValue(value string) string {
	value = strings.Map(func(r rune) rune {
		if r <= ' ' || r == '"' || r == '=' {
			return '_'
		}
		return r
	}, value)
	if len(value) > 80 {
		value = value[:80]
	}
	return value
}
