package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

type crewTeamMonitorConnection struct {
	Connection string             `json:"connection"`
	Network    string             `json:"network,omitempty"`
	NetworkID  string             `json:"network_id,omitempty"`
	Teams      []crewTeamLiveView `json:"teams"`
	// Company is everyone on that server and their work, Teams or not: the Team menu's Company tab, kept apart from the
	// viewer's Teams (owner, 1 Dec), shown to everyone (owner, 2 Dec).
	Company    []crewTeamAdminPerson `json:"company,omitempty"`
	HasCompany bool                  `json:"has_company,omitempty"`
	// Shares are pages shared with this person on that server (#8983), kept on the connection, not its Teams: someone
	// named under Specific people may be in no Team there.
	Shares []artifactShareNotice `json:"shares,omitempty"`
	Error  string                `json:"error,omitempty"`
}
type crewTeamMonitorReply struct {
	Connections []crewTeamMonitorConnection `json:"connections"`
	Notice      string                      `json:"notice,omitempty"`
	// People is the "By person" view: everyone in the viewer's Teams, across servers, with what they did.
	People []crewTeamOverviewPerson `json:"people"`
	// Tokens is the tokens used in the last 24 hours across all the listed Teams.
	Tokens int64 `json:"tokens"`
	// Summary is the menu's top line: "3 people working now · 4 Teams active today · 2.4M tokens".
	Summary string `json:"summary,omitempty"`
	// Overview: the viewer may see the board (admins only where company Teams are on, #8127). False, the reply keeps the
	// viewer's own Teams list (their cards, Pair invites, chat copies, Needs you) without the board, and the app shows no
	// Team monitor button.
	Overview           bool `json:"overview"`
	PersonalMCPCatchUp bool `json:"personal_mcp_catchup,omitempty"`
}

// Team membership, not the own-project sidebar, is the monitor's inventory.
func crewTeamMonitorFor(ctx context.Context, viewer, period string) ([]crewTeamLiveView, error) {
	started := time.Now()
	ctx = crewroot.EnsureReadResolver(ctx, fsutil.WorkspaceDocsRoot())
	out := []crewTeamLiveView{}
	root, err := crewroot.StateRoot()
	if err != nil {
		return out, err
	}
	entries, err := os.ReadDir(filepath.Join(root, "team-folders"))
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return out, err
	}
	teams := []crewTeam{}
	headerSkipped := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		// Read team.json live from disk (no auth cache), decoding only header
		// membership fields first; only admitted Teams pay for full Agents map
		// decode and withProjectRecords() (#7004).
		hdr, raw, path, err := readCrewTeamHeaderRaw(entry.Name())
		if err != nil {
			continue
		}
		if !crewTeamReachOpen(hdr, viewer) {
			crewTeamRecordHeaderOnly.Add(1)
			headerSkipped++
			continue
		}
		team, err := decodeCrewTeamFull(entry.Name(), path, raw)
		if err != nil {
			continue
		}
		teams = append(teams, team)
	}
	logAtMostEvery("crew_team_monitor_scan|"+viewer, logOnChangeRepeat, "[CREW_TEAM_READ] caller=monitor viewer=%s total_dirs=%d full_decodes=%d header_skipped=%d", viewer, len(entries), len(teams), headerSkipped)
	// Share one request-scoped live snapshot, batched terminal claims lookup,
	// and single-pass conversation indexes across this request's admitted Teams
	// (#7142). Nothing is kept after this request returns or shared across viewers.
	scope := newCrewTeamRequestScope(viewer)
	ctx = withCrewTeamRequestScope(ctx, scope)
	scope.preloadTerminals(ctx, teams)
	// Independent admitted Teams do not wait in series behind one slow Mac.
	out = make([]crewTeamLiveView, len(teams))
	var wg sync.WaitGroup
	for i, team := range teams {
		wg.Add(1)
		go func(i int, team crewTeam) {
			defer wg.Done()
			out[i] = crewTeamLiveFor(ctx, team, teamAgentsByPerson(ctx, team, viewer), viewer)
			overview := crewTeamOverviewOf(ctx, team, out[i], viewer, period, false)
			out[i].Overview = &overview
			// The overview's newest item (a file change, a chat, a commit) is also work: after a restart no agent may have
			// worked yet, and the Team still shows when it last did.
			if overview.Last != nil && overview.Last.At.After(out[i].lastWorkedAt) {
				out[i].lastWorkedAt = overview.Last.At
			}
			out[i].Work = crewTeamMonitorWorkFor(out[i], time.Now())
		}(i, team)
	}
	wg.Wait()
	elapsed := time.Since(started)
	if elapsed >= 200*time.Millisecond {
		log.Printf("[CREW_TEAM_MONITOR] event=request viewer=%s teams=%d terminal_preloads=%d snapshot_reads=%d activity_reads=%d default_key_reads=%d registry_doc_reads=%d ms=%d slow=true", viewer, len(teams), scope.terminalPreloads.Load(), scope.snapshotReads.Load(), scope.activityReads.Load(), scope.defaultKeyReads.Load(), scope.registryDocReads.Load(), elapsed.Milliseconds())
	} else {
		logAtMostEvery("crew_team_monitor_req|"+viewer, logOnChangeRepeat, "[CREW_TEAM_MONITOR] event=request viewer=%s teams=%d terminal_preloads=%d snapshot_reads=%d activity_reads=%d default_key_reads=%d registry_doc_reads=%d ms=%d", viewer, len(teams), scope.terminalPreloads.Load(), scope.snapshotReads.Load(), scope.activityReads.Load(), scope.defaultKeyReads.Load(), scope.registryDocReads.Load(), elapsed.Milliseconds())
	}
	return out, nil
}

func (api *StreamingAPI) handleCrewTeamMonitor(w http.ResponseWriter, r *http.Request) {
	steps, outcome := newCrewTeamMonitorSteps(r.Context()), "refused"
	claims := GetUserFromContext(r.Context())
	if claims != nil {
		defer func() { steps.log(claims.UserID, requestLogID(r), outcome) }()
	}
	if !crewTeamClaims(claims, "", false) || claims.AccessToken != nil || claims.Scope != "" {
		externalError(w, 403, "team_forbidden", "Open your Teams from your own AgentWorks account.")
		return
	}
	// The Teams overview (board=1) is for admins where company Teams are on (owner, 15 Dec, #8127); everyone else keeps
	// their own Teams list below (the projects whose People include them), without the board.
	board, overview := r.URL.Query().Get("board") == "1", companyTeamsOverviewAllowed(claims)
	if !overview && board {
		logOnChange(fmt.Sprintf("company_teams_overview|%s|true", claims.UserID), "[COMPANY_TEAMS] event=overview reason=not_admin viewer=%s route=monitor board=true outcome=refused", logUsernameForUserID(claims.UserID))
		externalError(w, http.StatusForbidden, "overview_admins_only", companyTeamsOverviewAdminsOnly)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	// The Team menu reads today; the Teams overview page also reads the last 7 days (period=week).
	// Callers that do not show the Company view pass company=0 so we skip the Company usage read (#7003).
	period, _, _ := crewTeamOverviewWindow(r.URL.Query().Get("period"))
	includeCompany := r.URL.Query().Get("company") != "0" && overview
	outcome = "unavailable"
	teams, err := crewTeamMonitorFor(r.Context(), claims.UserID, period)
	steps.mark("teams")
	if err != nil {
		externalError(w, 503, "team_unavailable", "Your Teams could not be loaded. Try again.")
		return
	}
	local := crewTeamMonitorConnection{Connection: "local", Teams: teams, Shares: artifactShareNotices(claims)}
	steps.mark("shares")
	// Everyone who sees the board sees the Organization tab (owner, 2 Dec: "yes make it for everyone"); scoped tokens
	// are already refused above.
	if overview && !IsLocalMode() {
		local.HasCompany = true
		if includeCompany {
			local.Company = crewTeamCompanyPeople(r.Context(), claims)
			steps.mark("company")
		}
	}
	out := crewTeamMonitorReply{Connections: []crewTeamMonitorConnection{local}, Overview: overview, PersonalMCPCatchUp: personalMCPCatchUpOn()}
	failed := []string{}
	if IsLocalMode() {
		out.Connections[0].Network = "This Mac"
		connections, err := teamServerConnections(claims.UserID)
		if err != nil {
			externalError(w, 503, "team_unavailable", "Your connected Teams could not be loaded. Try again.")
			return
		}
		var mu sync.Mutex
		var wg sync.WaitGroup
		noBoard, boardServers := []string{}, 0
		for _, connection := range connections {
			wg.Add(1)
			go func(c desktopConnection) {
				defer wg.Done()
				result := crewTeamMonitorConnection{Connection: c.ID, Network: crewTeamMonitorServerName(c), NetworkID: c.Server, Teams: []crewTeamLiveView{}}
				var good crewTeamMonitorGood
				var hasGood bool
				// A recent good read answers this poll at once and the server is read again in the background: one server
				// that doesn't answer held every poll for its whole wait (17-20 s) and slowed the whole app.
				// When the caller opens Organization and we haven't fetched its rows yet, do a fresh read with company=1.
				if cached, ok := crewTeamMonitorLastGood(claims.UserID, c.ID, period); ok && (!includeCompany || cached.hasCompanyRows || !cached.overview) {
					good, hasGood = cached, true
					crewTeamMonitorRefresh(claims.UserID, c, period, includeCompany, crewTeamMonitorRefreshWait)
				} else if reason, failed := crewTeamMonitorRecentFailureForConnection(claims.UserID, c, period); failed {
					// Honour the failure cooldown instead of launching another background poll on every request (#6376).
					result.Error = reason
				} else {
					read, err := crewTeamMonitorRead(r.Context(), claims.UserID, c, period, includeCompany, crewTeamMonitorFirstWait)
					if err != nil {
						result.Error = err.Error()
					} else {
						good, hasGood = read, true
					}
				}
				if hasGood {
					result.Teams, result.Shares = good.teams, artifactShareNoticesOn(c.Server, good.shares)
					if includeCompany {
						result.Company = good.company
					}
					result.HasCompany = good.hasCompany || len(result.Company) > 0
					// A server that shows this person no board (company Teams on, not an admin there, #8127) keeps its own list
					// (cards, Needs you, Pair, chat copies) without board lines or Organization rows, as on its website.
					if !good.overview {
						own := make([]crewTeamLiveView, len(result.Teams))
						copy(own, result.Teams)
						for i := range own {
							own[i].Overview = nil
						}
						result.Teams, result.Company, result.HasCompany = own, nil, false
						if board {
							result.Teams = []crewTeamLiveView{}
						}
						mu.Lock()
						noBoard = append(noBoard, c.ID)
						mu.Unlock()
						logOnChange(fmt.Sprintf("company_teams_overview_mac|%s|%s", claims.UserID, c.ID), "[COMPANY_TEAMS] event=overview reason=not_admin viewer=%s route=mac_monitor connection=%s board=%t outcome=own_list projects=%d", logUsernameForUserID(claims.UserID), c.ID, board, len(own))
					} else {
						mu.Lock()
						boardServers++
						mu.Unlock()
					}
				}
				if result.Error != "" {
					label := result.Network
					if label == "" {
						label = "A saved server"
					}
					mu.Lock()
					failed = append(failed, label+": "+result.Error)
					mu.Unlock()
				}
				mu.Lock()
				out.Connections = append(out.Connections, result)
				mu.Unlock()
			}(connection)
		}
		wg.Wait()
		steps.mark("servers")
		// The Mac shows the board (and its Team button) only when a saved server shows it to this person: the servers
		// that don't stay out of it (#8127).
		if len(noBoard) > 0 && boardServers == 0 {
			overview, out.Overview = false, false
			if board {
				logOnChange(fmt.Sprintf("company_teams_overview|%s|true", claims.UserID), "[COMPANY_TEAMS] event=overview reason=not_admin viewer=%s route=mac_monitor board=true outcome=refused servers=%d", logUsernameForUserID(claims.UserID), len(noBoard))
				externalError(w, http.StatusForbidden, "overview_admins_only", companyTeamsOverviewAdminsOnly)
				return
			}
		}
	}
	for _, source := range out.Connections {
		outcome := "listed"
		if source.Error != "" {
			outcome = "unavailable"
		}
		logOnChange("monitor|"+source.Connection+"|"+claims.UserID, "[TEAM_MONITOR] connection=%s viewer=%s teams=%d dropped_no_live=0 outcome=%s", source.Connection, claims.UserID, len(source.Teams), outcome)
	}
	// Name each server and its real reason; a count alone is not actionable.
	slices.Sort(failed)
	out.Notice = strings.Join(failed, " · ")
	if !overview {
		// The person's own Teams list (owner, 15 Dec 09:19, #8127): the Teams above are already only the projects whose
		// People include them, each card as an admin gets it (agents, Needs you, Pair, work line), so the phone home and
		// the top bar's own signals keep working. The board stays out: no per-Team overview lines, people, summary or
		// Organization rows.
		for i := range teams {
			teams[i].Overview = nil
		}
		out.People = []crewTeamOverviewPerson{}
		logOnChange(fmt.Sprintf("company_teams_overview|%s|false", claims.UserID), "[COMPANY_TEAMS] event=overview reason=not_admin viewer=%s route=monitor board=false outcome=own_list projects=%d", logUsernameForUserID(claims.UserID), len(teams))
		externalJSON(w, out)
		steps.mark("encode")
		outcome = "own_list"
		return
	}
	out.People, out.Tokens = crewTeamMonitorPeople(out.Connections)
	out.Summary = crewTeamMonitorSummary(out.Connections, out.Tokens, period)
	steps.mark("people")
	externalJSON(w, out)
	steps.mark("encode")
	outcome = "board"
}

// The first read of a server waits briefly; refreshes behind a recent good read may take longer.
var (
	crewTeamMonitorFirstWait   = 5 * time.Second
	crewTeamMonitorRefreshWait = 30 * time.Second
)

var crewTeamMonitorRefreshing sync.Map // viewer\x00connection -> refresh in progress

// A server that just failed is reported at once and retried only after its cooldown expires, not on every poll (#6376).
var (
	crewTeamMonitorFailureFor     = 30 * time.Second
	crewTeamMonitorAuthFailureFor = 10 * time.Minute
)

type crewTeamMonitorFailed struct {
	at         time.Time
	reason     string
	authFailed bool
	tokenHash  string
}

var crewTeamMonitorFailures sync.Map // viewer\x00connection -> crewTeamMonitorFailed

func crewTeamMonitorTokenFingerprint(token string) string {
	if token == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:8])
}

func crewTeamMonitorFailureLogKey(viewer, connection, period string) string {
	return "monitor_failed|" + connection + "|" + viewer + "|" + period
}

// crewTeamMonitorKey keys what the monitor remembers per viewer, saved server and period.
func crewTeamMonitorKey(viewer, connection, period string) string {
	return viewer + "\x00" + connection + "\x00" + period
}

// invalidateCrewTeamMonitorCache clears cached remote monitor reads for a connection after a
// server-pushed team.changed event (e.g. Pair start/stop/request, #5962) so the very next
// GET /api/crew-team-monitor returns fresh data instead of serving a stale cached snapshot.
// Preserves crewTeamMonitorFailures cooldown so unreachable servers don't stall polls (#6023).
func invalidateCrewTeamMonitorCache(viewer, connection string) {
	for _, period := range []string{"day", "week"} {
		key := crewTeamMonitorKey(viewer, connection, period)
		crewTeamMonitorGoodReads.Delete(key)
	}
}

// refreshCrewTeamMonitorBackground kicks off an async refresh on frequent team.busy events
// without deleting cached good reads (avoiding 5s synchronous waits on polls) or failure cooldown (#6023).
func refreshCrewTeamMonitorBackground(viewer, connection string) {
	if _, failed := crewTeamMonitorRecentFailure(viewer, connection, "day"); failed {
		return
	}
	connections, err := teamServerConnections(viewer)
	if err != nil {
		return
	}
	for _, c := range connections {
		if c.ID == connection {
			crewTeamMonitorRefresh(viewer, c, "day", false, crewTeamMonitorRefreshWait)
			// The week view (Teams overview) is refreshed too once someone has read it, so it doesn't stay behind
			// the day view; a week nobody opened is not read (review of 494248ca9a).
			if _, read := crewTeamMonitorGoodReads.Load(crewTeamMonitorKey(viewer, connection, "week")); read {
				crewTeamMonitorRefresh(viewer, c, "week", false, crewTeamMonitorRefreshWait)
			}
			return
		}
	}
}

func crewTeamMonitorRecentFailure(viewer, connection, period string) (string, bool) {
	v, ok := crewTeamMonitorFailures.Load(crewTeamMonitorKey(viewer, connection, period))
	if !ok {
		return "", false
	}
	failed := v.(crewTeamMonitorFailed)
	ttl := crewTeamMonitorFailureFor
	if failed.authFailed {
		ttl = crewTeamMonitorAuthFailureFor
	}
	if time.Since(failed.at) > ttl {
		return "", false
	}
	return failed.reason, true
}

// crewTeamMonitorRecentFailureForConnection honours transient and auth-failure cooldowns
// while clearing an auth failure immediately once the saved connection's token changes on re-sign-in (#6376).
func crewTeamMonitorRecentFailureForConnection(viewer string, c desktopConnection, period string) (string, bool) {
	key := crewTeamMonitorKey(viewer, c.ID, period)
	v, ok := crewTeamMonitorFailures.Load(key)
	if !ok {
		return "", false
	}
	failed := v.(crewTeamMonitorFailed)
	if failed.authFailed && failed.tokenHash != crewTeamMonitorTokenFingerprint(c.Token) {
		crewTeamMonitorFailures.Delete(key)
		logOnChangeLast.Delete(crewTeamMonitorFailureLogKey(viewer, c.ID, period))
		return "", false
	}
	ttl := crewTeamMonitorFailureFor
	if failed.authFailed {
		ttl = crewTeamMonitorAuthFailureFor
	}
	if time.Since(failed.at) > ttl {
		return "", false
	}
	return failed.reason, true
}

// crewTeamMonitorRefresh reads one server again in the background, one read per server at a time.
func crewTeamMonitorRefresh(viewer string, c desktopConnection, period string, includeCompany bool, wait time.Duration) {
	key := crewTeamMonitorKey(viewer, c.ID, period)
	if _, busy := crewTeamMonitorRefreshing.LoadOrStore(key, true); busy {
		return
	}
	go func() {
		defer crewTeamMonitorRefreshing.Delete(key)
		if _, err := crewTeamMonitorRead(context.Background(), viewer, c, period, includeCompany, wait); err != nil {
			// A server that keeps failing drops out once its last good read is older than crewTeamMonitorLastGoodFor.
			if _, _, _, transient := crewTeamMonitorFailure(err); !transient {
				crewTeamMonitorGoodReads.Delete(key)
			}
		}
	}()
}

// crewTeamMonitorRead reads one saved server's Teams and remembers a good read.
func crewTeamMonitorRead(ctx context.Context, viewer string, c desktopConnection, period string, includeCompany bool, wait time.Duration) (crewTeamMonitorGood, error) {
	key := crewTeamMonitorKey(viewer, c.ID, period)
	round, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	path := "/api/crew-team-monitor?period=" + period
	if !includeCompany {
		path += "&company=0"
	}
	var reply crewTeamMonitorReply
	if err := crewTeamRemoteJSON(round, viewer, c, http.MethodGet, path, nil, &reply); err != nil {
		status, code, reason, transient := crewTeamMonitorFailure(err)
		authFailed := !transient && (status == http.StatusUnauthorized || status == http.StatusForbidden)
		cooldown := crewTeamMonitorFailureFor
		if authFailed {
			cooldown = crewTeamMonitorAuthFailureFor
		}
		logOnChange(crewTeamMonitorFailureLogKey(viewer, c.ID, period),
			"[TEAM_MONITOR] connection=%s viewer=%s outcome=failed status=%d code=%q reason=%q wait=%s cooldown=%s",
			c.ID, viewer, status, code, reason, wait, cooldown)
		crewTeamMonitorFailures.Store(key, crewTeamMonitorFailed{
			at:         time.Now(),
			reason:     reason,
			authFailed: authFailed,
			tokenHash:  crewTeamMonitorTokenFingerprint(c.Token),
		})
		return crewTeamMonitorGood{}, &crewTeamMonitorReadError{reason: reason, cause: err}
	}
	teams := []crewTeamLiveView{}
	company := []crewTeamAdminPerson{}
	shares := []artifactShareNotice{}
	hasCompany := false
	for _, source := range reply.Connections {
		for _, share := range source.Shares {
			// A named share opens on its server's website; a Team copy opens here, from this Mac's synced Team folder.
			if share.Kind != "team" {
				share.URL = strings.TrimRight(c.Server, "/") + share.URL
			}
			shares = append(shares, share)
		}
		if source.HasCompany || len(source.Company) > 0 {
			hasCompany = true
		}
		company = append(company, source.Company...)
		for _, live := range source.Teams {
			crewTeamLiveLocalSelf(&live, c)
			live.Connection = c.ID
			if local := crewLocalCopyOf(live.ProjectID); local != "" {
				if b, err := crewroot.ReadSync(local); err == nil && b != nil && b.ConnectionID == c.ID {
					live.LocalProjectID = local
				}
			}
			teams = append(teams, live)
		}
	}
	good := crewTeamMonitorGood{
		at:             time.Now(),
		teams:          teams,
		shares:         shares,
		overview:       reply.Overview,
		hasCompany:     hasCompany,
		hasCompanyRows: includeCompany,
	}
	if includeCompany {
		good.company = company
	}
	crewTeamMonitorGoodReads.Store(key, good)
	crewTeamMonitorFailures.Delete(key)
	logOnChangeLast.Delete(crewTeamMonitorFailureLogKey(viewer, c.ID, period))
	return good, nil
}

type crewTeamMonitorReadError struct {
	reason string
	cause  error
}

func (e *crewTeamMonitorReadError) Error() string { return e.reason }
func (e *crewTeamMonitorReadError) Unwrap() error { return e.cause }

// crewTeamMonitorFailure turns one failed remote monitor read into its status,
// code, a plain reason and whether it is the kind that clears on the next poll.
func crewTeamMonitorFailure(err error) (status int, code, reason string, transient bool) {
	var httpErr *crewRemoteHTTPError
	var transport *crewRemoteTransportError
	var syntax *json.SyntaxError
	switch {
	case errors.As(err, &syntax):
		// An older server answers a route it doesn't have with its web page (#3900).
		return 0, "not_json", "needs an update to show Teams", false
	case errors.As(err, &transport):
		return 0, "transport", "didn't answer", true
	case errors.As(err, &httpErr):
		status, code = httpErr.Status, httpErr.Code
		switch {
		case status == http.StatusUnauthorized:
			return status, code, "sign in again", false
		case status == http.StatusForbidden:
			return status, code, "Teams aren't open to this sign-in", false
		case status == http.StatusNotFound:
			return status, code, "needs an update to show Teams", false
		case status >= 500:
			return status, code, "Teams didn't load", true
		}
		return status, code, "Teams didn't load", false
	}
	// 502/504 come back as plain errors from crewTeamRemoteDo; decode errors too.
	return 0, "", "Teams didn't load", true
}

const crewTeamMonitorLastGoodFor = 2 * time.Minute

type crewTeamMonitorGood struct {
	at             time.Time
	teams          []crewTeamLiveView
	shares         []artifactShareNotice
	overview       bool
	hasCompany     bool
	hasCompanyRows bool
	company        []crewTeamAdminPerson
}

var crewTeamMonitorGoodReads sync.Map // crewTeamMonitorKey -> crewTeamMonitorGood

func crewTeamMonitorLastGood(viewer, connection, period string) (crewTeamMonitorGood, bool) {
	v, ok := crewTeamMonitorGoodReads.Load(crewTeamMonitorKey(viewer, connection, period))
	if !ok || time.Since(v.(crewTeamMonitorGood).at) > crewTeamMonitorLastGoodFor {
		return crewTeamMonitorGood{}, false
	}
	return v.(crewTeamMonitorGood), true
}

// One Team-level summary, built only from the viewer-admitted live projection.
// Hidden/terminal journals are never read here; their explicit posts may appear.
type crewTeamMonitorWork = apicontract.TeamMonitorWork

func crewTeamMonitorWorkFor(live crewTeamLiveView, now time.Time) *crewTeamMonitorWork {
	out := &crewTeamMonitorWork{Working: len(crewTeamWorkingPeople(live))}
	if out.Working > 0 {
		out.Label = crewTeamPeopleWorkingLabel(out.Working)
	}
	at := live.lastWorkedAt
	// Preserve observed activity for stable recency ordering. Current work is
	// proof of activity only when its timestamp is otherwise unknown; quiet
	// reads never reset it.
	if out.Working > 0 && at.IsZero() {
		at = now
	}
	if !at.IsZero() {
		out.LastWorkedAt = at.UTC().Format(time.RFC3339Nano)
		age := max(time.Duration(0), now.Sub(at))
		switch {
		case age < time.Minute:
			out.LastWorkedLabel = "just now"
		case age < time.Hour:
			out.LastWorkedLabel = fmt.Sprintf("%dm ago", int(age/time.Minute))
		case age < 24*time.Hour:
			out.LastWorkedLabel = fmt.Sprintf("%dh ago", int(age/time.Hour))
		default:
			out.LastWorkedLabel = fmt.Sprintf("%dd ago", int(age/(24*time.Hour)))
		}
	}
	return out
}

func crewTeamMonitorServerName(c desktopConnection) string {
	name := friendlyServerName(c.Name, c.Server)
	if strings.EqualFold(name, "server") || strings.ContainsAny(name, ".:/") {
		return ""
	}
	return name
}

// crewTeamMonitorPeople merges each Team's people into one row per person and server, adding up what they did in
// all of the viewer's Teams, and the tokens of every listed Team.
func crewTeamMonitorPeople(connections []crewTeamMonitorConnection) ([]crewTeamOverviewPerson, int64) {
	merged := map[string]*crewTeamOverviewPerson{}
	order := []string{}
	var tokens int64
	for _, source := range connections {
		for _, team := range source.Teams {
			if team.Overview == nil {
				continue
			}
			tokens += team.Overview.Counts.Tokens
			for _, p := range team.Overview.People {
				key := source.Connection + "\x00" + p.UserID
				m := merged[key]
				if m == nil {
					m = &crewTeamOverviewPerson{UserID: p.UserID, Person: p.Person, Network: source.Network, Now: []crewTeamOverviewNow{}, Teams: []string{}}
					merged[key] = m
					order = append(order, key)
				}
				// A person working in two Teams is one person working, shown with one line.
				if p.Working > 0 && m.Working == 0 {
					m.Working = 1
					m.Now = append(m.Now, p.Now...)
				}
				if p.Working > 0 || p.Counts != (crewTeamOverviewCounts{}) {
					m.Teams = append(m.Teams, team.Name)
				}
				m.Counts.Chats += p.Counts.Chats
				m.Counts.Decisions += p.Counts.Decisions
				m.Counts.Tokens += p.Counts.Tokens
				if p.Working > 0 || p.Counts != (crewTeamOverviewCounts{}) {
					w := apicontract.TeamOverviewPersonTeam{ProjectID: team.ProjectID, Team: team.Name, Working: p.Working > 0, Done: crewTeamOverviewDoneLine(p.Counts), Last: p.Last}
					if len(p.Now) > 0 {
						w.Now = p.Now[0].Agent
						if p.Now[0].Title != "" {
							w.Now += " — " + p.Now[0].Title
						}
					}
					m.Work = append(m.Work, w)
				}
				if p.Last != nil && (m.Last == nil || p.Last.At.After(m.Last.At)) {
					last := *p.Last
					last.Line += " in " + team.Name
					m.Last = &last
				}
			}
		}
	}
	out := []crewTeamOverviewPerson{}
	for _, key := range order {
		merged[key].Done = crewTeamOverviewDoneLine(merged[key].Counts)
		crewTeamOverviewSortWork(merged[key].Work)
		out = append(out, *merged[key])
	}
	crewTeamOverviewSortPeople(out)
	return out, tokens
}

// Working Teams first, then the one worked in most recently, then by name.
func crewTeamOverviewSortWork(work []apicontract.TeamOverviewPersonTeam) {
	slices.SortFunc(work, func(a, b apicontract.TeamOverviewPersonTeam) int {
		if a.Working != b.Working {
			if a.Working {
				return -1
			}
			return 1
		}
		var at, bt time.Time
		if a.Last != nil {
			at = a.Last.At
		}
		if b.Last != nil {
			bt = b.Last.At
		}
		if c := bt.Compare(at); c != 0 {
			return c
		}
		return strings.Compare(a.Team, b.Team)
	})
}

// crewTeamMonitorSummary says in one line how much is going on across the viewer's Teams, leaving out what is zero.
func crewTeamMonitorSummary(connections []crewTeamMonitorConnection, tokens int64, period string) string {
	_, label, _ := crewTeamOverviewWindow(period)
	if period == "week" {
		label = "this week"
	}
	people, active := map[string]bool{}, 0
	for _, source := range connections {
		for _, team := range source.Teams {
			if team.Overview == nil {
				continue
			}
			for _, row := range team.Agents {
				people[source.Connection+"\x00"+row.OwnerID] = true
			}
			if !team.Overview.Quiet {
				active++
			}
		}
	}
	parts := []string{}
	if len(people) > 0 {
		parts = append(parts, crewTeamPeopleWorkingLabel(len(people))+" now")
	}
	switch {
	case active == 1:
		parts = append(parts, "1 Team active "+label)
	case active > 1:
		parts = append(parts, fmt.Sprintf("%d Teams active %s", active, label))
	}
	if tokens > 0 {
		parts = append(parts, crewTeamOverviewTokensLabel(tokens)+" tokens")
	}
	return strings.Join(parts, " · ")
}
