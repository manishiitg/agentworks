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

// agy 1.5.27+ accepts audio, video, and PDF attachments up to 20 MiB each in ACP session/prompt.
const nativeChatAgyMediaMaxBytes = 20 << 20

func nativeChatAudioMIME(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".wav":
		return "audio/wav"
	case ".mp3":
		return "audio/mpeg"
	case ".m4a":
		return "audio/mp4"
	case ".aac":
		return "audio/aac"
	case ".ogg", ".oga":
		return "audio/ogg"
	case ".flac":
		return "audio/flac"
	case ".aiff", ".aif":
		return "audio/aiff"
	}
	return ""
}

func nativeChatAudioSupported(provider string) bool {
	return provider == "agy-cli"
}

func nativeChatAudioHeaderValid(mime string, header []byte) bool {
	switch mime {
	case "audio/wav":
		return len(header) >= 12 && bytes.Equal(header[0:4], []byte("RIFF")) && bytes.Equal(header[8:12], []byte("WAVE"))
	case "audio/flac":
		return len(header) >= 4 && bytes.Equal(header[0:4], []byte("fLaC"))
	case "audio/ogg":
		return len(header) >= 4 && bytes.Equal(header[0:4], []byte("OggS"))
	case "audio/mp4":
		return len(header) >= 8 && bytes.Equal(header[4:8], []byte("ftyp"))
	case "audio/mpeg":
		return (len(header) >= 3 && bytes.Equal(header[0:3], []byte("ID3"))) || (len(header) >= 2 && header[0] == 0xff && (header[1]&0xe0) == 0xe0)
	case "audio/aac":
		return (len(header) >= 2 && header[0] == 0xff && (header[1]&0xf0) == 0xf0) || (len(header) >= 4 && bytes.Equal(header[0:4], []byte("ADIF")))
	case "audio/aiff":
		return len(header) >= 12 && bytes.Equal(header[0:4], []byte("FORM")) && (bytes.Equal(header[8:12], []byte("AIFF")) || bytes.Equal(header[8:12], []byte("AIFC")))
	}
	return false
}

// The audio file is sent as saved: the same admitted-file access check as an image, a container header check,
// and no size change since it was attached.
func (api *StreamingAPI) nativeChatAudioInput(ctx context.Context, session, provider string, ref admittedChatAttachment) llmtypes.NativeImageInput {
	mime := nativeChatAudioMIME(ref.Path)
	return llmtypes.NativeImageInput{ID: ref.Hash, Skipped: func(reason string) {
		api.recordChatImageNotice(session, "An audio file could not be sent directly. Its file path is still available.")
	}, Open: func(deliveryCtx context.Context) (io.ReadCloser, string, int64, error) {
		if err := deliveryCtx.Err(); err != nil {
			return nil, "", 0, err
		}
		file, err := api.openAdmittedChatImage(context.WithoutCancel(ctx), ref)
		if err != nil {
			log.Printf("[CHAT_AUDIO] session=%s provider=%s audio=%s bytes=%d native=false action=failed reason=access_refused", session, provider, ref.Hash, ref.Bytes)
			return nil, "", 0, err
		}
		stat, err := file.Stat()
		header := make([]byte, 12)
		var n int
		if err == nil {
			n, err = io.ReadFull(file, header)
			if errors.Is(err, io.ErrUnexpectedEOF) && n > 0 {
				err = nil
			}
		}
		if err == nil && !nativeChatAudioHeaderValid(mime, header[:n]) {
			err = errors.New("audio_header_invalid")
		}
		if err == nil && (stat.Size() <= 0 || stat.Size() != ref.Bytes) {
			err = errors.New("audio_changed_reattach")
		}
		if err == nil {
			_, err = file.Seek(0, io.SeekStart)
		}
		if err != nil {
			file.Close()
			log.Printf("[CHAT_AUDIO] session=%s provider=%s audio=%s bytes=%d native=false action=failed reason=%v", session, provider, ref.Hash, ref.Bytes, err)
			return nil, "", 0, err
		}
		log.Printf("[CHAT_AUDIO] session=%s provider=%s audio=%s bytes=%d native=true action=done reason=opened", session, provider, ref.Hash, stat.Size())
		return file, mime, stat.Size(), nil
	}}
}
