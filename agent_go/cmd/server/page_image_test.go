package server

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// Chat apps show an empty box for an SVG link preview (#9205): a public page shows a PNG drawn from it, or no picture.
func TestPublicPreviewImageIsNeverSVG(t *testing.T) {
	t.Setenv("PUBLIC_URL", "https://app.example.com")
	real := drawCover
	t.Cleanup(func() { drawCover = real })
	const svg, drawn = "data:image/svg+xml;base64,PHN2Zy8+", "data:image/png;base64,iVBORw0KGgo="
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
	if got := shared(svg); got != drawn {
		t.Fatalf("SVG cover: %s", got)
	}
	failed = errors.New("no browser")
	if got := shared(svg); got != "" {
		t.Fatalf("an SVG that can't be drawn: %s", got)
	}
	if shared(drawn) != drawn || shared("") != "" {
		t.Fatal("other covers stay as they are")
	}
	// Every public page names a picture, with its own address for each version.
	for _, image := range []string{svg, drawn, ""} {
		if head := grantHead(artifactGrant{ID: "code", Title: "Page", Image: image, Version: 3}); strings.Count(head, `content="https://app.example.com/p/code/image?v=3"`) != 2 {
			t.Fatalf("%q: %s", image, head)
		}
	}
}

// A public page without a picture chat apps can show gives its title card (#9205).
func TestPublicPageAlwaysHasAPreviewImage(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner"}]}`)
	dir, err := artifactGrantDir()
	if err != nil {
		t.Fatal(err)
	}
	id := "s" + strings.Repeat("a", 22)
	open := func(g artifactGrant) *httptest.ResponseRecorder {
		t.Helper()
		g.ID, g.Owner, g.HTML = id, "owner", "<p>x</p>"
		if err := saveArtifactGrant(dir, g); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		servePublicPageImage(w, httptest.NewRequest(http.MethodGet, "/p/"+id+"/image", nil), id)
		return w
	}
	for _, image := range []string{"", "data:image/svg+xml;base64,PHN2Zy8+", "data:image/png;base64,!"} {
		w := open(artifactGrant{Access: "public", Title: "Lunch places compared", Desc: "Three lunch spots.", Image: image})
		got, err := png.DecodeConfig(w.Body)
		if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" || err != nil || got.Width != 1200 || got.Height != 630 {
			t.Fatalf("%q: %d %s %+v %v", image, w.Code, w.Header().Get("Content-Type"), got, err)
		}
	}
	if w := open(artifactGrant{Access: "people", Readers: []string{"other"}, Title: "Private"}); w.Code != http.StatusNotFound {
		t.Fatalf("a page that isn't public gave its card: %d", w.Code)
	}
	for _, title := range []string{"", "🥗", strings.Repeat("Superlongword", 30), strings.Repeat("many words here ", 60)} {
		if _, err := png.Decode(bytes.NewReader(pageCard(title, title))); err != nil {
			t.Fatalf("%.20q: %v", title, err)
		}
	}
	// Chat apps crop to the middle square: nothing is drawn outside it, below the coloured bar.
	card, err := png.Decode(bytes.NewReader(pageCard("Lunch places compared v2", strings.Repeat("a long description ", 20))))
	if err != nil {
		t.Fatal(err)
	}
	inked := 0
	for y := 12; y < cardHeight; y++ {
		for x := 0; x < cardWidth; x++ {
			if card.At(x, y) != card.At(0, cardHeight-1) {
				if inked++; x < (cardWidth-cardHeight)/2 || x >= (cardWidth+cardHeight)/2 {
					t.Fatalf("text at %d,%d is cropped away", x, y)
				}
			}
		}
	}
	if inked == 0 {
		t.Fatal("the card has no text")
	}
	if out := os.Getenv("PAGE_CARD_OUT"); out != "" {
		_ = os.WriteFile(out, pageCard("Lunch places compared v2", "Side-by-side comparison of three made-up lunch spots on price, speed, food and fit (test data only)."), 0o600)
		_ = os.WriteFile(out+"2", pageCard("Recommendations for internationalization of our quarterly operations reporting 🥗", strings.Repeat("And a long description to go with it. ", 12)), 0o600)
	}
}
