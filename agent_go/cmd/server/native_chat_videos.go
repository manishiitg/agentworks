package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"path/filepath"
	"strings"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// A video attached to a Muse (media/upload) or Antigravity 1.5.27+ (ACP embedded resource) chat is also given to
// the agent directly, as an image is. Other programs keep only the saved file path in the message.
const nativeChatVideoMaxBytes = 100 << 20

func nativeChatVideoMIME(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".mov":
		return "video/quicktime"
	}
	return ""
}

func nativeChatVideoMIMEForProvider(provider, path string) string {
	if mime := nativeChatVideoMIME(path); mime != "" {
		return mime
	}
	if provider != "agy-cli" {
		return ""
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".webm":
		return "video/webm"
	case ".mkv":
		return "video/x-matroska"
	case ".3gp":
		return "video/3gpp"
	}
	return ""
}

func nativeChatVideosSupported(provider string) bool {
	return provider == "muse-cli" || provider == "agy-cli"
}

func nativeChatVideoMaxBytesForProvider(provider string) int64 {
	if provider == "agy-cli" {
		return nativeChatAgyMediaMaxBytes
	}
	return nativeChatVideoMaxBytes
}

func nativeChatVideoHeaderValid(mime string, header []byte) bool {
	switch mime {
	case "video/mp4", "video/quicktime", "video/3gpp":
		return len(header) >= 8 && bytes.Equal(header[4:8], []byte("ftyp"))
	case "video/webm", "video/x-matroska":
		return len(header) >= 4 && header[0] == 0x1a && header[1] == 0x45 && header[2] == 0xdf && header[3] == 0xa3
	}
	return false
}

// The video is sent as saved: the same admitted-file access check as an image, a container header check, and no
// size change since it was attached.
func (api *StreamingAPI) nativeChatVideoInput(ctx context.Context, session, provider string, ref admittedChatAttachment) llmtypes.NativeImageInput {
	mime := nativeChatVideoMIMEForProvider(provider, ref.Path)
	return llmtypes.NativeImageInput{ID: ref.Hash, Skipped: func(reason string) {
		api.recordChatImageNotice(session, "A video could not be sent directly. Its file path is still available.")
	}, Open: func(deliveryCtx context.Context) (io.ReadCloser, string, int64, error) {
		if err := deliveryCtx.Err(); err != nil {
			return nil, "", 0, err
		}
		file, err := api.openAdmittedChatImage(context.WithoutCancel(ctx), ref)
		if err != nil {
			log.Printf("[CHAT_VIDEO] session=%s provider=%s video=%s bytes=%d native=false action=failed reason=access_refused", session, provider, ref.Hash, ref.Bytes)
			return nil, "", 0, err
		}
		stat, err := file.Stat()
		header := make([]byte, 8)
		if err == nil {
			_, err = io.ReadFull(file, header)
		}
		if err == nil && !nativeChatVideoHeaderValid(mime, header) {
			err = errors.New("video_header_invalid")
		}
		if err == nil && (stat.Size() <= 0 || stat.Size() != ref.Bytes) {
			err = errors.New("video_changed_reattach")
		}
		if err == nil {
			_, err = file.Seek(0, io.SeekStart)
		}
		if err != nil {
			file.Close()
			log.Printf("[CHAT_VIDEO] session=%s provider=%s video=%s bytes=%d native=false action=failed reason=%v", session, provider, ref.Hash, ref.Bytes, err)
			return nil, "", 0, err
		}
		log.Printf("[CHAT_VIDEO] session=%s provider=%s video=%s bytes=%d native=true action=done reason=opened", session, provider, ref.Hash, stat.Size())
		return file, mime, stat.Size(), nil
	}}
}
