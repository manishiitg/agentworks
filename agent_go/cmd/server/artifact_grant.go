package server

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// Hosted copies are outside every workspace. An ACL and its exact document
// always change in one rename. No project ACL or Team folder is consulted.
type artifactGrant struct {
	ID       string           `json:"share_id"`
	Owner    string           `json:"owner"`
	Project  string           `json:"source_project"`
	Page     string           `json:"dashboard_id"`
	Title    string           `json:"title"`
	Desc     string           `json:"description,omitempty"`
	Icon     string           `json:"icon,omitempty"`
	Image    string           `json:"image,omitempty"` // cover picture as a data:image URL (#8960)
	Access   string           `json:"access"`
	People   []runSharePerson `json:"people,omitempty"`
	Readers  []string         `json:"account_ids,omitempty"`
	Revision string           `json:"revision"`
	Version  int              `json:"share_version"`
	HTML     string           `json:"html,omitempty"`
	URL      string           `json:"url,omitempty"`

	// Added is when each account was first given the page, unix ms: its "shared with you" card (#8983).
	Added map[string]int64 `json:"added_at,omitempty"`
}
type artifactGrantRequest struct {
	Mode     string   `json:"mode"`
	ID       string   `json:"share_id,omitempty"`
	Version  int      `json:"share_version,omitempty"`
	Access   string   `json:"access,omitempty"`
	Emails   []string `json:"emails,omitempty"`
	Project  string   `json:"source_project,omitempty"`
	Page     string   `json:"dashboard_id,omitempty"`
	Revision string   `json:"revision,omitempty"`
	Title    string   `json:"title,omitempty"`
	// Description and Icon (a data:image URL) head the public page (#8954).
	Description string `json:"description,omitempty"`
	Icon        string `json:"icon,omitempty"`
	Image       string `json:"image,omitempty"`
	HTML        string `json:"html,omitempty"`
	Account     string `json:"account,omitempty"`
}

// Leave room for the snapshot policy in the 1,500,000 byte signed-in HTML viewer.
const artifactGrantLimit = 1_499_500

var artifactGrantMu sync.RWMutex
var artifactShareCode = regexp.MustCompile(`^s[A-Za-z0-9_-]{22}$`)
var missingArtifactGrant = dashboardFailure(404, "Artifact unavailable")

func artifactGrantDir() (string, error) {
	root, err := crewroot.StateRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "artifact-shares-v1"), nil
}
func (g artifactGrant) key() string { return fmt.Sprintf("%x", sha256.Sum256([]byte(g.ID))) }
func (g artifactGrant) visibleTo(user string, public bool) bool {
	if g.HTML == "" {
		return false
	}
	if public {
		return g.Access == "public"
	}
	return user != "" && (g.Owner == user || (g.Access == "people" && slices.Contains(g.Readers, user)) || g.Access == "public")
}
func (g artifactGrant) info(base string) artifactGrant {
	g.HTML = ""
	path := "/d/"
	if g.Access == "public" {
		path = "/p/"
	}
	g.URL = base + path + g.ID
	return g
}
func readArtifactGrant(dir, id string) (artifactGrant, error) {
	var g artifactGrant
	if !artifactShareCode.MatchString(id) {
		return g, missingArtifactGrant
	}
	data, err := os.ReadFile(filepath.Join(dir, id+".json"))
	if err != nil || json.Unmarshal(data, &g) != nil || g.ID != id || g.HTML == "" {
		return artifactGrant{}, missingArtifactGrant
	}
	return g, nil
}
func saveArtifactGrant(dir string, g artifactGrant) error {
	if os.MkdirAll(dir, 0700) != nil || fsutil.WriteJSONAtomic(filepath.Join(dir, g.ID+".json"), g, 0600) != nil {
		return dashboardFailure(503, "Could not save this share. Inspect before retrying.")
	}
	return nil
}
func artifactGrants(dir, base, owner string, q artifactGrantRequest, ids []string) ([]artifactGrant, error) {
	artifactGrantMu.Lock()
	defer artifactGrantMu.Unlock()
	matches := func(g artifactGrant) bool {
		return owner != "" && g.Owner == owner && (q.Project == "" || g.Project == q.Project) && (q.Page == "" || g.Page == q.Page)
	}
	if owner == "" {
		return nil, missingArtifactGrant
	}
	var g artifactGrant
	switch q.Mode {
	case "list", "publish":
		entries, err := os.ReadDir(dir)
		if err != nil && !os.IsNotExist(err) {
			return nil, dashboardFailure(503, "Shares unavailable")
		}
		result := []artifactGrant{}
		for _, e := range entries {
			name := e.Name()
			if filepath.Ext(name) != ".json" {
				continue
			}
			old, err := readArtifactGrant(dir, name[:len(name)-5])
			if err != nil || !matches(old) {
				continue
			}
			if q.Mode == "list" {
				result = append(result, old.info(base))
				continue
			}
			if old.Access == q.Access {
				if old.Revision == q.Revision && old.HTML == q.HTML && slices.Equal(old.Readers, ids) {
					return []artifactGrant{old.info(base)}, nil
				}
				return nil, dashboardFailure(409, "Already shared. Inspect and update this share instead.")
			}
		}
		if q.Mode == "list" {
			return result, nil
		}
		if q.ID != "" || q.Version != 0 {
			return nil, dashboardFailure(400, "Use update for an existing share.")
		}
		code, err := newDashboardPublicCode()
		if err != nil {
			return nil, dashboardFailure(503, "Link unavailable")
		}
		g = artifactGrant{ID: "s" + code, Owner: owner, Project: q.Project, Page: q.Page, Access: q.Access}
	case "inspect", "revoke", "update", "recipients":
		var err error
		g, err = readArtifactGrant(dir, q.ID)
		if err != nil || !matches(g) {
			return nil, missingArtifactGrant
		}
		if q.Mode == "inspect" {
			return []artifactGrant{g.info(base)}, nil
		}
		if q.Mode == "revoke" {
			if os.Remove(filepath.Join(dir, g.ID+".json")) != nil {
				return nil, dashboardFailure(503, "Could not revoke share")
			}
			return []artifactGrant{}, nil
		}
		if q.Version != g.Version || q.Access != g.Access {
			return nil, dashboardFailure(409, "Inspect the current share and audience before changing it.")
		}
		if q.Mode == "recipients" && g.Access != "people" {
			return nil, missingArtifactGrant
		}
	default:
		return nil, dashboardFailure(400, "Unknown share operation")
	}
	if q.Mode != "recipients" {
		if q.Project == "" || q.Page == "" || q.HTML == "" || q.Revision == "" || len(q.HTML) > artifactGrantLimit || dashboardPublicToken.MatchString(q.HTML) {
			return nil, dashboardFailure(400, "A saved static Artifact is required.")
		}
		g.HTML, g.Revision, g.Title, g.Desc, g.Icon, g.Image = q.HTML, q.Revision, q.Title, q.Description, q.Icon, q.Image
		if !strings.HasPrefix(g.Image, "data:image/") || len(g.Image) > 3<<20 {
			g.Image = ""
		}
		if !strings.HasPrefix(g.Icon, "data:image/") || len(g.Icon) > 32<<10 {
			g.Icon = ""
		}
		if len(g.Desc) > 1200 {
			g.Desc = ""
		}
	}
	if q.Mode != "update" {
		g.Readers = ids
	}
	if !(g.Access == "people" && len(g.Readers) > 0 || g.Access == "public" && len(g.Readers) == 0) {
		return nil, dashboardFailure(400, "Choose specific accounts or explicit public access.")
	}
	g.Version++
	added := g.noteAdded(time.Now())
	if err := saveArtifactGrant(dir, g); err != nil {
		return nil, err
	}
	for _, person := range added {
		publishCrewPanelForPerson(person)
	}
	if len(added) > 0 {
		log.Printf("[ARTIFACT_SHARE] event=people_added item=%.12s owner=%s added=%d", g.key(), g.Owner, len(added))
	}
	return []artifactGrant{g.info(base)}, nil
}

// noteAdded records when each reader was first given the page and forgets those taken off it; it returns the new ones.
func (g *artifactGrant) noteAdded(now time.Time) []string {
	kept, added := map[string]int64{}, []string{}
	for _, reader := range g.Readers {
		if at, ok := g.Added[reader]; ok {
			kept[reader] = at
			continue
		}
		kept[reader] = now.UnixMilli()
		added = append(added, reader)
	}
	g.Added = kept
	if len(kept) == 0 {
		g.Added = nil
	}
	return added
}
