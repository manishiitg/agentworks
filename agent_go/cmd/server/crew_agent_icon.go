package server

import (
	"encoding/base64"
	"errors"
	"strings"
	"unicode"
)

// An agent's icon (#9057): one emoji, or a small picture the person's browser already shrank to 64 x 64. It is kept on
// the agent's Team record next to its limits, so every list and card shows the same one.

// agentPictureMaxBytes bounds a picture: it travels with every row that shows the agent.
const agentPictureMaxBytes = 12 << 10

var errAgentIcon = errors.New("use one emoji or a small picture (PNG, JPEG or WebP) as the icon")

// cleanAgentIcon returns the icon to save; "" clears it.
func cleanAgentIcon(icon string) (string, error) {
	icon = strings.TrimSpace(icon)
	if icon == "" {
		return "", nil
	}
	if strings.HasPrefix(icon, "data:") {
		for _, kind := range []string{"data:image/png;base64,", "data:image/jpeg;base64,", "data:image/webp;base64,"} {
			if body, ok := strings.CutPrefix(icon, kind); ok && len(icon) <= agentPictureMaxBytes {
				if raw, err := base64.StdEncoding.DecodeString(body); err == nil && len(raw) > 0 {
					return icon, nil
				}
			}
		}
		return "", errAgentIcon
	}
	if !isOneEmoji(icon) {
		return "", errAgentIcon
	}
	return icon, nil
}

// isOneEmoji: a symbol with its joiners and colour marks, never letters, digits or markup.
func isOneEmoji(s string) bool {
	runes := []rune(s)
	if len(runes) > 12 {
		return false
	}
	symbol := false
	for _, r := range runes {
		switch {
		case r == 0x200D || r == 0xFE0F || r == 0x20E3 || r >= 0xE0020 && r <= 0xE007F: // joiner, emoji style, keycap, flag tags
		case r > 0x7F && unicode.IsSymbol(r):
			symbol = true
		default:
			return false
		}
	}
	return symbol
}

// agentIconKind names the icon in a log line without its content.
func agentIconKind(icon string) string {
	switch {
	case icon == "":
		return "none"
	case strings.HasPrefix(icon, "data:"):
		return "picture"
	}
	return "emoji"
}
