package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/manishiitg/coding-agent-loop/workspace/pluginbundle"
	"github.com/spf13/viper"
)

// The small project index is the only activation point. Files are immutable,
// private to this project and addressed by content, never by archive paths.
// Normal project edits live separately in skills/ and win name collisions.
type pluginRecord struct {
	Archived       bool   `json:"archived,omitempty"`
	CatalogBinding string `json:"catalog_binding,omitempty"`
	PolicyBlocked  bool   `json:"policy_blocked,omitempty"` // response only; derived from operator policy
	// Rotate even on rollback to identical bytes: a release digest is not a grant.
	Activation         string            `json:"activation,omitempty"`
	VisibilityRevision map[string]string `json:"visibility_revision,omitempty"` // private index only
	HiddenIn           map[string]bool   `json:"hidden_in,omitempty"`           // private index only
	Hidden             bool              `json:"hidden,omitempty"`              // response for the current project

	Current  pluginbundle.Release  `json:"current"`
	Previous *pluginbundle.Release `json:"previous,omitempty"`
}
type pluginIndex map[string]pluginRecord

// Report only discovery status, never account, execution or native readiness.
// Not persisted in the release index or included in a digest.
type pluginInventory struct {
	Scope  string            `json:"scope"`
	Digest string            `json:"digest"`
	Guides map[string]string `json:"guides"`
}

func (w skillWorkspace) pluginGuide(local map[string]bool, s pluginbundle.Skill) ([]byte, string) {
	if local[s.Alias] {
		return nil, "local_override"
	}
	guide, err := w.pluginBlob(s.GuideHash)
	if err != nil {
		return nil, "content_unavailable"
	}
	return guide, "available"
}

type pluginResult struct {
	CleanupIncomplete bool                       `json:"cleanup_incomplete,omitempty"`
	ResolvedScope     string                     `json:"resolved_scope,omitempty"`
	PolicyStatus      string                     `json:"policy_status,omitempty"`
	PersonalAvailable bool                       `json:"personal_available,omitempty"`
	Personal          []pluginRecord             `json:"personal,omitempty"`
	Inventory         map[string]pluginInventory `json:"inventory,omitempty"`
	Installed         []pluginRecord             `json:"installed"`
	Preview           *pluginbundle.Bundle       `json:"preview,omitempty"`
}

var pluginKey = regexp.MustCompile(`^[a-f0-9]{64}$`)

func (w skillWorkspace) pluginDir() string { return filepath.Join(w.config, ".plugin-packages") }
func (w skillWorkspace) pluginIndex() (pluginIndex, error) {
	idx := pluginIndex{}
	if err := refuseSymlinkComponents(w.config, filepath.Join(w.pluginDir(), "index.json")); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(w.pluginDir(), "index.json"))
	if os.IsNotExist(err) {
		return idx, nil
	}
	if err != nil || json.Unmarshal(raw, &idx) != nil || idx == nil {
		return nil, errors.New("cannot read the project plugin index")
	}
	return idx, nil
}
func (w skillWorkspace) pluginBlob(key string) ([]byte, error) {
	if !pluginKey.MatchString(key) {
		return nil, errors.New("invalid plugin content key")
	}
	name := filepath.Join(w.pluginDir(), key)
	if err := refuseSymlinkComponents(w.config, name); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(name)
	if os.IsNotExist(err) {
		return nil, os.ErrNotExist
	}
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != key {
		return nil, errors.New("plugin content changed or missing; inspect the source again")
	}
	return raw, nil
}

func (w skillWorkspace) writePluginFile(name string, data []byte) error {
	if name != "index.json" && !pluginKey.MatchString(name) {
		return errors.New("invalid release file")
	}
	dir := w.pluginDir()
	if err := refuseSymlinkComponents(w.config, dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if name != "index.json" {
		// Publish a new blob without ever replacing an edited or orphaned file.
		return os.Link(f.Name(), filepath.Join(dir, name))
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}

func (idx pluginIndex) keys() map[string]bool {
	out := map[string]bool{}
	for _, p := range idx {
		for _, r := range []*pluginbundle.Release{&p.Current, p.Previous} {
			if r != nil {
				for _, s := range r.Skills {
					out[s.Hash] = true
					out[s.GuideHash] = true
				}
			}
		}
	}
	return out
}

func (w skillWorkspace) pluginAliases(idx pluginIndex, b *pluginbundle.Bundle) error {
	used := map[string]bool{"review": true, "discuss": true, "help": true, "compact": true, "limits": true, "fork": true, "theme": true, "btw": true}
	for id, p := range idx {
		if id != b.ID {
			for _, s := range p.Current.Skills {
				used[strings.ToLower(s.Alias)] = true
			}
		}
	}
	for _, base := range []string{w.dir, w.native} {
		if base == "" {
			continue
		}
		for _, root := range workspaceSkillRoots {
			dir := filepath.Join(base, root)
			if refuseSymlinkComponents(base, dir) != nil {
				continue
			}
			entries, err := os.ReadDir(dir)
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			for _, e := range entries {
				used[strings.ToLower(e.Name())] = true
			}
		}
	}
	for i, s := range b.Skills {
		alias := s.Name
		for _, old := range idx[b.ID].Current.Skills {
			if old.Name == s.Name {
				alias = old.Alias
			}
		}
		if used[strings.ToLower(alias)] {
			alias = "p-" + b.ID[:8] + "-" + s.Name
		}
		if used[strings.ToLower(alias)] {
			return fmt.Errorf("skill name %s is already taken; rename the local copy first", alias)
		}
		used[strings.ToLower(alias)] = true
		b.Skills[i].Alias = alias
	}
	return nil
}

func (w skillWorkspace) changePlugin(req pluginbundle.Request, b pluginbundle.Bundle, policy managedPluginPolicy) (pluginResult, error) {
	var out pluginResult
	idx, err := w.pluginIndex()
	if err != nil {
		return out, err
	}
	return w.changeIndexedPlugin(idx, req, b, policy)
}

func (w skillWorkspace) changeIndexedPlugin(idx pluginIndex, req pluginbundle.Request, b pluginbundle.Bundle, policy managedPluginPolicy) (pluginResult, error) {
	var out pluginResult
	id := req.ID
	if req.Action == "inspect" || req.Action == "install" {
		if len(b.Choices) > 0 {
			if req.Action != "inspect" {
				return out, errors.New("choose a plugin to inspect first")
			}
			out.Preview = &b
			return out, nil
		}
		if !pluginKey.MatchString(b.ID) || id != "" && id != b.ID {
			return out, errors.New("the source does not match this plugin")
		}
		id = b.ID
		if err := w.pluginAliases(idx, &b); err != nil {
			return out, err
		}
		// Bind confirmation to the folder names shown, including conflict aliases.
		data, _ := json.Marshal(b.Release)
		if req.Scope == "personal" {
			data = append([]byte("personal\x00"), data...)
		}
		if req.CatalogBinding != "" {
			data = append([]byte(req.CatalogBinding+"\x00"), data...)
		}
		b.Digest = fmt.Sprintf("%x", sha256.Sum256(data))
	}
	old, exists := idx[id]
	if strings.HasPrefix(old.Current.Source, "company-plugin:") && (req.Action == "inspect" || req.Action == "install" || req.Action == "rollback") && (old.CatalogBinding != req.CatalogBinding || old.Current.Source != req.Source) {
		return out, errors.New("use the original company account for this plugin")
	}
	if w.hideCatalog && strings.HasPrefix(old.Current.Source, "company-plugin:") {
		return out, errors.New("plugin unavailable")
	}
	if old.Archived && req.Action != "remove" {
		return out, errors.New("this is an inactive local copy; remove it before reinstalling")
	}
	before := idx.keys()
	var staged []string
	committed := false
	defer func() {
		if !committed {
			for _, key := range staged {
				_ = os.Remove(filepath.Join(w.pluginDir(), key))
			}
		}
	}()
	switch req.Action {
	case "list":
	case "inspect":
		out.Preview = &b
	case "install", "rollback", "remove", "hide", "show", "keep":
		if req.Base != old.Current.Digest || (!exists && req.Action != "install") {
			return out, errors.New("installed version changed; refresh before continuing")
		}
		switch req.Action {
		case "install":
			if req.Digest != b.Digest {
				return out, errors.New("package changed after preview; inspect it again")
			}
			chosen := map[string]bool{}
			for _, name := range req.Selected {
				chosen[name] = true
			}
			next := b.Release
			next.Skills = nil
			for _, s := range b.Skills {
				if chosen[s.Name] {
					next.Skills = append(next.Skills, s)
				}
			}
			if len(next.Skills) == 0 || len(next.Skills) != len(chosen) {
				return out, errors.New("choose one or more listed skills")
			}
			data, _ := json.Marshal(next)
			next.Digest = fmt.Sprintf("%x", sha256.Sum256(data))
			if next.Digest == req.Base {
				return out, errors.New("already installed with this selection")
			}
			for _, s := range next.Skills {
				raw, err := json.Marshal(b.Files[s.Name])
				if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != s.Hash {
					return out, errors.New("invalid staged content")
				}
				for key, content := range map[string][]byte{s.Hash: raw, s.GuideHash: b.Files[s.Name]["SKILL.md"]} {
					if fmt.Sprintf("%x", sha256.Sum256(content)) != key {
						return out, errors.New("invalid staged file")
					}
					if err := w.writePluginFile(key, content); err != nil {
						if !os.IsExist(err) {
							return out, err
						}
						if _, err := w.pluginBlob(key); err != nil {
							return out, err
						}
						continue
					}
					staged = append(staged, key)
				}
			}
			record := pluginRecord{Current: next, CatalogBinding: req.CatalogBinding}
			if exists {
				record.Previous = &old.Current
			}
			idx[id] = record
		case "rollback":
			if old.Previous == nil {
				return out, errors.New("no previous release")
			}
			if strings.HasPrefix(old.Current.Source, "company-plugin:") && (req.Digest != old.Previous.Digest || old.Previous.Source != old.Current.Source) {
				return out, errors.New("previous release changed; refresh before continuing")
			}
			for _, s := range old.Previous.Skills {
				if _, err := w.pluginBlob(s.GuideHash); err != nil {
					return out, err
				}
				if _, err := w.pluginBlob(s.Hash); err != nil {
					return out, err
				}
				if len(w.locations(s.Alias)) != 0 {
					return out, fmt.Errorf("a local skill now uses %s", s.Alias)
				}
				for other, p := range idx {
					if other != id {
						for _, v := range p.Current.Skills {
							if v.Alias == s.Alias {
								return out, fmt.Errorf("another plugin uses %s", s.Alias)
							}
						}
					}
				}
			}
			idx[id] = pluginRecord{Current: *old.Previous, Previous: &old.Current, CatalogBinding: old.CatalogBinding}
		case "keep":
			if w.crew == nil || !w.crew.Local || !strings.HasPrefix(req.Source, "company-plugin:") || req.Source != old.Current.Source || !pluginKey.MatchString(req.CatalogBinding) || req.CatalogBinding != old.CatalogBinding || policy.Required[id] != "" {
				return out, errors.New("cannot save a local copy under this policy or account")
			}
			// Preserve both releases and all blobs, but never reactivate either.
			old.Activation = ""
			old.Archived = true
			old.CatalogBinding = ""
			idx[id] = old
		case "hide", "show":
			if req.Scope != "personal" || w.crew == nil || w.crew.ID == "" {
				return out, errors.New("choose a personal plugin in your own project")
			}
			if old.HiddenIn == nil {
				old.HiddenIn = map[string]bool{}
			}
			key := visibilityKey(w.crew.ID)
			if req.Action == "hide" {
				old.HiddenIn[key] = true
			} else {
				delete(old.HiddenIn, key)
			}
		case "remove":
			delete(idx, id)
		}
		if req.Action != "remove" && req.Action != "keep" {
			record := idx[id]
			if req.Action == "hide" || req.Action == "show" {
				if record.VisibilityRevision == nil {
					record.VisibilityRevision = map[string]string{}
				}
				record.VisibilityRevision[visibilityKey(w.crew.ID)] = rand.Text()
			} else {
				record.Activation = rand.Text()
			}
			record.HiddenIn = old.HiddenIn
			idx[id] = record
		}
		if req.Scope != "personal" && policy.Required[id] != "" && idx[id].Current.Digest != policy.Required[id] {
			log.Printf("[PLUGINS] event=refused project=%q package=%s reason=required_project_pin action=%s", policy.Project, id, req.Action)
			return out, errors.New("this managed project requires a specific plugin release and selection")
		}
		if err := idx.validateGuidePins(req.Scope); err != nil {
			log.Printf("[PLUGINS] event=refused package=%s reason=invalid_guide_pins action=%s", id, req.Action)
			return out, err
		}
		data, err := json.Marshal(idx)
		if err != nil {
			return out, err
		}
		if err := w.writePluginFile("index.json", data); err != nil {
			return out, err
		}
		committed = true
		retained := idx.keys()
		for key := range before {
			if !retained[key] && pluginKey.MatchString(key) {
				// Retry one transient unlink failure before releasing the index lock.
				// Recheck content on both attempts; never sweep unrelated files.
				for attempt := 1; attempt <= 2; attempt++ {
					if _, err := w.pluginBlob(key); err != nil {
						if !os.IsNotExist(err) {
							out.CleanupIncomplete = true
							log.Printf("[PLUGINS] event=cleanup reason=changed_or_unreadable hash=%s", key)
						}
						break
					}
					if err := os.Remove(filepath.Join(w.pluginDir(), key)); err == nil || os.IsNotExist(err) {
						break
					}
					log.Printf("[PLUGINS] event=cleanup reason=remove_failed hash=%s attempt=%d", key, attempt)
					if attempt == 2 {
						out.CleanupIncomplete = true
					}
				}
			}
		}
	default:
		return out, errors.New("unknown plugin action")
	}
	blocked := policy.blocked(idx, req.Scope == "personal")
	if len(policy.Required) > 0 && req.Scope != "personal" && !w.hideCatalog {
		out.PolicyStatus = "pins_matched"
		if len(blocked) > 0 {
			out.PolicyStatus = "project_pins_needed"
		}
	}
	// Only explicit management requests inspect guides. Ordinary catalog listings
	// and chat startup do not rescan roots or read any package blobs.
	if req.IncludeInventory && len(idx) > 0 {
		local := w.localSkillNames()
		out.Inventory = make(map[string]pluginInventory, len(idx))
		for id, p := range idx {
			if w.hideCatalog && strings.HasPrefix(p.Current.Source, "company-plugin:") {
				continue
			}
			v := pluginInventory{Scope: "project", Digest: p.Current.Digest, Guides: map[string]string{}}
			for _, skill := range p.Current.Skills {
				if blocked[id] || p.Archived {
					v.Guides[skill.Alias] = "policy_blocked"
					continue
				}
				_, status := w.pluginGuide(local, skill)
				v.Guides[skill.Alias] = status
				if status != "available" {
					log.Printf("[PLUGINS] event=guide_unavailable package=%s digest=%s alias=%q reason=%s", id, p.Current.Digest, skill.Alias, status)
				}
			}
			out.Inventory[id] = v
		}
	}
	out.Installed = []pluginRecord{}
	for id, p := range idx {
		p.PolicyBlocked = blocked[id] || p.Archived
		if w.hideCatalog && strings.HasPrefix(p.Current.Source, "company-plugin:") {
			continue
		}
		if req.Scope == "personal" && w.crew != nil {
			key := visibilityKey(w.crew.ID)
			p.Hidden = p.HiddenIn[key]
			if revision := p.VisibilityRevision[key]; revision != "" && p.Activation != "" {
				p.Activation += ":" + revision
			}
		}
		p.HiddenIn = nil
		p.VisibilityRevision = nil
		out.Installed = append(out.Installed, p)
	}
	sort.Slice(out.Installed, func(i, j int) bool { return out.Installed[i].Current.ID < out.Installed[j].Current.ID })
	return out, nil
}

func handlePluginPackages(c *gin.Context) {
	var req struct {
		WorkspacePath string `json:"workspace_path"`
		pluginbundle.Request
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 24<<20)
	if c.ShouldBindJSON(&req) != nil || !strings.HasPrefix(req.WorkspacePath, "Crew/") {
		c.JSON(400, gin.H{"error": "choose a project and a valid package"})
		return
	}
	w, err := skillWorkspaceRoots(viper.GetString("docs-dir"), req.WorkspacePath)
	if err != nil {
		c.JSON(400, gin.H{"error": "project unavailable"})
		return
	}
	if (req.Scope == "personal") != strings.HasPrefix(req.Action, "personal:") ||
		(req.Scope == "default") != strings.HasPrefix(req.Action, "default:") {
		c.JSON(400, gin.H{"error": "invalid plugin scope"})
		return
	}
	if req.Scope == "personal" || req.Scope == "default" {
		req.Action = strings.TrimPrefix(req.Action, req.Scope+":")
	}
	// An older workspace must reject this action rather than silently
	// treating an organization bundle as an unrestricted ZIP.
	if strings.HasPrefix(req.Source, "company-plugin:") {
		if !strings.HasPrefix(req.Action, "catalog:") || !w.catalogReader(c) {
			c.JSON(400, gin.H{"error": "catalog-aware workspace required"})
			return
		}
		req.Action = strings.TrimPrefix(req.Action, "catalog:")
	}
	var b pluginbundle.Bundle
	if req.Action == "inspect" || req.Action == "install" {
		b, err = pluginbundle.Inspect(c.Request.Context(), req.Request)
		if err != nil {
			c.JSON(400, gin.H{"error": err.Error()})
			return
		}
	}
	workspaceSkillsMu.Lock()
	result, err := w.managePackages(c.GetHeader("X-Plugin-Actor"), req.Request, b)
	workspaceSkillsMu.Unlock()
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, result)
}

func (w skillWorkspace) pluginFiles(s pluginbundle.Skill) (map[string][]byte, error) {
	raw, err := w.pluginBlob(s.Hash)
	if err != nil {
		return nil, err
	}
	var files map[string][]byte
	if json.Unmarshal(raw, &files) != nil {
		return nil, errors.New("invalid skill files")
	}
	return files, nil
}

// Validate the proposed index before its atomic replacement. Installing a
// dependent never installs another package or grants any runtime authority.
func (idx pluginIndex) validateGuidePins(scope string) error {
	visiting := map[string]bool{}
	depths := map[string]int{}
	var visit func(string, int) (int, error)
	visit = func(id string, level int) (int, error) {
		if visiting[id] || level > 8 {
			return 0, errors.New("cyclic or too deeply nested project guide pins")
		}
		if d, ok := depths[id]; ok {
			return d, nil
		}
		visiting[id] = true
		depth := 0
		for child, digest := range idx[id].Current.GuidePins {
			if scope == "personal" {
				return 0, errors.New("guide pins require a project installation")
			}
			record, ok := idx[child]
			if !ok || record.Archived || !pluginKey.MatchString(child) || !pluginKey.MatchString(digest) || record.Current.Digest != digest {
				return 0, fmt.Errorf("plugin %s needs project guide %s at its reviewed digest; install the exact guide first or remove the dependent before changing it", id, child)
			}
			r := record.Current
			if r.ID != child || r.ComponentDigest != "" || len(r.Unavailable) > 0 || len(r.Skills) == 0 {
				return 0, errors.New("only installed guide-only releases can satisfy pins")
			}
			for _, skill := range r.Skills {
				if skill.Setup || len(skill.Scripts) > 0 {
					return 0, errors.New("pinned guides cannot require scripts or setup")
				}
			}
			d, err := visit(child, level+1)
			if err != nil {
				return 0, err
			}
			depth = max(depth, d+1)
			if depth > 8 {
				return 0, errors.New("too many nested project guide pins")
			}
		}
		delete(visiting, id)
		depths[id] = depth
		return depth, nil
	}
	for id, p := range idx {
		if len(p.Current.GuidePins) > 0 {
			if _, err := visit(id, 0); err != nil {
				return err
			}
		}
	}
	return nil
}
