package pluginbundle

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type catalogTransport func(*http.Request) (*http.Response, error)

func (f catalogTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestPluginCatalogLink(t *testing.T) {
	const sha = "1234567890abcdef1234567890abcdef12345678"
	const url = "https://github.com/example/kit/tree/"
	for _, bad := range []string{url + "main", url + sha + "/../secrets", url + sha + "?token=test", "https://example.com/example/kit/tree/" + sha} {
		if (CatalogLink{GitHub: bad, Version: "v1"}).Valid() {
			t.Fatal("unsafe link")
		}
	}
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	calls := 0
	http.DefaultTransport = catalogTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != "https://codeload.github.com/example/kit/zip/"+sha || r.Header.Get("Authorization") != "" {
			t.Fatal("unexpected request")
		}
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		for p, v := range map[string]string{"plugin.json": `{"name":"kit","version":"1.2"}`, "skills/alpha/SKILL.md": string(guide("alpha")), "skills/beta/SKILL.md": string(guide("beta")), "skills/beta/scripts/run.sh": "echo hello"} {
			w, _ := z.Create("repo/" + p)
			io.WriteString(w, v)
		}
		z.Close()
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(buf.Bytes()))}, nil
	})
	raw, _ := json.Marshal(CatalogLink{GitHub: url + sha, Version: "v1"})
	req := Request{Source: "company-plugin:kit", Archive: raw}
	b, err := Inspect(context.Background(), req)
	if err != nil || calls != 1 || b.Source != req.Source || b.Upstream != url+sha || b.UpstreamVersion != "1.2" || b.Version != "v1" || b.UpstreamSkills != 2 || len(b.Skills) != 2 || !strings.Contains(string(b.Files["beta"]["scripts/run.sh"]), "hello") {
		t.Fatal("link resolution", err)
	}
}
