package musecli

import (
	"context"
	"encoding/base64"
	"strings"
	"time"
	"unicode/utf8"
)

// Muse sends a tool's output trimmed to its transcript budget (visibleOutput)
// and keeps the whole output behind outputRef. The chat shows the whole
// output, up to museMSPFullOutputMax, read with item/readOutput (#4711).

type museMSPOutputRef struct {
	ID           string `json:"id"`
	ByteLen      int    `json:"byteLen"`
	MediaType    string `json:"mediaType"`
	Availability string `json:"availability"`
}

const (
	museMSPFullOutputMax  = 128 << 10
	museMSPFullOutputWait = 3 * time.Second
)

// museMSPFullOutput is the tool's whole stored output when Muse trimmed what
// it sent, else visible. Binary or unreadable output keeps visible.
func museMSPFullOutput(ctx context.Context, s *museMSPSession, item museMSPItem) string {
	visible := item.VisibleOutput
	ref := item.OutputRef
	if s == nil || s.rpc == nil || ref == nil || ref.ID == "" || ref.Availability != "available" || ref.ByteLen <= len(visible) {
		return visible
	}
	if media := strings.ToLower(ref.MediaType); media != "" && !strings.HasPrefix(media, "text/") && !strings.Contains(media, "json") && media != "application/octet-stream" {
		return visible
	}
	s.mu.Lock()
	sessionID := s.sessionID
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, museMSPFullOutputWait)
	defer cancel()
	var page struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
		EOF      bool   `json:"eof"`
	}
	if err := s.rpc.call(ctx, "item/readOutput", map[string]any{"sessionId": sessionID, "itemId": item.ItemID, "outputRef": ref.ID, "lengthBytes": museMSPFullOutputMax}, &page); err != nil {
		return visible
	}
	full := page.Content
	if page.Encoding == "base64" {
		raw, err := base64.StdEncoding.DecodeString(page.Content)
		if err != nil {
			return visible
		}
		full = string(raw)
	}
	if !page.EOF {
		// Cut at a whole character and say the rest is not shown.
		for cut := 0; cut < utf8.UTFMax && len(full) > 0 && !utf8.ValidString(full); cut++ {
			full = full[:len(full)-1]
		}
		full += "\n… (output continues; the rest is not shown)"
	}
	if !utf8.ValidString(full) || len(full) <= len(visible) {
		return visible
	}
	return full
}
