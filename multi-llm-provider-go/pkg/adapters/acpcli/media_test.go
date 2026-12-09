package acpcli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

type mediaFrame struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		Prompt []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Data     string `json:"data"`
			MIME     string `json:"mimeType"`
			Resource *struct {
				URI  string `json:"uri"`
				MIME string `json:"mimeType"`
				Blob string `json:"blob"`
			} `json:"resource"`
		} `json:"prompt"`
	} `json:"params"`
}

type mediaWire struct {
	bytes.Buffer
	rpc      *conn
	requests chan mediaFrame
}

func (w *mediaWire) Close() error                      { return nil }
func (w *mediaWire) WriteString(s string) (int, error) { return w.Write([]byte(s)) }
func (w *mediaWire) Write(p []byte) (int, error) {
	n, _ := w.Buffer.Write(p)
	if bytes.Contains(p, []byte{'\n'}) {
		var request mediaFrame
		if err := json.Unmarshal(w.Bytes(), &request); err != nil {
			return 0, err
		}
		w.Reset()
		w.requests <- request
	}
	return n, nil
}
func (w *mediaWire) reply(id json.RawMessage, result json.RawMessage) {
	w.rpc.mu.Lock()
	ch := w.rpc.pending[string(id)]
	w.rpc.mu.Unlock()
	ch <- message{Result: result}
}

// agy 1.5.27+ advertises promptCapabilities.image=true, audio=true, embeddedContext=true.
// Images stream as type=image, audio as type=audio, and PDF/video as embedded resources.
func TestACPMultimodalPDFAndAudioAndVideoEncoding(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wire := &mediaWire{requests: make(chan mediaFrame, 1)}
	rpc := newConn("media-chat", "agy", wire)
	wire.rpc = rpc

	pdfPayload := "%PDF-1.7\nhello"
	wavPayload := "RIFF\x24\x00\x00\x00WAVEfmt "
	mp4Payload := "\x00\x00\x00\x18ftypmp42"
	pngPayload := "\x89PNG\r\n\x1a\n"
	closedChs := make([]chan struct{}, 4)
	for i := range closedChs {
		closedChs[i] = make(chan struct{})
	}
	inputs := []llmtypes.NativeImageInput{
		{Open: func(context.Context) (io.ReadCloser, string, int64, error) {
			return &imageReader{strings.NewReader(pdfPayload), closedChs[0]}, "application/pdf", int64(len(pdfPayload)), nil
		}},
		{Open: func(context.Context) (io.ReadCloser, string, int64, error) {
			return &imageReader{strings.NewReader(wavPayload), closedChs[1]}, "audio/wav", int64(len(wavPayload)), nil
		}},
		{Open: func(context.Context) (io.ReadCloser, string, int64, error) {
			return &imageReader{strings.NewReader(mp4Payload), closedChs[2]}, "video/mp4", int64(len(mp4Payload)), nil
		}},
		{Open: func(context.Context) (io.ReadCloser, string, int64, error) {
			return &imageReader{strings.NewReader(pngPayload), closedChs[3]}, "image/png", int64(len(pngPayload)), nil
		}},
	}
	delivery := llmtypes.WithNativeImageInputs(ctx, "media-chat", inputs)
	caps := promptCapabilities{Image: true, Audio: true, EmbeddedContext: true}
	params, cleanup, err := paramsWithImages(delivery, "agy-cli", "media-chat", map[string]any{"sessionId": "native", "prompt": []any{map[string]any{"type": "text", "text": "inspect"}}}, nil, caps)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	done := make(chan error, 1)
	go func() { done <- rpc.call(ctx, "session/prompt", params, nil) }()
	frame := <-wire.requests
	if len(frame.Params.Prompt) != 5 {
		t.Fatalf("prompt parts = %d, want 5", len(frame.Params.Prompt))
	}

	// 1: PDF embedded resource
	pPDF := frame.Params.Prompt[1]
	if pPDF.Type != "resource" || pPDF.Resource == nil || pPDF.Resource.MIME != "application/pdf" || pPDF.Resource.URI != "attachment:///1.pdf" {
		t.Fatalf("PDF block = %+v", pPDF)
	}
	if b, err := base64.StdEncoding.DecodeString(pPDF.Resource.Blob); err != nil || string(b) != pdfPayload {
		t.Fatalf("PDF blob decode err=%v got=%q", err, string(b))
	}
	// 2: audio inline block
	pAudio := frame.Params.Prompt[2]
	if pAudio.Type != "audio" || pAudio.MIME != "audio/wav" {
		t.Fatalf("audio block = %+v", pAudio)
	}
	if b, err := base64.StdEncoding.DecodeString(pAudio.Data); err != nil || string(b) != wavPayload {
		t.Fatalf("audio data decode err=%v got=%q", err, string(b))
	}
	// 3: video embedded resource
	pVideo := frame.Params.Prompt[3]
	if pVideo.Type != "resource" || pVideo.Resource == nil || pVideo.Resource.MIME != "video/mp4" || pVideo.Resource.URI != "attachment:///3.mp4" {
		t.Fatalf("video block = %+v", pVideo)
	}
	if b, err := base64.StdEncoding.DecodeString(pVideo.Resource.Blob); err != nil || string(b) != mp4Payload {
		t.Fatalf("video blob decode err=%v got=%q", err, string(b))
	}
	// 4: image inline block
	pImg := frame.Params.Prompt[4]
	if pImg.Type != "image" || pImg.MIME != "image/png" {
		t.Fatalf("image block = %+v", pImg)
	}
	if b, err := base64.StdEncoding.DecodeString(pImg.Data); err != nil || string(b) != pngPayload {
		t.Fatalf("image data decode err=%v got=%q", err, string(b))
	}

	for i, ch := range closedChs {
		select {
		case <-ch:
		case <-ctx.Done():
			t.Fatalf("reader %d was not closed at write", i)
		}
	}
	wire.reply(frame.ID, json.RawMessage(`{"stopReason":"end_turn"}`))
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// Older agy (<= 1.5.26) advertises image=true, embeddedContext=true, audio=false: images go through,
// while PDF/audio/video are skipped rather than sent to an agent that does not accept them.
func TestACPMultimodalCapabilitiesGateOlderAgents(t *testing.T) {
	ctx := context.Background()
	var skippedReasons []string
	mk := func(mime, body string) llmtypes.NativeImageInput {
		return llmtypes.NativeImageInput{
			Open: func(context.Context) (io.ReadCloser, string, int64, error) {
				return io.NopCloser(strings.NewReader(body)), mime, int64(len(body)), nil
			},
			Skipped: func(reason string) { skippedReasons = append(skippedReasons, mime+":"+reason) },
		}
	}
	delivery := llmtypes.WithNativeImageInputs(ctx, "old-agy", []llmtypes.NativeImageInput{
		mk("image/png", "png"),
		mk("application/pdf", "%PDF-1.7"),
		mk("audio/wav", "RIFF0000WAVE"),
		mk("video/mp4", "0000ftyp"),
	})
	caps := promptCapabilities{Image: true, Audio: false, EmbeddedContext: true}
	params, cleanup, err := paramsWithImages(delivery, "agy-cli", "old-agy", map[string]any{"sessionId": "s", "prompt": []any{}}, nil, caps)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	ip, ok := params.(*imageParams)
	if !ok || len(ip.images) != 1 || ip.images[0].mime != "image/png" {
		t.Fatalf("expected only image/png prepared, got %+v", params)
	}
	if len(skippedReasons) != 3 {
		t.Fatalf("skipped = %v, want 3 skipped non-image media", skippedReasons)
	}
	for _, r := range skippedReasons {
		if !strings.HasSuffix(r, ":unsupported_media_capability") {
			t.Fatalf("unexpected skip reason %q", r)
		}
	}
}

// Per-item size caps: 10 MiB for images, 20 MiB for PDF/audio/video (matching agy 1.5.27).
func TestACPMultimodalMediaSizeLimits(t *testing.T) {
	ctx := context.Background()
	var skipped []string
	mk := func(mime string, size int64) llmtypes.NativeImageInput {
		return llmtypes.NativeImageInput{
			Open: func(context.Context) (io.ReadCloser, string, int64, error) {
				return io.NopCloser(io.LimitReader(repeatedByte('x'), size)), mime, size, nil
			},
			Skipped: func(reason string) { skipped = append(skipped, mime+":"+reason) },
		}
	}
	delivery := llmtypes.WithNativeImageInputs(ctx, "limits", []llmtypes.NativeImageInput{
		mk("application/pdf", 15<<20), // allowed (<= 20 MiB)
		mk("audio/wav", 20<<20),       // allowed (exact 20 MiB)
		mk("video/mp4", (20<<20)+1),   // rejected (> 20 MiB)
		mk("image/png", (10<<20)+1),   // rejected (> 10 MiB)
	})
	caps := promptCapabilities{Image: true, Audio: true, EmbeddedContext: true}
	params, cleanup, err := paramsWithImages(delivery, "agy-cli", "limits", map[string]any{"sessionId": "s", "prompt": []any{}}, nil, caps)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	ip, ok := params.(*imageParams)
	if !ok || len(ip.images) != 2 {
		t.Fatalf("expected 2 accepted attachments (15 MiB PDF + 20 MiB WAV), got %+v", params)
	}
	if len(skipped) != 2 || skipped[0] != "video/mp4:image_limit" || skipped[1] != "image/png:image_limit" {
		t.Fatalf("skipped = %v", skipped)
	}
}

// Replayed user_message_chunk frames carrying embedded PDF/video resources have their base64 blob
// stripped before entering host memory, while tool rawInput remains intact.
func TestACPFrameStripsEchoedEmbeddedResourceBlob(t *testing.T) {
	prefix := `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"user_message_chunk","content":{"type":"resource","resource":{"uri":"attachment:///1.mp4","mimeType":"video/mp4","blob":"`
	suffix := `"}}}}}
`
	tool := `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call","rawInput":{"resource":{"blob":"keep tool blob"}}}}}
`
	src := io.MultiReader(strings.NewReader(prefix), io.LimitReader(repeatedByte('B'), 33<<20), strings.NewReader(suffix+tool))
	r := bufio.NewReaderSize(src, 64*1024)
	f1, err := readImageSafeFrame(r)
	if err != nil {
		t.Fatal(err)
	}
	if len(f1) > 1024 || !bytes.Contains(f1, []byte("[native image omitted]")) {
		t.Fatalf("embedded resource blob was not stripped: len=%d frame=%s", len(f1), string(f1))
	}
	f2, err := readImageSafeFrame(r)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(f2, []byte("keep tool blob")) {
		t.Fatalf("tool rawInput blob was redacted: %s", string(f2))
	}
}

// If agy 1.5.27 rejects a media attachment up front with JSON-RPC -32602 (for example an MP4 missing
// a finalized 'moov' atom), acpcli notifies the skip callback and retries once with text-only prompt.
func TestACPInvalidPromptMediaFallsBackToTextOnly(t *testing.T) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	defer c2sW.Close()
	defer s2cW.Close()

	rpc := newConn("media-fallback", "agy", c2sW)
	go rpc.read(s2cR)

	s := &session{
		agent: Agent{ID: "agy", Label: "Antigravity"},
		rpc:   rpc,
		caps: agentCapabilities{
			PromptCapabilities: promptCapabilities{Image: true, Audio: true, EmbeddedContext: true},
		},
		sessionID: "native-1",
	}
	go s.pump()

	var seenPrompts []mediaFrame
	go func() {
		dec := json.NewDecoder(c2sR)
		for {
			var req mediaFrame
			if err := dec.Decode(&req); err != nil {
				return
			}
			if req.Method != "session/prompt" {
				continue
			}
			seenPrompts = append(seenPrompts, req)
			if len(seenPrompts) == 1 {
				// Reject malformed media up front with -32602.
				resp, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"error":   map[string]any{"code": -32602, "message": "Invalid prompt: prompt[1]: resource attachment:///1.mp4: invalid video/mp4 payload: incomplete MP4/MOV container"},
				})
				_, _ = s2cW.Write(append(resp, '\n'))
				continue
			}
			// Accept fallback text-only prompt.
			upd, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": "native-1",
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]any{"type": "text", "text": "Read it from the saved path."},
					},
				},
			})
			_, _ = s2cW.Write(append(upd, '\n'))
			resp, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"stopReason": "end_turn"},
			})
			_, _ = s2cW.Write(append(resp, '\n'))
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	skippedReason := ""
	delivery := llmtypes.WithNativeImageInputs(ctx, "media-fallback", []llmtypes.NativeImageInput{{
		Open: func(context.Context) (io.ReadCloser, string, int64, error) {
			b := "\x00\x00\x00\x18ftypmp42"
			return io.NopCloser(strings.NewReader(b)), "video/mp4", int64(len(b)), nil
		},
		Skipped: func(reason string) { skippedReason = reason },
	}})
	resp, err := s.turn(delivery, "Watch this clip\n📁 Files in context: uploads/clip.mp4", "Watch this clip", false, false, func(llmtypes.StreamChunk) {}, turnImages{owner: "media-fallback"})
	if err != nil {
		t.Fatalf("turn failed instead of falling back to text-only: %v", err)
	}
	if resp == nil || len(resp.Choices) == 0 || resp.Choices[0].Content != "Read it from the saved path." {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if skippedReason != "invalid_prompt_media" {
		t.Fatalf("skippedReason = %q, want invalid_prompt_media", skippedReason)
	}
	if len(seenPrompts) != 2 {
		t.Fatalf("seenPrompts = %d, want 2 (media attempt + text fallback)", len(seenPrompts))
	}
	if len(seenPrompts[0].Params.Prompt) != 2 || len(seenPrompts[1].Params.Prompt) != 1 {
		t.Fatalf("prompt block counts = %d then %d, want 2 then 1", len(seenPrompts[0].Params.Prompt), len(seenPrompts[1].Params.Prompt))
	}
}
