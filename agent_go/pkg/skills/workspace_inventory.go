package skills

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productpolicy"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/wsauth"
	"github.com/manishiitg/coding-agent-loop/workspace/pluginbundle"
)

var WorkspaceSkillDirectories = []string{"skills", ".skills", ".agents/skills", ".claude/skills", ".cursor/skills", ".codex/skills", ".gemini/skills", ".pi/skills"}

func workspaceSkillOperation(ctx context.Context, workspaceAPIURL, operation, workspacePath, name string, result interface{}) error {
	if strings.TrimSpace(workspacePath) == "" {
		return fmt.Errorf("choose a workspace to manage skills")
	}
	if name != "" {
		if _, err := ValidateSkillName(name); err != nil {
			return err
		}
	}
	return workspaceSkillCall(ctx, workspaceAPIURL, operation, map[string]any{"workspace_path": workspacePath, "name": name}, result)
}

type pluginActorKey struct{}
type catalogCheckKey struct{}
type catalogCheck func(source, version, binding string) bool

// The callback is scoped to one read. A missing check is never a grant.
func WithCatalogCheck(ctx context.Context, check func(string, string, string) bool) context.Context {
	return context.WithValue(ctx, catalogCheckKey{}, catalogCheck(check))
}
func catalogAllowed(ctx context.Context, source, version, binding string) bool {
	if source == "" && version == "" && binding == "" {
		return true
	}
	check, _ := ctx.Value(catalogCheckKey{}).(catalogCheck)
	return check != nil && source != "" && version != "" && check(source, version, binding)
}

func WithPluginActor(ctx context.Context, actor string) context.Context {
	return context.WithValue(ctx, pluginActorKey{}, actor)
}

func workspaceSkillCall(ctx context.Context, workspaceAPIURL, operation string, request any, result interface{}) error {
	payload, err := json.Marshal(request)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(workspaceAPIURL, "/")+"/api/skills/workspace/"+operation, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	wsauth.SetHeader(req)
	if actor, _ := ctx.Value(pluginActorKey{}).(string); actor != "" && (operation == "list" || operation == "files" || operation == "plugins") {
		req.Header.Set("X-Plugin-Actor", actor)
		if ctx.Value(catalogCheckKey{}) != nil {
			req.Header.Set("X-Plugin-Catalog-Check", "1")
		}
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var failure struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&failure)
		return fmt.Errorf("workspace skills: %s (status %d)", failure.Error, resp.StatusCode)
	}
	if operation == "files" && !catalogAllowed(ctx, resp.Header.Get("X-Plugin-Catalog-Source"), resp.Header.Get("X-Plugin-Catalog-Version"), resp.Header.Get("X-Plugin-Catalog-Binding")) {
		return fmt.Errorf("plugin access unavailable")
	}
	if result != nil {
		return json.NewDecoder(resp.Body).Decode(result)
	}
	return nil
}

// SkillPackageIn reads all of a workspace skill's files, SKILL.md included.
func SkillPackageIn(ctx context.Context, workspaceAPIURL, workspacePath, name string) (map[string][]byte, error) {
	if _, err := ValidateSkillName(name); err != nil {
		return nil, err
	}
	var result struct {
		Files []struct {
			RelPath string
			Content []byte
		} `json:"files"`
	}
	if err := workspaceSkillCall(ctx, workspaceAPIURL, "files", map[string]any{"workspace_path": workspacePath, "name": name, "guide": true}, &result); err != nil {
		return nil, err
	}
	files := make(map[string][]byte, len(result.Files))
	for _, f := range result.Files {
		files[f.RelPath] = f.Content
	}
	return files, nil
}

// SetSkillSourceIn records where a workspace skill's files come from, with how they are now; nil forgets it.
func SetSkillSourceIn(ctx context.Context, workspaceAPIURL, workspacePath, name string, source map[string]any) error {
	if _, err := ValidateSkillName(name); err != nil {
		return err
	}
	return workspaceSkillCall(ctx, workspaceAPIURL, "source", map[string]any{"workspace_path": workspacePath, "name": name, "source": source}, nil)
}

type WorkspaceInventory struct {
	Skills []Skill             `json:"skills"`
	Usage  map[string][]string `json:"usage"`
}

// Custom means extra files in the workspace, not proof that the person
// installed them. Old provider projections alone do not establish provenance.
func (s Skill) IsCustomWorkspaceSkill(workspacePath string) bool {
	if s.SourceType == "plugin" || s.Managed || s.FileManaged || s.FilePath == "" || s.FilePath == "Platform" {
		return false
	}
	if s.Source != "" || s.SourceURL != "" || s.BrainSource != "" {
		return true
	}
	path := strings.TrimPrefix(s.FilePath, strings.TrimRight(workspacePath, "/")+"/")
	return strings.HasPrefix(path, "skills/") || strings.HasPrefix(path, ".skills/")
}

func DiscoverSkillsIn(workspaceAPIURL, workspacePath string) (*WorkspaceInventory, error) {
	return DiscoverSkillsFor(context.Background(), workspaceAPIURL, workspacePath)
}

func DiscoverSkillsFor(ctx context.Context, workspaceAPIURL, workspacePath string) (*WorkspaceInventory, error) {
	return discoverSkillDocuments(ctx, workspaceAPIURL, workspacePath, "")
}
func discoverSkillDocuments(ctx context.Context, workspaceAPIURL, workspacePath, only string) (*WorkspaceInventory, error) {
	var raw struct {
		Documents []struct {
			CatalogSource  string   `json:"catalog_source"`
			CatalogBinding string   `json:"catalog_binding"`
			CatalogVersion string   `json:"catalog_version"`
			Name           string   `json:"folder_name"`
			FilePath       string   `json:"file_path"`
			Document       string   `json:"document"`
			Managed        bool     `json:"managed"`
			UsedBy         []string `json:"used_by"`
			BrainSource    string   `json:"brain_source"`
			BrainEdited    bool     `json:"brain_edited"`
			Source         string   `json:"source"`
			SourceType     string   `json:"source_type"`
		} `json:"documents"`
		Usage map[string][]string `json:"usage"`
	}
	if err := workspaceSkillOperation(ctx, workspaceAPIURL, "list", workspacePath, only, &raw); err != nil {
		return nil, err
	}
	result := &WorkspaceInventory{Skills: []Skill{}, Usage: raw.Usage}
	for _, doc := range raw.Documents {
		if only != "" && doc.Name != only {
			continue
		} // Older workspaces return the whole inventory.
		if !catalogAllowed(ctx, doc.CatalogSource, doc.CatalogVersion, doc.CatalogBinding) {
			delete(result.Usage, doc.Name)
			continue
		}
		if !(productpolicy.Selection{}).AllowsSkill(doc.Name) {
			delete(result.Usage, doc.Name)
			continue
		}
		if doc.Managed || IsBuiltinSkillIn(workspacePath, doc.Name) {
			doc.Document = (productpolicy.Selection{}).Text(doc.Document)
		}
		parsed, err := ParseSkillFromContent(doc.Document, doc.Name, doc.FilePath)
		if err != nil {
			// A malformed installed file is still part of the inventory. Show
			// the failure rather than silently losing it from the Skills panel.
			parsed = &Skill{Frontmatter: SkillFrontmatter{Name: doc.Name}, FolderName: doc.Name, FilePath: doc.FilePath, Content: doc.Document, ValidationError: err.Error()}
		}
		// Ownership comes from the workspace's managed-file marker. An
		// imported file may share a name with a registered product procedure;
		// that does not make this physical copy a platform-managed file.
		if doc.SourceType == "plugin" {
			parsed.CatalogSource, parsed.CatalogVersion, parsed.CatalogGuide = doc.CatalogSource, doc.CatalogVersion, parsed.Frontmatter.Name
			parsed.Frontmatter.Name = doc.Name
		}
		parsed.Managed = doc.Managed
		parsed.FileManaged, parsed.Builtin = doc.Managed, IsBuiltinSkillIn(workspacePath, doc.Name)
		parsed.UsedBy = doc.UsedBy
		parsed.BrainSource, parsed.BrainEdited = doc.BrainSource, doc.BrainEdited
		parsed.Source, parsed.SourceType = doc.Source, doc.SourceType
		result.Skills = append(result.Skills, *parsed)
	}
	for name, usedBy := range raw.Usage {
		if !(productpolicy.Selection{}).AllowsSkill(name) {
			delete(result.Usage, name)
			continue
		}
		builtin := (productpolicy.Selection{}).Skill(builtinAttachableSkillIn(workspacePath, name))
		if builtin == nil {
			continue
		}
		found := false
		for _, installed := range result.Skills {
			if installed.FolderName == name {
				found = true
				break
			}
		}
		if !found {
			result.Skills = append(result.Skills, Skill{Frontmatter: SkillFrontmatter{Name: builtin.Name, Description: builtin.Description}, FolderName: name, Content: builtin.Content, FilePath: "Platform", Managed: true, Builtin: true, UsedBy: usedBy})
		}
	}

	return result, nil
}
func UninstallSkillIn(ctx context.Context, workspaceAPIURL, workspacePath, name string) error {
	if _, err := ValidateSkillName(name); err != nil {
		return err
	}
	if IsBuiltinSkillIn(workspacePath, name) {
		return fmt.Errorf("this skill is managed by the platform")
	}
	return workspaceSkillOperation(ctx, workspaceAPIURL, "delete", workspacePath, name, nil)
}

func InstallSkillFilesIn(workspaceAPIURL, workspacePath, name string, files map[string][]byte) error {
	if strings.TrimSpace(workspacePath) == "" {
		return fmt.Errorf("choose a workspace before importing skills")
	}
	if _, err := ValidateSkillName(name); err != nil {
		return err
	}
	if IsBuiltinSkillIn(workspacePath, name) {
		return fmt.Errorf("this skill is managed by the platform")
	}
	payload, err := json.Marshal(map[string]interface{}{"workspace_path": workspacePath, "name": name, "files": files})
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, strings.TrimRight(workspaceAPIURL, "/")+"/api/skills/workspace/import", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	wsauth.SetHeader(req)
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		var failure struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&failure)
		return fmt.Errorf("import failed: %s", failure.Error)
	}
	return nil
}

// WorkspaceSkillDigest tracks selected project files, including references and
// scripts, so a retained coding chat picks up edits on its next turn. Built-in
// platform procedures do not become project-owned through a same-name file.
// ActiveProjectSkillNames returns the sorted folder names of every valid,
// non-builtin, non-managed skill present in the workspace's skills/ folder.
// Installed/present in skills/ = active (no separate manual select step required).
func ActiveProjectSkillNames(inventory *WorkspaceInventory) []string {
	if inventory == nil || len(inventory.Skills) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(inventory.Skills))
	out := make([]string, 0, len(inventory.Skills))
	for _, sk := range inventory.Skills {
		if sk.Builtin || sk.Managed || sk.ValidationError != "" {
			continue
		}
		name := strings.TrimSpace(sk.FolderName)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func WorkspaceSkillDigest(workspaceAPIURL, workspacePath string, names []string) (string, error) {
	started := time.Now()
	defer func() {
		log.Printf("[SKILL_REVISION] workspace=%q selected=%d duration_ms=%d", workspacePath, len(names), time.Since(started).Milliseconds())
	}()
	inventory, err := DiscoverSkillsIn(workspaceAPIURL, workspacePath)
	if err != nil {
		return "", err
	}
	return WorkspaceSkillDigestFromInventory(workspaceAPIURL, workspacePath, inventory, names), nil
}

// WorkspaceSkillDigestFromInventory computes the skill files digest using an already-fetched
// WorkspaceInventory so callers do not repeat DiscoverSkillsIn on the same turn.
func WorkspaceSkillDigestFromInventory(workspaceAPIURL, workspacePath string, inventory *WorkspaceInventory, names []string) string {
	selected := append([]string(nil), names...)
	sort.Strings(selected)
	h := sha256.New()
	encoder := json.NewEncoder(h)
	for _, name := range selected {
		if IsBuiltinSkillIn(workspacePath, name) {
			continue
		}
		var document struct {
			Name        string
			Frontmatter SkillFrontmatter
			Content     string
		}
		document.Name = name
		var pluginPath string
		if inventory != nil {
			for _, item := range inventory.Skills {
				if item.FolderName == name {
					document.Content, document.Frontmatter = item.Content, item.Frontmatter
					if item.SourceType == "plugin" {
						pluginPath = item.FilePath
					}
					break
				}
			}
		}
		_ = encoder.Encode(document)
		// Virtual paths include the release digest covering every supporting file.
		if pluginPath != "" {
			_ = encoder.Encode(pluginPath)
			continue
		}
		files := loadSkillSupportingFilesIn(workspaceAPIURL, workspacePath, name)
		sort.Slice(files, func(i, j int) bool { return files[i].RelPath < files[j].RelPath })
		for _, file := range files {
			_ = encoder.Encode(file)
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// PluginRequest uses the same authenticated workspace transport as skill discovery.
func PluginRequest(ctx context.Context, workspaceAPIURL, root string, input pluginbundle.Request) (map[string]any, error) {
	if strings.HasPrefix(input.Source, "company-plugin:") {
		input.Action = "catalog:" + input.Action
	}
	if input.Scope == "personal" || input.Scope == "default" {
		input.Action = input.Scope + ":" + input.Action
	}
	var result map[string]any
	err := workspaceSkillCall(ctx, workspaceAPIURL, "plugins", struct {
		WorkspacePath string `json:"workspace_path"`
		pluginbundle.Request
	}{root, input}, &result)
	return result, err
}
