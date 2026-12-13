package server

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/knowledgebase"
	"log"
	"net/http"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
	"github.com/manishiitg/coding-agent-loop/workspace/pluginbundle"
)

type setupPlugin struct {
	snapshot string
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Source   string   `json:"source"`
	Scope    string   `json:"scope"`
	Version  string   `json:"version,omitempty"`
	Skills   []string `json:"skills"`
	Status   string   `json:"status"`
	Scripts  int      `json:"scripts"`
	Setup    bool     `json:"setup"`
}
type setupRecord struct {
	Current pluginbundle.Release `json:"current"`
}
type setupCatalog struct {
	Installed         []setupRecord `json:"installed"`
	Personal          []setupRecord `json:"personal"`
	PersonalAvailable bool          `json:"personal_available"`
}
type setupGroup struct {
	Name, Scope, Source, Version, Reference string
	Rows                                    []skills.DiscoveredSkill
}

// Group only registry-backed siblings. Never merge unrelated standalone
// skills just because they came from the same account.
func setupGroups(sources []skills.NativeSource) []setupGroup {
	var groups []setupGroup
	seen := map[string]bool{}
	for _, src := range sources {
		key := src.Root + "\x00" + src.Directory
		if seen[key] {
			continue
		}
		seen[key] = true
		rows := skills.DiscoverNativeSkills([]skills.NativeSource{src})
		scope := "personal"
		if strings.HasPrefix(src.Label, "Project · ") {
			scope = "project"
		}
		reference := func(identity string) string {
			// Do not persist physical paths, login labels or a version-dependent cache path.
			return fmt.Sprintf("native:%x", sha256.Sum256([]byte(scope+"\x00"+src.Root+"\x00"+identity)))
		}
		if src.Prefix != "" {
			groups = append(groups, setupGroup{strings.TrimSuffix(src.Prefix, ":"), scope, src.Label, src.RegistryVersion, reference("registry:" + src.RegistryKey), rows})
		} else {
			for _, row := range rows {
				groups = append(groups, setupGroup{path.Base(row.Directory), scope, src.Label, "", reference("skill:" + row.Directory), []skills.DiscoveredSkill{row}})
			}
		}
	}
	return groups
}

// Narrower than manual ZIP import: only text from inside ordinary skill
// folders. Account config, registry data, hooks and login files stay out.
func setupAsset(name string, data []byte) bool {
	if !utf8.Valid(data) || knowledgebase.ContainsCredential(data) || bytes.IndexByte(data, 0) >= 0 {
		return false
	}
	for _, part := range strings.Split(strings.ToLower(name), "/") {
		if strings.HasPrefix(part, ".") || strings.Contains(part, "credential") || strings.Contains(part, "secret") || strings.Contains(part, "token") || part == "auth.json" || part == "config.toml" || part == "settings.json" || part == "hooks" || part == "id_rsa" || strings.HasSuffix(part, ".pem") || strings.HasSuffix(part, ".key") {
			return false
		}
	}
	return !bytes.Contains(data, []byte("PRIVATE KEY-----"))
}

// Build a deterministic, skills-only local snapshot. The public package
// inspector validates the same archive again at the workspace boundary.
func setupArchive(g setupGroup) ([]byte, error) {
	if len(g.Rows) == 0 {
		return nil, fmt.Errorf("missing source")
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	add := func(file string, data []byte) error {
		w, err := z.Create("bundle/" + file)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}
	manifest, _ := json.Marshal(map[string]string{"name": g.Name, "skills": "./skills", "version": g.Version})
	if err := add("plugin.json", manifest); err != nil {
		return nil, err
	}
	total := 0
	for _, row := range g.Rows {
		files, err := skills.ReadDiscoveredSkill(row)
		if err != nil {
			return nil, err
		}
		names := make([]string, 0, len(files))
		for file, data := range files {
			total += len(data)
			if total > 10<<20 || !setupAsset(file, data) {
				return nil, fmt.Errorf("unsupported asset")
			}
			names = append(names, file)
		}
		sort.Strings(names)
		for _, file := range names {
			if err := add(path.Join("skills", path.Base(row.Directory), file), files[file]); err != nil {
				return nil, err
			}
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func setupStatus(cat setupCatalog, b pluginbundle.Bundle, scope string) string {
	if scope == "personal" && !cat.PersonalAvailable {
		return "unavailable"
	}
	for _, set := range [][]setupRecord{cat.Installed, cat.Personal} {
		for _, item := range set {
			release := item.Current
			same := release.ID == b.ID
			overlap := 0
			hits := 0
			for _, want := range b.Skills {
				for _, got := range release.Skills {
					if want.Name == got.Name {
						overlap++
						if want.Hash == got.Hash {
							hits++
						}
					}
				}
			}
			if hits == len(b.Skills) {
				return "installed"
			}
			if same || overlap > 0 {
				return "conflict"
			}
		}
	}
	return "ready"
}

func setupCandidate(ctx context.Context, root string, g setupGroup, cat setupCatalog) (setupPlugin, pluginbundle.Request) {
	p := setupPlugin{Name: g.Name, Scope: g.Scope, Source: g.Source, Status: "unsupported"}
	req := pluginbundle.Request{Action: "inspect", Scope: g.Scope}
	for _, row := range g.Rows {
		p.Skills = append(p.Skills, row.Name)
	}
	if len(g.Rows) == 0 {
		p.Status = "unavailable"
		return p, req
	}
	if g.Scope == "project" && strings.HasPrefix(g.Rows[0].Directory, ".") {
		p.Status = "installed"
		return p, req
	}
	data, err := setupArchive(g)
	if err != nil {
		return p, req
	}
	req.Archive = data
	req.Source = g.Reference
	b, err := pluginbundle.Inspect(ctx, req)
	if err != nil || len(b.Skills) == 0 {
		return p, req
	}
	// Dedupe identical snapshots across accounts, but revalidate the chosen
	// reference separately at refresh time.
	p.snapshot = fmt.Sprintf("%s:%x", g.Scope, sha256.Sum256(data))
	p.ID = fmt.Sprintf("%x", sha256.Sum256([]byte(root+"\x00"+p.snapshot+"\x00"+g.Reference)))
	p.Status = setupStatus(cat, b, g.Scope)
	p.Version = b.Version
	req.ID = b.ID
	for _, s := range b.Skills {
		req.Selected = append(req.Selected, s.Name)
		p.Scripts += len(s.Scripts)
		p.Setup = p.Setup || s.Setup
	}
	return p, req
}

func (api *StreamingAPI) onboardingPlugins(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	root := r.URL.Query().Get("workspace_path")
	actor := personalPluginActor(ctx, root)
	if !localDesktopImportAllowed() || actor == "" {
		log.Printf("[PLUGINS] event=discover_refused reason=own_desktop_required")
		http.Error(w, "Open a project you own in the desktop app.", 403)
		return
	}
	var input struct {
		ID  string   `json:"id"`
		IDs []string `json:"ids"`
	}
	wanted := map[string]bool{}
	if r.Method == http.MethodPost {
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768)).Decode(&input) != nil {
			http.Error(w, "Choose plugins again.", 400)
			return
		}
		if input.ID != "" {
			input.IDs = append(input.IDs, input.ID)
		}
		if len(input.IDs) == 0 || len(input.IDs) > 256 {
			http.Error(w, "Choose 1 to 256 plugins.", 400)
			return
		}
		for _, id := range input.IDs {
			wanted[id] = true
		}
	}
	result, err := projectPluginRequest(ctx, root, pluginbundle.Request{Action: "list"})
	var cat setupCatalog
	raw, _ := json.Marshal(result)
	if err != nil || json.Unmarshal(raw, &cat) != nil {
		http.Error(w, "Could not check installed plugins.", 502)
		return
	}
	groups, checked, accountError, err := api.localPluginGroups(ctx, actor, root)
	if err != nil {
		http.Error(w, err.Error(), 403)
		return
	}
	rows := []setupPlugin{}
	seen := map[string]int{}
	imported := 0
	for _, g := range groups {
		if ctx.Err() != nil {
			return
		}
		p, req := setupCandidate(ctx, root, g, cat)
		if i, ok := seen[p.snapshot]; ok && p.ID != "" {
			if !strings.Contains(rows[i].Source, p.Source) {
				rows[i].Source += " · " + p.Source
			}
			continue
		}
		seen[p.snapshot] = len(rows)
		if wanted[p.ID] && p.ID != "" && p.Status == "ready" {
			preview, err := projectPluginRequest(ctx, root, req)
			info, _ := preview["preview"].(map[string]any)
			digest, _ := info["digest"].(string)
			if err == nil && digest != "" {
				req.Action = "install"
				req.Digest = digest
				// No base: the atomic install must never replace an existing release.
				var updated map[string]any
				updated, err = projectPluginRequest(ctx, root, req)
				if err == nil {
					imported++
					p.Status = "installed"
					raw, _ = json.Marshal(updated)
					cat = setupCatalog{}
					if json.Unmarshal(raw, &cat) != nil {
						http.Error(w, "Refresh the plugin list.", 502)
						return
					}
				}
			}
		}
		rows = append(rows, p)
	}
	log.Printf("[PLUGINS] event=onboarding project=%s providers=%d found=%d selected=%d imported=%d", root, len(checked), len(rows), len(wanted), imported)
	if imported != len(wanted) {
		http.Error(w, fmt.Sprintf("Imported %d of %d. A source or version changed. Check the list again.", imported, len(wanted)), 409)
		return
	}
	writeUsersJSON(w, 200, map[string]any{"plugins": rows, "checked": checked, "account_error": accountError, "imported": imported})
}

func (api *StreamingAPI) localPluginGroups(ctx context.Context, actor, root string) ([]setupGroup, map[string]bool, bool, error) {
	roots, bound, err := crewStorageRoots(root)
	if err != nil || !bound || !roots.Local || roots.Owner != actor {
		return nil, nil, false, fmt.Errorf("choose an existing folder on this computer")
	}
	sources := []skills.NativeSource{{Root: roots.Files, Directory: "skills", Label: "Project · skills"}}
	if manifest, name, version := skills.NativeProjectPackage(roots.Files); name != "" {
		sources[0].Prefix = name + ":"
		sources[0].RegistryKey = manifest
		sources[0].RegistryVersion = version
		sources[0].Label = "Project · " + manifest
	}
	for _, dir := range []string{".claude/skills", ".agents/skills", ".codex/skills", ".cursor/skills"} {
		sources = append(sources, skills.NativeSource{Root: roots.Files, Directory: dir, Label: "Project · " + dir})
	}
	accounts, accountErr := api.localNativeSources(ctx, actor, root)
	checked := map[string]bool{}
	if accountErr == nil {
		for _, account := range accounts {
			checked[account.Provider] = true
			sources = append(sources, pluginAccountSources(account)...)
			if account.Provider == "claude-code" {
				sources = append(sources, admittedRegistrySources(filepath.Dir(account.Root), account.Label, roots.Files)...)
			}
		}
	}

	return setupGroups(sources), checked, accountErr != nil, nil
}
