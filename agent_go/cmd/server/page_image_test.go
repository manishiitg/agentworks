package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Chat apps show an empty box for an SVG link preview (#9205): a public page shows a PNG drawn from it, or no picture.
func TestPublicPreviewImageIsNeverSVG(t *testing.T) {
	t.Setenv("PUBLIC_URL", "https://app.example.com")
	real := drawCover
	t.Cleanup(func() { drawCover = real })
	const svg, png = "data:image/svg+xml;base64,PHN2Zy8+", "data:image/png;base64,iVBORw0KGgo="
	var failed error
	drawCover = func(_ context.Context, _ *UserClaims, _ string, data []byte) ([]byte, error) {
		if string(data) != "<svg/>" {
			t.Fatalf("drew %q", data)
		}
		return []byte("\x89PNG\r\n\x1a\n"), failed
	}
	shared := func(image string) string {
		return grantPreviewImage(t.Context(), &UserClaims{UserID: "owner"}, artifactGrantRequest{Project: "project", Page: "page", Image: image})
	}
	if got := shared(svg); got != png {
		t.Fatalf("SVG cover: %s", got)
	}
	failed = errors.New("no browser")
	if got := shared(svg); got != "" {
		t.Fatalf("an SVG that can't be drawn: %s", got)
	}
	if shared(png) != png || shared("") != "" {
		t.Fatal("other covers stay as they are")
	}
	// A page shared before this still holds its SVG: its preview is plain text.
	for image, want := range map[string]bool{svg: false, png: true, "": false} {
		if head := grantHead(artifactGrant{ID: "code", Title: "Page", Image: image}); strings.Contains(head, "og:image") != want || strings.Contains(head, "twitter:image") != want {
			t.Fatalf("%q: %s", image, head)
		}
	}
	for kind, want := range map[string]int{"image/svg+xml": http.StatusNotFound, "image/png": http.StatusOK} {
		w := httptest.NewRecorder()
		if servePreviewImage(w, httptest.NewRequest(http.MethodGet, "/p/code/image", nil), []byte("x"), kind); w.Code != want {
			t.Fatalf("%s: %d", kind, w.Code)
		}
	}
}
