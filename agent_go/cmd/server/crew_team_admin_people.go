package server

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/costledger"
)

// An admin sees what everyone on this server is doing, not only people in their Teams (owner, 25 Nov, #3900):
// people working in their own projects, and Mac apps running on the server's AI account. Built from the cost ledger,
// which records every turn by person and project; it shows activity and counts only, never chat titles or text,
// so a person's private chats stay private.

type crewTeamAdminPerson = apicontract.TeamAdminPerson

// crewTeamAdminActiveFor: someone whose last turn ended this recently is still at work.
const crewTeamAdminActiveFor = 5 * time.Minute

type crewTeamAdminUsage struct {
	sessions    map[string]bool
	tokens      int64
	last        time.Time
	projects    map[string]string // product id -> name
	perProject  map[string]*crewTeamAdminProjectUse
	macTokens   int64
	macPrograms map[string]bool
}

// One project's part of a person's work: chats and tokens today, the last turn this week.
type crewTeamAdminProjectUse struct {
	sessions map[string]bool
	tokens   int64
	last     time.Time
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
	users := map[string]*crewTeamAdminUsage{}
	api := runningServerAPI
	if api == nil || api.costLedger == nil {
		return users
	}
	now := time.Now()
	// A week for "last active", so someone who worked two days ago is not missing; counts stay the last 24 hours.
	since := now.Add(-7 * 24 * time.Hour)
	today := now.Add(-24 * time.Hour)
	loc := costledger.DayLocation()
	_ = api.costLedger.VisitEntries(ctx, since.In(loc).Format("2006-01-02"), now.In(loc).Format("2006-01-02"), func(e costledger.Entry) error {
		user := firstNonEmptyTrimmed(e.ActorID, e.UserID)
		if user == "" || e.Timestamp.Before(since) {
			return nil
		}
		var a costledger.Aggregate
		a.AddEntry(e)
		n := crewTeamWorkTokens(a)
		u := users[user]
		if u == nil {
			u = &crewTeamAdminUsage{sessions: map[string]bool{}, projects: map[string]string{}, perProject: map[string]*crewTeamAdminProjectUse{}, macPrograms: map[string]bool{}}
			users[user] = u
		}
		if e.Timestamp.After(u.last) {
			u.last = e.Timestamp
		}
		// The name is looked up once per project, not on every entry: it reads the project's files.
		if e.Activity != "mac_app" && e.ProductID != "" && u.projects[e.ProductID] == "" {
			u.projects[e.ProductID] = firstNonEmptyTrimmed(e.ProductName, crewTeamAdminProductName(e.ProductKind, e.ProductID))
		}
		var use *crewTeamAdminProjectUse
		if e.Activity != "mac_app" && e.ProductID != "" {
			use = u.perProject[e.ProductID]
			if use == nil {
				use = &crewTeamAdminProjectUse{sessions: map[string]bool{}}
				u.perProject[e.ProductID] = use
			}
			if e.Timestamp.After(use.last) {
				use.last = e.Timestamp
			}
		}
		if e.Timestamp.Before(today) {
			return nil
		}
		if e.Activity == "mac_app" {
			u.macTokens += n
			if e.Provider != "" {
				u.macPrograms[providerAccountProductName(e.Provider)] = true
			}
			return nil
		}
		u.tokens += n
		if e.SessionID != "" {
			u.sessions[e.SessionID] = true
		}
		if use != nil {
			use.tokens += n
			if e.SessionID != "" {
				use.sessions[e.SessionID] = true
			}
		}
		return nil
	})
	return users
}

func crewTeamAdminProductName(kind, id string) string {
	if kind == "crew" {
		if _, title := crewOwnerAndTitle(id); title != "" {
			return title
		}
	}
	return ""
}

// crewTeamAdminMacsOnline is who has a Mac app connected to this server right now.
func crewTeamAdminMacsOnline() map[string]bool {
	out := map[string]bool{}
	crewMacSockets.Lock()
	defer crewMacSockets.Unlock()
	for _, sock := range crewMacSockets.byDevice {
		out[sock.owner] = true
	}
	return out
}

// crewTeamCompanyPeople is everyone on this server, for an admin only: the Team menu's Company tab, apart from the
// viewer's Teams (owner, 1 Dec: "team and company are seperate"). People with work this week, with one line per
// project; people whose Mac app is connected now; every other account as quiet.
func crewTeamCompanyPeople(ctx context.Context, viewer string) []crewTeamAdminPerson {
	now := time.Now()
	label := shareOwnerLabeler() // reads the user directory once, not once per person
	online := crewTeamAdminMacsOnline()
	usage := crewTeamAdminUsageToday(ctx)
	out := []crewTeamAdminPerson{}
	seen := map[string]bool{}
	for user, u := range usage {
		if seen[user] {
			continue
		}
		// One line per project, newest first: the admin opens the person to see where they worked (owner, 1 Dec).
		projects := []apicontract.TeamAdminProject{}
		for id, name := range u.projects {
			if name == "" {
				continue
			}
			row := apicontract.TeamAdminProject{Name: name}
			if use := u.perProject[id]; use != nil {
				row.Done = crewTeamOverviewDoneLine(crewTeamOverviewCounts{Chats: len(use.sessions), Tokens: use.tokens})
				if !use.last.IsZero() {
					row.Last = use.last.UTC().Format(time.RFC3339)
				}
			}
			projects = append(projects, row)
		}
		slices.SortFunc(projects, func(a, b apicontract.TeamAdminProject) int {
			if c := strings.Compare(b.Last, a.Last); c != 0 {
				return c
			}
			return strings.Compare(a.Name, b.Name)
		})
		seen[user] = true
		p := crewTeamAdminPerson{UserID: user, Person: firstNonEmptyTrimmed(label(user), "Someone"), Active: now.Sub(u.last) < crewTeamAdminActiveFor, Projects: projects, Online: online[user]}
		if !u.last.IsZero() {
			p.Last = u.last.UTC().Format(time.RFC3339)
		}
		if len(projects) > 0 && (len(u.sessions) > 0 || u.tokens > 0) {
			p.Done = crewTeamOverviewDoneLine(crewTeamOverviewCounts{Chats: len(u.sessions), Tokens: u.tokens})
		}
		if u.macTokens > 0 {
			programs := slices.Sorted(func(yield func(string) bool) {
				for name := range u.macPrograms {
					if !yield(name) {
						return
					}
				}
			})
			p.Mac = strings.Join(append([]string{crewTeamOverviewTokensLabel(u.macTokens) + " tokens"}, programs...), " · ")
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
			out = append(out, crewTeamAdminPerson{UserID: user, Person: firstNonEmptyTrimmed(label(user), "Someone"), Online: online[user], Quiet: !online[user]})
		}
	}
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
