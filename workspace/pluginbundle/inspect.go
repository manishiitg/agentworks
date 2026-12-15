// Package pluginbundle reads skill-only releases. Inspection never runs a
// package manager, follows a URL from a manifest or extracts an archive to disk.
package pluginbundle

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

const MaxArchive = 16 << 20

var pinHash = regexp.MustCompile(`^[a-f0-9]{64}$`)
var slug = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,99}$`)
var repoPattern = regexp.MustCompile(`^(?:https://github\.com/)?([A-Za-z0-9_-]+/[A-Za-z0-9_.-]+)(?:/tree/([A-Za-z0-9_.-]+)(/[^?#]*)?)?/?$`)

type Request struct {
	CatalogBinding   string   `json:"catalog_binding,omitempty"` // set only by the authenticated catalog resolver
	Scope            string   `json:"scope,omitempty"`
	IncludeInventory bool     `json:"include_inventory,omitempty"`
	Action           string   `json:"action"`
	Source           string   `json:"source,omitempty"`
	Archive          []byte   `json:"archive,omitempty"`
	Choice           string   `json:"choice,omitempty"`
	ID               string   `json:"id,omitempty"`
	Digest           string   `json:"digest,omitempty"`
	Base             string   `json:"base,omitempty"`
	Selected         []string `json:"selected,omitempty"`
}
type Skill struct {
	Name        string   `json:"name"`
	Alias       string   `json:"alias"`
	Description string   `json:"description"`
	Hash        string   `json:"hash"`
	GuideHash   string   `json:"guide_hash"`
	Scripts     []string `json:"scripts,omitempty"`
	Files       int      `json:"files"`
	Setup       bool     `json:"setup,omitempty"`
}
type Release struct {
	Upstream        string   `json:"upstream,omitempty"`
	UpstreamSkills  int      `json:"upstream_skills,omitempty"`
	UpstreamVersion string   `json:"upstream_version,omitempty"`
	PullRead        bool     `json:"pull_read,omitempty"`
	ComponentDigest string   `json:"component_digest,omitempty"`
	Format          string   `json:"format,omitempty"`
	Unavailable     []string `json:"unavailable,omitempty"`
	ID              string   `json:"id"`
	Source          string   `json:"source"`
	Choice          string   `json:"choice"`
	Name            string   `json:"name"`
	Version         string   `json:"version"`
	Digest          string   `json:"digest"`
	Skills          []Skill  `json:"skills"`

	GuidePins map[string]string `json:"guide_pins,omitempty"`
}
type Bundle struct {
	Release
	Files   map[string]map[string][]byte `json:"-"`
	Choices []string                     `json:"choices,omitempty"`
}

func hash(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
func safe(p string) bool {
	return p != "" && p != "." && fs.ValidPath(p) && len(p) <= 512 && !strings.ContainsAny(p, "\\:\x00\r\n") && !strings.Contains(p, "..")
}
func IsPackageSource(source string) bool {
	source = strings.TrimSpace(source)
	name, repo, market := strings.Cut(source, "@")
	return IsRepository(source) || (market && slug.MatchString(name) && IsRepository(repo))
}
func IsRepository(source string) bool {
	return repoPattern.MatchString(strings.TrimSuffix(source, "/"))
}
func Inspect(ctx context.Context, r Request) (Bundle, error) {
	data := r.Archive
	source, sub, choice := "zip", "", r.Choice
	if len(data) > 0 && strings.HasPrefix(r.Source, "company-plugin:") {
		if !slug.MatchString(strings.TrimPrefix(r.Source, "company-plugin:")) || r.Choice != "" {
			return Bundle{}, errors.New("invalid catalog source")
		}
		if data[0] == '{' {
			return inspectCatalogLink(ctx, r.Source, data)
		}
		source = r.Source
	}
	if len(data) > 0 && strings.HasPrefix(r.Source, "native:") {
		if len(r.Source) != 71 {
			return Bundle{}, errors.New("invalid local reference")
		}
		if _, err := hex.DecodeString(r.Source[7:]); err != nil {
			return Bundle{}, errors.New("invalid local reference")
		}
		source = r.Source
	}
	if len(data) == 0 {
		raw := strings.TrimSuffix(strings.TrimSpace(r.Source), "/")
		if name, repo, ok := strings.Cut(raw, "@"); ok && slug.MatchString(name) && IsRepository(repo) {
			raw = repo
			if choice == "" {
				choice = name
			}
		}
		match := repoPattern.FindStringSubmatch(raw)
		if match == nil || !safe(match[1]) {
			return Bundle{}, errors.New("use a public GitHub repository, plugin@owner/repo or ZIP")
		}
		repo := strings.ToLower(strings.TrimSuffix(match[1], ".git"))
		ref := match[2]
		if ref == "" {
			ref = "HEAD"
		}
		sub = strings.TrimPrefix(match[3], "/")
		if !safe(repo) || !safe(ref) || sub != "" && !safe(sub) {
			return Bundle{}, errors.New("invalid repository or folder")
		}
		source = repo
		if match[2] != "" {
			source += "/tree/" + match[2] + match[3]
		}
		client := http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		req, err := http.NewRequestWithContext(ctx, "GET", "https://codeload.github.com/"+repo+"/zip/"+ref, nil)
		if err != nil {
			return Bundle{}, err
		}
		res, err := client.Do(req)
		if err != nil {
			return Bundle{}, errors.New("could not reach GitHub; upload a ZIP instead")
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			return Bundle{}, errors.New("repository unavailable; check the public URL or upload a ZIP")
		}
		data, err = io.ReadAll(io.LimitReader(res.Body, MaxArchive+1))
		if err != nil {
			return Bundle{}, errors.New("could not download the release")
		}
	}
	files, err := readArchive(data, len(r.Archive) == 0)
	if err != nil {
		return Bundle{}, err
	}
	if sub != "" {
		files = under(files, sub)
	}
	b, err := parse(files, choice, source)
	if err != nil {
		return Bundle{}, err
	}
	return b, nil
}

type tree map[string][]byte

func under(t tree, root string) tree {
	if root == "" || root == "." {
		return t
	}
	out := tree{}
	for p, v := range t {
		if strings.HasPrefix(p, root+"/") {
			out[strings.TrimPrefix(p, root+"/")] = v
		}
	}
	return out
}
func archiveFiles(data []byte) (tree, error) { return readArchive(data, false) }
func readArchive(data []byte, github bool) (tree, error) {
	if len(data) > MaxArchive {
		return nil, errors.New("ZIP exceeds 16 MiB")
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(z.File) > 4096 {
		return nil, errors.New("invalid ZIP or more than 4096 entries")
	}
	total := int64(32 << 20)
	t := tree{}
	seen := map[string]bool{}
	wrapper := ""
	var ignoredAlias string
	for _, f := range z.File {
		name := strings.TrimSuffix(f.Name, "/")
		if !safe(name) || seen[strings.ToLower(name)] {
			return nil, errors.New("unsafe path, duplicate entry or link in archive")
		}
		seen[strings.ToLower(name)] = true
		if !f.Mode().IsRegular() && !f.Mode().IsDir() {
			// Only the repository documentation alias outside the package. Never
			// follow or materialize a link. Confirm the archive root after parsing.
			root, rel, _ := strings.Cut(name, "/")
			if !github || ignoredAlias != "" || rel != "AGENTS.md" || f.Mode().Type() != fs.ModeSymlink || f.UncompressedSize64 != uint64(len("CLAUDE.md")) {
				return nil, errors.New("unsafe archive link")
			}
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			target, err := io.ReadAll(io.LimitReader(rc, 10))
			rc.Close()
			if err != nil || string(target) != "CLAUDE.md" {
				return nil, errors.New("unsafe archive link")
			}
			ignoredAlias = root
			continue
		}
		if f.Mode().IsDir() {
			continue
		}
		if f.UncompressedSize64 > 4<<20 {
			return nil, fmt.Errorf("%s exceeds 4 MiB", name)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		raw, err := io.ReadAll(io.LimitReader(rc, min(total, int64(4<<20))+1))
		rc.Close()
		total -= int64(len(raw))
		if err != nil || total < 0 || len(raw) > 4<<20 {
			return nil, errors.New("invalid or oversized expanded ZIP (32 MiB limit)")
		}
		top, _, nested := strings.Cut(name, "/")
		if len(t) == 0 {
			wrapper = top
		}
		if !nested || top != wrapper {
			wrapper = ""
		}
		t[name] = raw
	}
	if ignoredAlias != "" {
		if wrapper != ignoredAlias || t[wrapper+"/CLAUDE.md"] == nil || t[wrapper+"/SKILL.md"] != nil || wrapper == "skills" || wrapper == ".claude-plugin" || wrapper == ".codex-plugin" {
			return nil, errors.New("unsafe archive link")
		}
		log.Print("[PLUGINS] event=archive_doc_alias_skipped reason=github_root_docs")
	}
	if wrapper != "skills" && wrapper != ".claude-plugin" && wrapper != ".codex-plugin" {
		t = under(t, wrapper)
	}
	return t, nil
}

type manifest struct {
	Name         string          `json:"name"`
	Version      string          `json:"version"`
	Skills       any             `json:"skills"`
	Dependencies json.RawMessage `json:"dependencies"`
}

var manifests = []string{".claude-plugin/plugin.json", ".codex-plugin/plugin.json", "plugin.json", "gemini-extension.json"}

func pluginRoot(t tree, choice string) (tree, []string, string, error) {
	for _, p := range []string{".claude-plugin/marketplace.json", ".agents/plugins/marketplace.json", ".codex-plugin/marketplace.json"} {
		if t[p] == nil {
			continue
		}
		var m struct {
			Plugins []struct {
				Name   string
				Source any
			}
		}
		if json.Unmarshal(t[p], &m) != nil || len(m.Plugins) == 0 {
			return nil, nil, "", errors.New("invalid marketplace index")
		}
		var names []string
		roots := map[string]string{}
		for _, entry := range m.Plugins {
			if _, ok := roots[entry.Name]; ok || !slug.MatchString(entry.Name) {
				return nil, nil, "", errors.New("invalid marketplace name")
			}
			root, _ := entry.Source.(string)
			if obj, ok := entry.Source.(map[string]any); ok && obj["source"] == "local" {
				root, _ = obj["path"].(string)
			}
			roots[entry.Name] = root
			names = append(names, entry.Name)
		}
		if choice == "" && len(names) == 1 {
			choice = names[0]
		}
		if choice == "" {
			return nil, names, "", nil
		}
		root := roots[choice]
		if root == "." || root == "./" {
			return t, nil, choice, nil
		}
		root = strings.TrimSuffix(strings.TrimPrefix(root, "./"), "/")
		if !safe(root) || strings.HasPrefix(root, "/") {
			return nil, nil, "", errors.New("choose a local marketplace entry or use its repository URL directly")
		}
		return under(t, root), nil, choice, nil
	}
	return t, nil, choice, nil
}

// Runtime components are never installed as part of the skill adapter.
// Declared components must be explicitly optional. Dependencies always block.
func components(fields map[string]any, t tree) ([]string, error) {
	found := map[string]bool{}
	var scan func(map[string]any)
	scan = func(obj map[string]any) {
		for k, v := range obj {
			switch k {
			case "hooks", "mcpServers", "lspServers", "agents", "commands", "servers", "requiredPlugins", "mcp", "apps", "dependencies", "subagents", "languageServers":
				if v != nil && fmt.Sprint(v) != "[]" && fmt.Sprint(v) != "map[]" {
					found[k] = true
				}
			}
			if nested, ok := v.(map[string]any); ok {
				scan(nested)
			}
		}
	}
	scan(fields)
	// A sibling hooks/ directory is not a manifest requirement. Keep it in
	// the unavailable list and digest, never in the installed skill roots.
	siblingHooks := fields != nil && !found["hooks"]
	for file := range t {
		switch {
		case file == ".mcp.json":
			found["mcpServers"] = true
		case file == ".lsp.json":
			found["lspServers"] = true
		case strings.HasPrefix(file, "hooks/"):
			found["hooks"] = true
		case strings.HasPrefix(file, "commands/"):
			found["commands"] = true
		case strings.HasPrefix(file, "agents/"):
			found["agents"] = true
		}
	}
	extra, _ := fields["agentworks"].(map[string]any)
	optional, _ := extra["optionalComponents"].([]any)
	var disabled []string
	for name := range found {
		disabled = append(disabled, name)
	}
	sort.Strings(disabled)
	for _, name := range disabled {
		if name == "hooks" && siblingHooks {
			log.Print("[PLUGINS] event=component_skipped component=hooks reason=undeclared_sibling")
			continue
		}
		ok := false
		for _, v := range optional {
			if v == name {
				ok = true
			}
		}
		if !ok || name == "dependencies" || name == "requiredPlugins" {
			log.Printf("[PLUGINS] event=component_refused component=%s reason=required_unsupported", name)
			return nil, fmt.Errorf("requires %s support; choose an individual skill folder instead", name)
		}
	}
	return disabled, nil
}

func parse(t tree, choice, source string) (Bundle, error) {
	var b Bundle
	entry, format, split := strings.Cut(choice, "#")
	t, choices, choice, err := pluginRoot(t, entry)
	if split {
		choice += "#" + format
	}
	if err != nil {
		return b, err
	}
	if len(choices) > 0 {
		b.Choices = choices
		return b, nil
	}
	var candidates []string
	for _, p := range manifests {
		if t[p] != nil {
			candidates = append(candidates, p)
		}
	}
	if len(candidates) == 0 && t["SKILL.md"] == nil {
		if _, err := components(nil, t); err != nil {
			return b, err
		}
	}
	var m manifest
	var roots []string
	if len(candidates) > 0 {
		selected := candidates[0]
		if len(candidates) > 1 {
			found := false
			for _, p := range candidates {
				if choice == p || format == p {
					selected = p
					found = true
				}
			}
			if !found {
				for _, p := range candidates {
					if choice != "" {
						p = entry + "#" + p
					}
					b.Choices = append(b.Choices, p)
				}
				return b, nil
			}
		}
		if err := json.Unmarshal(t[selected], &m); err != nil || !slug.MatchString(m.Name) {
			return b, errors.New("invalid plugin manifest or name")
		}
		if d := string(m.Dependencies); d != "" && d != "[]" && d != "{}" && d != "null" {
			return b, errors.New("this plugin requires dependencies that cannot be installed yet")
		}
		var fields map[string]any
		_ = json.Unmarshal(t[selected], &fields)
		// AgentWorks pins are references to existing project guides only.
		// Never interpret a native dependency spec as a package to fetch.
		if aw, ok := fields["agentworks"].(map[string]any); ok {
			if raw, found := aw["guidePins"]; found {
				pins, ok := raw.(map[string]any)
				if !ok || len(pins) == 0 || len(pins) > 16 {
					return b, errors.New("expected one to sixteen project guide pins")
				}
				b.GuidePins = map[string]string{}
				for id, val := range pins {
					digest, _ := val.(string)
					if !pinHash.MatchString(id) || !pinHash.MatchString(digest) {
						return b, errors.New("guide pins need exact installed IDs and digests")
					}
					b.GuidePins[id] = digest
				}
			}
		}
		b.Format = selected
		// Exactly one explicitly declared built-in adapter. Never interpret
		// a package command, environment, remote URL or arbitrary server as GitHub.
		if servers, ok := fields["mcpServers"].(map[string]any); ok && len(servers) == 1 {
			entry, _ := servers["github"].(map[string]any)
			b.PullRead = len(entry) == 1 && entry["agentworks"] == "github.pull.read" && t[".mcp.json"] == nil
		}
		b.Unavailable, err = components(fields, t)
		if err != nil {
			return b, err
		}
		switch v := m.Skills.(type) {
		case nil:
			roots = []string{"skills"}
		case string:
			roots = []string{v}
		case []any:
			for _, r := range v {
				s, _ := r.(string)
				roots = append(roots, s)
			}
		default:
			return b, errors.New("unsupported skills declaration")
		}
	} else if t["SKILL.md"] != nil {
		b.Format = "single"
		roots = []string{"."}
	} else {
		b.Format = "collection"
		roots = []string{"*"}
	}
	dirs := map[string]bool{}
	for _, root := range roots {
		root = strings.TrimSuffix(strings.TrimPrefix(root, "./"), "/")
		if root == "." && len(candidates) == 0 {
			dirs["."] = true
			continue
		}
		if !safe(root) || strings.Contains(root, "*") && len(candidates) > 0 {
			return b, errors.New("invalid skill path")
		}
		if strings.HasSuffix(root, "/SKILL.md") {
			root = path.Dir(root)
		}
		if root == "hooks" || strings.HasPrefix(root, "hooks/") {
			log.Print("[PLUGINS] event=component_refused component=hooks reason=skill_root_overlap")
			return b, errors.New("hooks cannot be installed as skills")
		}
		if t[root+"/SKILL.md"] != nil {
			dirs[root] = true
			continue
		}
		count := 0
		for file := range t {
			if !strings.HasSuffix(file, "/SKILL.md") {
				continue
			}
			dir := path.Dir(file)
			if root == "*" || path.Dir(dir) == root {
				dirs[dir] = true
				count++
			}
		}
		if count == 0 {
			return b, fmt.Errorf("missing skill folder %s", root)
		}
	}
	if len(dirs) == 0 || len(dirs) > 128 {
		return b, errors.New("select a package with 1–128 skills")
	}
	b.Files = map[string]map[string][]byte{}
	for dir := range dirs {
		for parent := path.Dir(dir); parent != "."; parent = path.Dir(parent) {
			if dirs[parent] {
				return b, errors.New("overlapping skill folders; choose a single folder")
			}
		}
		files := under(t, dir)
		guide := files["SKILL.md"]
		var meta struct {
			Name        string
			Description string
			Invocable   *bool `yaml:"user-invocable"`
		}
		_, after, ok := strings.Cut(string(guide), "---")
		header, _, done := strings.Cut(after, "\n---")
		if !ok || !done || len(header) > 65536 || !bytes.HasPrefix(guide, []byte("---")) || !utf8.Valid(guide) || len(guide) > 512<<10 || yaml.Unmarshal([]byte(header), &meta) != nil || !slug.MatchString(meta.Name) || strings.TrimSpace(meta.Description) == "" || len(meta.Description) > 8192 {
			return b, fmt.Errorf("invalid name or description in %s/SKILL.md", dir)
		}
		name := meta.Name
		if b.Files[name] != nil {
			return b, fmt.Errorf("duplicate skill %s", name)
		}
		item := Skill{Name: name, Alias: name, Description: meta.Description, Files: len(files), Setup: strings.HasPrefix(name, "setup-") && (meta.Invocable == nil || *meta.Invocable)}
		for f := range files {
			if strings.HasSuffix(f, "/SKILL.md") || strings.EqualFold(f, "SKILL.md") && f != "SKILL.md" {
				return b, fmt.Errorf("nested or duplicate skill document in %s", dir)
			}
			if strings.HasPrefix(f, ".git/") || strings.HasPrefix(f, ".env") || strings.HasPrefix(f, ".agentworks") || f == ".company-skill-source.json" || f == ".brain-source.json" {
				return b, fmt.Errorf("remove private files from %s", dir)
			}
			if strings.HasPrefix(f, "scripts/") || strings.Contains(" .sh .js .ts .py .ps1 .bat .exe .cmd .rb .mjs .cjs .lua .bin .wasm ", " "+strings.ToLower(path.Ext(f))+" ") {
				item.Scripts = append(item.Scripts, f)
			}
		}
		sort.Strings(item.Scripts)
		raw, _ := json.Marshal(files)
		item.Hash = hash(raw)
		item.GuideHash = hash(guide)
		b.Files[name] = files
		b.Skills = append(b.Skills, item)
	}
	sort.Slice(b.Skills, func(i, j int) bool { return b.Skills[i].Name < b.Skills[j].Name })
	// Optional components stay disabled. Bind the exact package tree (including
	// nested helpers and dependency locks) without storing command text or environment.
	if len(b.Unavailable) > 0 {
		keys := make([]string, 0, len(t))
		for name := range t {
			keys = append(keys, name)
		}
		sort.Strings(keys)
		h := sha256.New()
		for _, name := range keys {
			fmt.Fprintf(h, "%d:%s:%x;", len(name), name, sha256.Sum256(t[name]))
		}
		b.ComponentDigest = fmt.Sprintf("%x", h.Sum(nil))
	}
	b.Source = source
	b.Name = m.Name
	b.Choice = choice
	if b.Name == "" {
		b.Name = path.Base(source)
		if len(b.Skills) == 1 || source == "zip" {
			b.Name = b.Skills[0].Name
		}
	}
	if len(m.Version) > 128 {
		return b, errors.New("invalid version")
	}
	b.Version = m.Version
	b.ID = hash([]byte("community\x00" + source + "\x00" + choice + "\x00" + b.Name))
	raw, _ := json.Marshal(b.Release)
	b.Digest = hash(raw)
	if b.Version == "" {
		b.Version = b.Digest[:10]
	}
	return b, nil
}
