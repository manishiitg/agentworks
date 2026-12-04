package musecli

import (
	"bytes"
	"context"
	"io"
	"sync"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// An attached video is uploaded to Muse in chunks (media/upload) and the turn
// names it in a video part.
func TestMuseMSPSendsAttachedVideo(t *testing.T) {
	var mu sync.Mutex
	var chunks []map[string]any
	rpc := museMSPTestHost(t, func(method string, params map[string]any) any {
		if method == "media/upload" {
			mu.Lock()
			chunks = append(chunks, params)
			mu.Unlock()
			return map[string]any{"commandId": params["commandId"], "status": "accepted", "uploadId": params["uploadId"]}
		}
		return map[string]any{}
	})
	museMSPTestSession(t, "owner-video", rpc)
	video := append([]byte("\x00\x00\x00\x18ftypmp42"), bytes.Repeat([]byte{7}, museVideoChunkBytes+10)...)
	ctx := llmtypes.WithNativeImageInputs(context.Background(), "owner-video", []llmtypes.NativeImageInput{{ID: "v1", Open: func(context.Context) (io.ReadCloser, string, int64, error) {
		return io.NopCloser(bytes.NewReader(video)), "video/mp4", int64(len(video)), nil
	}}})
	base := map[string]any{"sessionId": "parent-1", "input": []map[string]any{{"type": "text", "text": "what happens here?"}}}
	params, done, err := museParamsWithImages(ctx, "owner-video", base, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	mu.Lock()
	defer mu.Unlock()
	if len(chunks) != 2 || chunks[0]["uploadId"] != chunks[1]["uploadId"] || chunks[1]["chunkIndex"] != float64(1) || chunks[0]["totalBytes"] != float64(len(video)) || chunks[0]["mediaType"] != "video/mp4" {
		t.Fatalf("upload chunks: %d %+v", len(chunks), chunks)
	}
	input := params.(map[string]any)["input"].([]map[string]any)
	if len(input) != 2 || input[0]["type"] != "text" || input[1]["type"] != "video" || input[1]["uploadId"] != chunks[0]["uploadId"] {
		t.Fatalf("turn input: %+v", input)
	}
}
