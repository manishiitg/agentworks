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

// A video attached to a Muse serve chat is also given to Muse to watch (media/upload), as an image is. Other
// programs keep only the saved file path in the message.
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

func nativeChatVideosSupported(provider string) bool {
	return provider == "muse-cli"
}

// The video is sent as saved: the same admitted-file access check as an image, an MP4/QuickTime "ftyp" box, and no
// size change since it was attached.
func (api *StreamingAPI) nativeChatVideoInput(ctx context.Context, session, provider string, ref admittedChatAttachment) llmtypes.NativeImageInput {
	mime := nativeChatVideoMIME(ref.Path)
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
		if err == nil && !bytes.Equal(header[4:8], []byte("ftyp")) {
			err = errors.New("video_not_mp4_or_mov")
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
