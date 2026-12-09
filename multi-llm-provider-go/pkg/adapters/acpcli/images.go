package acpcli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

const imageMaxBytes int64 = 10 << 20
const mediaMaxBytes int64 = 20 << 20 // agy 1.5.27 enforces a 20 MiB per-media limit for audio, video, and PDF.
const turnImageMaxBytes int64 = 80 << 20

type mediaBlockKind int

const (
	mediaBlockImage mediaBlockKind = iota
	mediaBlockAudio
	mediaBlockResource
)

type preparedImage struct {
	reader io.ReadCloser
	mime   string
	bytes  int64
	kind   mediaBlockKind
	uri    string
}

func classifyACPAttachment(mime string) (kind mediaBlockKind, maxBytes int64, ext string, ok bool) {
	switch mime {
	case "image/png", "image/jpeg", "image/webp", "image/bmp":
		return mediaBlockImage, imageMaxBytes, "", true
	case "audio/wav", "audio/x-wav", "audio/mpeg", "audio/mp3", "audio/mp4", "audio/m4a", "audio/x-m4a",
		"audio/aac", "audio/ogg", "audio/flac", "audio/webm", "audio/aiff", "audio/l16", "audio/amr":
		return mediaBlockAudio, mediaMaxBytes, "", true
	case "application/pdf":
		return mediaBlockResource, mediaMaxBytes, ".pdf", true
	case "video/mp4":
		return mediaBlockResource, mediaMaxBytes, ".mp4", true
	case "video/quicktime":
		return mediaBlockResource, mediaMaxBytes, ".mov", true
	case "video/webm":
		return mediaBlockResource, mediaMaxBytes, ".webm", true
	case "video/x-matroska":
		return mediaBlockResource, mediaMaxBytes, ".mkv", true
	case "video/3gpp":
		return mediaBlockResource, mediaMaxBytes, ".3gp", true
	case "video/avi", "video/mpeg", "video/x-flv", "video/wmv":
		return mediaBlockResource, mediaMaxBytes, ".video", true
	default:
		return 0, 0, "", false
	}
}

func (c promptCapabilities) allows(kind mediaBlockKind) bool {
	switch kind {
	case mediaBlockImage:
		return c.Image
	case mediaBlockAudio:
		return c.Audio
	case mediaBlockResource:
		return c.embeddedMedia()
	default:
		return false
	}
}

// Streaming parameters deliberately bypass encoding/json's pooled full-message
// buffer: an 80 MB media turn must not retain a second base64 copy in the host.
type streamingParams interface{ writeJSON(io.Writer) error }
type imageParams struct {
	base     map[string]any
	provider string
	owner    string
	writeCtx context.Context
	wrote    chan error
	images   []preparedImage
	skipped  []func(string)
}

func (p *imageParams) hasTextPrompt() bool {
	if p == nil {
		return false
	}
	input, err := json.Marshal(p.base["prompt"])
	return err == nil && len(input) > 2 && string(input) != "null"
}

func (p *imageParams) notifySkipped(reason string) {
	if p == nil {
		return
	}
	cbs := p.skipped
	p.skipped = nil
	for _, fn := range cbs {
		if fn != nil {
			fn(reason)
		}
	}
}

func isInvalidMediaPromptError(err error) bool {
	var rpcErr *RPCError
	return errors.As(err, &rpcErr) && rpcErr.Code == -32602
}

func writeJSONValue(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}
func (p *imageParams) writeJSON(w io.Writer) error {
	if _, err := io.WriteString(w, "{"); err != nil {
		return err
	}
	first := true
	for key, value := range p.base {
		if key == "prompt" {
			continue
		}
		if !first {
			if _, err := io.WriteString(w, ","); err != nil {
				return err
			}
		}
		first = false
		if err := writeJSONValue(w, key); err != nil {
			return err
		}
		if _, err := io.WriteString(w, ":"); err != nil {
			return err
		}
		if err := writeJSONValue(w, value); err != nil {
			return err
		}
	}
	if !first {
		if _, err := io.WriteString(w, ","); err != nil {
			return err
		}
	}
	if _, err := io.WriteString(w, `"prompt":[`); err != nil {
		return err
	}
	// Text is small and already escaped by the ordinary parameter builder.
	input, err := json.Marshal(p.base["prompt"])
	if err != nil {
		return err
	}
	hasText := len(input) > 2 && string(input) != "null"
	if hasText {
		if _, err = w.Write(input[1 : len(input)-1]); err != nil {
			return err
		}
	}
	for i, img := range p.images {
		if hasText || i > 0 {
			if _, err = io.WriteString(w, ","); err != nil {
				return err
			}
		}
		var trailer string
		switch img.kind {
		case mediaBlockAudio:
			if _, err = io.WriteString(w, `{"type":"audio","mimeType":`); err != nil {
				return err
			}
			if err = writeJSONValue(w, img.mime); err != nil {
				return err
			}
			if _, err = io.WriteString(w, `,"data":"`); err != nil {
				return err
			}
			trailer = `"}`
		case mediaBlockResource:
			if _, err = io.WriteString(w, `{"type":"resource","resource":{"uri":`); err != nil {
				return err
			}
			if err = writeJSONValue(w, img.uri); err != nil {
				return err
			}
			if _, err = io.WriteString(w, `,"mimeType":`); err != nil {
				return err
			}
			if err = writeJSONValue(w, img.mime); err != nil {
				return err
			}
			if _, err = io.WriteString(w, `,"blob":"`); err != nil {
				return err
			}
			trailer = `"}}`
		default:
			if _, err = io.WriteString(w, `{"type":"image","mimeType":`); err != nil {
				return err
			}
			if err = writeJSONValue(w, img.mime); err != nil {
				return err
			}
			if _, err = io.WriteString(w, `,"data":"`); err != nil {
				return err
			}
			trailer = `"}`
		}
		encoder := base64.NewEncoder(base64.StdEncoding, w)
		n, copyErr := io.Copy(encoder, io.LimitReader(img.reader, img.bytes))
		closeErr := encoder.Close()
		if copyErr != nil {
			return copyErr
		}
		if n != img.bytes {
			return io.ErrUnexpectedEOF
		}
		if closeErr != nil {
			return closeErr
		}
		if _, err = io.WriteString(w, trailer); err != nil {
			return err
		}
	}
	_, err = io.WriteString(w, "]}")
	return err
}
func (p *imageParams) close() {
	for i := range p.images {
		_ = p.images[i].reader.Close()
		p.images[i].reader = nil
	}
	p.images = nil
}

// All access checks and image preparation finish before any RPC bytes are
// written. Only prepared file handles remain open, never decoded pixels. A
// preparation refusal cannot corrupt framing or interrupt an unrelated turn.
func paramsWithImages(ctx context.Context, provider, owner string, base map[string]any, messages []llmtypes.MessageContent, caps promptCapabilities) (any, func(), error) {
	inputs := llmtypes.ClaimNativeImageInputsForSession(ctx, owner)
	if len(inputs) == 0 {
		// Direct callers use the same pending-human boundary as their text.
		// The app uses admitted factories instead, so no media is saved in history.
		for _, message := range llmtypes.PendingHumanMessages(messages) {
			for _, part := range message.Parts {
				switch v := part.(type) {
				case llmtypes.ImageContent:
					img := v
					inputs = append(inputs, directBase64Attachment(img.SourceType, img.MediaType, img.Data, imageMaxBytes))
				case *llmtypes.ImageContent:
					if v != nil {
						img := *v
						inputs = append(inputs, directBase64Attachment(img.SourceType, img.MediaType, img.Data, imageMaxBytes))
					}
				case llmtypes.DocumentContent:
					doc := v
					inputs = append(inputs, directBase64Attachment(doc.SourceType, doc.MediaType, doc.Data, mediaMaxBytes))
				case *llmtypes.DocumentContent:
					if v != nil {
						doc := *v
						inputs = append(inputs, directBase64Attachment(doc.SourceType, doc.MediaType, doc.Data, mediaMaxBytes))
					}
				}
			}
		}
	}
	if len(inputs) == 0 {
		return base, func() {}, nil
	}
	p := &imageParams{base: base, provider: provider, owner: owner, writeCtx: ctx, wrote: make(chan error, 1)}
	var total int64
	skip := func(input llmtypes.NativeImageInput, reason string) {
		log.Printf("[CHAT_IMAGE] session=%s provider=%s images=1 bytes=0 native=false action=skipped reason=%s", owner, provider, reason)
		if input.Skipped != nil {
			input.Skipped(reason)
		}
	}
	if !caps.anyMedia() {
		for _, input := range inputs {
			skip(input, "unsupported_image_capability")
		}
		return base, func() {}, nil
	}
	for _, input := range inputs {
		if err := ctx.Err(); err != nil {
			p.close()
			return nil, func() {}, err
		}
		if len(p.images) >= 16 {
			skip(input, "image_count")
			continue
		}
		if input.Open == nil {
			skip(input, "image_unavailable")
			continue
		}
		reader, mime, n, err := input.Open(ctx)
		if err != nil || reader == nil {
			if reader != nil {
				_ = reader.Close()
			}
			skip(input, "image_unavailable")
			continue
		}
		kind, maxBytes, ext, validMime := classifyACPAttachment(mime)
		if !validMime {
			_ = reader.Close()
			skip(input, "image_limit")
			continue
		}
		if !caps.allows(kind) {
			_ = reader.Close()
			reason := "unsupported_media_capability"
			if kind == mediaBlockImage {
				reason = "unsupported_image_capability"
			}
			skip(input, reason)
			continue
		}
		if n <= 0 || n > maxBytes || total+n > turnImageMaxBytes {
			_ = reader.Close()
			skip(input, "image_limit")
			continue
		}
		uri := ""
		if kind == mediaBlockResource {
			uri = fmt.Sprintf("attachment:///%d%s", len(p.images)+1, ext)
		}
		p.images = append(p.images, preparedImage{reader: reader, mime: mime, bytes: n, kind: kind, uri: uri})
		if input.Skipped != nil {
			p.skipped = append(p.skipped, input.Skipped)
		}
		total += n
	}
	if len(p.images) == 0 {
		return base, func() {}, nil
	}
	log.Printf("[CHAT_IMAGE] session=%s provider=%s images=%d bytes=%d native=true action=started", owner, provider, len(p.images), total)
	return p, func() { p.close() }, nil
}

func directBase64Attachment(sourceType, mediaType, data string, maxBytes int64) llmtypes.NativeImageInput {
	return llmtypes.NativeImageInput{Open: func(context.Context) (io.ReadCloser, string, int64, error) {
		if sourceType != "base64" {
			return nil, "", 0, errors.New("image_source_unavailable") // Never fetch URLs.
		}
		if int64(len(data)) > int64(base64.StdEncoding.EncodedLen(int(maxBytes))+4) {
			return nil, "", 0, errors.New("image_too_large")
		}
		n, err := io.Copy(io.Discard, io.LimitReader(base64.NewDecoder(base64.StdEncoding, strings.NewReader(data)), maxBytes+1))
		if err != nil {
			return nil, "", 0, errors.New("invalid_image_base64")
		}
		return io.NopCloser(base64.NewDecoder(base64.StdEncoding, strings.NewReader(data))), mediaType, n, nil
	}}
}

func finishImageDelivery(params any, err error) {
	p, ok := params.(*imageParams)
	if !ok {
		return
	}
	var n int64
	for _, image := range p.images {
		n += image.bytes
	}
	action, reason := "done", "bridge_written"
	if err != nil {
		action, reason = "failed", "native_rpc_failed"
		if errors.Is(err, llmtypes.ErrCodingAgentInputNotSent) {
			reason = "input_not_sent"
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			reason = "canceled"
		}
	}
	log.Printf("[CHAT_IMAGE] session=%s provider=%s images=%d bytes=%d native=true action=%s reason=%s", p.owner, p.provider, len(p.images), n, action, reason)
}

// The outer RPC metadata is small; image bytes are streamed inside params.
type imageRequest struct {
	header map[string]any
	params *imageParams
}

func (r *imageRequest) writeJSON(w io.Writer) error {
	b, err := json.Marshal(r.header)
	if err != nil {
		return err
	}
	if _, err = w.Write(b[:len(b)-1]); err != nil {
		return err
	}
	if _, err = io.WriteString(w, `,"params":`); err != nil {
		return err
	}
	if err = r.params.writeJSON(w); err != nil {
		return err
	}
	_, err = io.WriteString(w, "}")
	return err
}

type turnImages struct {
	owner    string
	messages []llmtypes.MessageContent
}

func hasPendingImages(ctx context.Context, owner string, messages []llmtypes.MessageContent) bool {
	if len(llmtypes.NativeImageInputsForSession(ctx, owner)) > 0 {
		return true
	}
	for _, m := range llmtypes.PendingHumanMessages(messages) {
		for _, p := range m.Parts {
			switch p.(type) {
			case llmtypes.ImageContent, *llmtypes.ImageContent, llmtypes.DocumentContent, *llmtypes.DocumentContent:
				return true
			}
		}
	}
	return false
}
