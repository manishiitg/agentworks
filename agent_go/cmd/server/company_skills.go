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
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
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
	companySkillsSyncGen     sync.Map // "<workspacePath>\x00<userID>" -> workspaceCompanySkillSyncState
)

type workspaceCompanySkillSyncState struct {
	gen            uint64
	installedSlugs map[string]string // slug -> installed content hash (empty when workspace has no installed company skills)
}

func invalidateWorkspaceCompanySkillSync(workspacePath string) {
	prefix := strings.TrimSpace(workspacePath) + "\x00"
	if prefix == "\x00" {
		return
	}
	companySkillsSyncGen.Range(func(k, _ any) bool {
		if ks, ok := k.(string); ok && strings.HasPrefix(ks, prefix) {
			companySkillsSyncGen.Delete(k)
		}
		return true
	})
}

func extractInstalledCompanySkillVersions(inv *skills.WorkspaceInventory) map[string]string {
	if inv == nil {
		return nil
	}
	var out map[string]string
	for _, sk := range inv.Skills {
		if sk.BrainSource == "" {
			continue
		}
		var rec companySkillRecord
		if json.Unmarshal([]byte(sk.BrainSource), &rec) != nil {
			continue
		}
		slug := rec.resolvedSlug()
		if slug == "" {
			continue
		}
		if out == nil {
			out = make(map[string]string)
		}
		out[slug] = rec.Version
	}
	return out
}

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
	companySkillsCachedRoot = root
	store.OnTeamShare = func(before, after companyskills.SkillSummary) {
		signalSharedGuidance()
		recordTeamPluginShare(before, after)
	}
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

func companySkillActor(ctx context.Context, isAdminOverride ...bool) companyskills.Actor {
	actor, _ := companyCatalogActor(ctx, isAdminOverride...)
	return actor
}

// A failed membership lookup can narrow visibility. Never treat that
// partial view as proof of withdrawal.
func companyCatalogActor(ctx context.Context, isAdminOverride ...bool) (companyskills.Actor, bool) {
	claims := GetUserFromContext(ctx)
	if claims == nil {
		return companyskills.Actor{}, false
	}
	complete := true
	isAdmin := userAccessForClaims(claims).Admin
	if len(isAdminOverride) > 0 {
		isAdmin = isAdminOverride[0]
	}
	name := strings.TrimSpace(claims.Username)
	email := strings.TrimSpace(claims.Email)
	if name == "" || email == "" {
		if dir, err := loadUserDirectory(); err != nil || dir == nil {
			complete = email != ""
		} else {
			for _, u := range dir.Users {
				if u.ID == claims.UserID {
					if name == "" {
						name = strings.TrimSpace(u.Username)
					}
					if email == "" {
						email = strings.TrimSpace(u.Email)
					}
					break
				}
			}
		}
	}
	var teamIDs []string
	if !isAdmin {
		if store, err := companySkillsStore(); err == nil {
			if refs := store.ReferencedTeamIDs(); len(refs) > 0 {
				var resolved bool
				teamIDs, resolved = userTeamIDsForRefs(strings.TrimSpace(claims.UserID), refs)
				complete = complete && resolved
			}
		} else {
			complete = false
		}
	}
	return companyskills.Actor{
		UserID:  strings.TrimSpace(claims.UserID),
		Name:    name,
		Email:   email,
		IsAdmin: isAdmin,
		TeamIDs: teamIDs,
	}, complete
}

func userTeamIDsForRefs(userID string, refs []string) ([]string, bool) {
	if userID == "" || len(refs) == 0 {
		return nil, false
	}
	complete := true
	var out []string
	var unresolved []string

	companyByID := map[string]companyTeam{}
	companyByName := map[string]companyTeam{}
	if companyTeams, err := readCompanyTeams(); err == nil {
		for _, ct := range companyTeams {
			if id := strings.TrimSpace(ct.ID); id != "" {
				companyByID[id] = ct
			}
			if name := strings.ToLower(strings.TrimSpace(ct.Name)); name != "" {
				companyByName[name] = ct
			}
		}
	} else {
		complete = false
	}

	for _, ref := range refs {
		trimmed := strings.TrimSpace(ref)
		if ct, ok := companyByID[trimmed]; ok {
			if slices.Contains(ct.Members, userID) {
				out = append(out, ct.ID)
				if name := strings.TrimSpace(ct.Name); name != "" {
					out = append(out, name)
				}
			}
			continue
		}
		if ct, ok := companyByName[strings.ToLower(trimmed)]; ok {
			if slices.Contains(ct.Members, userID) {
				out = append(out, ct.ID)
				if name := strings.TrimSpace(ct.Name); name != "" {
					out = append(out, name)
				}
			}
			continue
		}
		// Legacy Crew team-folder compatibility for plugins already scoped to Crew project-team IDs.
		t, err := readCrewTeamRecord(ref)
		if err != nil {
			complete = complete && errors.Is(err, os.ErrNotExist)
			unresolved = append(unresolved, ref)
			continue
		}
		if !t.On {
			continue
		}
		member := t.OwnerID == userID
		if !member {
			for _, p := range t.People {
				if p.UserID == userID {
					member = true
					break
				}
			}
		}
		if member {
			out = append(out, t.ProjectID)
			if name := strings.TrimSpace(t.Name); name != "" {
				out = append(out, name)
			}
		}
	}
	if len(unresolved) > 0 {
		log.Printf("[COMPANY_SKILLS] event=team_lookup_fallback user=%s refs=%d unresolved=%d reason=unresolved_team_ref", userID, len(refs), len(unresolved))
		ids, ok := userTeamIDs(userID)
		return ids, complete && ok
	}
	return out, complete
}

func userTeamIDs(userID string) ([]string, bool) {
	if userID == "" {
		return nil, false
	}
	complete := true
	var out []string
	if companyTeams, err := readCompanyTeams(); err == nil {
		for _, ct := range companyTeams {
			if slices.Contains(ct.Members, userID) {
				out = append(out, ct.ID)
				if name := strings.TrimSpace(ct.Name); name != "" {
					out = append(out, name)
				}
			}
		}
	} else {
		complete = false
	}
	if root, err := crewroot.StateRoot(); err == nil && root != "" {
		entries, err := os.ReadDir(filepath.Join(root, "team-folders"))
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				complete = false
			}
		} else {
			for _, entry := range entries {
				if !entry.IsDir() {
					continue
				}
				t, err := readCrewTeamRecord(entry.Name())
				if err != nil {
					complete = false
					continue
				}
				if !t.On {
					continue
				}
				member := t.OwnerID == userID
				if !member {
					for _, p := range t.People {
						if p.UserID == userID {
							member = true
							break
						}
					}
				}
				if member {
					out = append(out, t.ProjectID)
					if name := strings.TrimSpace(t.Name); name != "" {
						out = append(out, name)
					}
				}
			}
		}
	}
	return out, complete
}

func resolveCompanySkillAllowedTeams(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	byID := map[string]string{}
	byName := map[string]string{}
	// Resolve Organization Teams first (matching Vault Keys, Vault MCPs, and Org Brain).
	if companyTeams, err := readCompanyTeams(); err == nil {
		for _, ct := range companyTeams {
			if id := strings.TrimSpace(ct.ID); id != "" {
				byID[id] = id
				if n := strings.ToLower(strings.TrimSpace(ct.Name)); n != "" {
					byName[n] = id
				}
			}
		}
	}
	// Preserve legacy Crew team-folder resolution when no Organization Team shares the ID/name.
	if root, err := crewroot.StateRoot(); err == nil && root != "" {
		if entries, err := os.ReadDir(filepath.Join(root, "team-folders")); err == nil {
			for _, entry := range entries {
				if !entry.IsDir() {
					continue
				}
				t, err := readCrewTeamRecord(entry.Name())
				if err != nil {
					continue
				}
				if _, exists := byID[t.ProjectID]; !exists {
					byID[t.ProjectID] = t.ProjectID
				}
				if n := strings.ToLower(strings.TrimSpace(t.Name)); n != "" {
					if _, exists := byName[n]; !exists {
						byName[n] = t.ProjectID
					}
				}
			}
		}
	}
	resolved := make([]string, 0, len(raw))
	for _, item := range raw {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		switch {
		case byID[trimmed] != "":
			resolved = append(resolved, byID[trimmed])
		case byName[strings.ToLower(trimmed)] != "":
			resolved = append(resolved, byName[strings.ToLower(trimmed)])
		default:
			resolved = append(resolved, trimmed)
		}
	}
	return companyskills.NormalizeAllowedUsers(resolved)
}

// enrichCompanySkillAudienceNames fills AllowedTeamNames and AllowedUserNames on each summary
// so UIs show actual Team names and People names instead of raw IDs or generic counts.
func enrichCompanySkillAudienceNames(items []companyskills.SkillSummary) {
	if len(items) == 0 {
		return
	}
	needTeams, needUsers := false, false
	for _, item := range items {
		if len(item.AllowedTeams) > 0 {
			needTeams = true
		}
		if len(item.AllowedUsers) > 0 {
			needUsers = true
		}
	}
	teamNames := map[string]string{}
	if needTeams {
		if root, err := crewroot.StateRoot(); err == nil && root != "" {
			if entries, err := os.ReadDir(filepath.Join(root, "team-folders")); err == nil {
				for _, entry := range entries {
					if !entry.IsDir() {
						continue
					}
					t, err := readCrewTeamRecord(entry.Name())
					if err != nil {
						continue
					}
					if name := strings.TrimSpace(t.Name); name != "" {
						teamNames[t.ProjectID] = name
						teamNames[strings.ToLower(t.ProjectID)] = name
						teamNames[strings.ToLower(name)] = name
					}
				}
			}
		}
		if companyTeams, err := readCompanyTeams(); err == nil {
			for _, t := range companyTeams {
				if name := strings.TrimSpace(t.Name); name != "" {
					teamNames[t.ID] = name
					teamNames[strings.ToLower(t.ID)] = name
					teamNames[strings.ToLower(name)] = name
				}
			}
		}
	}
	userNames := map[string]string{}
	if needUsers {
		if dir, err := loadUserDirectory(); err == nil && dir != nil {
			for _, u := range dir.Users {
				display := strings.TrimSpace(u.Username)
				if display == "" {
					display = strings.TrimSpace(u.Email)
				}
				if display == "" {
					display = strings.TrimSpace(u.ID)
				}
				if display == "" {
					continue
				}
				userNames[u.ID] = display
				if e := strings.ToLower(strings.TrimSpace(u.Email)); e != "" {
					userNames[e] = display
				}
				if n := strings.ToLower(strings.TrimSpace(u.Username)); n != "" {
					userNames[n] = display
				}
			}
		}
	}
	for i := range items {
		if len(items[i].AllowedTeams) > 0 {
			seen := map[string]bool{}
			names := make([]string, 0, len(items[i].AllowedTeams))
			for _, raw := range items[i].AllowedTeams {
				label := teamNames[raw]
				if label == "" {
					label = teamNames[strings.ToLower(strings.TrimSpace(raw))]
				}
				if label == "" {
					label = strings.TrimSpace(raw)
				}
				if label != "" && !seen[strings.ToLower(label)] {
					seen[strings.ToLower(label)] = true
					names = append(names, label)
				}
			}
			items[i].AllowedTeamNames = names
		}
		if len(items[i].AllowedUsers) > 0 {
			seen := map[string]bool{}
			names := make([]string, 0, len(items[i].AllowedUsers))
			for _, raw := range items[i].AllowedUsers {
				label := userNames[raw]
				if label == "" {
					label = userNames[strings.ToLower(strings.TrimSpace(raw))]
				}
				if label == "" {
					label = strings.TrimSpace(raw)
				}
				if label != "" && !seen[strings.ToLower(label)] {
					seen[strings.ToLower(label)] = true
					names = append(names, label)
				}
			}
			items[i].AllowedUserNames = names
		}
	}
}

// syncWorkspaceCompanySkillsIfNeeded is the zero-I/O fast path called at chat turn start.
// Normal turns do one atomic integer comparison and return immediately. When the global
// store generation (or linked company server catalog generation in local mode) advances,
// workspaces with no installed company skills or whose installed slugs did not change
// skip DiscoverSkillsIn completely and advance their generation in memory.
func syncWorkspaceCompanySkillsIfNeeded(ctx context.Context, actor companyskills.Actor, workspaceAPIURL, workspacePath string) {
	if strings.TrimSpace(workspacePath) == "" {
		return
	}
	syncMySkillsSoon(actor.UserID, workspaceAPIURL, workspacePath)
	var (
		gen           uint64
		remoteSkills  []companyskills.SkillSummary
		localModeSync bool
		store         *companyskills.Store
	)
	if IsLocalMode() {
		conn, ok, reason := companySkillsRemoteServerFor(actor.UserID, workspacePath)
		if !ok {
			logOnChange("company_skills_turn_sync|"+actor.UserID+"|"+workspacePath, "[COMPANY_SKILLS] event=remote_sync_skipped owner=%s workspace=%q op=turn_sync reason=%s", logUsernameForUserID(actor.UserID), workspacePath, reason)
			return
		}
		resp, remoteGen, ready := remoteCompanySkillsListCached(ctx, actor.UserID, conn, false)
		if !ready || remoteGen == 0 {
			return
		}
		gen = remoteGen
		remoteSkills = resp.Skills
		localModeSync = true
	} else {
		var err error
		store, err = companySkillsStore()
		if err != nil || !store.HasSkills() {
			return
		}
		gen = store.Generation()
	}
	key := workspacePath + "\x00" + actor.UserID
	if raw, ok := companySkillsSyncGen.Load(key); ok {
		if prev, ok := raw.(workspaceCompanySkillSyncState); ok {
			if prev.gen == gen {
				return
			}
			if len(prev.installedSlugs) == 0 {
				companySkillsSyncGen.Store(key, workspaceCompanySkillSyncState{gen: gen})
				log.Printf("[COMPANY_SKILLS] event=sync_skipped workspace=%s gen=%d reason=no_installed_skills", workspacePath, gen)
				return
			}
			hasChanges := false
			if localModeSync {
				hasChanges = remoteSkillListHasChanges(remoteSkills, prev.installedSlugs)
			} else {
				hasChanges = store.HasSlugChanges(prev.installedSlugs)
			}
			if !hasChanges {
				companySkillsSyncGen.Store(key, workspaceCompanySkillSyncState{gen: gen, installedSlugs: prev.installedSlugs})
				log.Printf("[COMPANY_SKILLS] event=sync_skipped workspace=%s installed=%d gen=%d reason=no_installed_slug_changed", workspacePath, len(prev.installedSlugs), gen)
				return
			}
		}
	}
	start := time.Now()
	inv, err := skills.DiscoverSkillsIn(workspaceAPIURL, workspacePath)
	if err != nil {
		return
	}
	updated := syncInstalledCompanySkills(ctx, actor, workspaceAPIURL, workspacePath, inv)
	installed := extractInstalledCompanySkillVersions(inv)
	companySkillsSyncGen.Store(key, workspaceCompanySkillSyncState{gen: gen, installedSlugs: installed})
	log.Printf("[COMPANY_SKILLS] event=sync_checked workspace=%s installed=%d updated=%d gen=%d ms=%d local=%t", workspacePath, len(installed), updated, gen, time.Since(start).Milliseconds(), localModeSync)
}

func decodeCompanySkillPackageFiles(pkg *companyskills.SkillPackage) (map[string][]byte, error) {
	files := map[string][]byte{}
	for _, f := range pkg.Files {
		if f.ContentBase64 != "" {
			data, err := base64.StdEncoding.DecodeString(f.ContentBase64)
			if err != nil {
				return nil, fmt.Errorf("company skill file %s is not valid base64", f.Path)
			}
			files[f.Path] = data
		} else {
			files[f.Path] = []byte(f.Content)
		}
	}
	return files, nil
}

// installCompanySkill copies one Company skill into a workspace's skills/ folder.
func installCompanySkill(ctx context.Context, workspaceAPIURL, workspacePath, slug, productID string) (string, error) {
	actor := companySkillActor(ctx)
	pkg, err := installCompanySkillPackage(ctx, actor, workspaceAPIURL, workspacePath, slug, false)
	if err != nil {
		return "", err
	}
	verLabel := "v" + pkg.DisplayVersion
	if pkg.DisplayVersion == "" {
		verLabel = "v1.0"
	}
	autoSelectInstalledWorkspaceSkills(ctx, workspacePath, pkg.Slug)
	return fmt.Sprintf("Installed and enabled company skill **%s** (%s, %d files) in this project (`/%s` and active for the agent on the next turn). Installed copies auto-update when new company versions are published unless edited locally.", pkg.Slug, verLabel, len(pkg.Files), pkg.Slug), nil
}

func fetchCompanySkillPackage(ctx context.Context, actor companyskills.Actor, workspacePath, slug string) (*companyskills.SkillPackage, error) {
	if slug == "" {
		return nil, fmt.Errorf("name the company skill slug, for example company:release-notes")
	}
	if IsLocalMode() {
		return remoteCompanySkillGet(ctx, actor.UserID, workspacePath, slug)
	}
	store, err := companySkillsStore()
	if err != nil {
		return nil, fmt.Errorf("open company skills store: %w", err)
	}
	return store.GetFor(actor, slug)
}

func installFetchedCompanySkillPackage(actor companyskills.Actor, workspaceAPIURL, workspacePath string, pkg *companyskills.SkillPackage, forceReset bool) (*companyskills.SkillPackage, error) {
	if pkg != nil && pkg.IsPlugin() {
		return nil, fmt.Errorf("inspect %s%s with the plugin installer and choose guides before installing", catalogBundlePrefix, pkg.Slug)
	}
	files, err := decodeCompanySkillPackageFiles(pkg)
	if err != nil {
		return nil, err
	}
	if !forceReset {
		if edited, err := installedCompanySkillEdited(workspaceAPIURL, workspacePath, pkg.Slug); err == nil && edited {
			return nil, fmt.Errorf("the installed copy of %s was edited in this workspace, so installing company:%s again would overwrite those edits; uninstall_skill %s first or pass reset=true if you want the company version", pkg.Slug, pkg.Slug, pkg.Slug)
		}
	}
	files[companySkillMarkerFile] = companySkillMarker(pkg.Slug, pkg.Version, files)
	if err := skills.InstallSkillFilesIn(workspaceAPIURL, workspacePath, pkg.Slug, files); err != nil {
		return nil, fmt.Errorf("install company skill %s: %w", pkg.Slug, err)
	}
	invalidateWorkspaceCompanySkillSync(workspacePath)
	log.Printf("[COMPANY_SKILLS] event=install slug=%s version=%s workspace=%s actor=%s reset=%t", pkg.Slug, pkg.Version, workspacePath, actor.UserID, forceReset)
	return pkg, nil
}

func installCompanySkillPackage(ctx context.Context, actor companyskills.Actor, workspaceAPIURL, workspacePath, slug string, forceReset bool) (*companyskills.SkillPackage, error) {
	pkg, err := fetchCompanySkillPackage(ctx, actor, workspacePath, slug)
	if err != nil {
		return nil, err
	}
	return installFetchedCompanySkillPackage(actor, workspaceAPIURL, workspacePath, pkg, forceReset)
}

// syncInstalledCompanySkills automatically updates unedited installed company skills when
// the company registry has a newer version that actor can view.
// Fast-path: returns immediately with zero store reads if no skill in inv came from Company Skills.
func syncInstalledCompanySkills(ctx context.Context, actor companyskills.Actor, workspaceAPIURL, workspacePath string, inv *skills.WorkspaceInventory) int {
	if inv == nil || workspacePath == "" {
		return 0
	}
	hasCompany := false
	for _, sk := range inv.Skills {
		if sk.BrainSource != "" {
			hasCompany = true
			break
		}
	}
	if !hasCompany {
		return 0
	}
	var (
		visible []companyskills.SkillSummary
		store   *companyskills.Store
	)
	if IsLocalMode() {
		conn, ok, _ := companySkillsRemoteServerFor(actor.UserID, workspacePath)
		if !ok {
			return 0
		}
		resp, _, ready := remoteCompanySkillsListCached(ctx, actor.UserID, conn, true)
		if !ready {
			return 0
		}
		visible = resp.Skills
	} else {
		var err error
		store, err = companySkillsStore()
		if err != nil {
			return 0
		}
		visible, err = store.ListFor(actor, "")
		if err != nil {
			return 0
		}
	}
	bySlug := make(map[string]companyskills.SkillSummary, len(visible))
	for _, item := range visible {
		if !item.IsPlugin() {
			bySlug[item.Slug] = item
		}
	}
	updated := 0
	for i := range inv.Skills {
		sk := &inv.Skills[i]
		if sk.BrainSource == "" || sk.BrainEdited {
			continue
		}
		var rec companySkillRecord
		if json.Unmarshal([]byte(sk.BrainSource), &rec) != nil {
			continue
		}
		slug := rec.resolvedSlug()
		if slug == "" {
			continue
		}
		latest, ok := bySlug[slug]
		if !ok || latest.Version == "" || latest.Version == rec.Version {
			continue
		}
		var (
			pkg *companyskills.SkillPackage
			err error
		)
		if IsLocalMode() {
			pkg, err = remoteCompanySkillGet(ctx, actor.UserID, workspacePath, slug)
		} else {
			pkg, err = store.GetFor(actor, slug)
		}
		if err != nil {
			continue
		}
		files, err := decodeCompanySkillPackageFiles(pkg)
		if err != nil {
			continue
		}
		marker := companySkillMarker(pkg.Slug, pkg.Version, files)
		files[companySkillMarkerFile] = marker
		if err := skills.InstallSkillFilesIn(workspaceAPIURL, workspacePath, pkg.Slug, files); err != nil {
			log.Printf("[COMPANY_SKILLS] event=auto_update_failed slug=%s workspace=%s err=%v", pkg.Slug, workspacePath, err)
			continue
		}
		if skillMD, ok := files[companyskills.SkillFile]; ok {
			if parsed, pErr := skills.ParseSkillFromContent(string(skillMD), sk.FolderName, sk.FilePath); pErr == nil {
				sk.Frontmatter = parsed.Frontmatter
				sk.Content = parsed.Content
				sk.ValidationError = ""
			}
		}
		sk.BrainSource = string(marker)
		sk.BrainEdited = false
		updated++
		log.Printf("[COMPANY_SKILLS] event=auto_update slug=%s workspace=%s from=%s to=%s files=%d actor=%s", pkg.Slug, workspacePath, shortSkillVersion(rec.Version), shortSkillVersion(pkg.Version), len(pkg.Files), actor.UserID)
	}
	return updated
}

// companySkillSearch lists company skills matching query for search_skills (independent of Brain access).
func companySkillSearch(ctx context.Context, query string) string {
	actor := companySkillActor(ctx)
	var list []companyskills.SkillSummary
	if IsLocalMode() {
		conn, ok, _ := companySkillsRemoteServerFor(actor.UserID, "")
		if !ok {
			return ""
		}
		resp, _, ready := remoteCompanySkillsListCached(ctx, actor.UserID, conn, true)
		if !ready {
			return ""
		}
		list = filterCompanySkillSummaries(resp.Skills, query)
	} else {
		store, err := companySkillsStore()
		if err != nil {
			return ""
		}
		var err2 error
		list, err2 = store.ListFor(actor, query)
		if err2 != nil {
			return ""
		}
	}
	if len(list) == 0 {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "## Company skills (%d)\n\nInstall with `install_skill` using source `company:<slug>`.\n\n", len(list))
	for _, s := range list {
		pub := s.PublishedByName
		if pub == "" {
			pub = s.PublishedBy
		}
		if pub != "" {
			fmt.Fprintf(&sb, "- **%s** (company:%s, by %s) — %s\n", s.Name, s.Slug, pub, s.Description)
		} else {
			fmt.Fprintf(&sb, "- **%s** (company:%s) — %s\n", s.Name, s.Slug, s.Description)
		}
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
	// Mine marks a copy of the person's own skill (my_computers_skills.go), which is not a Company skill.
	Mine string `json:"mine,omitempty"`
}

// resolvedSlug is the Company skill the copy came from; "" when it is not one.
func (r companySkillRecord) resolvedSlug() string {
	if r.Mine != "" {
		return ""
	}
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
	actor := companySkillActor(ctx)
	var list []companyskills.SkillSummary
	if IsLocalMode() {
		conn, ok, _ := companySkillsRemoteServerFor(actor.UserID, "")
		if !ok {
			return nil
		}
		resp, _, ready := remoteCompanySkillsListCached(ctx, actor.UserID, conn, true)
		if !ready {
			return nil
		}
		list = resp.Skills
	} else {
		store, err := companySkillsStore()
		if err != nil {
			return nil
		}
		var err2 error
		list, err2 = store.ListFor(actor, "")
		if err2 != nil {
			return nil
		}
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
	add(externalCompanySkillsTool, "Organization Plugins & live Shared guidance (separate from Brain knowledge). action=guides lists live Org/Team plugin guides you can read right away with zero install; action=read_guide reads one live guide's SKILL.md or supporting file by guide_id (and optional guide_file); action=list finds accessible Organization Plugins (with resolved allowed_team_names and allowed_user_names); action=get returns one plugin's files; action=list_targets returns active company people and accessible Teams for scoping access; action=publish (administrators only) publishes or updates a plugin package — new plugins require explicit access (\"company\" or \"users\" with allowed_users/allowed_teams); action=set_access (administrators only) changes who can see and install a plugin; action=delete (administrators only) removes an Organization Plugin.", true, false, map[string]any{
		"action":     map[string]any{"type": "string", "enum": []any{"guides", "read_guide", "list", "get", "list_targets", "publish", "set_access", "delete"}, "description": "Action to perform."},
		"guide_id":   externalString("Live shared guide ID from action=guides (for example \"my-skill\" or \"my-plugin:review\"); required for read_guide."),
		"guide_file": externalString("Optional supporting file path inside the guide for read_guide (defaults to SKILL.md)."),
		"slug":       externalString("Skill slug (required for get, set_access, and delete; optional for publish, defaults to SKILL.md frontmatter name)."),
		"query":      externalString("Optional search query for list or list_targets (matches name, slug, email, or username)."),
		"access":     map[string]any{"type": "string", "enum": []any{"company", "users"}, "description": "Required when publishing a new skill (optional on updates to keep existing access): company (everyone) or users (only allowed_users / allowed_teams + author + admins)."},
		"allowed_users": map[string]any{
			"type":        "array",
			"items":       map[string]any{"type": "string"},
			"description": "User IDs, emails, or usernames allowed when access is \"users\" (emails/usernames are resolved automatically).",
		},
		"allowed_teams": map[string]any{
			"type":        "array",
			"items":       map[string]any{"type": "string"},
			"description": "Team names or Crew IDs allowed when access is \"users\" (team names are resolved automatically).",
		},
		"bump": map[string]any{
			"type":        "string",
			"enum":        []any{"minor", "major"},
			"description": "Optional version bump on publish: minor (default when content changes, e.g. 1.0 -> 1.1) or major (e.g. 1.2 -> 2.0).",
		},
		"plugin_preview": externalString("For a multi-guide plugin publish without this field first. Show the guides and resolved audience to the owner. Only after approval repeat with the returned plugin_preview and identical arguments."),
		"version":        externalString("Optional explicit major.minor version on publish (for example \"1.0\" or \"2.0\")."),
		"files": map[string]any{
			"type":        "array",
			"minItems":    1,
			"maxItems":    companyskills.MaxSkillFiles,
			"description": "Standalone SKILL.md and supporting files, or plugin.json (name, description only), skills/<name>/SKILL.md and optional references/*.md or *.txt in each skill. Plugins require explicit access and a reviewed preview.",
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

func parseStringSliceArg(raw any) []string {
	if raw == nil {
		return nil
	}
	arr, ok := raw.([]any)
	if !ok {
		if ss, ok := raw.([]string); ok {
			return ss
		}
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, v := range arr {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

type companySkillTargetPerson struct {
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	Username string `json:"username,omitempty"`
	Email    string `json:"email,omitempty"`
}

type companySkillTargetTeam struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// listCompanySkillTargets returns active company users and accessible Teams for scoping
// Company Skill access. Admins see all active Teams; non-admins see active Teams they belong to.
func listCompanySkillTargets(actor companyskills.Actor, query string) ([]companySkillTargetPerson, []companySkillTargetTeam) {
	q := strings.ToLower(strings.TrimSpace(query))
	people := []companySkillTargetPerson{}
	if dir, err := loadUserDirectory(); err == nil && dir != nil {
		for _, u := range dir.Users {
			if u.Disabled || strings.TrimSpace(u.ID) == "" {
				continue
			}
			display := strings.TrimSpace(u.Username)
			if q != "" {
				hay := strings.ToLower(u.ID + " " + display + " " + u.Email)
				if !strings.Contains(hay, q) {
					continue
				}
			}
			people = append(people, companySkillTargetPerson{
				ID:       u.ID,
				Name:     display,
				Username: u.Username,
				Email:    u.Email,
			})
		}
		sort.Slice(people, func(i, j int) bool {
			li := strings.ToLower(people[i].Name + people[i].Username + people[i].ID)
			lj := strings.ToLower(people[j].Name + people[j].Username + people[j].ID)
			return li < lj
		})
	}

	teams := []companySkillTargetTeam{}
	if companyTeams, err := readCompanyTeams(); err == nil {
		for _, ct := range companyTeams {
			if !actor.IsAdmin && !slices.Contains(ct.Members, actor.UserID) {
				continue
			}
			name := strings.TrimSpace(ct.Name)
			if name == "" {
				name = ct.ID
			}
			if q != "" {
				hay := strings.ToLower(ct.ID + " " + name)
				if !strings.Contains(hay, q) {
					continue
				}
			}
			teams = append(teams, companySkillTargetTeam{
				ID:   ct.ID,
				Name: name,
			})
		}
		sort.Slice(teams, func(i, j int) bool {
			return strings.ToLower(teams[i].Name) < strings.ToLower(teams[j].Name)
		})
	}
	return people, teams
}

func resolveCompanySkillAllowedUsers(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	dir, err := loadUserDirectory()
	if err != nil || dir == nil {
		return companyskills.NormalizeAllowedUsers(raw)
	}
	byEmail := map[string]string{}
	byUsername := map[string]string{}
	byID := map[string]string{}
	for _, u := range dir.Users {
		if u.Disabled {
			continue
		}
		byID[u.ID] = u.ID
		if e := strings.ToLower(strings.TrimSpace(u.Email)); e != "" {
			byEmail[e] = u.ID
		}
		if n := strings.ToLower(strings.TrimSpace(u.Username)); n != "" {
			byUsername[n] = u.ID
		}
	}
	resolved := make([]string, 0, len(raw))
	for _, entry := range raw {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			continue
		}
		lower := strings.ToLower(trimmed)
		switch {
		case byID[trimmed] != "":
			resolved = append(resolved, byID[trimmed])
		case byEmail[lower] != "":
			resolved = append(resolved, byEmail[lower])
		case byUsername[lower] != "":
			resolved = append(resolved, byUsername[lower])
		default:
			resolved = append(resolved, trimmed)
		}
	}
	return companyskills.NormalizeAllowedUsers(resolved)
}

// createCompanySkillsTools registers company_skills for in-app project chats so
// platformtools.Project folds company_skills_list/get/targets/publish/set_access/delete
// into the chat's `skills` tool (same behavior & admin checks as external MCP).
func createCompanySkillsTools(userID, workspace string) ([]llmtypes.Tool, map[string]interface{}, map[string]string) {
	params := &llmtypes.Parameters{
		Type: "object",
		Properties: map[string]interface{}{
			"action": map[string]interface{}{
				"type":        "string",
				"enum":        []string{"guides", "read_guide", "list", "get", "list_targets", "publish", "set_access", "delete"},
				"description": "Action to perform on Organization Plugins.",
			},
			"guide_id": map[string]interface{}{
				"type":        "string",
				"description": "Live shared guide ID from action=guides (for example \"my-skill\" or \"my-plugin:review\"); required for read_guide.",
			},
			"guide_file": map[string]interface{}{
				"type":        "string",
				"description": "Optional supporting file path inside the guide for read_guide (defaults to SKILL.md).",
			},
			"slug": map[string]interface{}{
				"type":        "string",
				"description": "Plugin/skill slug (required for get, set_access, and delete; optional for publish, defaults to SKILL.md frontmatter name).",
			},
			"query": map[string]interface{}{
				"type":        "string",
				"description": "Optional search query for list or list_targets (matches name, slug, email, or username).",
			},
			"access": map[string]interface{}{
				"type":        "string",
				"enum":        []string{"company", "users"},
				"description": "Required when publishing a new plugin (optional on updates to keep existing access): company (everyone) or users (only allowed_users / allowed_teams + author + admins).",
			},
			"allowed_users": map[string]interface{}{
				"type":        "array",
				"items":       map[string]interface{}{"type": "string"},
				"description": "User IDs, emails, or usernames allowed when access is \"users\" (resolved automatically).",
			},
			"allowed_teams": map[string]interface{}{
				"type":        "array",
				"items":       map[string]interface{}{"type": "string"},
				"description": "Team names or Crew IDs allowed when access is \"users\" (resolved automatically).",
			},
			"bump": map[string]interface{}{
				"type":        "string",
				"enum":        []string{"minor", "major"},
				"description": "Optional version bump on publish: minor (default when content changes, e.g. 1.0 -> 1.1) or major (e.g. 1.2 -> 2.0).",
			},
			"plugin_preview": map[string]interface{}{
				"type":        "string",
				"description": "For a multi-guide plugin publish without this field first. Show the guides and resolved audience to the owner. Only after approval repeat with the returned plugin_preview and identical arguments.",
			},
			"version": map[string]interface{}{
				"type":        "string",
				"description": "Optional explicit major.minor version on publish (for example \"1.0\" or \"2.0\").",
			},
			"files": map[string]interface{}{
				"type":        "array",
				"minItems":    1,
				"maxItems":    companyskills.MaxSkillFiles,
				"description": "Standalone SKILL.md and supporting files, or plugin.json (name, description only), skills/<name>/SKILL.md and optional references/*.md or *.txt in each skill.",
				"items": map[string]interface{}{
					"type":                 "object",
					"additionalProperties": false,
					"required":             []string{"path"},
					"properties": map[string]interface{}{
						"path":           map[string]interface{}{"type": "string", "description": "Relative path inside the skill, for example SKILL.md, references/guide.md, or scripts/run.py."},
						"content":        map[string]interface{}{"type": "string", "description": "UTF-8 text content."},
						"content_base64": map[string]interface{}{"type": "string", "description": "Base64 bytes for a non-text file."},
					},
				},
			},
		},
		Required: []string{"action"},
	}

	tool := llmtypes.Tool{
		Type: "function",
		Function: &llmtypes.FunctionDefinition{
			Name:        externalCompanySkillsTool,
			Description: "Organization Plugins (Organization › Plugins, separate from Brain). List accessible plugins, inspect files, list scoping targets, or publish/scope/delete Organization Plugins (administrators only).",
			Parameters:  params,
		},
	}

	exec := func(ctx context.Context, args map[string]interface{}) (string, error) {
		claims := GetUserFromContext(ctx)
		if claims == nil || strings.TrimSpace(claims.UserID) == "" {
			if trimmed := strings.TrimSpace(userID); trimmed != "" {
				claims = &UserClaims{UserID: trimmed}
				ctx = context.WithValue(ctx, UserContextKey, claims)
			} else {
				return "", errors.New("Authentication is required.")
			}
		}
		action := strings.ToLower(strings.TrimSpace(externalArg(args, "action")))
		isRead := action == "guides" || action == "read_guide" || action == "list" || action == "get"
		if !isRead && (crewAskInputFromContext(ctx) != nil || ctx.Value(crewMacSharedAskKey{}) != nil || ctx.Value(directWebhookExecutionKey{}) != nil) {
			log.Printf("[COMPANY_SKILLS] event=refused action=%s actor=%s reason=delegated_turn", action, logUsernameForUserID(claims.UserID))
			return "", errors.New("Organization Plugin changes require the administrator's own interactive chat.")
		}
		actor := companySkillActor(ctx)
		var (
			payload any
			err     error
		)
		if IsLocalMode() {
			ws := strings.TrimSpace(workspace)
			if argWS := strings.TrimSpace(externalArg(args, "workspace_path")); argWS != "" {
				ws = argWS
			}
			payload, _, _, err = runCompanySkillsRemote(ctx, actor, ws, action, args)
		} else {
			payload, _, _, err = runCompanySkillsLocal(ctx, actor, action, args)
		}
		if err != nil {
			return "", err
		}
		b, err := json.Marshal(payload)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}

	return []llmtypes.Tool{tool},
		map[string]interface{}{externalCompanySkillsTool: exec},
		map[string]string{externalCompanySkillsTool: "skill_tools"}
}

func runCompanySkillsRemote(ctx context.Context, actor companyskills.Actor, workspace, action string, args map[string]any) (any, int, string, error) {
	switch action {
	case "guides", "read_guide":
		conn, ok, reason := companySkillsRemoteServerFor(actor.UserID, workspace)
		if !ok {
			return nil, 0, "company_skills_err", remoteCompanySkillsNotLinkedError(reason)
		}
		guideID := ""
		guideFile := ""
		if action == "read_guide" {
			guideID = strings.TrimSpace(externalArg(args, "guide_id"))
			if guideID == "" {
				return nil, http.StatusBadRequest, "INVALID_ARGUMENT", errors.New("guide_id is required for read_guide.")
			}
			guideFile = strings.TrimSpace(externalArg(args, "guide_file"))
		}
		q := url.Values{"id": {guideID}, "file": {guideFile}}
		status, data, reqErr := remoteCompanySkillsDo(ctx, actor.UserID, conn, http.MethodGet, "/api"+sharedGuidancePath+"?"+q.Encode(), nil, remoteCompanySkillsPkgTimeout)
		if reqErr != nil || status != http.StatusOK {
			return nil, http.StatusNotFound, "unavailable", errSharedUnavailable
		}
		var reply sharedReply
		if json.Unmarshal(data, &reply) != nil {
			return nil, http.StatusBadGateway, "unavailable", errSharedUnavailable
		}
		return reply, http.StatusOK, "", nil
	case "list":
		conn, ok, reason := companySkillsRemoteServerFor(actor.UserID, workspace)
		if !ok {
			return nil, 0, "company_skills_err", remoteCompanySkillsNotLinkedError(reason)
		}
		out, _, csErr := remoteCompanySkillsListFresh(ctx, actor.UserID, conn, externalArg(args, "query"))
		if csErr != nil {
			return nil, 0, "company_skills_err", csErr
		}
		return map[string]any{"skills": out.Skills, "server_name": conn.Name}, http.StatusOK, "", nil
	case "get":
		slug := externalArg(args, "slug")
		if slug == "" {
			slug = externalArg(args, "folder_path")
		}
		pkg, err := remoteCompanySkillGet(ctx, actor.UserID, workspace, slug)
		if err != nil {
			return nil, 0, "company_skills_err", err
		}
		return pkg, http.StatusOK, "", nil
	case "list_targets":
		people, teams, err := remoteCompanySkillTargets(ctx, actor.UserID, workspace, externalArg(args, "query"))
		if err != nil {
			return nil, 0, "company_skills_err", err
		}
		return map[string]any{"people": people, "teams": teams}, http.StatusOK, "", nil
	case "publish":
		files, err := parseSkillFileInputs(args["files"])
		if err != nil {
			return nil, http.StatusBadRequest, "INVALID_ARGUMENT", err
		}
		payload := map[string]any{
			"slug":                    externalArg(args, "slug"),
			"files":                   files,
			"access":                  externalArg(args, "access"),
			"allowed_users":           parseStringSliceArg(args["allowed_users"]),
			"allowed_teams":           parseStringSliceArg(args["allowed_teams"]),
			"bump":                    externalArg(args, "bump"),
			"version":                 externalArg(args, "version"),
			"require_explicit_access": true,
			"plugin_preview":          externalArg(args, "plugin_preview"),
		}
		summary, err := remoteCompanySkillPublish(ctx, actor.UserID, workspace, payload)
		if err != nil {
			return nil, 0, "company_skills_err", err
		}
		return summary, http.StatusOK, "", nil
	case "set_access":
		summary, err := remoteCompanySkillUpdateAccess(ctx, actor.UserID, workspace, externalArg(args, "slug"), externalArg(args, "access"), parseStringSliceArg(args["allowed_users"]), parseStringSliceArg(args["allowed_teams"]))
		if err != nil {
			return nil, 0, "company_skills_err", err
		}
		return summary, http.StatusOK, "", nil
	case "delete":
		slug := externalArg(args, "slug")
		if err := remoteCompanySkillDelete(ctx, actor.UserID, workspace, slug); err != nil {
			return nil, 0, "company_skills_err", err
		}
		return map[string]any{"deleted": true, "slug": companyskills.NormalizeSlug(slug)}, http.StatusOK, "", nil
	default:
		return nil, http.StatusBadRequest, "INVALID_ARGUMENT", errors.New("Unknown company_skills action.")
	}
}

func runCompanySkillsLocal(ctx context.Context, actor companyskills.Actor, action string, args map[string]any) (any, int, string, error) {
	store, err := companySkillsStore()
	if err != nil {
		return nil, http.StatusInternalServerError, "STORAGE_UNAVAILABLE", err
	}
	switch action {
	case "guides":
		reply, err := serveSharedGuidance(ctx, "", "")
		if err != nil {
			return nil, http.StatusNotFound, "unavailable", errSharedUnavailable
		}
		logOnChangeEvery("ext_mcp_shared_tool|"+actor.UserID, 0, "[EXTERNAL_MCP_SKILLS] event=shared_listed person=%s guides=%d via=tool", actor.UserID, len(reply.Guides))
		return reply, http.StatusOK, "", nil
	case "read_guide":
		guideID := strings.TrimSpace(externalArg(args, "guide_id"))
		if guideID == "" {
			return nil, http.StatusBadRequest, "INVALID_ARGUMENT", errors.New("guide_id is required for read_guide.")
		}
		reply, err := serveSharedGuidance(ctx, guideID, strings.TrimSpace(externalArg(args, "guide_file")))
		if err != nil {
			return nil, http.StatusNotFound, "unavailable", errSharedUnavailable
		}
		return reply, http.StatusOK, "", nil
	case "list":
		items, err := store.ListFor(actor, externalArg(args, "query"))
		if err != nil {
			return nil, 0, "company_skills_err", err
		}
		enrichCompanySkillAudienceNames(items)
		return map[string]any{"skills": items}, http.StatusOK, "", nil
	case "get":
		slug := externalArg(args, "slug")
		if slug == "" {
			slug = externalArg(args, "folder_path")
		}
		pkg, err := store.GetFor(actor, slug)
		if err != nil {
			return nil, 0, "company_skills_err", err
		}
		return pkg, http.StatusOK, "", nil
	case "list_targets":
		people, teams := listCompanySkillTargets(actor, externalArg(args, "query"))
		return map[string]any{"people": people, "teams": teams}, http.StatusOK, "", nil
	case "publish":
		if !actor.IsAdmin {
			log.Printf("[COMPANY_SKILLS] event=publish_refused actor=%s via=tool reason=admin_required", actor.UserID)
			return nil, http.StatusForbidden, "FORBIDDEN", errors.New("Only an administrator can publish or update Organization Plugins.")
		}
		files, err := parseSkillFileInputs(args["files"])
		if err != nil {
			return nil, http.StatusBadRequest, "INVALID_ARGUMENT", err
		}
		users := resolveCompanySkillAllowedUsers(parseStringSliceArg(args["allowed_users"]))
		teams := resolveCompanySkillAllowedTeams(parseStringSliceArg(args["allowed_teams"]))
		if err := checkGuideAudience(actor, files, users, teams); err != nil {
			return nil, http.StatusBadRequest, "INVALID_ARGUMENT", err
		}
		summary, err := store.PublishWithOptions(actor, externalArg(args, "slug"), files, companyskills.PublishOptions{
			AllowPlugin: true, PluginPreview: externalArg(args, "plugin_preview"),
			Access:                externalArg(args, "access"),
			AllowedUsers:          users,
			AllowedTeams:          teams,
			Bump:                  externalArg(args, "bump"),
			DisplayVersion:        externalArg(args, "version"),
			RequireExplicitAccess: true,
		})
		if err != nil {
			return nil, 0, "company_skills_err", err
		}
		return summary, http.StatusOK, "", nil
	case "set_access":
		if !actor.IsAdmin {
			log.Printf("[COMPANY_SKILLS] event=set_access_refused actor=%s via=tool reason=admin_required", actor.UserID)
			return nil, http.StatusForbidden, "FORBIDDEN", errors.New("Only an administrator can change access for Organization Plugins.")
		}
		summary, err := store.UpdateAccess(actor, externalArg(args, "slug"), externalArg(args, "access"), resolveCompanySkillAllowedUsers(parseStringSliceArg(args["allowed_users"])), resolveCompanySkillAllowedTeams(parseStringSliceArg(args["allowed_teams"])))
		if err != nil {
			return nil, 0, "company_skills_err", err
		}
		return summary, http.StatusOK, "", nil
	case "delete":
		if !actor.IsAdmin {
			log.Printf("[COMPANY_SKILLS] event=delete_refused actor=%s via=tool reason=admin_required", actor.UserID)
			return nil, http.StatusForbidden, "FORBIDDEN", errors.New("Only an administrator can remove Organization Plugins.")
		}
		if err := store.DeleteFor(actor, externalArg(args, "slug")); err != nil {
			return nil, 0, "company_skills_err", err
		}
		return map[string]any{"deleted": true, "slug": companyskills.NormalizeSlug(externalArg(args, "slug"))}, http.StatusOK, "", nil
	default:
		return nil, http.StatusBadRequest, "INVALID_ARGUMENT", errors.New("Unknown company_skills action.")
	}
}

func (api *StreamingAPI) externalCompanySkillsCall(w http.ResponseWriter, r *http.Request, args map[string]any) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		externalError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Authentication is required.")
		return
	}
	actor := companySkillActor(r.Context(), currentUserIsAdmin(r))
	action := externalArg(args, "action")
	var (
		payload any
		status  int
		code    string
		err     error
	)
	if IsLocalMode() {
		workspace := strings.TrimSpace(r.URL.Query().Get("workspace_path"))
		if workspace == "" {
			workspace = externalArg(args, "workspace_path")
		}
		payload, status, code, err = runCompanySkillsRemote(r.Context(), actor, workspace, action, args)
	} else {
		payload, status, code, err = runCompanySkillsLocal(r.Context(), actor, action, args)
	}
	if err != nil {
		if code == "company_skills_err" {
			writeCompanySkillsError(w, err)
			return
		}
		externalError(w, status, code, err.Error())
		return
	}
	externalJSON(w, payload)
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
		case "BUSY", "UNAVAILABLE":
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
	actor, complete := companyCatalogActor(r.Context(), currentUserIsAdmin(r))
	if IsLocalMode() {
		workspace := strings.TrimSpace(r.URL.Query().Get("workspace_path"))
		conn, ok, reason := companySkillsRemoteServerFor(actor.UserID, workspace)
		if !ok {
			logOnChange("company_skills_list|"+actor.UserID+"|"+workspace, "[COMPANY_SKILLS] event=remote_sync_skipped owner=%s workspace=%q op=list reason=%s", logUsernameForUserID(actor.UserID), workspace, reason)
			externalJSON(w, map[string]any{
				"skills":              []companyskills.SkillSummary{},
				"available":           false,
				"reason":              reason,
				"can_publish":         false,
				"can_publish_scripts": false,
			})
			return
		}
		out, result, csErr := remoteCompanySkillsListFresh(r.Context(), actor.UserID, conn, r.URL.Query().Get("query"))
		if result != "ok" {
			errMsg := ""
			if csErr != nil {
				errMsg = csErr.Message
			}
			externalJSON(w, map[string]any{
				"skills":              []companyskills.SkillSummary{},
				"available":           false,
				"reason":              result,
				"server_name":         conn.Name,
				"error_message":       errMsg,
				"can_publish":         false,
				"can_publish_scripts": false,
			})
			return
		}
		externalJSON(w, map[string]any{
			"skills":              out.Skills,
			"available":           true,
			"server_name":         conn.Name,
			"can_publish":         out.CanPublish,
			"can_publish_scripts": out.CanPublishScripts,
			"current_user_id":     out.CurrentUserID,
			"is_admin":            out.IsAdmin,
		})
		return
	}
	store, err := companySkillsStore()
	if err != nil {
		writeCompanySkillsError(w, err)
		return
	}
	items, err := store.ListFor(actor, r.URL.Query().Get("query"))
	if err != nil {
		writeCompanySkillsError(w, err)
		return
	}
	enrichCompanySkillAudienceNames(items)
	var withdrawals []pluginWithdrawal
	if complete && actor.UserID != "" && r.URL.Query().Get("withdrawals") == "1" && r.URL.Query().Get("query") == "" {
		w.Header().Set("Cache-Control", "no-store")
		withdrawals = pluginWithdrawals(actor.UserID, items)
	}
	externalJSON(w, map[string]any{
		"withdrawals":                 withdrawals,
		"skills":                      items,
		"plugin_catalog_complete":     complete && r.URL.Query().Get("query") == "",
		"allow_withdrawn_plugin_copy": os.Getenv("AGENTWORKS_ALLOW_WITHDRAWN_PLUGIN_COPY") == "true",
		"available":                   true,
		"can_publish":                 actor.IsAdmin,
		"can_publish_scripts":         actor.IsAdmin,
		"current_user_id":             actor.UserID,
		"is_admin":                    actor.IsAdmin,
	})
}

func (api *StreamingAPI) handleListCompanySkillTargets(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		externalError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Authentication is required.")
		return
	}
	actor := companySkillActor(r.Context(), currentUserIsAdmin(r))
	if IsLocalMode() {
		people, teams, err := remoteCompanySkillTargets(r.Context(), actor.UserID, r.URL.Query().Get("workspace_path"), r.URL.Query().Get("query"))
		if err != nil {
			writeCompanySkillsError(w, err)
			return
		}
		externalJSON(w, map[string]any{"people": people, "teams": teams})
		return
	}
	people, teams := listCompanySkillTargets(actor, r.URL.Query().Get("query"))
	externalJSON(w, map[string]any{"people": people, "teams": teams})
}

func (api *StreamingAPI) handleGetCompanySkill(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	actor := companySkillActor(r.Context(), currentUserIsAdmin(r))
	if IsLocalMode() {
		pkg, err := remoteCompanySkillGet(r.Context(), actor.UserID, r.URL.Query().Get("workspace_path"), mux.Vars(r)["slug"])
		if err != nil {
			writeCompanySkillsError(w, err)
			return
		}
		externalJSON(w, pkg)
		return
	}
	store, err := companySkillsStore()
	if err != nil {
		writeCompanySkillsError(w, err)
		return
	}
	pkg, err := store.GetFor(actor, mux.Vars(r)["slug"])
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
		Slug                  string                         `json:"slug"`
		Files                 []companyskills.SkillFileInput `json:"files"`
		Access                string                         `json:"access,omitempty"`
		AllowedUsers          []string                       `json:"allowed_users,omitempty"`
		AllowedTeams          []string                       `json:"allowed_teams,omitempty"`
		Bump                  string                         `json:"bump,omitempty"`
		Version               string                         `json:"version,omitempty"`
		RequireExplicitAccess bool                           `json:"require_explicit_access,omitempty"`
		PluginPreview         string                         `json:"plugin_preview,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<20)).Decode(&req); err != nil {
		externalError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Invalid JSON body.")
		return
	}
	actor := companySkillActor(r.Context(), currentUserIsAdmin(r))
	if IsLocalMode() {
		summary, err := remoteCompanySkillPublish(r.Context(), actor.UserID, r.URL.Query().Get("workspace_path"), map[string]any{
			"slug":                    req.Slug,
			"files":                   req.Files,
			"access":                  req.Access,
			"allowed_users":           req.AllowedUsers,
			"allowed_teams":           req.AllowedTeams,
			"bump":                    req.Bump,
			"version":                 req.Version,
			"require_explicit_access": req.RequireExplicitAccess,
			"plugin_preview":          req.PluginPreview,
		})
		if err != nil {
			writeCompanySkillsError(w, err)
			return
		}
		externalJSON(w, summary)
		return
	}
	if !actor.IsAdmin {
		log.Printf("[COMPANY_SKILLS] event=publish_refused actor=%s via=http reason=admin_required", actor.UserID)
		externalError(w, http.StatusForbidden, "FORBIDDEN", "Only an administrator can publish or update Organization Plugins.")
		return
	}
	store, err := companySkillsStore()
	if err != nil {
		writeCompanySkillsError(w, err)
		return
	}
	users := resolveCompanySkillAllowedUsers(req.AllowedUsers)
	teams := resolveCompanySkillAllowedTeams(req.AllowedTeams)
	if err := checkGuideAudience(actor, req.Files, users, teams); err != nil {
		externalError(w, 400, "INVALID_ARGUMENT", err.Error())
		return
	}
	summary, err := store.PublishWithOptions(actor, req.Slug, req.Files, companyskills.PublishOptions{
		AllowPlugin: true, PluginPreview: req.PluginPreview,
		Access:                req.Access,
		AllowedUsers:          users,
		AllowedTeams:          teams,
		Bump:                  req.Bump,
		DisplayVersion:        req.Version,
		RequireExplicitAccess: req.RequireExplicitAccess,
	})
	if err != nil {
		writeCompanySkillsError(w, err)
		return
	}
	externalJSON(w, summary)
}

func (api *StreamingAPI) handleUpdateCompanySkillAccess(w http.ResponseWriter, r *http.Request) {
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
		Access       string   `json:"access"`
		AllowedUsers []string `json:"allowed_users,omitempty"`
		AllowedTeams []string `json:"allowed_teams,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		externalError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Invalid JSON body.")
		return
	}
	actor := companySkillActor(r.Context(), currentUserIsAdmin(r))
	if IsLocalMode() {
		summary, err := remoteCompanySkillUpdateAccess(r.Context(), actor.UserID, r.URL.Query().Get("workspace_path"), mux.Vars(r)["slug"], req.Access, req.AllowedUsers, req.AllowedTeams)
		if err != nil {
			writeCompanySkillsError(w, err)
			return
		}
		externalJSON(w, summary)
		return
	}
	if !actor.IsAdmin {
		log.Printf("[COMPANY_SKILLS] event=set_access_refused actor=%s via=http reason=admin_required", actor.UserID)
		externalError(w, http.StatusForbidden, "FORBIDDEN", "Only an administrator can change access for Organization Plugins.")
		return
	}
	store, err := companySkillsStore()
	if err != nil {
		writeCompanySkillsError(w, err)
		return
	}
	summary, err := store.UpdateAccess(actor, mux.Vars(r)["slug"], req.Access, resolveCompanySkillAllowedUsers(req.AllowedUsers), resolveCompanySkillAllowedTeams(req.AllowedTeams))
	if err != nil {
		writeCompanySkillsError(w, err)
		return
	}
	externalJSON(w, summary)
}

func (api *StreamingAPI) handleInstallCompanySkill(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	workspacePath := r.URL.Query().Get("workspace_path")
	var req struct {
		Reset bool `json:"reset,omitempty"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req)
	}
	actor := companySkillActor(r.Context(), currentUserIsAdmin(r))
	pkg, err := installCompanySkillPackage(r.Context(), actor, getWorkspaceAPIURL(), workspacePath, mux.Vars(r)["slug"], req.Reset)
	if err != nil {
		writeCompanySkillsError(w, err)
		return
	}
	autoSelectInstalledWorkspaceSkills(r.Context(), workspacePath, pkg.Slug)
	externalJSON(w, map[string]any{
		"installed":       true,
		"slug":            pkg.Slug,
		"version":         pkg.Version,
		"display_version": pkg.DisplayVersion,
		"files":           len(pkg.Files),
	})
}

func (api *StreamingAPI) handleDetachCompanySkill(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	workspacePath := strings.TrimSpace(r.URL.Query().Get("workspace_path"))
	folder := strings.TrimSpace(mux.Vars(r)["slug"])
	if workspacePath == "" || folder == "" || strings.ContainsAny(folder, "/\\") || folder == "." || folder == ".." {
		externalError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Valid workspace_path and skill folder are required.")
		return
	}
	// Remove both the current and legacy source markers so the installed copy becomes a standalone local skill.
	for _, marker := range []string{companySkillMarkerFile, ".brain-skill-source.json"} {
		_ = skills.DeleteFile(path.Join(workspacePath, "skills", folder, marker))
	}
	invalidateWorkspaceCompanySkillSync(workspacePath)
	actor := companySkillActor(r.Context(), currentUserIsAdmin(r))
	log.Printf("[COMPANY_SKILLS] event=detach slug=%s workspace=%s actor=%s", folder, workspacePath, actor.UserID)
	externalJSON(w, map[string]any{
		"detached": true,
		"slug":     folder,
	})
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
	slug := mux.Vars(r)["slug"]
	actor := companySkillActor(r.Context(), currentUserIsAdmin(r))
	if IsLocalMode() {
		if err := remoteCompanySkillDelete(r.Context(), actor.UserID, r.URL.Query().Get("workspace_path"), slug); err != nil {
			writeCompanySkillsError(w, err)
			return
		}
		externalJSON(w, map[string]any{"deleted": true, "slug": companyskills.NormalizeSlug(slug)})
		return
	}
	if !actor.IsAdmin {
		log.Printf("[COMPANY_SKILLS] event=delete_refused actor=%s via=http reason=admin_required", actor.UserID)
		externalError(w, http.StatusForbidden, "FORBIDDEN", "Only an administrator can remove Organization Plugins.")
		return
	}
	store, err := companySkillsStore()
	if err != nil {
		writeCompanySkillsError(w, err)
		return
	}
	if err := store.DeleteFor(actor, slug); err != nil {
		writeCompanySkillsError(w, err)
		return
	}
	externalJSON(w, map[string]any{"deleted": true, "slug": companyskills.NormalizeSlug(slug)})
}
