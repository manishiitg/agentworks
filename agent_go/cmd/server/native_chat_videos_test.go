package server

import "testing"

// Muse (media/upload, up to 100 MiB MP4/MOV) and Antigravity (ACP embedded resource, up to 20 MiB MP4/MOV/WebM/MKV/3GP)
// receive attached videos natively; other programs keep only the file path.
func TestNativeChatVideoOnlyForMuse(t *testing.T) {
	for path, want := range map[string]string{"clip.mp4": "video/mp4", "a/B.MOV": "video/quicktime", "x.m4v": "video/mp4", "notes.pdf": "", "movie.webm": ""} {
		if got := nativeChatVideoMIME(path); got != want {
			t.Fatalf("%s: %q, want %q", path, got, want)
		}
	}
	for path, want := range map[string]string{"clip.mp4": "video/mp4", "a/B.MOV": "video/quicktime", "movie.webm": "video/webm", "clip.mkv": "video/x-matroska", "phone.3gp": "video/3gpp", "notes.pdf": ""} {
		if got := nativeChatVideoMIMEForProvider("agy-cli", path); got != want {
			t.Fatalf("agy %s: %q, want %q", path, got, want)
		}
	}
	if nativeChatVideoMIMEForProvider("muse-cli", "movie.webm") != "" {
		t.Fatal("Muse must not advertise webm video support")
	}
	if !nativeChatVideosSupported("muse-cli") || !nativeChatVideosSupported("agy-cli") || nativeChatVideosSupported("claude-code") || nativeChatVideosSupported("codex-cli") {
		t.Fatal("video support must be Muse and Antigravity only")
	}
	if nativeChatVideoMaxBytesForProvider("muse-cli") != 100<<20 || nativeChatVideoMaxBytesForProvider("agy-cli") != 20<<20 {
		t.Fatalf("unexpected video max bytes: muse=%d agy=%d", nativeChatVideoMaxBytesForProvider("muse-cli"), nativeChatVideoMaxBytesForProvider("agy-cli"))
	}
	if !nativeChatVideoHeaderValid("video/mp4", []byte{0, 0, 0, 24, 'f', 't', 'y', 'p'}) {
		t.Fatal("valid MP4 ftyp header rejected")
	}
	if !nativeChatVideoHeaderValid("video/webm", []byte{0x1a, 0x45, 0xdf, 0xa3, 0, 0, 0, 0}) {
		t.Fatal("valid WebM EBML header rejected")
	}
	if nativeChatVideoHeaderValid("video/webm", []byte("not webm")) {
		t.Fatal("invalid WebM header accepted")
	}
}
