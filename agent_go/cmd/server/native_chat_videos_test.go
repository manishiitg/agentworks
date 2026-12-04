package server

import "testing"

// Only Muse chats get attached videos to watch; others keep the file path.
func TestNativeChatVideoOnlyForMuse(t *testing.T) {
	for path, want := range map[string]string{"clip.mp4": "video/mp4", "a/B.MOV": "video/quicktime", "x.m4v": "video/mp4", "notes.pdf": "", "movie.webm": ""} {
		if got := nativeChatVideoMIME(path); got != want {
			t.Fatalf("%s: %q, want %q", path, got, want)
		}
	}
	if !nativeChatVideosSupported("muse-cli") || nativeChatVideosSupported("claude-code") || nativeChatVideosSupported("codex-cli") {
		t.Fatal("video support must be Muse only")
	}
}
