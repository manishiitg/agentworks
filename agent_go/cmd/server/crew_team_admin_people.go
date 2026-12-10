package server

import (
	"context"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/costledger"
)

// The Company tab: what everyone on this server is doing, not only people in the viewer's Teams (owner, 25 Nov, #3900;
// for everyone since 2 Dec): people working in their own projects, and Mac apps running on the server's AI account.
// Built from the cost ledger, which records every turn by person and project; it shows activity and counts only, never
// chat titles or text. A project the viewer cannot open is shown without its name (an admin sees every name).

type crewTeamAdminPerson = apicontract.TeamAdminPerson

// crewTeamAdminActiveFor: someone whose last turn ended this recently is still at work.
const crewTeamAdminActiveFor = 5 * time.Minute

type crewTeamAdminUsage struct {
	crewTeamAdminUse
	projects   map[string]string // product id -> name
	kinds      map[string]string // product id -> kind ("crew", ...)
	perProject map[string]*crewTeamAdminUse
	perAgent   map[string]*crewTeamAdminUse // AI program ("Claude Code", "Muse (Mac app)")
	website    bool                         // worked on the server (website or online project) this week
	desktop    bool                         // used AI through a desktop app on the company account this week
}

// One part of a person's work (all of it, one project or one AI program): chats, tokens and active time today, the
// last turn this week.
type crewTeamAdminUse struct {
	sessions map[string]bool
	tokens   int64
	slots    map[int64]bool // active 5-minute slots today
	last     time.Time
}

// crewTeamAdminSlot: time is counted in 5-minute slots with model work in them, so "1h 20m" means about that long
// at work, not the time between the first and last turn (owner, 1 Dec: "token count ... and time also").
const crewTeamAdminSlot = 5 * time.Minute

func newCrewTeamAdminUse() *crewTeamAdminUse {
	return &crewTeamAdminUse{sessions: map[string]bool{}, slots: map[int64]bool{}}
}

func (u *crewTeamAdminUse) seen(at time.Time) {
	if at.After(u.last) {
		u.last = at
	}
}

// add counts one ledger entry from today: a turn ends at its timestamp and ran for its model time (capped at an hour).
func (u *crewTeamAdminUse) add(e costledger.Entry, tokens int64) {
	u.tokens += tokens
	if e.SessionID != "" {
		u.sessions[e.SessionID] = true
	}
	ran := min(time.Duration(e.LLMGenerationDurationMS)*time.Millisecond, time.Hour)
	for t := e.Timestamp.Add(-ran); !t.After(e.Timestamp); t = t.Add(crewTeamAdminSlot) {
		u.slots[t.Unix()/int64(crewTeamAdminSlot/time.Second)] = true
	}
	u.slots[e.Timestamp.Unix()/int64(crewTeamAdminSlot/time.Second)] = true
}

func (u *crewTeamAdminUse) doneLine() string {
	parts := []string{}
	if line := crewTeamOverviewDoneLine(crewTeamOverviewCounts{Chats: len(u.sessions), Tokens: u.tokens}); line != "" {
		parts = append(parts, line)
	}
	if n := len(u.slots); n > 0 {
		parts = append(parts, crewTeamAdminDuration(time.Duration(n)*crewTeamAdminSlot))
	}
	return strings.Join(parts, " · ")
}

func (u *crewTeamAdminUse) merge(o *crewTeamAdminUse) {
	u.tokens += o.tokens
	maps.Copy(u.sessions, o.sessions)
	maps.Copy(u.slots, o.slots)
	u.seen(o.last)
}

// crewTeamCompanyCanOpen: a project's name shows in the Company tab only to someone who can open it (a person's own
// projects stay private until they share them). Only Crews are checked; other kinds stay unnamed for non-admins.
// Answers are kept a minute: every open Team menu polls.
func crewTeamCompanyCanOpen(ctx context.Context, claims *UserClaims, kind, id string) bool {
	if kind != "crew" {
		return false
	}
	key := claims.UserID + "|" + id
	if v, ok := crewTeamCompanyAccess.Load(key); ok {
		if c := v.(crewTeamCompanyAccessAnswer); time.Since(c.at) < time.Minute {
			return c.ok
		}
	}
	ref, found := resolveCrewPath(ctx, claims.UserID, crewProjectRootByID(id))
	ok := found && crewAccessFor(claims, ref) != crewAccessNone
	crewTeamCompanyAccess.Store(key, crewTeamCompanyAccessAnswer{ok: ok, at: time.Now()})
	return ok
}

type crewTeamCompanyAccessAnswer struct {
	ok bool
	at time.Time
}

var crewTeamCompanyAccess sync.Map // viewer|project -> crewTeamCompanyAccessAnswer

func crewTeamAdminDuration(d time.Duration) string {
	h, m := int(d.Hours()), int(d.Minutes())%60
	switch {
	case h == 0:
		return fmt.Sprintf("%dm", m)
	case m == 0:
		return fmt.Sprintf("%dh", h)
	}
	return fmt.Sprintf("%dh %dm", h, m)
}

type crewTeamAdminCached struct {
	at    time.Time
	users map[string]*crewTeamAdminUsage
}

var (
	crewTeamAdminMu         sync.Mutex
	crewTeamAdminCache      crewTeamAdminCached
	crewTeamAdminRefreshing bool
)

// crewTeamAdminUsageToday reads the last week of the ledger (counts cover the last 24 hours) for the whole server. Only the first read waits; after
// that an admin's poll gets the last summary at once and an older one is read again in the background, one read at
// a time (reading on the poll made every admin's Team menu several times slower).
func crewTeamAdminUsageToday(ctx context.Context) map[string]*crewTeamAdminUsage {
	crewTeamAdminMu.Lock()
	cached := crewTeamAdminCache
	stale := time.Since(cached.at) >= crewTeamOverviewFor
	start := stale && cached.users != nil && !crewTeamAdminRefreshing
	if start {
		crewTeamAdminRefreshing = true
	}
	crewTeamAdminMu.Unlock()
	if cached.users == nil {
		users := crewTeamAdminReadUsage(ctx)
		crewTeamAdminMu.Lock()
		crewTeamAdminCache = crewTeamAdminCached{at: time.Now(), users: users}
		crewTeamAdminMu.Unlock()
		return users
	}
	if start {
		go func() {
			users := crewTeamAdminReadUsage(context.Background())
			crewTeamAdminMu.Lock()
			crewTeamAdminCache = crewTeamAdminCached{at: time.Now(), users: users}
			crewTeamAdminRefreshing = false
			crewTeamAdminMu.Unlock()
		}()
	}
	return cached.users
}

func crewTeamAdminReadUsage(ctx context.Context) map[string]*crewTeamAdminUsage {
	return crewTeamAdminReadUsageAt(ctx, time.Now())
}

func crewTeamAdminReadUsageAt(ctx context.Context, now time.Time) map[string]*crewTeamAdminUsage {
	started := time.Now()
	users := map[string]*crewTeamAdminUsage{}
	api := runningServerAPI
	if api == nil || api.costLedger == nil {
		return users
	}
	// A week for "last active", so someone who worked two days ago is not missing; counts stay the last 24 hours.
	since := now.Add(-7 * 24 * time.Hour)
	today := now.Add(-24 * time.Hour)
	loc := costledger.DayLocation()
	dayEnd := time.Date(now.In(loc).Year(), now.In(loc).Month(), now.In(loc).Day()+1, 0, 0, 0, 0, loc)
	res, err := api.costLedger.CompanyUsageSummary(ctx, since, today, dayEnd)
	if err != nil {
		log.Printf("[CREW_TEAM_COMPANY] event=usage_read_failed err=%v ms=%d", err, time.Since(started).Milliseconds())
		return users
	}

	userParts := func(user, activity, productKind, productID, productName, provider string) []*crewTeamAdminUse {
		u := users[user]
		if u == nil {
			u = &crewTeamAdminUsage{crewTeamAdminUse: *newCrewTeamAdminUse(), projects: map[string]string{}, kinds: map[string]string{}, perProject: map[string]*crewTeamAdminUse{}, perAgent: map[string]*crewTeamAdminUse{}}
			users[user] = u
		}
		parts := []*crewTeamAdminUse{&u.crewTeamAdminUse}
		if activity == "mac_app" {
			u.desktop = true
		} else {
			u.website = true
		}
		// The name is looked up once per project, not on every entry: it reads the project's files.
		if activity != "mac_app" && productID != "" {
			if u.projects[productID] == "" {
				u.projects[productID] = firstNonEmptyTrimmed(productName, crewTeamAdminProductName(productKind, productID))
				u.kinds[productID] = productKind
			}
			if u.perProject[productID] == nil {
				u.perProject[productID] = newCrewTeamAdminUse()
			}
			parts = append(parts, u.perProject[productID])
		}
		// Which AI program did the work; the Mac app's turns on the company account are named apart.
		if agent := providerAccountProductName(provider); agent != "" {
			if activity == "mac_app" {
				agent += " (Mac app)"
			}
			if u.perAgent[agent] == nil {
				u.perAgent[agent] = newCrewTeamAdminUse()
			}
			parts = append(parts, u.perAgent[agent])
		}
		return parts
	}

	for _, g := range res.Groups {
		for _, part := range userParts(g.Person, g.Activity, g.ProductKind, g.ProductID, g.ProductName, g.Provider) {
			part.seen(g.LastAt)
			part.tokens += g.DayTokens
		}
	}
	for _, s := range res.Sessions {
		for _, part := range userParts(s.Person, s.Activity, "", s.ProductID, "", s.Provider) {
			part.sessions[s.SessionID] = true
		}
	}
	for _, sl := range res.Slots {
		startSlot, endSlot := sl.StartSlot, sl.EndSlot
		if startSlot > endSlot {
			startSlot = endSlot
		}
		for _, part := range userParts(sl.Person, sl.Activity, "", sl.ProductID, "", sl.Provider) {
			for slot := startSlot; slot <= endSlot; slot++ {
				part.slots[slot] = true
			}
		}
	}

	log.Printf("[CREW_TEAM_COMPANY] event=usage_read rows_summary=%d rows_sessions=%d rows_slots=%d users=%d ms=%d",
		len(res.Groups), len(res.Sessions), len(res.Slots), len(users), time.Since(started).Milliseconds())
	return users
}

func crewTeamAdminLine(name string, use *crewTeamAdminUse) apicontract.TeamAdminProject {
	row := apicontract.TeamAdminProject{Name: name, Done: use.doneLine()}
	if !use.last.IsZero() {
		row.Last = use.last.UTC().Format(time.RFC3339)
	}
	return row
}

func crewTeamAdminSortLines(rows []apicontract.TeamAdminProject) []apicontract.TeamAdminProject {
	slices.SortFunc(rows, func(a, b apicontract.TeamAdminProject) int {
		if c := strings.Compare(b.Last, a.Last); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	return rows
}

func crewTeamAdminProductName(kind, id string) string {
	if kind == "crew" {
		if _, title := crewOwnerAndTitle(id); title != "" {
			return title
		}
	}
	return ""
}

// crewTeamAdminMacsOnline is who has a desktop app connected to this server right now, and which one ("Mac app").
func crewTeamAdminMacsOnline() map[string]string {
	out := map[string]string{}
	crewMacSockets.Lock()
	defer crewMacSockets.Unlock()
	for _, sock := range crewMacSockets.byDevice {
		out[sock.owner] = firstNonEmptyTrimmed(sock.app, "Desktop app")
	}
	return out
}

// crewDesktopAppName names a desktop app by the OS it said in hello; older apps don't say.
func crewDesktopAppName(platform string) string {
	switch platform {
	case "darwin":
		return "Mac app"
	case "windows":
		return "Windows app"
	case "linux":
		return "Linux app"
	}
	return "Desktop app"
}

// Which desktop apps each person connected with since the server started (Company tab: what people use, owner 7 Dec).
var crewDesktopApps = struct {
	sync.Mutex
	byUser map[string]map[string]bool
}{byUser: map[string]map[string]bool{}}

func crewDesktopAppSeen(user, app string) {
	crewDesktopApps.Lock()
	defer crewDesktopApps.Unlock()
	if crewDesktopApps.byUser[user] == nil {
		crewDesktopApps.byUser[user] = map[string]bool{}
	}
	crewDesktopApps.byUser[user][app] = true
}

// crewTeamCompanyApps is where a person uses AgentWorks: their desktop apps and the website, as the Company row shows it.
func crewTeamCompanyApps(user string, u *crewTeamAdminUsage) []string {
	crewDesktopApps.Lock()
	apps := slices.Sorted(maps.Keys(crewDesktopApps.byUser[user]))
	crewDesktopApps.Unlock()
	if len(apps) > 1 {
		apps = slices.DeleteFunc(apps, func(a string) bool { return a == "Desktop app" })
	}
	if u != nil && u.desktop && len(apps) == 0 {
		apps = append(apps, "Desktop app")
	}
	if u != nil && u.website {
		apps = append(apps, "Website")
	}
	return apps
}

// crewTeamCompanyPeople is everyone on this server: the Team menu's Company tab, apart from the viewer's Teams (owner,
// 1 Dec: "team and company are seperate"), for everyone (owner, 2 Dec). People with work this week, with one line per
// project; people whose Mac app is connected now; every other account as quiet.
func crewTeamCompanyPeople(ctx context.Context, claims *UserClaims) []crewTeamAdminPerson {
	viewer, admin := claims.UserID, claimsIsAdmin(claims)
	now := time.Now()
	label := shareOwnerLabeler() // reads the user directory once, not once per person
	online := crewTeamAdminMacsOnline()
	usage := crewTeamAdminUsageToday(ctx)
	out := []crewTeamAdminPerson{}
	seen := map[string]bool{}
	hiddenTotal := 0
	for user, u := range usage {
		if seen[user] {
			continue
		}
		// One line per project and per AI program, newest first: the admin opens the person to see where they worked and
		// with which agents (owner, 1 Dec). Projects the viewer cannot open fold into one unnamed line.
		projects := []apicontract.TeamAdminProject{}
		hidden, hiddenUse := 0, newCrewTeamAdminUse()
		for id, name := range u.projects {
			use := u.perProject[id]
			if name == "" || use == nil {
				continue
			}
			if !admin && user != viewer && !crewTeamCompanyCanOpen(ctx, claims, u.kinds[id], id) {
				hidden++
				hiddenUse.merge(use)
				continue
			}
			projects = append(projects, crewTeamAdminLine(name, use))
		}
		if hidden > 0 {
			hiddenTotal += hidden
			name := "1 private project"
			if hidden > 1 {
				name = fmt.Sprintf("%d private projects", hidden)
			}
			projects = append(projects, crewTeamAdminLine(name, hiddenUse))
		}
		agents := []apicontract.TeamAdminProject{}
		for name, use := range u.perAgent {
			agents = append(agents, crewTeamAdminLine(name, use))
		}
		seen[user] = true
		p := crewTeamAdminPerson{UserAvatarFields: avatarFieldsFor(user, ""), UserID: user, Person: firstNonEmptyTrimmed(label(user), "Someone"), Active: now.Sub(u.last) < crewTeamAdminActiveFor, Projects: crewTeamAdminSortLines(projects), Agents: crewTeamAdminSortLines(agents), Online: online[user] != "", OpenApp: online[user], Apps: crewTeamCompanyApps(user, u), Done: u.doneLine()}
		if !u.last.IsZero() {
			p.Last = u.last.UTC().Format(time.RFC3339)
		}
		out = append(out, p)
	}
	// The rest of the accounts: a connected Mac app, or quiet.
	if dir, err := loadUserDirectory(); err == nil {
		for _, user := range directoryUsers(dir) {
			if seen[user] {
				continue
			}
			seen[user] = true
			out = append(out, crewTeamAdminPerson{UserAvatarFields: avatarFieldsFor(user, ""), UserID: user, Person: firstNonEmptyTrimmed(label(user), "Someone"), Online: online[user] != "", OpenApp: online[user], Apps: crewTeamCompanyApps(user, nil), Quiet: online[user] == ""})
		}
	}
	logOnChange(fmt.Sprintf("team_company|%s|%v|%d|%d", viewer, admin, len(out), hiddenTotal),
		"[TEAM_MONITOR] event=company_view person=%s admin=%v people=%d private_projects=%d", viewer, admin, len(out), hiddenTotal)
	// Names as the Team menu shows them everywhere else: a first name, not the sign-in email (owner, 1 Dec).
	raw := map[string]string{}
	for _, p := range out {
		raw[p.UserID] = p.Person
	}
	names := crewTeamDistinctNames(raw)
	for i := range out {
		out[i].Person = firstNonEmptyTrimmed(names[out[i].UserID], out[i].Person)
		if out[i].UserID == viewer {
			out[i].Person = "You"
		}
	}
	// Active people first, then connected Mac apps, then the most recent; quiet accounts by name.
	slices.SortFunc(out, func(a, b crewTeamAdminPerson) int {
		for _, first := range [][2]bool{{a.Active, b.Active}, {!a.Quiet, !b.Quiet}, {a.Online, b.Online}} {
			if first[0] != first[1] {
				if first[0] {
					return -1
				}
				return 1
			}
		}
		if a.Quiet {
			return strings.Compare(strings.ToLower(a.Person), strings.ToLower(b.Person))
		}
		return strings.Compare(b.Last, a.Last)
	})
	return out
}
