package acpcli

import (
	"encoding/json"
	"sort"
	"strings"
)

// agy 1.5.25+ attaches its Auto-review verdict to tool calls and permission requests in auto and accept-edits
// modes: _meta.antigravity.autoReview = {"decision":"escalated","mode":"auto","trigger":{"type":"default_fallback"}}.
// The permission card says why the person is being asked.
type autoReview struct {
	Decision string         `json:"decision"`
	Mode     string         `json:"mode"`
	Trigger  map[string]any `json:"trigger"`
}

func parseAutoReview(meta json.RawMessage) (autoReview, bool) {
	var m struct {
		Antigravity struct {
			AutoReview *autoReview `json:"autoReview"`
		} `json:"antigravity"`
	}
	if len(meta) == 0 || json.Unmarshal(meta, &m) != nil || m.Antigravity.AutoReview == nil || strings.TrimSpace(m.Antigravity.AutoReview.Decision) == "" {
		return autoReview{}, false
	}
	return *m.Antigravity.AutoReview, true
}

// triggerType is the trigger's type ("" when none), for logs.
func (a autoReview) triggerType() string {
	t, _ := a.Trigger["type"].(string)
	return strings.TrimSpace(t)
}

// reason is the trigger in plain words, with any other short text fields agy sends with it (a rule, a pattern).
func (a autoReview) reason() string {
	var reason string
	switch t := a.triggerType(); t {
	case "":
	case "default_fallback":
		reason = "no rule allows this action, so Auto-review asks by default"
	default:
		reason = strings.ReplaceAll(t, "_", " ")
	}
	keys := make([]string, 0, len(a.Trigger))
	for k := range a.Trigger {
		if k != "type" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		if v, ok := a.Trigger[k].(string); ok && strings.TrimSpace(v) != "" && len(v) <= 200 {
			if reason != "" {
				reason += "; "
			}
			reason += k + ": " + strings.TrimSpace(v)
		}
	}
	return reason
}

// note is the line added to a permission card, "" when agy's verdict is not an escalation.
func (a autoReview) note() string {
	if a.Decision != "escalated" {
		return ""
	}
	if r := a.reason(); r != "" {
		return "Auto-review asked you first: " + r + "."
	}
	return "Auto-review asked you first."
}
