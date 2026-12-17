package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/livefeed"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
)

// Organization Vault key scoping (#8697, owner 17 Dec 2026):
// One list in Organization › Vault, with one access rule per key:
//   - "organization" (default when no policy row exists): every active account on this server gets it.
//   - "scoped": specific Company Teams (Organization › Teams, resolved live) and/or specific active people.
//
// Runtime delivery:
//   - A person's Mac and own chat turns receive every key where companyKeyAllowedForPerson(name, person) is true.
//   - An online project (server Crew) automatically receives every key where companyKeyAllowedForProject(name, project)
//     is true: all "organization" keys plus any "scoped" key whose AllowedTeams intersects the project's linked
//     Company Teams. User-only keys never leak into shared/automated runs; they follow that user on their own turns.
//   - Policy metadata stores names, Team IDs, User IDs, and monotonic revisions — never secret values.

const (
	companyKeyAccessOrg    = "organization"
	companyKeyAccessScoped = "scoped"
	companyKeysPolicyFile  = "company-keys-policy.json"
	companyKeysMaxRemoved  = 100
)

type companyKeyPolicy struct {
	Access       string   `json:"access"`
	AllowedTeams []string `json:"allowed_teams,omitempty"`
	AllowedUsers []string `json:"allowed_users,omitempty"`
	UpdatedAt    string   `json:"updated_at,omitempty"`
	UpdatedBy    string   `json:"updated_by,omitempty"`
	Revision     uint64   `json:"revision,omitempty"`
}

type companyKeyRemovedNotice struct {
	Name      string   `json:"name"`
	RemovedAt string   `json:"removed_at"`
	RemovedBy string   `json:"removed_by,omitempty"`
	Revision  uint64   `json:"revision"`
	Access    string   `json:"access"`
	Teams     []string `json:"allowed_teams,omitempty"`
	Users     []string `json:"allowed_users,omitempty"`
}

type companyKeysPolicyState struct {
	Keys    map[string]companyKeyPolicy        `json:"keys"`
	Removed map[string]companyKeyRemovedNotice `json:"removed,omitempty"`
}

var companyKeysPolicyStore struct {
	mu    sync.RWMutex
	path  string
	state companyKeysPolicyState
}

func companyKeysPolicyPath() string {
	state, err := workflowCLIStateRoot()
	if err != nil || strings.TrimSpace(state) == "" {
		return ""
	}
	return filepath.Join(state, companyKeysPolicyFile)
}

func cloneCompanyKeyPolicy(p companyKeyPolicy) companyKeyPolicy {
	p.AllowedTeams = append([]string(nil), p.AllowedTeams...)
	p.AllowedUsers = append([]string(nil), p.AllowedUsers...)
	return p
}

func cloneCompanyKeysPolicyState(in companyKeysPolicyState) companyKeysPolicyState {
	out := companyKeysPolicyState{
		Keys:    make(map[string]companyKeyPolicy, len(in.Keys)),
		Removed: make(map[string]companyKeyRemovedNotice, len(in.Removed)),
	}
	for k, v := range in.Keys {
		out.Keys[k] = cloneCompanyKeyPolicy(v)
	}
	for k, v := range in.Removed {
		v.Teams = append([]string(nil), v.Teams...)
		v.Users = append([]string(nil), v.Users...)
		out.Removed[k] = v
	}
	return out
}

func loadCompanyKeysPolicyStateLocked(path string) companyKeysPolicyState {
	if path == "" {
		return companyKeysPolicyState{Keys: map[string]companyKeyPolicy{}, Removed: map[string]companyKeyRemovedNotice{}}
	}
	if companyKeysPolicyStore.path == path && companyKeysPolicyStore.state.Keys != nil {
		return companyKeysPolicyStore.state
	}
	empty := companyKeysPolicyState{Keys: map[string]companyKeyPolicy{}, Removed: map[string]companyKeyRemovedNotice{}}
	raw, err := os.ReadFile(path)
	if err != nil {
		companyKeysPolicyStore.path = path
		companyKeysPolicyStore.state = empty
		return empty
	}
	var loaded companyKeysPolicyState
	if json.Unmarshal(raw, &loaded) != nil {
		companyKeysPolicyStore.path = path
		companyKeysPolicyStore.state = empty
		return empty
	}
	if loaded.Keys == nil {
		loaded.Keys = map[string]companyKeyPolicy{}
	}
	if loaded.Removed == nil {
		loaded.Removed = map[string]companyKeyRemovedNotice{}
	}
	companyKeysPolicyStore.path = path
	companyKeysPolicyStore.state = loaded
	return loaded
}

func readCompanyKeysPolicyState() companyKeysPolicyState {
	path := companyKeysPolicyPath()
	companyKeysPolicyStore.mu.Lock()
	defer companyKeysPolicyStore.mu.Unlock()
	return cloneCompanyKeysPolicyState(loadCompanyKeysPolicyStateLocked(path))
}

func mutateCompanyKeysPolicyState(fn func(*companyKeysPolicyState) error) error {
	path := companyKeysPolicyPath()
	companyKeysPolicyStore.mu.Lock()
	defer companyKeysPolicyStore.mu.Unlock()
	cur := cloneCompanyKeysPolicyState(loadCompanyKeysPolicyStateLocked(path))
	if err := fn(&cur); err != nil {
		return err
	}
	if path != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := fsutil.WriteJSONAtomic(path, cur, 0o600); err != nil {
			return err
		}
	}
	companyKeysPolicyStore.path = path
	companyKeysPolicyStore.state = cur
	return nil
}

func resetCompanyKeysPolicyCacheForTest() {
	companyKeysPolicyStore.mu.Lock()
	companyKeysPolicyStore.path = ""
	companyKeysPolicyStore.state = companyKeysPolicyState{}
	companyKeysPolicyStore.mu.Unlock()
}

// resolveCompanyKeyAllowedTeams resolves Company Team names or IDs (cteam_...) into canonical IDs.
func resolveCompanyKeyAllowedTeams(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	byID := map[string]string{}
	byName := map[string]string{}
	if teams, err := readCompanyTeams(); err == nil {
		for _, t := range teams {
			byID[t.ID] = t.ID
			if n := strings.ToLower(strings.TrimSpace(t.Name)); n != "" {
				byName[n] = t.ID
			}
		}
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(raw))
	for _, entry := range raw {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			continue
		}
		id := trimmed
		if mapped := byID[trimmed]; mapped != "" {
			id = mapped
		} else if mapped := byName[strings.ToLower(trimmed)]; mapped != "" {
			id = mapped
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// resolveCompanyKeyAllowedUsers resolves user IDs, emails, or usernames into canonical active user IDs.
func resolveCompanyKeyAllowedUsers(raw []string) []string {
	resolved := resolveCompanySkillAllowedUsers(raw)
	if len(resolved) == 0 {
		return nil
	}
	sort.Strings(resolved)
	return resolved
}

// normalizeCompanyKeyAccess validates and canonicalizes an access assignment for an Organization key.
func normalizeCompanyKeyAccess(access string, rawTeams, rawUsers []string) (string, []string, []string, error) {
	norm := strings.ToLower(strings.TrimSpace(access))
	switch norm {
	case "", companyKeyAccessOrg, "company", "everyone", "all":
		return companyKeyAccessOrg, nil, nil, nil
	case companyKeyAccessScoped, "users", "teams", "team", "user", "specific":
		teams := resolveCompanyKeyAllowedTeams(rawTeams)
		users := resolveCompanyKeyAllowedUsers(rawUsers)
		if len(teams) == 0 && len(users) == 0 {
			return "", nil, nil, errors.New("Select at least one Team or person when restricting access")
		}
		return companyKeyAccessScoped, teams, users, nil
	default:
		return "", nil, nil, fmt.Errorf("access must be %q (everyone) or %q (specific teams and people)", companyKeyAccessOrg, companyKeyAccessScoped)
	}
}

func companyKeyPolicyFor(name string) companyKeyPolicy {
	st := readCompanyKeysPolicyState()
	if p, ok := st.Keys[name]; ok {
		if p.Access == "" {
			p.Access = companyKeyAccessOrg
		}
		return p
	}
	return companyKeyPolicy{Access: companyKeyAccessOrg}
}

func personCompanyTeamIDs(person string) map[string]bool {
	out := map[string]bool{}
	if strings.TrimSpace(person) == "" {
		return out
	}
	teams, err := readCompanyTeams()
	if err != nil {
		return out
	}
	for _, t := range teams {
		if slices.Contains(t.Members, person) {
			out[t.ID] = true
		}
	}
	return out
}

func companyKeyPolicyAllowsPerson(p companyKeyPolicy, person string, userTeams map[string]bool) bool {
	if !companyKeyReader(person) {
		return false
	}
	if p.Access != companyKeyAccessScoped {
		return true
	}
	if slices.Contains(p.AllowedUsers, person) {
		return true
	}
	for _, tid := range p.AllowedTeams {
		if userTeams[tid] {
			return true
		}
	}
	return false
}

// companyKeyAllowedForPerson reports whether person may read/use the Organization key name.
func companyKeyAllowedForPerson(name, person string) bool {
	if !isCompanyKeyName(name) || !companyKeyReader(person) {
		return false
	}
	p := companyKeyPolicyFor(name)
	if p.Access != companyKeyAccessScoped {
		return true
	}
	return companyKeyPolicyAllowsPerson(p, person, personCompanyTeamIDs(person))
}

func projectCompanyTeamIDs(project string) map[string]bool {
	out := map[string]bool{}
	project = strings.TrimSpace(project)
	if project == "" {
		return out
	}
	root := crewProjectRootByID(project)
	if root == "" {
		return out
	}
	rec, ok := crewOwnerRecordAt(root)
	if !ok {
		return out
	}
	for _, tid := range rec.CompanyTeams {
		out[tid] = true
	}
	for tid := range rec.TeamSelections {
		out[tid] = true
	}
	return out
}

// companyKeyAllowedForProject reports whether an online project (including automated schedules/workflows)
// receives the Organization key name automatically:
//   - "organization" keys reach every online project.
//   - "scoped" keys reach an online project when one of their AllowedTeams is linked to that project.
//   - User-only scoped keys follow that user on their own turns (crew_own_chat_keys.go) and never leak into shared runs.
func companyKeyAllowedForProject(name, project string) bool {
	if !isCompanyKeyName(name) {
		return false
	}
	p := companyKeyPolicyFor(name)
	if p.Access != companyKeyAccessScoped {
		return true
	}
	if project == "" || len(p.AllowedTeams) == 0 {
		return false
	}
	linked := projectCompanyTeamIDs(project)
	for _, tid := range p.AllowedTeams {
		if linked[tid] {
			return true
		}
	}
	return false
}

// scopedCompanyKeysForPerson returns all Organization keys allowed for person (names + values) so
// own turns in online projects receive the caller's User- and Team-scoped keys even in projects not linked to that Team.
func scopedCompanyKeysForPerson(person string) []resolvedSecret {
	if !companyKeysOn() || !companyKeyReader(person) {
		return nil
	}
	st := readCompanyKeysPolicyState()
	userTeams := personCompanyTeamIDs(person)
	out := []resolvedSecret{}
	for _, s := range getGlobalSecrets() {
		if !isCompanyKeyName(s.Name) || strings.TrimSpace(s.Value) == "" {
			continue
		}
		p, ok := st.Keys[s.Name]
		if !ok || p.Access != companyKeyAccessScoped {
			continue
		}
		if companyKeyPolicyAllowsPerson(p, person, userTeams) {
			out = append(out, resolvedSecret{Name: s.Name, Value: s.Value})
		}
	}
	return out
}

// recordCompanyKeySaved records metadata & revision bump after saving/rotating a key.
// When updateAccess is false, existing access scope is preserved (defaulting to "organization" for new keys).
func recordCompanyKeySaved(name, actor, access string, teams, users []string, updateAccess bool) (companyKeyPolicy, error) {
	var saved companyKeyPolicy
	err := mutateCompanyKeysPolicyState(func(st *companyKeysPolicyState) error {
		prev := st.Keys[name]
		rev := prev.Revision + 1
		if rem, ok := st.Removed[name]; ok && rem.Revision >= rev {
			rev = rem.Revision + 1
		}
		next := prev
		if next.Access == "" {
			next.Access = companyKeyAccessOrg
		}
		if updateAccess {
			normAccess, normTeams, normUsers, err := normalizeCompanyKeyAccess(access, teams, users)
			if err != nil {
				return err
			}
			next.Access = normAccess
			next.AllowedTeams = normTeams
			next.AllowedUsers = normUsers
		}
		next.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		next.UpdatedBy = actor
		next.Revision = rev
		st.Keys[name] = next
		delete(st.Removed, name)
		saved = cloneCompanyKeyPolicy(next)
		return nil
	})
	if err == nil {
		log.Printf("[COMPANY_KEYS] event=saved name=%s actor=%s access=%s teams=%d users=%d revision=%d",
			name, logUsernameForUserID(actor), saved.Access, len(saved.AllowedTeams), len(saved.AllowedUsers), saved.Revision)
		pushCompanyKeysChanged()
	}
	return saved, err
}

// recordCompanyKeyAccess updates access scoping for an existing Organization key without changing its value.
func recordCompanyKeyAccess(name, actor, access string, teams, users []string) (companyKeyPolicy, error) {
	if _, ok := managedGlobalValue(name); !ok || !isCompanyKeyName(name) {
		return companyKeyPolicy{}, errGlobalNotFound
	}
	normAccess, normTeams, normUsers, err := normalizeCompanyKeyAccess(access, teams, users)
	if err != nil {
		return companyKeyPolicy{}, err
	}
	var saved companyKeyPolicy
	err = mutateCompanyKeysPolicyState(func(st *companyKeysPolicyState) error {
		prev := st.Keys[name]
		rev := prev.Revision + 1
		next := companyKeyPolicy{
			Access:       normAccess,
			AllowedTeams: normTeams,
			AllowedUsers: normUsers,
			UpdatedAt:    time.Now().UTC().Format(time.RFC3339),
			UpdatedBy:    actor,
			Revision:     rev,
		}
		st.Keys[name] = next
		saved = cloneCompanyKeyPolicy(next)
		return nil
	})
	if err == nil {
		log.Printf("[COMPANY_KEYS] event=access_updated name=%s actor=%s access=%s teams=%d users=%d revision=%d",
			name, logUsernameForUserID(actor), saved.Access, len(saved.AllowedTeams), len(saved.AllowedUsers), saved.Revision)
		pushCompanyKeysChanged()
	}
	return saved, err
}

// recordCompanyKeyDeleted removes policy state and stores a bounded tombstone so previously-eligible users
// see the one-time amber removal notice above chat.
func recordCompanyKeyDeleted(name, actor string) {
	var rev uint64
	_ = mutateCompanyKeysPolicyState(func(st *companyKeysPolicyState) error {
		prev, existed := st.Keys[name]
		rev = prev.Revision + 1
		access := prev.Access
		if access == "" {
			access = companyKeyAccessOrg
		}
		delete(st.Keys, name)
		if existed || rev > 0 {
			st.Removed[name] = companyKeyRemovedNotice{
				Name:      name,
				RemovedAt: time.Now().UTC().Format(time.RFC3339),
				RemovedBy: actor,
				Revision:  rev,
				Access:    access,
				Teams:     append([]string(nil), prev.AllowedTeams...),
				Users:     append([]string(nil), prev.AllowedUsers...),
			}
			// Bound tombstone map size (drop oldest entries if > companyKeysMaxRemoved).
			if len(st.Removed) > companyKeysMaxRemoved {
				type pair struct {
					k string
					t string
				}
				all := make([]pair, 0, len(st.Removed))
				for k, v := range st.Removed {
					all = append(all, pair{k, v.RemovedAt})
				}
				sort.Slice(all, func(i, j int) bool { return all[i].t < all[j].t })
				for i := 0; i < len(all)-companyKeysMaxRemoved; i++ {
					delete(st.Removed, all[i].k)
				}
			}
		}
		return nil
	})
	log.Printf("[COMPANY_KEYS] event=deleted name=%s actor=%s revision=%d", name, logUsernameForUserID(actor), rev)
	pushCompanyKeysChanged()
}

// pushCompanyKeysChanged notifies connected browsers and paired Macs immediately (zero polling).
func pushCompanyKeysChanged() {
	invalidateMacCompanyKeysCache()
	livefeed.Default.PublishProject(livefeed.CrewPanel, "")
}

func invalidateMacCompanyKeysCache() {
	macCompanyKeysCache.Range(func(k, _ any) bool {
		macCompanyKeysCache.Delete(k)
		return true
	})
}

func companyKeyTargetMaps() (map[string]apicontract.CompanyKeyTarget, map[string]apicontract.CompanyKeyTarget) {
	teamMap := map[string]apicontract.CompanyKeyTarget{}
	if teams, err := readCompanyTeams(); err == nil {
		for _, t := range teams {
			name := strings.TrimSpace(t.Name)
			if name == "" {
				name = t.ID
			}
			teamMap[t.ID] = apicontract.CompanyKeyTarget{ID: t.ID, Name: name}
		}
	}
	userMap := map[string]apicontract.CompanyKeyTarget{}
	if dir, err := loadUserDirectory(); err == nil && dir != nil {
		for _, u := range dir.Users {
			if u.Disabled {
				continue
			}
			name := strings.TrimSpace(u.Username)
			if name == "" {
				name = strings.TrimSpace(u.Email)
			}
			if name == "" {
				name = u.ID
			}
			userMap[u.ID] = apicontract.CompanyKeyTarget{ID: u.ID, Name: name, Email: strings.TrimSpace(u.Email)}
		}
	}
	return teamMap, userMap
}

func companyKeyTargetsForAdmin() ([]apicontract.CompanyKeyTarget, []apicontract.CompanyKeyTarget) {
	teamMap, userMap := companyKeyTargetMaps()
	teams := make([]apicontract.CompanyKeyTarget, 0, len(teamMap))
	for _, t := range teamMap {
		teams = append(teams, t)
	}
	sort.Slice(teams, func(i, j int) bool { return strings.ToLower(teams[i].Name) < strings.ToLower(teams[j].Name) })
	users := make([]apicontract.CompanyKeyTarget, 0, len(userMap))
	for _, u := range userMap {
		users = append(users, u)
	}
	sort.Slice(users, func(i, j int) bool { return strings.ToLower(users[i].Name) < strings.ToLower(users[j].Name) })
	return teams, users
}

func companyKeyAudienceLabel(p companyKeyPolicy, person string, userTeams map[string]bool, teamMap, userMap map[string]apicontract.CompanyKeyTarget) string {
	if p.Access != companyKeyAccessScoped {
		return "Everyone"
	}
	names := []string{}
	for _, tid := range p.AllowedTeams {
		if person != "" && !userTeams[tid] {
			continue
		}
		if t, ok := teamMap[tid]; ok {
			names = append(names, t.Name)
		} else {
			names = append(names, tid)
		}
	}
	if person != "" {
		if len(names) > 0 {
			return strings.Join(names, ", ")
		}
		if slices.Contains(p.AllowedUsers, person) {
			return "Shared with you"
		}
		return "Restricted"
	}
	for _, uid := range p.AllowedUsers {
		if u, ok := userMap[uid]; ok {
			names = append(names, u.Name)
		} else {
			names = append(names, logUsernameForUserID(uid))
		}
	}
	if len(names) == 0 {
		return "Restricted"
	}
	if len(names) <= 2 {
		return strings.Join(names, ", ")
	}
	parts := []string{}
	if len(p.AllowedTeams) > 0 {
		unit := "teams"
		if len(p.AllowedTeams) == 1 {
			unit = "team"
		}
		parts = append(parts, fmt.Sprintf("%d %s", len(p.AllowedTeams), unit))
	}
	if len(p.AllowedUsers) > 0 {
		unit := "people"
		if len(p.AllowedUsers) == 1 {
			unit = "person"
		}
		parts = append(parts, fmt.Sprintf("%d %s", len(p.AllowedUsers), unit))
	}
	return strings.Join(parts, ", ")
}

func companyKeyItemsFor(person string, admin bool, visibleNames []string) []apicontract.CompanyKeyItem {
	st := readCompanyKeysPolicyState()
	teamMap, userMap := companyKeyTargetMaps()
	userTeams := personCompanyTeamIDs(person)
	items := make([]apicontract.CompanyKeyItem, 0, len(visibleNames))
	for _, name := range visibleNames {
		p, ok := st.Keys[name]
		if !ok || p.Access == "" {
			p.Access = companyKeyAccessOrg
		}
		if !admin && !companyKeyPolicyAllowsPerson(p, person, userTeams) {
			continue
		}
		row := apicontract.CompanyKeyItem{
			Name:      name,
			Access:    p.Access,
			UpdatedAt: p.UpdatedAt,
			Revision:  p.Revision,
		}
		if p.UpdatedBy != "" {
			row.UpdatedBy = logUsernameForUserID(p.UpdatedBy)
		}
		if p.Access == companyKeyAccessScoped {
			if admin {
				for _, tid := range p.AllowedTeams {
					if t, ok := teamMap[tid]; ok {
						row.AllowedTeams = append(row.AllowedTeams, t)
					} else {
						row.AllowedTeams = append(row.AllowedTeams, apicontract.CompanyKeyTarget{ID: tid, Name: tid})
					}
				}
				for _, uid := range p.AllowedUsers {
					if u, ok := userMap[uid]; ok {
						row.AllowedUsers = append(row.AllowedUsers, u)
					} else {
						row.AllowedUsers = append(row.AllowedUsers, apicontract.CompanyKeyTarget{ID: uid, Name: logUsernameForUserID(uid)})
					}
				}
				row.AudienceLabel = companyKeyAudienceLabel(p, "", nil, teamMap, userMap)
			} else {
				row.AudienceLabel = companyKeyAudienceLabel(p, person, userTeams, teamMap, userMap)
			}
		} else {
			row.AudienceLabel = "Everyone"
		}
		items = append(items, row)
	}
	return items
}
