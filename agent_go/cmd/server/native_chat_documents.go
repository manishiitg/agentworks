package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

const (
	pdfEncryptHeadScanBytes int64 = 64 * 1024
	pdfEncryptTailScanBytes int64 = 256 * 1024
)

var pdfEncryptPattern = regexp.MustCompile(`/Encrypt\s+(?:\d+\s+\d+\s+R|<<)`)

// pdfFileEncrypted checks the head and tail of a PDF for a trailer/xref
// /Encrypt entry. Password-protected PDFs are rejected by Anthropic with 400
// invalid_request_error and can poison subsequent turns if attached natively.
func pdfFileEncrypted(file *os.File, size int64) (bool, error) {
	headLen := size
	if headLen > pdfEncryptHeadScanBytes {
		headLen = pdfEncryptHeadScanBytes
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return false, err
	}
	head := make([]byte, headLen)
	if _, err := io.ReadFull(file, head); err != nil {
		return false, err
	}
	if pdfEncryptPattern.Match(head) {
		return true, nil
	}
	if size <= headLen {
		return false, nil
	}
	tailStart := size - pdfEncryptTailScanBytes
	if tailStart < headLen {
		tailStart = headLen
	}
	tailLen := size - tailStart
	if _, err := file.Seek(tailStart, io.SeekStart); err != nil {
		return false, err
	}
	tail := make([]byte, tailLen)
	if _, err := io.ReadFull(file, tail); err != nil {
		return false, err
	}
	return pdfEncryptPattern.Match(tail), nil
}

// #3189 / agy 1.5.27: a PDF attached to a Claude (SDK) or Antigravity (ACP) chat is also given to the agent
// natively, as an image is. Other programs (and other document types) keep only the saved file path in the message,
// which they read themselves.
func nativeChatDocumentPath(path string) bool {
	return strings.ToLower(filepath.Ext(path)) == ".pdf"
}

func nativeChatDocumentsSupported(provider string) bool {
	return provider == "claude-code" || provider == "agy-cli"
}

func nativeChatDocumentMaxBytes(provider string) int64 {
	if provider == "agy-cli" {
		return nativeChatAgyMediaMaxBytes
	}
	return nativeChatImageMaxBytes
}

// The PDF is sent as saved: no preparation, but the same admitted-file access check as an image, a real PDF header,
// not password-protected (/Encrypt), and no size change since it was attached.
func (api *StreamingAPI) nativeChatDocumentInput(ctx context.Context, session, provider string, ref admittedChatAttachment) llmtypes.NativeImageInput {
	encrypted := false
	return llmtypes.NativeImageInput{ID: ref.Hash, Skipped: func(reason string) {
		if encrypted {
			api.recordChatImageNotice(session, "A password-protected PDF could not be sent directly. Its file path is still available.")
			return
		}
		api.recordChatImageNotice(session, "A PDF could not be sent directly. Its file path is still available.")
	}, Open: func(deliveryCtx context.Context) (io.ReadCloser, string, int64, error) {
		if err := deliveryCtx.Err(); err != nil {
			return nil, "", 0, err
		}
		file, err := api.openAdmittedChatImage(context.WithoutCancel(ctx), ref)
		if err != nil {
			log.Printf("[CHAT_DOCUMENT] session=%s provider=%s document=%s bytes=%d native=false action=failed reason=access_refused", session, provider, ref.Hash, ref.Bytes)
			return nil, "", 0, err
		}
		stat, err := file.Stat()
		header := make([]byte, 5)
		if err == nil {
			_, err = io.ReadFull(file, header)
		}
		if err == nil && !bytes.Equal(header, []byte("%PDF-")) {
			err = errors.New("document_not_pdf")
		}
		if err == nil && (stat.Size() <= 0 || stat.Size() != ref.Bytes) {
			err = errors.New("document_changed_reattach")
		}
		if err == nil {
			var isEncrypted bool
			isEncrypted, err = pdfFileEncrypted(file, stat.Size())
			if err == nil && isEncrypted {
				encrypted = true
				err = errors.New("document_encrypted")
			}
		}
		if err == nil {
			_, err = file.Seek(0, io.SeekStart)
		}
		if err != nil {
			file.Close()
			log.Printf("[CHAT_DOCUMENT] session=%s provider=%s document=%s bytes=%d native=false action=failed reason=%v", session, provider, ref.Hash, ref.Bytes, err)
			return nil, "", 0, err
		}
		log.Printf("[CHAT_DOCUMENT] session=%s provider=%s document=%s bytes=%d native=true action=done reason=opened", session, provider, ref.Hash, stat.Size())
		return file, "application/pdf", stat.Size(), nil
	}}
}
