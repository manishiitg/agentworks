package claudecode

import (
	_ "embed"
	"fmt"
	"sort"
	"strings"
	"sync/atomic"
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

// ClaudeAILinkInbound is input the person gave on claude.ai or in the Claude app for this chat (#8241). The host
// handles it on the chat's own paths: a message is a message typed in the chat.
type ClaudeAILinkInbound struct {
	Owner  string
	Kind   string // message, set_model or rename
	Text   string
	Images int
	Model  string // set_model: the model picked on claude.ai ("" is Claude's default)
	Title  string // rename: the new chat name
}

var claudeAILinkInboundListener atomic.Pointer[func(ClaudeAILinkInbound)]

// SetClaudeAILinkInboundListener receives claude.ai input for linked chats.
func SetClaudeAILinkInboundListener(listener func(ClaudeAILinkInbound)) {
	if listener == nil {
		claudeAILinkInboundListener.Store(nil)
		return
	}
	claudeAILinkInboundListener.Store(&listener)
}

func emitClaudeAILinkInbound(owner string, link map[string]any) {
	if strings.TrimSpace(owner) == "" || link == nil {
		return
	}
	in := ClaudeAILinkInbound{Owner: owner}
	in.Kind, _ = link["kind"].(string)
	in.Text, _ = link["text"].(string)
	in.Model, _ = link["model"].(string)
	in.Title, _ = link["title"].(string)
	if images, ok := link["images"].(float64); ok {
		in.Images = int(images)
	}
	if listener := claudeAILinkInboundListener.Load(); listener != nil {
		go (*listener)(in)
	}
}
