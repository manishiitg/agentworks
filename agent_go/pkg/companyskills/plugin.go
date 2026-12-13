package companyskills

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/manishiitg/coding-agent-loop/workspace/pluginbundle"
)

const pluginManifest = "plugin.json"

var releaseTag = regexp.MustCompile(`^v?[0-9]{1,8}\.[0-9]{1,8}\.[0-9]{1,8}(-[a-zA-Z0-9.-]{1,48})?$`)

type guideManifest struct {
	Release     string   `json:"release,omitempty"`
	GitHub      string   `json:"github,omitempty"`
	Choice      string   `json:"choice,omitempty"`
	Files       []string `json:"files,omitempty"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
}

// Organization releases share the existing publisher, audience, and atomic
// package store. An explicit file inventory opts into full package validation.
// Never reinterpret a third-party runtime declaration as a guide bundle.
func guideArchive(files map[string][]byte, version string) (guideManifest, []string, []byte, error) {
	var m guideManifest
	var fields map[string]json.RawMessage
	invalid := func() (guideManifest, []string, []byte, error) {
		return guideManifest{}, nil, nil, csErr("INVALID_ARGUMENT", "Use plugin.json with name and description plus either a pinned GitHub link alone or a complete files list. Do not mix sources.")
	}
	if json.Unmarshal(files[pluginManifest], &m) != nil || json.Unmarshal(files[pluginManifest], &fields) != nil || fields["name"] == nil || fields["description"] == nil || !slugPattern.MatchString(m.Name) || strings.TrimSpace(m.Description) == "" || len(m.Description) > 8192 {
		return invalid()
	}
	for p, data := range files {
		if err := checkPluginFile(p, data); err != nil {
			return guideManifest{}, nil, nil, err
		}
	}
	if m.GitHub != "" {
		for key := range fields {
			switch key {
			case "name", "description", "github", "choice", "release":
			default:
				return invalid()
			}
		}
		if len(files) != 1 || fields["github"] == nil || m.Release != "" && !releaseTag.MatchString(m.Release) {
			return invalid()
		}
		data, err := linkDescriptor(m, version)
		return m, nil, data, err
	}
	full := m.Files != nil
	if full {
		if len(fields) != 3 || fields["files"] == nil {
			return invalid()
		}
		projected, err := projectPackage(m, files)
		if err != nil {
			return guideManifest{}, nil, nil, err
		}
		files = projected
	} else if len(fields) != 2 {
		return invalid()
	}
	paths := make([]string, 0, len(files))
	total := 0
	for p, data := range files {
		total += len(data)
		if total > pluginbundle.MaxArchive || !isText(data) {
			return invalid()
		}
		if p != pluginManifest {
			parts := strings.SplitN(p, "/", 3)
			if len(parts) != 3 || parts[0] != "skills" || !slugPattern.MatchString(parts[1]) || files["skills/"+parts[1]+"/SKILL.md"] == nil {
				return invalid()
			}
			rel := parts[2]
			if rel == SkillFile {
				if name, _ := ParseSkillFrontmatter(string(data)); name != parts[1] {
					return invalid()
				}
			}
			if !full && rel != "SKILL.md" && (!strings.HasPrefix(rel, "references/") || (!strings.HasSuffix(rel, ".md") && !strings.HasSuffix(rel, ".txt"))) {
				return invalid()
			}
		}
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, p := range paths {
		w, err := z.Create(p)
		if err != nil {
			return invalid()
		}
		data := files[p]
		if p == pluginManifest {
			data, _ = json.Marshal(map[string]string{"name": m.Name, "version": version})
		}
		if _, err = w.Write(data); err != nil {
			return invalid()
		}
	}
	if z.Close() != nil {
		return invalid()
	}
	b, err := pluginbundle.Inspect(context.Background(), pluginbundle.Request{Archive: buf.Bytes()})
	if err != nil || len(b.Skills) == 0 || len(b.Unavailable) > 0 {
		return invalid()
	}
	names := make([]string, 0, len(b.Skills))
	for _, sk := range b.Skills {
		if files["skills/"+sk.Name+"/SKILL.md"] == nil || !full && (len(sk.Scripts) > 0 || sk.Setup) {
			return invalid()
		}
		names = append(names, sk.Name)
	}
	return m, names, buf.Bytes(), nil
}

// Validate again on the recipient's host, including responses from a linked
// server. Content version, not the publisher's display label, pins the ZIP.
func PluginArchive(pkg *SkillPackage) ([]byte, error) {
	invalid := errors.New("published plugin unavailable or changed; inspect again")
	if pkg == nil || !pkg.IsPlugin() || len(pkg.Files) > MaxSkillFiles {
		return nil, invalid
	}
	files := map[string][]byte{}
	for _, f := range pkg.Files {
		p, err := cleanSkillRelPath(f.Path)
		if err != nil || p != f.Path || files[p] != nil {
			return nil, invalid
		}
		data, _, err := decodeSkillFile(f)
		if err != nil {
			return nil, invalid
		}
		files[p] = data
	}
	if computePackageVersion(files) != pkg.Version {
		return nil, invalid
	}
	m, _, archive, err := guideArchive(files, pkg.Version)
	if err != nil || pkg.Slug != m.Name || m.GitHub != pkg.PluginGitHub || m.Choice != pkg.PluginChoice || m.Release != pkg.PluginRelease {
		return nil, invalid
	}
	return archive, nil
}

func publicationPreview(actor Actor, prev, summary SkillSummary) string {
	data, _ := json.Marshal([]any{"guide-release-v1", actor.UserID, prev, summary.Slug, summary.Version, summary.DisplayVersion, summary.Access, summary.AllowedUsers, summary.AllowedTeams})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}
