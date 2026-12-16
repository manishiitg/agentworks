package server

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/livefeed"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// A changed sync binding changes the project's crew-sync reply; screens wait for this notice instead of polling (#8001).
func init() { crewroot.OnSyncWritten = publishCrewPanelChanged }

// IDs only; current Crew admission is checked at delivery as well as on GET.
func publishCrewPanelChanged(project string) {
	if project != "" {
		forgetCompanyAppsNotOnServer(project)
		livefeed.Default.PublishProject(livefeed.CrewPanel, project)
	}
}
func (api *StreamingAPI) crewPanelNoticeAllowed(ctx context.Context, claims *UserClaims, notice livefeed.Notice) bool {
	if notice.Project == "" {
		return true
	}
	if api == nil || api.agentProfiles == nil || !externalWorkspaceAllowed(claims) {
		return false
	}
	id := workspaceTokenProjectID(strings.TrimSpace(notice.Project))
	if !workspaceOriginAllowed(claims, crewProfileID) || claims.AccessToken != nil && !workspaceDashboardTokenAllows(claims, crewProfileID, id) {
		return false
	}
	// #2989: notices carry only an issued project ID. Resolving a conversation
	// binding here scanned metadata and expanded all jobs for every notice.
	// Locate its registered root without copying the full registry map, short-circuit
	// non-owners when sharing is off, then recheck current admission and metadata;
	// never cache a person's access on this long-lived stream.
	records, err := defaultProjectOwners().FindAllByProjectID(crewProfileID, id)
	if err != nil || len(records) == 0 {
		return false
	}
	callerSanitized := sanitizeUserIDForPath(claims.UserID)
	owned, shared := []string{}, []string{}
	for _, record := range records {
		root := firstNonEmptyTrimmed(record.CanonicalRoot, "Crew/"+record.Folder)
		if record.OwnerID == callerSanitized {
			owned = append(owned, root)
		} else {
			shared = append(shared, root)
		}
	}
	roots := owned
	if len(roots) == 0 && projectSharingEnabled() {
		roots = shared
	}
	if len(roots) != 1 {
		return false // absent or ambiguous identity
	}
	if _, err := api.agentProfiles.Resolve(crewProfileID, 0, claims.UserID); err != nil {
		return false
	}
	ref, ok := resolveCrewPath(ctx, claims.UserID, roots[0])
	if !ok || crewAccessFor(claims, ref) == crewAccessNone {
		return false
	}
	manifest, err := readCrewProjectMetadata(ctx, crewProfileID, roots[0])
	return err == nil && manifest.ID == id
}

// Shared-folder rounds use a remote project ID. The local panel belongs to
// LocalProject, so publish that ID, not the remote Crew's ID on the Mac feed.
func publishCrewPanelRoundChanged(dir string) {
	if binding, err := readCrewTeamLocal(dir); err == nil {
		publishCrewPanelChanged(binding.LocalProject)
	}
}

// A committed workspace write already passed its existing file guard. Resolve
// its registered Crew ID rather than placing any private path on the feed.
func publishCrewPanelPathChanged(filePath string) {
	if project := crewPanelProjectForPath(filePath); project != "" {
		publishCrewPanelChanged(project)
	}
}
func crewPanelProjectForPath(filePath string) string {
	parts := strings.Split(strings.Trim(filePath, "/"), "/")
	if len(parts) > 1 && parts[0] == "Crew" {
		if record, ok := defaultProjectOwners().Lookup("work", parts[1]); ok {
			return record.ProjectID
		}
	} else if len(parts) > 2 && parts[0] == "_system" && parts[1] == "crew-data" {
		return parts[2]
	} else if len(parts) > 1 && parts[0] == "Workflow" {
		if binding, err := findCrewExecutable("Workflow/" + parts[1]); err == nil && binding != nil {
			return binding.CrewID
		}
	}
	return ""
}

// The panel's Git row keeps its last snapshot for a while (crewPanelSource.background). A Git action or the end of
// an agent turn changes the checkouts at a known moment, so a snapshot taken before it must not be shown again.
var crewPanelChangesDirty sync.Map // project -> time.Time

func markCrewPanelChangesDirty(filePath string) {
	if project := crewPanelProjectForPath(filePath); project != "" {
		crewPanelChangesDirty.Store(project, time.Now())
	}
}
// Direct Remote Control toggles reachability across all local projects on this Mac.
// Track the last toggle time so cached "access" sections invalidate immediately.
var crewPanelAccessDirtyAt atomic.Int64

func markCrewPanelAccessDirty() {
	crewPanelAccessDirtyAt.Store(time.Now().UnixNano())
}

func crewPanelAccessDirtyTime() (time.Time, bool) {
	ns := crewPanelAccessDirtyAt.Load()
	if ns == 0 {
		return time.Time{}, false
	}
	return time.Unix(0, ns), true
}

func publishCrewPanelForPerson(person string) {
	livefeed.Default.PublishToUser(livefeed.CrewPanel, person, "")
}
