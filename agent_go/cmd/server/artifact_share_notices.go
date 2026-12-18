package server

import (
	"log"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// "Shared with you" (owner, 18 Dec, #8983): when someone shares an Artifact with this person, through a Team they are in
// or by naming them under Specific people, the Team monitor carries a notice and the app shows one card, Open or Not now.
// Notices come from what the server confirmed, never from a folder diff: a named share's grant records when each person
// was added, and a Team copy's first save is in the Team's ledger. One page shared both ways is one notice.
type artifactShareNotice = apicontract.ArtifactShareNotice

// Only recent shares are offered; the app also never shows what was there before it first looked.
const artifactShareNoticeWindow = 7 * 24 * time.Hour

func artifactSharePageKey(owner, project, page string) string {
	return "page:" + owner + ":" + project + ":" + page
}

// artifactShareNotices are the pages shared with this person on this server, oldest first. A Mac has none of its own:
// it carries those its saved servers report.
func artifactShareNotices(claims *UserClaims) []artifactShareNotice {
	if IsLocalMode() || claims == nil || claims.UserID == "" {
		return nil
	}
	viewer, since := claims.UserID, time.Now().Add(-artifactShareNoticeWindow).UnixMilli()
	byKey := map[string]artifactShareNotice{}
	add := func(n artifactShareNotice) {
		if old, ok := byKey[n.Key]; !ok || n.At < old.At {
			byKey[n.Key] = n
		}
	}
	named := 0
	if dir, err := artifactGrantDir(); err == nil {
		entries, _ := os.ReadDir(dir)
		artifactGrantMu.RLock()
		for _, e := range entries {
			name := e.Name()
			if filepath.Ext(name) != ".json" {
				continue
			}
			g, err := readArtifactGrant(dir, strings.TrimSuffix(name, ".json"))
			if err != nil || g.Access != "people" || g.Owner == viewer || !slices.Contains(g.Readers, viewer) || g.Added[viewer] < since {
				continue
			}
			named++
			add(artifactShareNotice{Key: artifactSharePageKey(g.Owner, g.Project, g.Page), Kind: "people", By: g.Owner, ByName: crewPersonShortName(g.Owner), Title: g.Title, Description: g.Desc, Icon: g.Icon, URL: "/d/" + g.ID, At: g.Added[viewer]})
		}
		artifactGrantMu.RUnlock()
	}
	teamCopies := 0
	for _, source := range crewTeamArtifactSources(claims) {
		team, err := readCrewTeam(source.project)
		if err != nil {
			continue
		}
		first := crewTeamArtifactsFirstShared(source.project)
		for _, a := range source.place.list() {
			shared, ok := first[a.Path]
			if !ok || a.Code == "" || shared.at < since {
				continue
			}
			maker := shared.by
			if recorded, ok := lookupArtifactTeamMaker(source.project, a.Path); ok {
				maker = recorded
			}
			if maker == "" || maker == viewer {
				continue
			}
			teamCopies++
			add(artifactShareNotice{Key: artifactSharePageKey(maker, a.Project, a.Artifact), Kind: "team", By: maker, ByName: crewPersonShortName(maker), Title: a.Title, Team: team.Name, URL: "/d/" + a.Code, At: shared.at})
		}
	}
	out := make([]artifactShareNotice, 0, len(byKey))
	for _, n := range byKey {
		out = append(out, n)
	}
	slices.SortFunc(out, func(a, b artifactShareNotice) int { return int(a.At - b.At) })
	logOnChange("artifact_share_notices|"+viewer, "[ARTIFACT_SHARE] event=notices viewer=%s named=%d team_copies=%d shown=%d", viewer, named, teamCopies, len(out))
	return out
}

// artifactShareNoticesOn makes a saved server's notice links full addresses on that server. A Mac carries them; a
// bare "/d/<code>" would open on the Mac itself and, in the Mac app, replace the app window with no way back.
func artifactShareNoticesOn(server string, notices []artifactShareNotice) []artifactShareNotice {
	server = strings.TrimRight(strings.TrimSpace(server), "/")
	out := make([]artifactShareNotice, len(notices))
	for i, n := range notices {
		if server != "" && strings.HasPrefix(n.URL, "/") && !strings.HasPrefix(n.URL, "//") {
			n.URL = server + n.URL
		}
		out[i] = n
	}
	return out
}

type crewTeamFirstShare struct {
	by string
	at int64
}

// crewTeamArtifactsFirstShared is when each page in the Team's artifacts folders was first saved since it was last
// removed, and by whom, from the Team's ledger. Later saves are edits: they show the "page was updated" bar instead.
func crewTeamArtifactsFirstShared(project string) map[string]crewTeamFirstShare {
	out := map[string]crewTeamFirstShare{}
	l, err := openCrewTeamLedgerReadOnly(project, false)
	if err != nil {
		return out
	}
	defer l.db.Close()
	rows, err := l.db.Query(`SELECT path, COALESCE(NULLIF(author,''), actor), at, hash IS NULL FROM events WHERE folder=? AND path LIKE '%artifacts/%.html' ORDER BY ordinal`, l.folder)
	if err != nil {
		log.Printf("[ARTIFACT_SHARE] event=notices_skipped team_project=%s reason=%q", project, err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var rel, by, at string
		var removed bool
		if rows.Scan(&rel, &by, &at, &removed) != nil || path.Base(path.Dir(rel)) != "artifacts" {
			continue
		}
		if removed {
			delete(out, rel)
			continue
		}
		if _, seen := out[rel]; seen {
			continue
		}
		when, err := time.Parse(time.RFC3339Nano, at)
		if err != nil {
			continue
		}
		out[rel] = crewTeamFirstShare{by: by, at: when.UnixMilli()}
	}
	return out
}
