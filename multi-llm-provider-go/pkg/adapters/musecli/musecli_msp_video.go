package musecli

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
)

const (
	museVideoMaxBytes   int64 = 100 << 20
	museVideoChunkBytes       = 4 << 20
	museVideoMaxPerTurn       = 4
)

func museVideoMIME(mime string) bool { return mime == "video/mp4" || mime == "video/quicktime" }

// museMSPUploadVideo sends one attached video to the chat's Muse session in
// chunks (media/upload) and returns the receipt a turn's video part names.
func museMSPUploadVideo(ctx context.Context, owner string, r io.Reader, mime string, size int64) (string, error) {
	s := museMSPSessionFor(owner)
	if s == nil || s.rpc == nil || s.sessionID == "" {
		return "", errors.New("no Muse serve session")
	}
	uploadID := museCommandID()
	count := int((size + museVideoChunkBytes - 1) / museVideoChunkBytes)
	buf := make([]byte, museVideoChunkBytes)
	var sent int64
	for i := 0; i < count; i++ {
		n, err := io.ReadFull(r, buf[:min(int64(museVideoChunkBytes), size-sent)])
		if err != nil {
			return "", fmt.Errorf("read video: %w", err)
		}
		sent += int64(n)
		params := map[string]any{
			"commandId": museCommandID(), "sessionId": s.sessionID, "uploadId": uploadID,
			"chunkIndex": i, "chunkCount": count, "totalBytes": size, "mediaType": mime,
			"chunkBase64": base64.StdEncoding.EncodeToString(buf[:n]),
		}
		if err := s.rpc.call(ctx, "media/upload", params, nil); err != nil {
			log.Printf("[CHAT_VIDEO] session=%s provider=muse-cli videos=1 bytes=%d native=false action=failed reason=upload_refused chunk=%d/%d error=%v", owner, size, i+1, count, err)
			return "", err
		}
	}
	log.Printf("[CHAT_VIDEO] session=%s provider=muse-cli videos=1 bytes=%d chunks=%d native=true action=uploaded", owner, size, count)
	return uploadID, nil
}

// museWithVideoParts adds the uploaded videos after the turn's text parts.
func museWithVideoParts(base map[string]any, uploadIDs []string) map[string]any {
	next := make(map[string]any, len(base))
	for k, v := range base {
		next[k] = v
	}
	var input []map[string]any
	switch v := base["input"].(type) {
	case []map[string]any:
		input = append(input, v...)
	case []any:
		for _, part := range v {
			if m, ok := part.(map[string]any); ok {
				input = append(input, m)
			}
		}
	}
	for _, id := range uploadIDs {
		input = append(input, map[string]any{"type": "video", "uploadId": id})
	}
	next["input"] = input
	return next
}
