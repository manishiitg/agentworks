package server

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type releaseTestTransport func(*http.Request) (*http.Response, error)

func (f releaseTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestPluginReleasePin(t *testing.T) {
	const base = "https://github.com/example/kit"
	calls := 0
	sha := strings.Repeat("a", 40)
	tr := releaseTestTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != "https://api.github.com/repos/example/kit/commits/refs/tags/v1.3.2" || r.Header.Get("Authorization") != "" || r.Header.Get("Accept") != "application/vnd.github.sha" {
			t.Fatal("unexpected release request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(sha))}, nil
	})
	p := catalogPublication{GitHub: base + "/releases/tag/v1.3.2"}
	if err := p.pinRelease(context.Background(), tr); err != nil || p.release != "v1.3.2" || p.GitHub != base+"/tree/"+sha {
		t.Fatal("pin", err)
	}
	for _, bad := range []string{base + "/releases/tag/main", "https://example.com/a/b/releases/tag/v1.3.2", base + "/releases/tag/v1.3.2?x=1"} {
		p.GitHub = bad
		if p.pinRelease(context.Background(), tr) == nil {
			t.Fatal("bad tag")
		}
	}
	if calls != 1 {
		t.Fatal("unexpected network access")
	}
}
