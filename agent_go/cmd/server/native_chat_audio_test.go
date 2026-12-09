package server

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func TestNativeChatAudioForAgyOnly(t *testing.T) {
	for path, want := range map[string]string{
		"voice.wav": "audio/wav",
		"CLIP.MP3":  "audio/mpeg",
		"memo.m4a":  "audio/mp4",
		"song.aac":  "audio/aac",
		"note.ogg":  "audio/ogg",
		"note.oga":  "audio/ogg",
		"loss.flac": "audio/flac",
		"rec.aiff":  "audio/aiff",
		"doc.pdf":   "",
		"clip.mp4":  "",
	} {
		if got := nativeChatAudioMIME(path); got != want {
			t.Fatalf("%s: %q, want %q", path, got, want)
		}
	}
	if !nativeChatAudioSupported("agy-cli") || nativeChatAudioSupported("claude-code") || nativeChatAudioSupported("codex-cli") || nativeChatAudioSupported("muse-cli") {
		t.Fatal("audio support must be Antigravity only")
	}

	docs := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docs)
	env := newTriggerLinkEnv(t)
	env.api.agentProfiles = env.svc.registry
	attach := func(name string, content []byte, digit string) (QueryRequest, context.Context) {
		path := filepath.Join(docs, linkBetaPath, "uploads", name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, content, 0600); err != nil {
			t.Fatal(err)
		}
		ctx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "owner"})
		req := QueryRequest{AgentProfileID: crewProfileID, AgentProfileConversationKey: "beta:chat:side", Query: "Transcribe"}
		hash := strings.Repeat(digit, 64)
		req.PendingAttachments = []pendingChatAttachment{{Hash: hash, Name: name}}
		key := pendingAttachmentKey("owner", "chat", req, hash)
		env.api.planPendingChatUpload(key)
		env.api.finishPendingChatUpload(key, linkBetaPath+"/uploads/"+name, int64(len(content)))
		ctx = env.api.bindReadyChatAttachments(ctx, "owner", "chat", &req)
		return req, ctx
	}

	wav := []byte("RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00")
	req, ctx := attach("voice.wav", wav, "a")
	inputs := llmtypes.NativeImageInputsForSession(env.api.withNativeChatImages(ctx, "owner", "chat", "agy-cli", req), "chat")
	if len(inputs) != 1 {
		t.Fatalf("Antigravity did not get the audio: %d inputs", len(inputs))
	}
	reader, mime, n, err := inputs[0].Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(reader)
	reader.Close()
	if mime != "audio/wav" || n != int64(len(wav)) || string(got) != string(wav) {
		t.Fatalf("mime=%s n=%d got=%q", mime, n, got)
	}
	if others := llmtypes.NativeImageInputsForSession(env.api.withNativeChatImages(ctx, "owner", "chat", "claude-code", req), "chat"); len(others) != 0 {
		t.Fatal("Claude was given an audio input; it keeps the path")
	}

	fakeReq, fakeCtx := attach("fake.wav", []byte("not a wav file!!"), "b")
	fake := llmtypes.NativeImageInputsForSession(env.api.withNativeChatImages(fakeCtx, "owner", "chat", "agy-cli", fakeReq), "chat")
	if len(fake) != 1 {
		t.Fatal("fake WAV reference missing")
	}
	if r, _, _, err := fake[0].Open(context.Background()); err == nil {
		r.Close()
		t.Fatal("invalid WAV header was accepted")
	}

	webm := []byte{0x1a, 0x45, 0xdf, 0xa3, 0x9f, 0x42, 0x86, 0x81}
	vReq, vCtx := attach("capture.webm", webm, "c")
	vInputs := llmtypes.NativeImageInputsForSession(env.api.withNativeChatImages(vCtx, "owner", "chat", "agy-cli", vReq), "chat")
	if len(vInputs) != 1 {
		t.Fatalf("Antigravity did not get the WebM video: %d inputs", len(vInputs))
	}
	vReader, vMIME, vN, err := vInputs[0].Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	vReader.Close()
	if vMIME != "video/webm" || vN != int64(len(webm)) {
		t.Fatalf("webm mime=%s n=%d", vMIME, vN)
	}
}
