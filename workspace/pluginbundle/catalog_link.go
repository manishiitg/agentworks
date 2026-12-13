package pluginbundle

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
)

// CatalogLink is carried instead of a ZIP only on catalog-aware requests.
// The recipient fetches public GitHub content, never the publisher's checkout.
type CatalogLink struct {
	GitHub  string `json:"github"`
	Choice  string `json:"choice,omitempty"`
	Version string `json:"version"`
}

var pinnedGitHub = regexp.MustCompile(`^https://github\.com/[A-Za-z0-9_-]+/[A-Za-z0-9_.-]+/tree/[a-f0-9]{40}(/[A-Za-z0-9_.-]+)*$`)

func (l CatalogLink) Valid() bool {
	return pinnedGitHub.MatchString(l.GitHub) && safe(strings.TrimPrefix(l.GitHub, "https://github.com/")) && (l.Choice == "" || slug.MatchString(l.Choice)) && l.Version != "" && len(l.Version) <= 128
}

func inspectCatalogLink(ctx context.Context, source string, raw []byte) (Bundle, error) {
	var link CatalogLink
	if json.Unmarshal(raw, &link) != nil || !link.Valid() {
		return Bundle{}, errors.New("expected a GitHub link pinned to a commit")
	}
	b, err := Inspect(ctx, Request{Source: link.GitHub, Choice: link.Choice})
	if err != nil {
		return Bundle{}, err
	}
	if len(b.Choices) > 0 || len(b.Skills) == 0 {
		return Bundle{}, errors.New("ask the publisher to choose a plugin within this repository")
	}
	// Retain the catalog identity so current audience checks still apply at use.
	b.UpstreamSkills = len(b.Skills)
	b.Upstream = link.GitHub
	b.UpstreamVersion = b.Version
	b.Source = source
	b.Version = link.Version
	b.ID = hash([]byte("catalog-link\x00" + source))
	b.Digest = ""
	data, err := json.Marshal(b.Release)
	if err != nil {
		return Bundle{}, err
	}
	b.Digest = hash(data)
	return b, nil
}
