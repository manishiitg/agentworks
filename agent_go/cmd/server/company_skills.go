package server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
)

const (
	externalCompanySkillsTool = "company_skills"
	companySkillSourcePrefix  = "company:"
	legacyBrainSkillPrefix    = "brain:"
	companySkillMarkerFile    = ".company-skill-source.json"
)

var (
	companySkillsMu          sync.Mutex
	companySkillsCachedRoot  string
	companySkillsCachedStore *companyskills.Store
)

func companySkillsRoot() string {
	return filepath.Join(mcpagentTokensRoot(), platformMCPTokenUserID, "company-skills")
}

// companySkillsStore returns the standalone Company Skills store, running a non-destructive
// one-time import of any existing Brain/Skills/* packages on first open for a root.
func companySkillsStore() (*companyskills.Store, error) {
	root := companySkillsRoot()
	companySkillsMu.Lock()
	defer companySkillsMu.Unlock()
	if companySkillsCachedStore != nil && companySkillsCachedRoot == root {
		return companySkillsCachedStore, nil
	}
	store, err := companyskills.New(root)
	if err != nil {
		return nil, err
	}
	// Non-destructive one-time import from legacy Brain/Skills/ folder if present.
	if cfg, cfgErr := knowledgebaseConfig(); cfgErr == nil && cfg.LiveRoot != "" {
		if n, impErr := store.ImportFromBrainSkillsDir(cfg.LiveRoot); impErr != nil {
			log.Printf("[COMPANY_SKILLS] event=import_from_brain_failed err=%v", impErr)
		} else if n > 0 {
			log.Printf("[COMPANY_SKILLS] event=import_from_brain_complete count=%d", n)
		}
	}
	companySkillsCachedRoot = root
	companySkillsCachedStore = store
	return store, nil
}

// companySkillSlug extracts a slug from "company:<slug>" or legacy "brain:<folder>" sources.
func companySkillSlug(source string) (string, bool) {
	s := strings.TrimSpace(source)
	switch {
	case strings.HasPrefix(s, companySkillSourcePrefix):
		return companyskills.NormalizeSlug(strings.TrimPrefix(s, companySkillSourcePrefix)), true
	case strings.HasPrefix(s, legacyBrainSkillPrefix):
		return companyskills.NormalizeSlug(strings.TrimPrefix(s, legacyBrainSkillPrefix)), true
	default:
		return "", false
	}
}

// installCompanySkill copies one Company skill into a workspace's skills/ folder.
func installCompanySkill(ctx context.Context, workspaceAPIURL, workspacePath, slug, productID string) (string, error) {
	if slug == "" {
		return "", fmt.Errorf("name the company skill slug, for example company:release-notes")
	}
	store, err := companySkillsStore()
	if err != nil {
		return "", fmt.Errorf("open company skills store: %w", err)
	}
	pkg, err := store.Get(slug)
	if err != nil {
		return "", fmt.Errorf("read company skill %s: %w", slug, err)
	}
	files := map[string][]byte{}
	for _, f := range pkg.Files {
		if f.ContentBase64 != "" {
			data, err := base64.StdEncoding.DecodeString(f.ContentBase64)
			if err != nil {
				return "", fmt.Errorf("company skill file %s is not valid base64", f.Path)
			}
			files[f.Path] = data
		} else {
			files[f.Path] = []byte(f.Content)
		}
	}
	if edited, err := installedCompanySkillEdited(workspaceAPIURL, workspacePath, pkg.Slug); err == nil && edited {
		return "", fmt.Errorf("the installed copy of %s was edited in this workspace, so installing company:%s again would overwrite those edits; uninstall_skill %s first if you want the company version", pkg.Slug, pkg.Slug, pkg.Slug)
	}
	files[companySkillMarkerFile] = companySkillMarker(pkg.Slug, pkg.Version, files)
	if err := skills.InstallSkillFilesIn(workspaceAPIURL, workspacePath, pkg.Slug, files); err != nil {
		return "", fmt.Errorf("install company skill %s: %w", pkg.Slug, err)
	}
	return fmt.Sprintf("Installed company skill **%s** (version %s, %d files) into this workspace's skills/ folder as `%s`. Re-install it to take a newer version. %s", pkg.Slug, shortSkillVersion(pkg.Version), len(pkg.Files), pkg.Slug, skillSelectionHintForContext(ctx, productID, "It")), nil
}

// companySkillSearch lists company skills matching query for search_skills (independent of Brain access).
func companySkillSearch(ctx context.Context, query string) string {
	store, err := companySkillsStore()
	if err != nil {
		return ""
	}
	list, err := store.List(query)
	if err != nil || len(list) == 0 {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "## Company skills (%d)\n\nInstall with `install_skill` using source `company:<slug>`.\n\n", len(list))
	for _, s := range list {
		fmt.Fprintf(&sb, "- **%s** (company:%s) — %s\n", s.Name, s.Slug, s.Description)
	}
	return sb.String() + "\n"
}

func companySkillMarker(slug, version string, files map[string][]byte) []byte {
	sums := map[string]string{}
	for rel, data := range files {
		if rel == companySkillMarkerFile || rel == ".brain-source.json" {
			continue
		}
		sum := sha256.Sum256(data)
		sums[rel] = hex.EncodeToString(sum[:])
	}
	out, _ := json.Marshal(map[string]any{"slug": slug, "folder": "Skills/" + slug, "version": version, "files": sums})
	return out
}

func installedCompanySkillEdited(workspaceAPIURL, workspacePath, name string) (bool, error) {
	inventory, err := skills.DiscoverSkillsIn(workspaceAPIURL, workspacePath)
	if err != nil {
		return false, err
	}
	for _, skill := range inventory.Skills {
		if skill.FolderName == name && skill.BrainSource != "" {
			return skill.BrainEdited, nil
		}
	}
	return false, nil
}

type companySkillRecord struct {
	Slug    string `json:"slug"`
	Folder  string `json:"folder"`
	Version string `json:"version"`
}

func (r companySkillRecord) resolvedSlug() string {
	if r.Slug != "" {
		return r.Slug
	}
	if r.Folder != "" {
		return companyskills.NormalizeSlug(path.Base(r.Folder))
	}
	return ""
}

func companySkillCurrentVersions(ctx context.Context, installed []skills.Skill) map[string]string {
	hasCompany := false
	for _, skill := range installed {
		hasCompany = hasCompany || skill.BrainSource != ""
	}
	if !hasCompany {
		return nil
	}
	store, err := companySkillsStore()
	if err != nil {
		return nil
	}
	list, err := store.List("")
	if err != nil {
		return nil
	}
	versions := make(map[string]string, len(list))
	for _, item := range list {
		versions[item.Slug] = item.Version
	}
	return versions
}

func companySkillUpdateNote(skill skills.Skill, current map[string]string) string {
	if skill.BrainSource == "" {
		return ""
	}
	var rec companySkillRecord
	if json.Unmarshal([]byte(skill.BrainSource), &rec) != nil {
		return ""
	}
	slug := rec.resolvedSlug()
	if slug == "" {
		return ""
	}
	note := fmt.Sprintf(" [Company skill company:%s, installed %s", slug, shortSkillVersion(rec.Version))
	switch latest, known := current[slug]; {
	case current == nil:
	case !known:
		note += "; no longer in Company skills"
	case latest != rec.Version:
		note += fmt.Sprintf("; UPDATE AVAILABLE (company has %s): install_skill source company:%s", shortSkillVersion(latest), slug)
	default:
		note += "; up to date"
	}
	if skill.BrainEdited {
		note += "; edited in this workspace, so an update needs uninstall_skill first"
	}
	return note + "]"
}

func shortSkillVersion(v string) string {
	v = strings.TrimPrefix(v, "v_")
	if len(v) > 8 {
		return v[:8]
	}
	return v
}

// externalCompanySkillsDefinition registers the standalone company_skills tool in the external MCP catalog.
func externalCompanySkillsDefinition(add func(string, string, bool, bool, map[string]any, ...string)) {
	add(externalCompanySkillsTool, "Company skills registry (separate from Brain knowledge). action=list finds company skills; action=get returns one skill's files to install into a workspace; action=publish shares a skill package (SKILL.md plus optional references/, scripts/, assets/) company-wide (text-only skills: any signed-in user; skills with scripts: administrators only); action=delete removes a company skill.", true, false, map[string]any{
		"action": map[string]any{"type": "string", "enum": []any{"list", "get", "publish", "delete"}, "description": "Action to perform."},
		"slug":   externalString("Skill slug (required for get and delete; optional for publish, defaults to SKILL.md frontmatter name)."),
		"query":  externalString("Optional search query for list (matches slug, name, description)."),
		"files": map[string]any{
			"type":        "array",
			"minItems":    1,
			"maxItems":    companyskills.MaxSkillFiles,
			"description": "Skill files for publish (must include SKILL.md).",
			"items": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []any{"path"},
				"properties": map[string]any{
					"path":           externalString("Relative path inside the skill, for example SKILL.md, references/guide.md, or scripts/run.py."),
					"content":        externalString("UTF-8 text content."),
					"content_base64": externalString("Base64 bytes for a non-text file."),
				},
			},
		},
	}, "action")
}

func (api *StreamingAPI) externalCompanySkillsCall(w http.ResponseWriter, r *http.Request, args map[string]any) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		externalError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Authentication is required.")
		return
	}
	store, err := companySkillsStore()
	if err != nil {
		externalError(w, http.StatusInternalServerError, "STORAGE_UNAVAILABLE", err.Error())
		return
	}
	action := externalArg(args, "action")
	switch action {
	case "list":
		items, err := store.List(externalArg(args, "query"))
		if err != nil {
			writeCompanySkillsError(w, err)
			return
		}
		externalJSON(w, map[string]any{"skills": items})
	case "get":
		slug := externalArg(args, "slug")
		if slug == "" {
			slug = externalArg(args, "folder_path")
		}
		pkg, err := store.Get(slug)
		if err != nil {
			writeCompanySkillsError(w, err)
			return
		}
		externalJSON(w, pkg)
	case "publish":
		files, err := parseSkillFileInputs(args["files"])
		if err != nil {
			externalError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
			return
		}
		summary, err := store.Publish(claims.UserID, currentUserIsAdmin(r), externalArg(args, "slug"), files)
		if err != nil {
			writeCompanySkillsError(w, err)
			return
		}
		externalJSON(w, summary)
	case "delete":
		if err := store.Delete(claims.UserID, currentUserIsAdmin(r), externalArg(args, "slug")); err != nil {
			writeCompanySkillsError(w, err)
			return
		}
		externalJSON(w, map[string]any{"deleted": true, "slug": companyskills.NormalizeSlug(externalArg(args, "slug"))})
	default:
		externalError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Unknown company_skills action.")
	}
}

func parseSkillFileInputs(raw any) ([]companyskills.SkillFileInput, error) {
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, errors.New("files must be an array of skill file objects")
	}
	var out []companyskills.SkillFileInput
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, errors.New("files must be an array of skill file objects")
	}
	return out, nil
}

func writeCompanySkillsError(w http.ResponseWriter, err error) {
	var ce *companyskills.Error
	if errors.As(err, &ce) {
		status := http.StatusBadRequest
		switch ce.Code {
		case "UNAUTHENTICATED":
			status = http.StatusUnauthorized
		case "FORBIDDEN":
			status = http.StatusForbidden
		case "NOT_FOUND":
			status = http.StatusNotFound
		case "BUSY":
			status = http.StatusServiceUnavailable
		}
		externalError(w, status, ce.Code, ce.Message)
		return
	}
	externalError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
}

// HTTP routes for Company -> Skills UI (/api/company-skills)

func (api *StreamingAPI) handleListCompanySkills(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	store, err := companySkillsStore()
	if err != nil {
		writeCompanySkillsError(w, err)
		return
	}
	items, err := store.List(r.URL.Query().Get("query"))
	if err != nil {
		writeCompanySkillsError(w, err)
		return
	}
	isAdmin := currentUserIsAdmin(r)
	externalJSON(w, map[string]any{
		"skills":              items,
		"can_publish":         true,
		"can_publish_scripts": isAdmin,
	})
}

func (api *StreamingAPI) handleGetCompanySkill(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	store, err := companySkillsStore()
	if err != nil {
		writeCompanySkillsError(w, err)
		return
	}
	pkg, err := store.Get(mux.Vars(r)["slug"])
	if err != nil {
		writeCompanySkillsError(w, err)
		return
	}
	externalJSON(w, pkg)
}

func (api *StreamingAPI) handlePublishCompanySkill(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		externalError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Authentication is required.")
		return
	}
	var req struct {
		Slug  string                         `json:"slug"`
		Files []companyskills.SkillFileInput `json:"files"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<20)).Decode(&req); err != nil {
		externalError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Invalid JSON body.")
		return
	}
	store, err := companySkillsStore()
	if err != nil {
		writeCompanySkillsError(w, err)
		return
	}
	summary, err := store.Publish(claims.UserID, currentUserIsAdmin(r), req.Slug, req.Files)
	if err != nil {
		writeCompanySkillsError(w, err)
		return
	}
	externalJSON(w, summary)
}

func (api *StreamingAPI) handleDeleteCompanySkill(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		externalError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Authentication is required.")
		return
	}
	store, err := companySkillsStore()
	if err != nil {
		writeCompanySkillsError(w, err)
		return
	}
	slug := mux.Vars(r)["slug"]
	if err := store.Delete(claims.UserID, currentUserIsAdmin(r), slug); err != nil {
		writeCompanySkillsError(w, err)
		return
	}
	externalJSON(w, map[string]any{"deleted": true, "slug": companyskills.NormalizeSlug(slug)})
}
