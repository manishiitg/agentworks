package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
	"github.com/manishiitg/coding-agent-loop/workspace/pluginbundle"
	"golang.org/x/sync/singleflight"
)

const sharedGuidancePath = "/company-skills/live/guides"
const sharedCatalogReader = "shared-catalog"

type sharedGuide struct {
	ID          string `json:"id"`
	Description string `json:"description,omitempty"`
	Version     string `json:"version"`
	Hidden      bool   `json:"hidden,omitempty"`
}
type sharedReply struct {
	Guides  []sharedGuide `json:"guides,omitempty"`
	Content string        `json:"content,omitempty"`
	Files   []string      `json:"files,omitempty"`
	Version string        `json:"version,omitempty"`
}

var errSharedUnavailable = errors.New("Shared guidance unavailable. Check your connection and list the shared skills again.")

func liveSharedSkills() bool { return featureflags.On("live_shared_skills") }

// An immutable release index, not a permission cache. A hit must still match
// the person's current catalog. In particular, never refetch a GitHub archive
// per chat, per device or per supporting file.
type sharedRelease struct {
	guides []sharedGuide
	files  map[string]map[string][]byte
	size   int
}

var sharedIndex struct {
	sync.Mutex
	releases map[string]*sharedRelease
	bytes    int
	loads    singleflight.Group
}

func indexSharedRelease(ctx context.Context, pkg *companyskills.SkillPackage) (*sharedRelease, error) {
	groups := map[string]map[string][]byte{}
	if pkg.IsPlugin() {
		raw, err := companyskills.PluginArchive(pkg)
		if err != nil {
			return nil, err
		}
		b, err := pluginbundle.Inspect(ctx, pluginbundle.Request{Source: catalogBundlePrefix + pkg.Slug, Archive: raw})
		if err != nil {
			return nil, err
		}
		for name, files := range b.Files {
			groups[pkg.Slug+":"+name] = files
		}
	} else {
		files, err := decodeCompanySkillPackageFiles(pkg)
		if err != nil {
			return nil, err
		}
		groups[pkg.Slug] = files
	}
	out := &sharedRelease{files: map[string]map[string][]byte{}}
	for id, files := range groups {
		md := files[skills.SkillFileName]
		if !skills.SharedDocument(skills.SkillFileName, md) {
			continue
		}
		front, _, err := skills.ParseSkillFile(string(md))
		if err != nil {
			continue
		}
		guide := sharedGuide{ID: id, Description: front.Description, Version: pkg.Version, Hidden: front.UserInvocable != nil && !*front.UserInvocable}
		out.guides = append(out.guides, guide)
		docs := map[string][]byte{}
		for path, data := range files {
			if skills.SharedDocument(path, data) {
				docs[path] = data
				out.size += len(data)
			}
		}
		out.files[id] = docs
	}
	sort.Slice(out.guides, func(i, j int) bool { return out.guides[i].ID < out.guides[j].ID })
	if len(out.guides) == 0 {
		return nil, errSharedUnavailable
	}
	return out, nil
}

func loadSharedRelease(ctx context.Context, store *companyskills.Store, actor companyskills.Actor, item companyskills.SkillSummary) (*sharedRelease, error) {
	key := fmt.Sprintf("%p:%s:%s", store, item.Slug, item.Version)
	sharedIndex.Lock()
	existing := sharedIndex.releases[key]
	sharedIndex.Unlock()
	if existing != nil {
		return existing, nil
	}
	v, err, _ := sharedIndex.loads.Do(key, func() (any, error) {
		pkg, err := store.GetFor(actor, item.Slug)
		if err != nil || pkg.Version != item.Version {
			return nil, errSharedUnavailable
		}
		result, err := indexSharedRelease(ctx, pkg)
		if err != nil {
			return nil, err
		}
		const limit = 64 << 20
		sharedIndex.Lock()
		defer sharedIndex.Unlock()
		if result.size <= limit {
			if sharedIndex.releases == nil {
				sharedIndex.releases = make(map[string]*sharedRelease)
			}
			if old := sharedIndex.releases[key]; old != nil {
				return old, nil
			}
			for k, old := range sharedIndex.releases {
				if sharedIndex.bytes+result.size <= limit && len(sharedIndex.releases) < 512 {
					break
				}
				sharedIndex.bytes -= old.size
				delete(sharedIndex.releases, k)
			}
			sharedIndex.releases[key] = result
			sharedIndex.bytes += result.size
		}
		return result, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*sharedRelease), nil
}

// Use the live recipient, never an administrator's wider inventory or another
// chat's credentials. A person-only grant stays in the explicit install flow.
func sharedSummaries(ctx context.Context) (*companyskills.Store, companyskills.Actor, []companyskills.SkillSummary, error) {
	claims := GetUserFromContext(ctx)
	if claims == nil || claims.UserID == "" {
		return nil, companyskills.Actor{}, nil, errSharedUnavailable
	}
	actor := companyskills.Actor{UserID: claims.UserID}
	store, err := companySkillsStore()
	if err != nil {
		return nil, actor, nil, err
	}
	// Use the same roster as the Team panel, including Organization Teams
	// (personCompanyTeamIDs, #8766/#8785) even before joining a project Team.
	// Never infer membership from a display name, pending invite or admin role.
	seenTeams := map[string]bool{}
	for tid := range personCompanyTeamIDs(actor.UserID) {
		if tid != "" && !seenTeams[tid] {
			seenTeams[tid] = true
			actor.TeamIDs = append(actor.TeamIDs, tid)
		}
	}
	for _, ref := range store.ReferencedTeamIDs() {
		if seenTeams[ref] {
			continue
		}
		if t, e := readCrewTeamRecord(ref); e == nil && t.On && t.ProjectID == ref && t.member(actor.UserID) {
			seenTeams[ref] = true
			actor.TeamIDs = append(actor.TeamIDs, ref)
		}
	}
	items, err := store.ListFor(actor, "")
	if err != nil {
		return nil, actor, nil, err
	}
	visible := items[:0]
	for _, it := range items {
		if it.Access == companyskills.AccessCompany || overlapsSharedTeam(it.AllowedTeams, actor.TeamIDs) {
			visible = append(visible, it)
		}
	}
	return store, actor, visible, nil
}

func overlapsSharedTeam(grants, memberships []string) bool {
	for _, id := range grants {
		for _, member := range memberships {
			if id != "" && id == member {
				return true
			}
		}
	}
	return false
}

func sharedRevision(items []companyskills.SkillSummary) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(companySkillsDigest(items))))[:20]
}

func serveSharedGuidance(ctx context.Context, id, file string) (sharedReply, error) {
	start := time.Now()
	changed := sharedWakeChannel()
	store, actor, items, err := sharedSummaries(ctx)
	if err != nil {
		return sharedReply{}, err
	}
	reply := sharedReply{Version: sharedRevision(items)}
	slug, _, _ := strings.Cut(id, ":")
	for _, item := range items {
		if id != "" && slug != item.Slug {
			continue
		}
		release, err := loadSharedRelease(ctx, store, actor, item)
		if err != nil {
			logOnChange("shared_release|"+item.Slug+"|"+item.Version, "[SKILLS] event=unavailable source=%s reason=release_unavailable", item.Slug)
			if id != "" {
				return sharedReply{}, errSharedUnavailable
			}
			continue
		}
		if id == "" {
			reply.Guides = append(reply.Guides, release.guides...)
			continue
		}
		if file == "" {
			file = skills.SkillFileName
		}
		docs := release.files[id]
		data, ok := docs[file]
		if !ok {
			return sharedReply{}, errSharedUnavailable
		}
		for p := range docs {
			reply.Files = append(reply.Files, p)
		}
		sort.Strings(reply.Files)
		reply.Content = string(data)
		reply.Version = item.Version
		break
	}
	// Lookup may have waited on a pinned upstream release. Check the audience
	// and version again before returning either names or bytes.
	if id != "" && reply.Files == nil {
		return sharedReply{}, errSharedUnavailable
	}
	select {
	case <-changed:
		_, _, now, err := sharedSummaries(ctx)
		if err != nil || sharedRevision(now) != sharedRevision(items) {
			return sharedReply{}, errSharedUnavailable
		}
	default:
	}
	if id != "" {
		log.Printf("[SKILLS] event=shared_read person=%s source=%s version=%s ms=%d reason=current", actor.UserID, slug, reply.Version, time.Since(start).Milliseconds())
	}
	return reply, nil
}

func (api *StreamingAPI) handleSharedGuidance(w http.ResponseWriter, r *http.Request) {
	if !liveSharedSkills() || IsLocalMode() || mySkillsPerson(r.Context()) == "" {
		externalError(w, 403, "unavailable", errSharedUnavailable.Error())
		return
	}
	q := r.URL.Query()
	writeSharedGuidance(w, r.Context(), q.Get("id"), q.Get("file"))
}
func writeSharedGuidance(w http.ResponseWriter, ctx context.Context, id, file string) {
	w.Header().Set("Cache-Control", "no-store")
	result, err := serveSharedGuidance(ctx, id, file)
	if err != nil {
		log.Printf("[SKILLS] event=shared_refused person=%s reason=unavailable", GetUserIDFromContext(ctx))
		externalError(w, 404, "unavailable", errSharedUnavailable.Error())
		return
	}
	externalJSON(w, result)
}

type remoteSharedGuidanceCacheEntry struct {
	at    time.Time
	reply sharedReply
}

var (
	remoteSharedGuidanceCache      sync.Map // "owner|connID|server|account" -> remoteSharedGuidanceCacheEntry
	remoteSharedGuidanceRefreshing sync.Map // key -> struct{}
	remoteSharedGuidanceFlight     singleflight.Group
	remoteSharedGuidanceInvalidGen uint64
)

func remoteSharedGuidanceCacheKey(person string, conn desktopConnection) string {
	return person + "|" + conn.ID + "|" + conn.Server + "|" + conn.User.ID
}

func invalidateRemoteSharedGuidanceCache(owner, connID string) {
	prefix := owner + "|" + connID + "|"
	atomic.AddUint64(&remoteSharedGuidanceInvalidGen, 1)
	remoteSharedGuidanceCache.Range(func(k, _ any) bool {
		if ks, ok := k.(string); ok && strings.HasPrefix(ks, prefix) {
			remoteSharedGuidanceCache.Delete(ks)
			remoteSharedGuidanceFlight.Forget(ks)
		}
		return true
	})
}

func resetRemoteSharedGuidanceCacheForTest() {
	remoteSharedGuidanceCache.Range(func(k, _ any) bool {
		remoteSharedGuidanceCache.Delete(k)
		return true
	})
	remoteSharedGuidanceRefreshing.Range(func(k, _ any) bool {
		remoteSharedGuidanceRefreshing.Delete(k)
		return true
	})
	atomic.StoreUint64(&remoteSharedGuidanceInvalidGen, 0)
}

func remoteSharedGuidanceListFresh(ctx context.Context, person string, conn desktopConnection) (sharedReply, error) {
	started := time.Now()
	startInvalidGen := atomic.LoadUint64(&remoteSharedGuidanceInvalidGen)
	q := url.Values{"id": {""}, "file": {""}}
	status, data, err := remoteCompanySkillsDo(ctx, person, conn, http.MethodGet, "/api"+sharedGuidancePath+"?"+q.Encode(), nil, remoteCompanySkillsPkgTimeout)
	if err != nil {
		log.Printf("[SKILLS] event=shared_remote_fetch owner=%s server=%s result=unreachable ms=%d", logUsernameForUserID(person), conn.Name, time.Since(started).Milliseconds())
		return sharedReply{}, errSharedUnavailable
	}
	if status == http.StatusUnauthorized {
		invalidateRemoteCompanySkillsCache(person, conn.ID)
		log.Printf("[SKILLS] event=shared_remote_fetch owner=%s server=%s result=sign_in ms=%d", logUsernameForUserID(person), conn.Name, time.Since(started).Milliseconds())
		return sharedReply{}, errSharedUnavailable
	}
	var result sharedReply
	if status != http.StatusOK || json.Unmarshal(data, &result) != nil || result.Version == "" {
		log.Printf("[SKILLS] event=shared_remote_fetch owner=%s server=%s result=refused status=%d ms=%d", logUsernameForUserID(person), conn.Name, status, time.Since(started).Milliseconds())
		return sharedReply{}, errSharedUnavailable
	}
	if atomic.LoadUint64(&remoteSharedGuidanceInvalidGen) == startInvalidGen {
		remoteSharedGuidanceCache.Store(remoteSharedGuidanceCacheKey(person, conn), remoteSharedGuidanceCacheEntry{
			at:    time.Now(),
			reply: result,
		})
	}
	log.Printf("[SKILLS] event=shared_remote_fetch owner=%s server=%s result=ok guides=%d ms=%d", logUsernameForUserID(person), conn.Name, len(result.Guides), time.Since(started).Milliseconds())
	return result, nil
}

func remoteSharedGuidanceListSingleflight(ctx context.Context, key, person string, conn desktopConnection) (sharedReply, error) {
	ch := remoteSharedGuidanceFlight.DoChan(key, func() (any, error) {
		return remoteSharedGuidanceListFresh(context.Background(), person, conn)
	})
	select {
	case <-ctx.Done():
		return sharedReply{}, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return sharedReply{}, res.Err
		}
		reply, _ := res.Val.(sharedReply)
		return reply, nil
	}
}

// remoteSharedGuidanceListCached serves local-mode slash/$ picker discovery
// using bounded stale-while-revalidate (same TTL bounds as Company Skills) so
// opening the picker never blocks on cross-network HTTPS latency. Actual guide
// reads (read_skill) and explicit skill dispatch stay live via appSharedGuidance.
func remoteSharedGuidanceListCached(ctx context.Context, person string, conn desktopConnection, allowBlocking bool) (sharedReply, bool, string) {
	key := remoteSharedGuidanceCacheKey(person, conn)
	var stale remoteSharedGuidanceCacheEntry
	hasStale := false
	if raw, ok := remoteSharedGuidanceCache.Load(key); ok {
		entry := raw.(remoteSharedGuidanceCacheEntry)
		age := time.Since(entry.at)
		if age < remoteCompanySkillsFresh {
			return entry.reply, true, "cache_fresh"
		}
		if age < remoteCompanySkillsStaleMax {
			stale = entry
			hasStale = true
		}
	}
	triggerBg := func() {
		if _, already := remoteSharedGuidanceRefreshing.LoadOrStore(key, struct{}{}); !already {
			go func(key, person string, conn desktopConnection) {
				defer remoteSharedGuidanceRefreshing.Delete(key)
				_, _ = remoteSharedGuidanceListSingleflight(context.Background(), key, person, conn)
			}(key, person, conn)
		}
	}
	if hasStale {
		triggerBg()
		return stale.reply, true, "cache_stale"
	}
	if !allowBlocking {
		triggerBg()
		return sharedReply{}, false, "cold_async"
	}
	reply, err := remoteSharedGuidanceListSingleflight(ctx, key, person, conn)
	if err != nil {
		return sharedReply{}, false, "unavailable"
	}
	return reply, true, "live"
}

func warmRemoteSkillCatalogsAsync(person string, conn desktopConnection) {
	if !IsLocalMode() || strings.TrimSpace(person) == "" || conn.ID == "" {
		return
	}
	_, _, _, _ = remoteCompanySkillsListCachedSource(context.Background(), person, conn, false)
	if liveSharedSkills() {
		_, _, _ = remoteSharedGuidanceListCached(context.Background(), person, conn, false)
	}
}

func appSharedGuidance(ctx context.Context, person, workspace, id, file string) (sharedReply, error) {
	if !liveSharedSkills() || person == "" {
		return sharedReply{}, errSharedUnavailable
	}
	if !IsLocalMode() {
		return serveSharedGuidance(context.WithValue(ctx, UserContextKey, &UserClaims{UserID: person}), id, file)
	}
	conn, ok, _ := companySkillsRemoteServerFor(person, workspace)
	if !ok {
		return sharedReply{}, errSharedUnavailable
	}
	q := url.Values{"id": {id}, "file": {file}}
	status, data, err := remoteCompanySkillsDo(ctx, person, conn, http.MethodGet, "/api"+sharedGuidancePath+"?"+q.Encode(), nil, remoteCompanySkillsPkgTimeout)
	var result sharedReply
	if err != nil || status != 200 || json.Unmarshal(data, &result) != nil || result.Version == "" {
		return sharedReply{}, errSharedUnavailable
	}
	return result, nil
}

// Colons are reserved by read_skill for MCP. Slugs and guide names cannot
// contain dots, so the app reader name is reversible without a session map.
func sharedReaderName(id string) string { return "shared." + strings.ReplaceAll(id, ":", ".") }

func appendSharedChoices(r *http.Request, out *nativeSkillCatalog, provider string) {
	if !liveSharedSkills() {
		return
	}
	root := r.URL.Query().Get("workspace_path")
	person := personalPluginActor(r.Context(), root)
	if person == "" {
		return
	}
	reply, err := appSharedGuidance(r.Context(), person, root, "", "")
	if err != nil {
		logOnChange("shared_choices|"+person+"|"+root, "[SKILLS] event=discovery_skipped person=%s project=%q reason=unavailable", person, root)
		return
	}
	mergeSharedChoices(out, reply.Guides, firstNonEmptyTrimmed(provider, out.Provider))
	logOnChange("shared_choices|"+person+"|"+root, "[SKILLS] event=discovery person=%s project=%q revision=%s guides=%d reason=current", person, root, reply.Version, len(reply.Guides))
}

func appendSharedChoicesForPicker(r *http.Request, out *nativeSkillCatalog, provider string, allowBlocking bool) (string, bool) {
	if !liveSharedSkills() {
		return "disabled", false
	}
	root := r.URL.Query().Get("workspace_path")
	person := personalPluginActor(r.Context(), root)
	if person == "" {
		return "no_actor", false
	}
	if !IsLocalMode() {
		reply, err := serveSharedGuidance(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: person}), "", "")
		if err != nil {
			logOnChange("shared_choices|"+person+"|"+root, "[SKILLS] event=discovery_skipped person=%s project=%q reason=unavailable", person, root)
			return "unavailable", false
		}
		mergeSharedChoices(out, reply.Guides, firstNonEmptyTrimmed(provider, out.Provider))
		logOnChange("shared_choices|"+person+"|"+root, "[SKILLS] event=discovery person=%s project=%q revision=%s guides=%d reason=current", person, root, reply.Version, len(reply.Guides))
		return "server", false
	}
	conn, ok, reason := companySkillsRemoteServerFor(person, root)
	if !ok {
		return firstNonEmptyTrimmed(reason, "no_server"), false
	}
	reply, ready, source := remoteSharedGuidanceListCached(r.Context(), person, conn, allowBlocking)
	if source == "cold_async" {
		return source, true
	}
	if !ready {
		logOnChange("shared_choices|"+person+"|"+root, "[SKILLS] event=discovery_skipped person=%s project=%q reason=unavailable", person, root)
		return source, false
	}
	mergeSharedChoices(out, reply.Guides, firstNonEmptyTrimmed(provider, out.Provider))
	logOnChange("shared_choices|"+person+"|"+root, "[SKILLS] event=discovery person=%s project=%q revision=%s guides=%d reason=current", person, root, reply.Version, len(reply.Guides))
	return source, false
}

func mergeSharedChoices(out *nativeSkillCatalog, guides []sharedGuide, provider string) {
	shared := map[string]bool{}
	for _, g := range guides {
		shared[g.ID] = true
	}
	keep := out.Skills[:0]
	names := map[string]bool{}
	for _, old := range out.Skills {
		if slug, ok := strings.CutPrefix(old.ID, companySkillSourcePrefix); ok && shared[slug] {
			continue
		}
		if old.sharedID != "" && shared[old.sharedID] {
			continue
		}
		names[old.Name] = true
		keep = append(keep, old)
	}
	out.Skills = keep
	for _, g := range guides {
		if g.Hidden {
			continue
		}
		pkg, guide, bundle := strings.Cut(g.ID, ":")
		choice := nativeSkillChoice{ID: "shared:" + g.ID, Name: g.ID, Description: g.Description, Provider: provider, Source: "Shared skill"}
		if bundle {
			choice.Source = "Shared plugin · " + pkg
			choice.Group = &skillCommandGroup{ID: catalogBundlePrefix + pkg, Name: pkg}
			choice.Shortcut = guide
			if !names[guide] {
				choice.Name = guide
			}
		}
		if names[choice.Name] {
			choice.Name = "shared:" + g.ID
		}
		names[choice.Name] = true
		out.Skills = append(out.Skills, choice)
		out.Prepared = true
		out.Supported = true
	}
}

// Same exact attachment as Team terminal operations. This action returns
// shared documents only, not personal libraries, admin data or project files.
func (api *StreamingAPI) externalSharedGuidance(w http.ResponseWriter, r *http.Request, args map[string]any) {
	named, live, err := currentAgentAttachment(r.Context(), GetUserFromContext(r.Context()), externalArg(args, "agent_name"), externalArg(args, "attachment_id"))
	if !liveSharedSkills() || IsLocalMode() || err != nil || live == nil || live.AccessToken == nil || live.AccessToken.FileGuard != nil || live.AccessToken.ProjectKind != "" || named.Attachment == nil || named.Attachment.SessionID == "" || (named.Attachment.Provider != "claude" && named.Attachment.Provider != "codex") {
		log.Printf("[SKILLS] event=native_refused reason=attachment_unavailable")
		externalError(w, 403, "attachment_refused", errSharedUnavailable.Error())
		return
	}
	writeSharedGuidance(w, context.WithValue(r.Context(), UserContextKey, live), externalArg(args, "guide_id"), externalArg(args, "guide_file"))
}
