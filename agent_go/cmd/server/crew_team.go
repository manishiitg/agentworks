package server

// PLAT-856-509: a Team is a folder grant, never another person's Crew Builder.
import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/coding-agent-loop/workspace/publication"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

type crewTeamPerson = apicontract.TeamPerson

// crewTeamInvite is a Team invite as the invited person sees it.
type crewTeamInvite struct {
	userAvatarFields
	ProjectID string               `json:"project_id"`
	Name      string               `json:"name"`
	OwnerName string               `json:"owner_name"`
	Notice    crewTeamInviteNotice `json:"notice"`
	// CanAddToMac: the Team shares a folder, so the Mac app can add this Crew to the person's Mac (Add to my Mac). The
	// server decides; the Mac app shows that button first when it is true.
	CanAddToMac bool `json:"can_add_to_mac"`
	// Folder is what the Team shares, so the Mac can accept an existing folder whose shared paths are still free.
	Folder crewTeamFolder `json:"folder"`
	// Repos lets the invited person's Mac suggest their project with the same code first (#7510).
	Repos []string `json:"repos,omitempty"`
	// Onboarding is the Team's plan preview (#8644): first task and the agents to meet, names and purposes only.
	Onboarding *crewTeamInvitePlan `json:"onboarding,omitempty"`
}

// crewTeamFolder is what the Team shares (owner, 5 Nov): one or more chosen folders inside the Crew. Files
// sync relative to the Crew's own folder, so a teammate's copy has the same layout (team/…, code/…). ID names the
// Team's file store. It stays the same when the choice changes (6 Nov: a new store for every added folder made every
// copy upload all its files again, thousands of false clashes): only what holds() admits changes, so files still
// shared stay in step and nothing is uploaded again.
type crewTeamFolder struct {
	ID      string               `json:"id"`
	Folders []string             `json:"-"` // derived path list; the wire and saved record use identities
	Paths   []crewTeamSharedPath `json:"-"`
}

// crewTeamMaxFolders keeps the folder list a choice people can read.
const crewTeamMaxFolders = 20

func (f crewTeamFolder) shared() bool { return len(f.Folders) > 0 }

// Personal memory, each person's own PROJECT_INSTRUCTIONS.md and the private per-member working copies never enter a
// Team share. Team-wide rules travel as a Team Todo whose instructions file is in a shared folder (owner, 17 Nov):
// everyone keeps and edits their own project instructions, and nobody's edit reaches anyone else (#2942).
func crewTeamPrivatePath(rel string) bool {
	return rel == "MEMORY.md" || rel == "PROJECT_INSTRUCTIONS.md" || rel == "memory" || strings.HasPrefix(rel, "memory/") ||
		rel == crewroot.TeamCopiesFolder || strings.HasPrefix(rel, crewroot.TeamCopiesFolder+"/")
}

// holds admits only a selected folder or the deliberately shared Crew setup.
func (f crewTeamFolder) holds(rel string) bool {
	if crewTeamPrivatePath(rel) {
		return false
	}
	if crewTeamSetupPath(rel) {
		return f.shared() // the Crew's setup is always part of what a Team shares (crew_team_setup.go)
	}
	for _, folder := range f.Folders {
		if rel == folder || strings.HasPrefix(rel, folder+"/") {
			return true
		}
	}
	return false
}

// walks: a capture descends into this folder (relative to the Crew): it is shared or leads to a shared folder.
func (f crewTeamFolder) walks(rel string) bool {
	return f.holds(rel) || slices.ContainsFunc(f.Folders, func(folder string) bool { return strings.HasPrefix(folder, rel+"/") })
}

// display names the selected folders, for example "team/, code/express/".
func (f crewTeamFolder) display() string {
	names := make([]string, 0, len(f.Folders))
	for _, folder := range f.Folders {
		names = append(names, folder+"/")
	}
	return strings.Join(names, ", ")
}

func (f crewTeamFolder) same(g crewTeamFolder) bool {
	return slices.Equal(f.Folders, g.Folders)
}

// cleanCrewTeamFolders checks a folder choice and keeps it short: sorted, no repeats, no folder inside another. A
// newly added folder inside one already shared is refused (6 Nov: adding team/e2e-check beside team/ was saved as no
// change); a folder shared before that a new parent now covers is folded into it. Errors are the sentences people see.
func cleanCrewTeamFolders(in, previous []string) ([]string, error) {
	if len(in) > crewTeamMaxFolders {
		return nil, fmt.Errorf("Choose at most %d folders.", crewTeamMaxFolders)
	}
	out := []string{}
	for _, folder := range in {
		folder = strings.Trim(strings.TrimSpace(folder), "/")
		if _, e := publication.CleanPath(folder); e != nil || publication.ExcludedDirectory(folder) || !crewTeamAllowed(folder+"/file.txt") || crewTeamPrivatePath(folder+"/file.txt") {
			if folder == "" {
				return nil, fmt.Errorf("Choose a folder inside this project to share.")
			}
			return nil, fmt.Errorf("%s/ is not a folder the team can share. Choose a folder inside this project, outside private state and credentials.", folder)
		}
		out = append(out, folder)
	}
	slices.Sort(out)
	out = slices.Compact(out)
	for _, folder := range out {
		at := slices.IndexFunc(out, func(parent string) bool { return strings.HasPrefix(folder, parent+"/") })
		if at >= 0 && !slices.Contains(previous, folder) {
			return nil, fmt.Errorf("%s/ already shares that folder.", out[at])
		}
	}
	return slices.DeleteFunc(out, func(folder string) bool {
		return slices.ContainsFunc(out, func(parent string) bool { return strings.HasPrefix(folder, parent+"/") })
	}), nil
}

type crewTeamServerData = apicontract.TeamServerData
type crewTeam struct {
	// OnlineHome and RosterSource are left in older records by the removed Team online home. Only the one-off server
	// migration (crew_team_server_migration.go) reads them; remove them with it.
	OnlineHome      string              `json:"online_home,omitempty"`
	RosterSource    string              `json:"roster_source,omitempty"`
	RegistryVersion int                 `json:"registry_version"`
	ServerData      *crewTeamServerData `json:"server_data,omitempty"`
	ProjectID       string              `json:"project_id"`
	Name            string              `json:"name"`
	OwnerID         string              `json:"owner_id"`
	// On is the Team tab's switch (owner, 4 Nov): off, the roster stays saved but only the owner is in the team.
	On     bool             `json:"on"`
	People []crewTeamPerson `json:"people"`
	// Projects are the online projects in this Team (#3664, crew_team_projects.go), changed only by their own route.
	// Always serialized before Agents (normalized to [] on write) so the streaming prefix header decoder can prove
	// every returned header field has been seen before stopping early (#7141).
	Projects []crewTeamProject `json:"projects"`
	Folder   crewTeamFolder    `json:"folder"`
	// FolderNote is a server/migration-authored setup note, never accepted from a settings caller.
	FolderNote string `json:"folder_note,omitempty"`
	// Repos are the code repositories (canonical git origin keys) in the Team's project, written by the owner's Mac
	// or this server, so a joiner's project with the same code is suggested first (#7510).
	Repos        []string `json:"repos,omitempty"`
	Revision     uint64   `json:"revision"`
	OwnerName    string   `json:"owner_name,omitempty"`
	CanManage    bool     `json:"can_manage"`
	FolderAccess bool     `json:"folder_access"`
	// Where the caller's own agents in this Crew work, for a member: "mac" or "web" (crew_team_where.go; never saved).
	Where       string `json:"where,omitempty"`
	MachineKind string `json:"machine_kind,omitempty"`
	MachineName string `json:"machine_name,omitempty"`
	// ChangeOnMac is the screen's line when the viewer is the owner of a Mac Crew reaching it through the server: all of
	// Share is read only for them (crew_owner_on_mac.go; never saved).
	ChangeOnMac string `json:"change_on_mac,omitempty"`
	// SharedAgents are the Team's agents with "Let the Team ask it" on, for every agent's prompt; sent on a Team read
	// so a Mac can build it too (crew_team_shared_agents_prompt.go; never saved).
	SharedAgents []crewTeamSharedAgent `json:"shared_agents,omitempty"`
	// Large/variable maps serialize last so streaming prefix header reads stop before reading or lexing them (#7141).
	Agents map[string]crewTeamRegisteredAgent `json:"agents,omitempty"`
	// SharingModel is set once the record has moved to the one audience per agent (#8197, withSharingModel).
	SharingModel int `json:"sharing_model,omitempty"`
	// AgentDefaults is how a maker's new agents in an online project start, by their row owner
	// (project:<id>/<maker>): "only_me", or absent for the Team default (owner, 1 Dec; crew_team_online_agents_sharing.go).
	AgentDefaults map[string]string `json:"agent_defaults,omitempty"`
	// Unexported live-read provenance stamped by readCrewTeamRecord so read-only
	// callers within the same request (assignCrewTeamAgentIDsWithDefault) can
	// verify team.json is unchanged on disk without a second decode (#7004).
	sourceGen   uint64
	sourceSize  int64
	sourceMtime int64
}

func crewTeamDir(project string) (string, error) {
	if project == "" || len(project) > 128 || project == "." || project == ".." || strings.ContainsAny(project, "/\\\x00") {
		return "", fmt.Errorf("choose a valid team")
	}
	root, err := crewroot.StateRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "team-folders", project), nil
}

// crewTeamRecordFullDecodes and crewTeamRecordHeaderOnly track live team.json
// decodes (full Agents-map decodes vs header-only admission skips) (#7004).
// crewTeamHeaderEarlyStops / crewTeamHeaderOldOrder / crewTeamHeaderBytesRead
// track streaming prefix header reads (#7141).
var (
	crewTeamRecordFullDecodes atomic.Int64
	crewTeamRecordHeaderOnly  atomic.Int64
	crewTeamHeaderEarlyStops  atomic.Int64
	crewTeamHeaderOldOrder    atomic.Int64
	crewTeamHeaderBytesRead   atomic.Int64
)

// crewTeamFullDecodeTrace, when a test sets it, is called on every full
// team.json decode so a read-count guard can name the extra caller.
var crewTeamFullDecodeTrace func()

func countCrewTeamFullDecode() {
	crewTeamRecordFullDecodes.Add(1)
	if trace := crewTeamFullDecodeTrace; trace != nil {
		trace()
	}
}

type crewTeamHeader struct {
	RegistryVersion int               `json:"registry_version,omitempty"`
	ProjectID       string            `json:"project_id"`
	Name            string            `json:"name"`
	OwnerID         string            `json:"owner_id"`
	On              bool              `json:"on"`
	Folder          crewTeamFolder    `json:"folder"`
	People          []crewTeamPerson  `json:"people"`
	Projects        []crewTeamProject `json:"projects,omitempty"`
}

const (
	crewTeamHeaderBitRegistryVersion uint16 = 1 << iota
	crewTeamHeaderBitProjectID
	crewTeamHeaderBitName
	crewTeamHeaderBitOwnerID
	crewTeamHeaderBitOn
	crewTeamHeaderBitFolder
	crewTeamHeaderBitPeople
	crewTeamHeaderBitProjects
)

const crewTeamHeaderAllBits = crewTeamHeaderBitRegistryVersion |
	crewTeamHeaderBitProjectID |
	crewTeamHeaderBitName |
	crewTeamHeaderBitOwnerID |
	crewTeamHeaderBitOn |
	crewTeamHeaderBitFolder |
	crewTeamHeaderBitPeople |
	crewTeamHeaderBitProjects

// crewTeamHeaderScratchPool reuses scratch byte slices for live team.json
// header reads (never caches Team data; length is reset to 0 before returning,
// and buffers >256 KB are dropped so spikes are never retained).
const (
	crewTeamHeaderPrefixBytes  = 4096
	crewTeamHeaderMaxPoolBytes = 256 << 10
)

var crewTeamHeaderScratchPool = sync.Pool{
	New: func() any {
		b := make([]byte, 0, crewTeamHeaderPrefixBytes)
		return &b
	},
}

type crewTeamHeaderByteCounter struct {
	r io.Reader
	n int64
}

func (c *crewTeamHeaderByteCounter) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

var crewTeamHeaderRequiredPrefixKeys = [][]byte{
	[]byte(`"registry_version"`),
	[]byte(`"project_id"`),
	[]byte(`"name"`),
	[]byte(`"owner_id"`),
	[]byte(`"on"`),
	[]byte(`"folder"`),
	[]byte(`"people"`),
	[]byte(`"projects"`),
}

// prefixLooksHeaderFirst is a zero-alloc pre-check that avoids allocating a
// json.NewDecoder when an old-order file places "agents" before the header
// fields (or omits a header field from the 4 KB prefix). Correctness never
// relies on this heuristic: a true result is always verified by full JSON
// decoding in tryDecodeCrewTeamHeaderPrefix, and a false result falls back to
// full json.Unmarshal (#7141).
func prefixLooksHeaderFirst(prefix []byte) bool {
	scan := prefix
	if agIdx := bytes.Index(prefix, []byte(`"agents"`)); agIdx >= 0 {
		scan = prefix[:agIdx]
	}
	for _, key := range crewTeamHeaderRequiredPrefixKeys {
		if !bytes.Contains(scan, key) {
			return false
		}
	}
	return true
}

// tryDecodeCrewTeamHeaderPrefix decodes only the 8 header fields from a 4 KB
// prefix of a >4 KB team.json. It succeeds ONLY when every returned header
// field appears before any body map (agents/pairs/etc.) inside the prefix;
// otherwise it bails immediately without allocating or scanning body maps (#7141).
func tryDecodeCrewTeamHeaderPrefix(prefix []byte, project string) (crewTeam, bool) {
	if !prefixLooksHeaderFirst(prefix) {
		return crewTeam{}, false
	}
	dec := json.NewDecoder(bytes.NewReader(prefix))
	tok, err := dec.Token()
	if err != nil {
		return crewTeam{}, false
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return crewTeam{}, false
	}
	var (
		h    crewTeamHeader
		seen uint16
	)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return crewTeam{}, false
		}
		key, ok := keyTok.(string)
		if !ok {
			return crewTeam{}, false
		}
		switch key {
		case "registry_version":
			if err := dec.Decode(&h.RegistryVersion); err != nil {
				return crewTeam{}, false
			}
			seen |= crewTeamHeaderBitRegistryVersion
		case "project_id":
			if err := dec.Decode(&h.ProjectID); err != nil {
				return crewTeam{}, false
			}
			seen |= crewTeamHeaderBitProjectID
		case "name":
			if err := dec.Decode(&h.Name); err != nil {
				return crewTeam{}, false
			}
			seen |= crewTeamHeaderBitName
		case "owner_id":
			if err := dec.Decode(&h.OwnerID); err != nil {
				return crewTeam{}, false
			}
			seen |= crewTeamHeaderBitOwnerID
		case "on":
			if err := dec.Decode(&h.On); err != nil {
				return crewTeam{}, false
			}
			seen |= crewTeamHeaderBitOn
		case "folder":
			if err := dec.Decode(&h.Folder); err != nil {
				return crewTeam{}, false
			}
			seen |= crewTeamHeaderBitFolder
		case "people":
			if err := dec.Decode(&h.People); err != nil {
				return crewTeam{}, false
			}
			seen |= crewTeamHeaderBitPeople
		case "projects":
			if err := dec.Decode(&h.Projects); err != nil {
				return crewTeam{}, false
			}
			seen |= crewTeamHeaderBitProjects
		default:
			// Old-order file or unknown field before all header fields: bail
			// immediately so the caller finishes reading into the pooled
			// scratch buffer and runs zero-copy json.Unmarshal.
			return crewTeam{}, false
		}
		if seen == crewTeamHeaderAllBits {
			if h.RegistryVersion != 1 || h.ProjectID != project || h.OwnerID == "" {
				return crewTeam{}, false
			}
			return crewTeam{
				RegistryVersion: h.RegistryVersion,
				ProjectID:       h.ProjectID,
				Name:            h.Name,
				OwnerID:         h.OwnerID,
				On:              h.On,
				Folder:          h.Folder,
				People:          h.People,
				Projects:        h.Projects,
			}, true
		}
	}
	return crewTeam{}, false
}

// decodeCrewTeamHeaderStream decodes the membership/header fields of team.json
// using a pooled scratch buffer:
//   - Files <=4 KB finish on the first read and decode directly via json.Unmarshal.
//   - Files >4 KB try tryDecodeCrewTeamHeaderPrefix on the 4 KB prefix and stop
//     early (without reading the rest of the file) when all 8 header fields
//     appear before any body map.
//   - Old-order files or headers >4 KB finish reading into the pooled scratch
//     buffer and decode via json.Unmarshal without buffering json.RawMessage
//     or allocating per-token strings inside agents.
//
// Malformed or truncated files always fail closed (#7141).
func decodeCrewTeamHeaderStream(r io.Reader, project string) (crewTeam, bool, error) {
	bp := crewTeamHeaderScratchPool.Get().(*[]byte)
	buf := (*bp)[:0]
	defer func() {
		if cap(buf) <= crewTeamHeaderMaxPoolBytes {
			*bp = buf[:0]
			crewTeamHeaderScratchPool.Put(bp)
		}
	}()
	if cap(buf) < crewTeamHeaderPrefixBytes {
		buf = make([]byte, 0, crewTeamHeaderPrefixBytes)
	}
	buf = buf[:crewTeamHeaderPrefixBytes]
	n := 0
	eof := false
	for n < crewTeamHeaderPrefixBytes {
		rn, err := r.Read(buf[n:crewTeamHeaderPrefixBytes])
		n += rn
		if err == io.EOF {
			eof = true
			break
		}
		if err != nil {
			return crewTeam{}, false, err
		}
	}
	buf = buf[:n]
	if !eof {
		if hdr, ok := tryDecodeCrewTeamHeaderPrefix(buf, project); ok {
			return hdr, true, nil
		}
		for {
			if len(buf) == cap(buf) {
				nextCap := cap(buf) * 2
				if nextCap < crewTeamHeaderPrefixBytes {
					nextCap = crewTeamHeaderPrefixBytes
				}
				next := make([]byte, len(buf), nextCap)
				copy(next, buf)
				buf = next
			}
			rn, err := r.Read(buf[len(buf):cap(buf)])
			buf = buf[:len(buf)+rn]
			if err == io.EOF {
				break
			}
			if err != nil {
				return crewTeam{}, false, err
			}
		}
	}
	trimmed := bytes.TrimSpace(buf)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return crewTeam{}, false, fmt.Errorf("team record is unavailable")
	}
	var h crewTeamHeader
	if err := json.Unmarshal(trimmed, &h); err != nil {
		return crewTeam{}, false, err
	}
	if h.RegistryVersion != 1 || h.ProjectID != project || h.OwnerID == "" {
		return crewTeam{}, false, fmt.Errorf("team record is unavailable")
	}
	return crewTeam{
		RegistryVersion: h.RegistryVersion,
		ProjectID:       h.ProjectID,
		Name:            h.Name,
		OwnerID:         h.OwnerID,
		On:              h.On,
		Folder:          h.Folder,
		People:          h.People,
		Projects:        h.Projects,
	}, false, nil
}

// crewTeamReqStats counts live team.json decodes and registry writes performed
// within a single HTTP request so [CREW_TEAM_TAB] event=reads is isolated from
// concurrent goroutines (#7125).
type crewTeamReqStats struct {
	teamDecodes    atomic.Int64
	registryWrites atomic.Int64
}

type crewTeamReqStatsKey struct{}

func withCrewTeamReqStats(ctx context.Context) (context.Context, *crewTeamReqStats) {
	st := &crewTeamReqStats{}
	return context.WithValue(ctx, crewTeamReqStatsKey{}, st), st
}

func crewTeamReqStatsFrom(ctx context.Context) *crewTeamReqStats {
	if ctx == nil {
		return nil
	}
	st, _ := ctx.Value(crewTeamReqStatsKey{}).(*crewTeamReqStats)
	return st
}

// readCrewTeamHeaderStats reads team.json live from disk (never cached) using
// a streaming 4 KB prefix decoder that stops once all returned header fields
// are decoded on new-order files (and reads on for old-order files) (#7141).
func readCrewTeamHeaderStats(project string) (crewTeam, string, bool, int64, error) {
	dir, err := crewTeamDir(project)
	if err != nil {
		return crewTeam{}, "", false, 0, err
	}
	path := filepath.Join(dir, "team.json")
	f, err := os.Open(path)
	if err != nil {
		return crewTeam{}, "", false, 0, err
	}
	cr := crewTeamHeaderByteCounter{r: f}
	hdr, earlyStop, decErr := decodeCrewTeamHeaderStream(&cr, project)
	_ = f.Close()
	if decErr != nil {
		return crewTeam{}, "", false, cr.n, decErr
	}
	crewTeamHeaderBytesRead.Add(cr.n)
	if earlyStop {
		crewTeamHeaderEarlyStops.Add(1)
	} else {
		crewTeamHeaderOldOrder.Add(1)
	}
	return hdr, path, earlyStop, cr.n, nil
}

// readCrewTeamHeaderRaw reads team.json live from disk (never cached) and
// streams only membership/header fields (never reading or lexing the trailing
// Agents map on new-order files). Returns raw=nil so decodeCrewTeamFull loads
// the full record only for admitted Teams (#7004, #7125, #7141).
func readCrewTeamHeaderRaw(project string) (crewTeam, []byte, string, error) {
	hdr, path, _, _, err := readCrewTeamHeaderStats(project)
	if err != nil {
		return crewTeam{}, nil, "", err
	}
	return hdr, nil, path, nil
}

// decodeCrewTeamFull decodes the full Team record (with online-project agent
// overrides). When raw is nil (from the streaming header reader), it reads the
// full file live via readCrewTeam (#7141).
func decodeCrewTeamFull(project, path string, raw []byte) (crewTeam, error) {
	if raw == nil {
		return readCrewTeam(project)
	}
	countCrewTeamFullDecode()
	t, err := decodeCrewTeamRecord(path, raw)
	if err == nil && (t.RegistryVersion != 1 || t.ProjectID != project || t.OwnerID == "") {
		err = fmt.Errorf("team record is unavailable")
	}
	if err == nil {
		t = t.withProjectRecords()
	}
	return t, err
}

// crewTeamWriteGen increments on every atomic write, move, or delete of any
// team.json so read-only fast paths detect same-tick in-process writes (#7004).
var crewTeamWriteGen atomic.Uint64

// evictCrewTeamParsed removes path from the stat-validated crewTeamParsed
// table immediately on write so same-tick updates are never stale (#7004).
func evictCrewTeamParsed(path string) {
	crewTeamWriteGen.Add(1)
	crewTeamParsed.Lock()
	delete(crewTeamParsed.byPath, path)
	crewTeamParsed.Unlock()
}

// writeCrewTeamFileAtomic persists dir/team.json atomically and evicts any
// cached parsed copy for that file. Callers hold crewTeamRecordMutex(dir).
func writeCrewTeamFileAtomic(dir string, t crewTeam) error {
	// Existing records migrate on read. A first save can already contain the first online chat;
	// without the stamp the next read treats it as a legacy always-on agent and enables Share (#8467).
	firstSave := t.SharingModel == 0
	if firstSave {
		t.SharingModel = crewTeamSharingModel
	}
	if t.Projects == nil {
		t.Projects = []crewTeamProject{}
	}
	path := filepath.Join(dir, "team.json")
	if len(t.Projects) > 0 {
		t = t.forRegistryWrite()
	}
	err := fsutil.WriteJSONAtomic(path, t, 0600)
	evictCrewTeamParsed(path)
	if firstSave && len(t.Agents) > 0 {
		log.Printf("[CREW_TEAM] event=sharing_model_initialized project=%s model=%d agents=%d saved=%t", t.ProjectID, t.SharingModel, len(t.Agents), err == nil)
	}
	// #8018: a linked copy may differ from the project. Report what actually
	// reached disk, independently of what the reader projects onto that copy.
	if err == nil && len(t.Projects) > 0 {
		for id, a := range t.Agents {
			if project, linked := crewTeamMemberProjectID(a.OwnerID); linked {
				reason := "linked_record_write"
				if a.savedInTeam != nil {
					reason = "preserve_copy"
				}
				logOnChangeEvery("team_copy_saved|"+t.ProjectID+"|"+id, logOnChangeSteady, "[CREW_TEAM] event=team_copy_saved project=%s agent=%s online_project=%s chat=%q in_team=%t reason=%s", t.ProjectID, id, project, a.ChatKey, a.pairedWithWholeTeam(), reason)
			}
		}
	}
	return err
}

// readCrewTeam is the Team record with each online project's agent row as the project's own record has it
// (crew_team_project_record.go). The atomic writer restores the original linked visibility.
func readCrewTeam(project string) (crewTeam, error) {
	return readCrewTeamCtx(nil, project)
}

func readCrewTeamCtx(ctx context.Context, project string) (crewTeam, error) {
	t, err := readCrewTeamRecordCtx(ctx, project)
	if err == nil {
		t = t.withProjectRecords()
	}
	return t, err
}

// readCrewTeamRecord is team.json as saved, for the project-record reads that must not apply other records.
func readCrewTeamRecord(project string) (crewTeam, error) {
	return readCrewTeamRecordCtx(nil, project)
}

func readCrewTeamRecordCtx(ctx context.Context, project string) (crewTeam, error) {
	dir, err := crewTeamDir(project)
	if err != nil {
		return crewTeam{}, err
	}
	path := filepath.Join(dir, "team.json")
	genBefore := crewTeamWriteGen.Load()
	f, err := os.Open(path)
	if err != nil {
		return crewTeam{}, err
	}
	info, statErr := f.Stat()
	b, readErr := io.ReadAll(f)
	_ = f.Close()
	if readErr != nil {
		return crewTeam{}, readErr
	}
	countCrewTeamFullDecode()
	if st := crewTeamReqStatsFrom(ctx); st != nil {
		st.teamDecodes.Add(1)
	}
	t, legacy, err := decodeCrewTeamRecordVersion(path, b)
	if err == nil && (t.RegistryVersion != 1 || t.ProjectID != project || t.OwnerID == "") {
		err = fmt.Errorf("team record is unavailable")
	}
	if err == nil {
		if legacy {
			saveCrewSharingMove(dir, b, t)
		}
		t = t.withoutChosenAudience()
	}
	if err == nil && statErr == nil && crewTeamWriteGen.Load() == genBefore {
		t.sourceGen = genBefore
		t.sourceSize = info.Size()
		t.sourceMtime = info.ModTime().UnixNano()
	}
	return t, err
}

// Only the canonical full record reaches here, never a header, projection or
// incoming Mac snapshot. A reader may already hold this lock: leave the move
// for that writer or the next read. Never replace a more recent sharing edit.
// Only the representation changes, not the published Team revision.
func saveCrewSharingMove(dir string, raw []byte, t crewTeam) {
	mu := crewTeamRecordMutex(dir)
	if !mu.TryLock() {
		return
	}
	defer mu.Unlock()
	current, err := os.ReadFile(filepath.Join(dir, "team.json"))
	if err != nil || !bytes.Equal(raw, current) {
		return
	}
	if err := writeCrewTeamFileAtomic(dir, t); err != nil {
		logOnChangeEvery("sharing_model_save|"+t.ProjectID, logOnChangeSteady, "[CREW_TEAM] event=sharing_model_save_failed project=%s reason=write_failed err=%v", t.ProjectID, err)
		return
	}
	paired, shared := 0, 0
	for _, a := range t.Agents {
		if a.audience() != crewTeamAudienceOnlyMe {
			paired++
		}
		if a.Shared {
			shared++
		}
	}
	log.Printf("[CREW_TEAM] event=sharing_model_moved project=%s agents=%d paired=%d shared=%d saved=true", t.ProjectID, len(t.Agents), paired, shared)
}

func writeCrewTeam(t crewTeam) error {
	return writeCrewTeamWithAgents(t, nil)
}

func pruneRemovedCrewTeamAgents(t *crewTeam) {
	for id, a := range t.Agents {
		project, online := crewTeamMemberProjectID(a.OwnerID)
		if online && t.hasProject(project) {
			continue // an online project's agents stay while it is in the Team (#3664)
		}
		if crewServerProjectMaker(t.ProjectID, a.OwnerID) {
			continue // co-owners of a server project keep their agents even when Team is off (#4940, #5108)
		}
		if a.OwnerID != t.OwnerID && !slices.ContainsFunc(t.People, func(p crewTeamPerson) bool { return p.UserID == a.OwnerID }) {
			delete(t.Agents, id)
		}
	}
}

func notifyCrewTeamSaved(t crewTeam) {
	publishCrewPanelChanged(t.ProjectID)
	go pushCrewTeamRecordChanged(t)
	reconcileCrewTeamVault(t)
}

// updateCrewTeam runs a locked read-modify-write on team.json under
// crewTeamRecordMutex(dir), always advancing Revision strictly above the
// stored revision so concurrent saves never lose updates or emit duplicate
// revisions that crewTeamPushed would drop.
func updateCrewTeam(project string, mutate func(*crewTeam) (bool, error)) (crewTeam, error) {
	dir, err := crewTeamDir(project)
	if err != nil {
		return crewTeam{}, err
	}
	if err = agentworksclient.EnsurePrivateDirectory(dir); err != nil {
		return crewTeam{}, err
	}
	mu := crewTeamRecordMutex(dir)
	mu.Lock()
	var t crewTeam
	raw, readErr := os.ReadFile(filepath.Join(dir, "team.json"))
	if readErr != nil {
		mu.Unlock()
		return crewTeam{}, readErr
	}
	if err = json.Unmarshal(raw, &t); err != nil {
		mu.Unlock()
		return crewTeam{}, err
	}
	t = t.withSharingModel(crewTeamSavedPairs(raw, t))
	if t.RegistryVersion != 1 || t.ProjectID != project || t.OwnerID == "" {
		mu.Unlock()
		return crewTeam{}, fmt.Errorf("team record is unavailable")
	}
	prevRev := t.Revision
	previousOn, previousPeople := t.On, slices.Clone(t.People)
	changed, err := mutate(&t)
	if err != nil || !changed {
		mu.Unlock()
		return t, err
	}
	t.RegistryVersion = 1
	if t.Revision <= prevRev {
		t.Revision = prevRev + 1
	}
	t.ServerData = nil
	t.Projects = slices.Clone(t.Projects)
	for i := range t.Projects {
		t.Projects[i].Name = ""
	}
	t.CanManage = false
	t.FolderAccess = false
	t.OwnerName = ""
	t.SharedAgents = nil
	if t.Agents == nil {
		t.Agents = map[string]crewTeamRegisteredAgent{}
	}
	if err = t.Folder.assignPaths(t.Folder, true); err != nil {
		mu.Unlock()
		return crewTeam{}, err
	}
	pruneRemovedCrewTeamAgents(&t)
	err = writeCrewTeamFileAtomic(dir, t)
	mu.Unlock()
	if err == nil {
		if previousOn != t.On || !sameSharedSkillRoster(previousPeople, t.People) {
			signalSharedGuidance()
		}
		notifyCrewTeamSaved(t)
	}
	return t, err
}

// writeCrewTeamWithAgents saves a full Team record. Callers that mutate
// non-Agents fields must hold wf.LockWorkspace(dir) across their
// read-modify-write; crewTeamRecordMutex(dir) serializes against Agents-only
// writers and reloads latest.Agents before advancing Revision.
func writeCrewTeamWithAgents(t crewTeam, choices func(map[string]crewTeamRegisteredAgent)) error {
	t.RegistryVersion = 1
	// Every Team write comes here, so a path that skips the Team handler still cannot share the AgentWorks project.
	dir, err := crewTeamDir(t.ProjectID)
	if err != nil {
		return err
	}
	if err = agentworksclient.EnsurePrivateDirectory(dir); err != nil {
		return err
	}
	t.ServerData = nil
	t.Projects = slices.Clone(t.Projects)
	for i := range t.Projects {
		t.Projects[i].Name = ""
	}
	t.CanManage = false
	t.FolderAccess = false
	t.OwnerName = ""
	t.SharedAgents = nil
	mu := crewTeamRecordMutex(dir)
	mu.Lock()
	var latest crewTeam
	if raw, readErr := os.ReadFile(filepath.Join(dir, "team.json")); readErr == nil {
		if err = json.Unmarshal(raw, &latest); err == nil {
			latest = latest.withSharingModel(crewTeamSavedPairs(raw, latest))
			if latest.RegistryVersion != 1 || latest.ProjectID != t.ProjectID || latest.OwnerID != t.OwnerID {
				err = fmt.Errorf("Team setup needs to be reset for this release")
			} else {
				t.OnlineHome, t.RosterSource = latest.OnlineHome, latest.RosterSource
				t.Agents, t.SharingModel = latest.Agents, latest.SharingModel
				if t.Revision <= latest.Revision {
					t.Revision = latest.Revision + 1
				}
			}
		}
	} else if !os.IsNotExist(readErr) {
		err = readErr
	} else {
		t.OnlineHome, t.RosterSource = "", ""
	}
	if err == nil {
		if t.Agents == nil {
			t.Agents = map[string]crewTeamRegisteredAgent{}
		}
		if choices != nil {
			choices(t.Agents)
		}
		if err = t.Folder.assignPaths(t.Folder, true); err != nil {
			mu.Unlock()
			return err
		}
		pruneRemovedCrewTeamAgents(&t)
		err = writeCrewTeamFileAtomic(dir, t)
	}
	mu.Unlock()
	if err == nil {
		if latest.On != t.On || !sameSharedSkillRoster(latest.People, t.People) {
			signalSharedGuidance()
		}
		notifyCrewTeamSaved(t)
	}
	return err
}
func sameSharedSkillRoster(a, b []crewTeamPerson) bool {
	return slices.EqualFunc(a, b, func(x, y crewTeamPerson) bool { return x.UserID == y.UserID && x.Invited == y.Invited })
}
func (t crewTeam) member(user string) bool {
	if user == "" || user == t.OwnerID {
		return user != ""
	}
	if !t.On {
		return false
	}
	source, rec := crewTeamPeopleSourceRecord(t)
	switch source {
	case crewPeopleSourceOnline:
		return crewRecordPeopleHas(rec, user) // an online project's People (#8127, company_teams.go)
	case crewPeopleSourceMac:
		return t.macPeopleHas(user) // a Mac project's People: team.json and its company Teams (#8127 Phase 4)
	}
	return slices.ContainsFunc(t.People, func(p crewTeamPerson) bool { return p.UserID == user && !p.Invited })
}
func (t crewTeam) edits(user string) bool {
	// Every joined member reads and writes the shared folder; there is no per-person switch (owner, 5 Nov).
	return t.Folder.shared() && t.member(user)
}

// invited: the person has an open invite to this team (Team on, not accepted yet, and still waiting: waitsToJoin).
func (t crewTeam) invited(user string) bool {
	return user != "" && t.On && slices.ContainsFunc(t.People, func(p crewTeamPerson) bool { return p.UserID == user && t.waitsToJoin(p) })
}

// Joined members manage the Team together. The main owner and each person's own
// machine/agent controls remain separate.
// readCrewTeamOrNew is the Crew's Team record, or, for a Crew that never had one, the empty Team its owner starts from.
// Every route that lets the owner act on a new Team (the Team tab, settings, people, the directory) reads it here, so
// the card, the settings and a person change agree on who can manage.
func readCrewTeamOrNew(project, caller string) (crewTeam, error) {
	return readCrewTeamOrNewCtx(nil, project, caller)
}

func readCrewTeamOrNewCtx(ctx context.Context, project, caller string) (crewTeam, error) {
	t, err := readCrewTeamCtx(ctx, project)
	if os.IsNotExist(err) && (crewProjectOwnedByCallerStrict(caller, crewProjectRootByID(project)) || remoteRouteOwnedBy(project, caller)) {
		return crewTeam{ProjectID: project, OwnerID: ownerOfCrewProjectID(project), People: []crewTeamPerson{}}, nil
	}
	return t, err
}

func crewTeamCanManage(t crewTeam, user string) bool {
	// A Remote Route's owner sets up its Team (Start Team on the Mac); their first Team save promotes it (#7963).
	return user != "" && crewTeamAccountActive(user) && (t.member(user) || crewProjectOwnedByCallerStrict(user, crewProjectRootByID(t.ProjectID)) || remoteRouteOwnedBy(t.ProjectID, user))
}

// crewTeamOwnerOnlyChange is the refusal for a save by someone other than the Crew's main owner that changes what only
// the owner decides, or "". input.Folder is already cleaned. Members add people and add shared folders.
func crewTeamOwnerOnlyChange(previous, input crewTeam, user string) string {
	if user == previous.OwnerID {
		return ""
	}
	owner := crewPersonShortName(previous.OwnerID)
	switch {
	case input.On != previous.On:
		return fmt.Sprintf("Only %s can turn the Team on or off.", owner)
	case slices.ContainsFunc(previous.Folder.Folders, func(f string) bool { return !slices.Contains(input.Folder.Folders, f) }):
		return fmt.Sprintf("Only %s can stop sharing a folder.", owner)
	}
	return ""
}

// A lost Team grant ends already-running work as well as refusing new turns.
// The main owner keeps their rights whatever the Team does.
func (api *StreamingAPI) stopRemovedCrewTeamSessions(previous, current crewTeam) {
	root := crewProjectRootByID(previous.ProjectID)
	if root == "" || !previous.On {
		return
	}
	for _, person := range previous.People {
		if !person.Invited && !current.member(person.UserID) && !crewProjectOwnedByCallerStrict(person.UserID, root) {
			log.Printf("[CREW_TEAM] project=%s event=access_revoked user=%s", previous.ProjectID, logUsernameForUserID(person.UserID))
			api.stopRemovedOwnerSessions(person.UserID, root)
		}
	}
}

func (t crewTeam) view(user string) crewTeam { return t.viewLedgerWithReason(user, false, "") }

// Writers already hold the Team filesystem lock, including during first import.
func (t crewTeam) viewLocked(user string) crewTeam { return t.viewLedgerWithReason(user, true, "") }

func (t crewTeam) viewWithLocalCopy(user string, recordedLocal bool) crewTeam {
	reason := ""
	if recordedLocal {
		reason = "local_copy"
	}
	return t.viewLedgerWithReason(user, false, reason)
}

func logCrewTeamMemberPlace(project, user, where, reason string) {
	if project == "" || user == "" {
		return
	}
	logOnChangeEvery("crew_team_member_place|"+project+"|"+user, logOnChangeSteady,
		"[CREW_TEAM] project=%s event=member_place user=%s where=%s reason=%s",
		project, user, where, reason)
}

func (t crewTeam) viewLedger(user string, writerLocked bool) crewTeam {
	return t.viewLedgerWithReason(user, writerLocked, "")
}

func (t crewTeam) viewLedgerWithReason(user string, writerLocked bool, placeReason string) crewTeam {
	t.CanManage = crewTeamCanManage(t, user)
	t = t.withProjectNames()
	t.Where = ""
	t.MachineKind, t.MachineName = "", ""
	if t.member(user) && user != t.OwnerID {
		t.Where = "web"
		reason := "no_mac_record"
		if _, onMac := t.memberMac(user); onMac {
			t.Where = "mac"
			t.MachineKind, t.MachineName = crewMachineForPerson(t, user)
			if placeReason != "" {
				reason = placeReason
			} else {
				reason = "mac_recorded"
			}
		}
		logCrewTeamMemberPlace(t.ProjectID, user, t.Where, reason)
	} else if user == t.OwnerID {
		ownerWhere := "web"
		if crewRelayTwin(t.ProjectID) {
			ownerWhere = "mac"
			t.MachineKind, t.MachineName = crewMachineForProject(t.ProjectID)
		}
		logCrewTeamMemberPlace(t.ProjectID, user, ownerWhere, "owner")
	}
	t.FolderAccess = t.edits(user)
	t.OwnerName = shareOwnerLabel(t.OwnerID)
	if t.edits(user) {
		// Polling Team cards never displays ServerData.SizeBytes (Team tab reads
		// folder totals from /tab via crewTeamTabSyncFor), so avoid opening and
		// scanning team.sqlite on every GET /api/crew-teams/{project} (#6917).
		t.ServerData = &crewTeamServerData{Kind: "team_folder", Name: t.Folder.display(), TeamProjectID: t.ProjectID}
	}
	t.SharedAgents = crewTeamSharedAgents(t)
	// Only an agent's person receives its editable settings snapshot.
	visible := map[string]crewTeamRegisteredAgent{}
	for id, a := range t.Agents {
		if a.OwnerID == user {
			visible[id] = a
		}
	}
	t.Agents = visible
	// The Mac pair is only the person's own routing fence.
	t.People = slices.Clone(t.People)
	for i := range t.People {
		if t.People[i].UserID != user {
			t.People[i].MacPair = ""
		}
	}
	// Team-only members can discover shared agents but do not learn folder contents.
	if !t.FolderAccess && !t.CanManage {
		t.Folder = crewTeamFolder{}
	}
	return t
}
func crewTeamClaims(claims *UserClaims, project string, write bool) bool {
	// Any of the person's own callers (owner, 5 Nov): the website, their Mac, their own MCP agent or an automatic run.
	// Membership is checked per Team; a token limited to some Crews or scopes keeps that limit.
	if claims == nil || claims.UserID == "" || userAccessForClaims(claims).Disabled || !userAllowedProduct(claims, crewProfileID) {
		return false
	}
	t := claims.AccessToken
	if t == nil {
		return true
	}
	scope := "crews:read"
	if write {
		scope = "crews:write"
	}
	return t.Allows(scope) && t.AllowsCrew(workspaceTokenProjectID(project))
}
func crewTeamAuthorize(claims *UserClaims, project, rel string, write, folder bool) (crewTeam, error) {
	if !crewTeamClaims(claims, project, write) {
		return crewTeam{}, fmt.Errorf("use your own account to open this team's shared folder")
	}
	// Live uncached header read: file-sync/folder/history/clash auth only inspects
	// membership and Folder fields, never the large Agents map (#7125).
	t, _, _, err := readCrewTeamHeaderRaw(project)
	if err != nil || !t.member(claims.UserID) || ownerOfCrewProjectID(project) != t.OwnerID || !crewTeamAccountActive(t.OwnerID) {
		return crewTeam{}, fmt.Errorf("this team is not shared with you; ask its owner to add you")
	}
	crewTeamRecordHeaderOnly.Add(1)
	if folder && !t.edits(claims.UserID) {
		return crewTeam{}, fmt.Errorf("this team has no shared folder yet; ask its owner to choose one")
	}
	if token := claims.AccessToken; token != nil && token.FileGuard != nil && !token.FileGuard.Allows(rel, write) {
		return crewTeam{}, fmt.Errorf("this connection cannot access that file; use the team's Files panel")
	}
	return t, nil
}

// Live resolution is also used on the Mac at message time. Cached UI membership
// is never authority; a failed server lookup admits no team/chosen share.
func liveCrewTeam(project string) (crewTeam, error) {
	if IsLocalMode() {
		b, e := crewroot.ReadSync(project)
		if e != nil {
			return crewTeam{}, e
		}
		if b != nil && b.Side == "local" {
			owner := ownerOfCrewProjectID(project)
			c, e := desktopConnectionFor(owner, b.ConnectionID)
			if e != nil {
				return crewTeam{}, e
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var t crewTeam
			e = crewTeamRemoteJSON(withCrewTeamCaller(ctx, "live_team"), owner, c, http.MethodGet, "/api/crew-teams/"+url.PathEscape(b.PeerProjectID), nil, &t)
			return t, e
		}
	}
	return readCrewTeam(project)
}

// liveCrewTeamReadOnly is liveCrewTeam for callers that only inspect fields without mutating maps/slices.
func liveCrewTeamReadOnly(project string) (crewTeam, error) {
	if IsLocalMode() {
		return liveCrewTeam(project)
	}
	return readCrewTeamReadOnly(project)
}
func crewTeamPeople(project string) []string {
	var (
		t   crewTeam
		err error
	)
	if IsLocalMode() {
		t, err = liveCrewTeam(project)
	} else {
		t, _, _, err = readCrewTeamHeaderRaw(project)
		if err == nil {
			crewTeamRecordHeaderOnly.Add(1)
		}
	}
	if err != nil {
		return nil
	}
	out := []string{t.OwnerID}
	if !t.On {
		return out
	}
	rows := t.People
	if !IsLocalMode() {
		rows = t.peopleRows() // a project's People where company Teams are on (#8127)
	}
	for _, p := range rows {
		if !p.Invited && p.UserID != t.OwnerID && !slices.Contains(out, p.UserID) && (IsLocalMode() || crewTeamAccountActive(p.UserID)) {
			out = append(out, p.UserID)
		}
	}
	return out
}
func crewTeamMember(project, user string) bool {
	return user != "" && slices.Contains(crewTeamPeople(project), user)
}

func (api *StreamingAPI) handleCrewTeam(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	project := mux.Vars(r)["project"]
	if project == "" {
		api.listCrewTeams(w, r)
		return
	}
	// An online project's own copy reads the Team it syncs with (#3664): the shared folder, not the people's settings.
	if t, ok := crewTeamProjectAdmitted(r, claims, project); ok && r.Method == http.MethodGet {
		externalJSON(w, crewTeam{ProjectID: t.ProjectID, Name: t.Name, OwnerID: t.OwnerID, On: t.On, Folder: t.Folder, Revision: t.Revision, FolderAccess: true, People: []crewTeamPerson{}})
		return
	}
	if !crewTeamClaims(claims, project, r.Method != http.MethodGet) {
		externalError(w, 403, "team_forbidden", "Use your own account to open this team.")
		return
	}
	// Where company Teams are on there is no Start Team: adding a person or Team shares the project (#8127 Phase 4).
	if r.Method == http.MethodPut && mux.Vars(r)["op"] == "" && refuseCrewMacStart(w, r, claims, project) {
		return
	}
	// A Remote Route has no Team until its owner starts one: it reads as an empty Team, and Start Team (PUT) promotes
	// it in place to the server Team record on the same ID and pair (#7963).
	if route, ok := remoteRouteByID(project); ok && route.OwnerID == claims.UserID {
		if r.Method == http.MethodGet {
			if _, e := readCrewTeamReadOnlyErr(project); os.IsNotExist(e) {
				externalJSON(w, crewTeam{ProjectID: project, OwnerID: route.OwnerID, People: []crewTeamPerson{}})
				return
			}
		} else if r.Method == http.MethodPut && mux.Vars(r)["op"] == "" {
			// Only Start Team writes a Team for a project that has none; any save from its owner promotes the route.
			if e := api.promoteRemoteRoute(r.Context(), claims, route); e != nil {
				externalError(w, 409, "team_link_failed", "This project's Team could not be started on the server. Try again.")
				return
			}
		}
	}
	owner := ownerOfCrewProjectID(project)
	if r.Method == http.MethodGet {
		noteCrewTeamGetRequest(r)
		t, e := readCrewTeamReadOnlyErr(project)
		if os.IsNotExist(e) && crewProjectOwnedByCallerStrict(claims.UserID, crewProjectRootByID(project)) {
			t = crewTeam{ProjectID: project, OwnerID: owner, People: []crewTeamPerson{}}
			e = nil
		}
		if os.IsNotExist(e) && owner == "" {
			// Deleting a project removes its Team with it. Said plainly, so a member's computer drops the Team too (#6813).
			logOnChange("crew_team_project_deleted|"+project+"|"+claims.UserID, "[CREW_TEAM] project=%s actor=%s event=read_refused reason=project_deleted", project, logUsernameForUserID(claims.UserID))
			externalError(w, 404, crewTeamProjectDeleted, "This project was deleted.")
			return
		}
		if e != nil || !crewTeamCanManage(t, claims.UserID) || t.OwnerID != owner || !crewTeamAccountActive(owner) {
			externalError(w, 403, "team_forbidden", "This project isn't shared with you right now. Ask its owner to add you to its Team.")
			return
		}
		// Exclude disabled/deleted members without mutating the shared read-only slice (#6932).
		activePeople := make([]crewTeamPerson, 0, len(t.People))
		for _, p := range t.People {
			if crewTeamAccountActive(p.UserID) {
				activePeople = append(activePeople, p)
			}
		}
		t.People = activePeople
		t, recordedLocal := crewTeamRecordMemberLocalMac(r.Context(), r, t, claims.UserID)
		view := t.viewWithLocalCopy(claims.UserID, recordedLocal)
		if crewOwnerOnlineOfMacCrew(r, project, claims.UserID) {
			view.ChangeOnMac, view.CanManage = crewChangeOnMacLine(project), false
		}
		// Where the Team tracks work, so agents open and link issues there (team_sync status).
		externalJSON(w, struct {
			crewTeam
			Trackers []apicontract.TeamTracker `json:"trackers,omitempty"`
		}{view, crewTeamTrackers(t, time.Now())})
		return
	}
	if refuseServerCrewTeam(w, project) {
		return
	}
	if r.Method == http.MethodDelete {
		deleteCrewTeamRecord(w, claims.UserID, project, owner)
		return
	}
	if mux.Vars(r)["op"] == "invite" {
		api.answerCrewTeamInvite(w, r, claims, project)
		return
	}
	if refuseCrewOwnerOnline(w, r, project, claims.UserID) {
		return
	}
	current, currentErr := readCrewTeam(project)
	if os.IsNotExist(currentErr) {
		current = crewTeam{ProjectID: project, OwnerID: owner}
	}
	if owner == "" || current.OwnerID != owner || !crewTeamAccountActive(owner) || !crewTeamCanManage(current, claims.UserID) {
		externalError(w, 403, "team_owner_required", "Join this project's Team to change its settings.")
		return
	}
	var input crewTeam
	dec := json.NewDecoder(io.LimitReader(r.Body, 64<<10))
	if dec.Decode(&input) != nil {
		externalError(w, 400, "invalid_team", "Choose people and what this team shares.")
		return
	}
	if len(input.People) > 100 {
		externalError(w, 400, "invalid_team", "Choose at most 100 people.")
		return
	}
	seen := map[string]bool{}
	for _, p := range input.People {
		if p.UserID == owner || seen[p.UserID] || !crewTeamAccountActive(p.UserID) {
			externalError(w, 400, "invalid_person", "Choose active people from your company.")
			return
		}
		seen[p.UserID] = true
	}
	dir, e := crewTeamDir(project)
	if e == nil {
		e = agentworksclient.EnsurePrivateDirectory(dir)
	}
	if e != nil {
		externalError(w, 409, "team_save_failed", e.Error())
		return
	}
	unlock, e := wf.LockWorkspace(r.Context(), dir)
	if e != nil {
		externalError(w, 409, "team_save_failed", e.Error())
		return
	}
	defer unlock()
	previous, e := readCrewTeam(project)
	if e != nil && !os.IsNotExist(e) {
		externalError(w, 409, "team_save_failed", e.Error())
		return
	}
	if os.IsNotExist(e) {
		previous = crewTeam{ProjectID: project, OwnerID: owner}
	}
	if previous.OwnerID != owner || !crewTeamCanManage(previous, claims.UserID) {
		externalError(w, 403, "team_owner_required", "Join this project's Team to change its settings.")
		return
	}
	if folders, e := cleanCrewTeamFolders(input.Folder.Folders, previous.Folder.Folders); e != nil {
		externalError(w, 400, "invalid_folder", e.Error())
		return
	} else {
		input.Folder.Folders = folders
	}
	// The Crew's main owner alone turns the Team on or off and stops sharing a folder
	// (owner, 5 Nov). Members add people and folders. Every caller (website, Mac app, chat,
	// MCP) saves here, so this is the one check.
	if refusal := crewTeamOwnerOnlyChange(previous, input, claims.UserID); refusal != "" {
		externalError(w, 403, "team_owner_only", refusal)
		return
	}
	// team-<project> names a Team vault's owner in the Vault service, never a person, so it can't be invited.
	for _, p := range input.People {
		if strings.HasPrefix(p.UserID, "team-") && !slices.ContainsFunc(previous.People, func(q crewTeamPerson) bool { return q.UserID == p.UserID }) {
			externalError(w, http.StatusBadRequest, "team_account", "That isn't a person, so it can't join a Team. Invite the people instead.")
			return
		}
	}
	// A person added to the Team is invited until they accept; existing people keep their own state. Where company
	// Teams are on, a person added is in at once, with no invite to accept, and adding the first person switches the
	// Team on: there is no Start Team (#8127 Phase 4).
	joinAtOnce := companyTeamsOn()
	if joinAtOnce && !previous.On && !input.On && slices.ContainsFunc(input.People, func(p crewTeamPerson) bool {
		return !slices.ContainsFunc(previous.People, func(q crewTeamPerson) bool { return q.UserID == p.UserID })
	}) {
		input.On = true
		log.Printf("[COMPANY_TEAMS] event=team_started project=%s actor=%s reason=first_person_added", project, logUsernameForUserID(claims.UserID))
	}
	for i := range input.People {
		at := slices.IndexFunc(previous.People, func(p crewTeamPerson) bool { return p.UserID == input.People[i].UserID })
		input.People[i].Invited = at < 0 && !joinAtOnce || at >= 0 && previous.People[at].Invited
		input.People[i].Where, input.People[i].MacPair = "", ""
		if at >= 0 { // where a member works is theirs to choose
			input.People[i].Where, input.People[i].MacPair = previous.People[at].Where, previous.People[at].MacPair
		}
		if at < 0 {
			event := map[bool]string{true: "added", false: "invited"}[joinAtOnce]
			log.Printf("[CREW_TEAM] project=%s actor=%s event=%s user=%s", project, logUsernameForUserID(claims.UserID), event, logUsernameForUserID(input.People[i].UserID))
		}
	}
	for _, p := range previous.People {
		if !slices.ContainsFunc(input.People, func(q crewTeamPerson) bool { return q.UserID == p.UserID }) {
			log.Printf("[CREW_TEAM] project=%s actor=%s event=removed user=%s was_invited=%t", project, logUsernameForUserID(claims.UserID), logUsernameForUserID(p.UserID), p.Invited)
		}
	}
	input.Agents = previous.Agents
	input.Projects = previous.Projects
	input.AgentDefaults = previous.AgentDefaults
	// Team on (owner, 4-5 Nov) starts, with nothing shared yet, with the Crew's team/ folder. The server decides it for
	// every caller (website, Mac app, chat, MCP); the owner's Mac makes the folder there when it applies the record
	// (crew_team_apply.go).
	if input.On && !previous.On && !input.Folder.shared() {
		input.Folder = crewTeamFolder{Folders: []string{crewTeamDefaultFolder}}
	}
	// Folders always shares at least one (owner, 6 Nov): stopping the last one is refused for every caller.
	if previous.Folder.shared() && !input.Folder.shared() {
		externalError(w, 400, "last_folder", "The Team shares at least one folder. Share another folder first.")
		return
	}
	// The same store for a changed choice (crewTeamFolder): copies keep what is still shared, nothing goes up again.
	input.Folder.ID = previous.Folder.ID
	if e = input.Folder.assignPaths(previous.Folder, claims.UserID == owner); e != nil {
		externalError(w, 400, "invalid_folder", e.Error())
		return
	}
	folderChanged := !previous.Folder.same(input.Folder)
	input.FolderNote = previous.FolderNote
	// The code repositories come from where the project's files are: the owner's Mac sends them; a Crew on this
	// server is read here. Any other caller keeps the saved ones.
	if repos := crewTeamCleanRepos(input.Repos); len(repos) > 0 && claims.UserID == owner {
		input.Repos = repos
	} else if roots, found, err := crewStorageRoots(crewProjectRootByID(project)); err == nil && found && !crewRelayTwin(project) {
		input.Repos = crewFolderRepos(roots.Files)
	} else {
		input.Repos = previous.Repos
	}
	if folderChanged {
		input.FolderNote = ""
	}
	if folderChanged {
		log.Printf("[CREW_TEAM] project=%s actor=%s event=folder folders=%d store=%s", project, logUsernameForUserID(claims.UserID), len(input.Folder.Folders), input.Folder.ID)
	}
	if input.Folder.shared() && input.Folder.ID == "" {
		input.Folder.ID = uuid.NewString()
	}
	input.ProjectID = project
	input.OwnerID = owner
	input.Revision = previous.Revision + 1
	input.Name = strings.TrimSpace(input.Name)
	if input.Name == "" {
		input.Name = previous.Name
	}
	if input.Name == "" {
		if _, manifest, ok := api.resolveExternalWorkspace(r.Context(), claims, project); ok {
			input.Name = firstNonEmptyTrimmed(manifest.Title, manifest.Label)
		}
	}
	if input.Name == "" {
		input.Name = "Shared work"
	}
	if len(input.Name) > 200 {
		externalError(w, 400, "invalid_name", "Use a shorter team name.")
		return
	}
	// A shared folder that is not there yet is made (owner, 5 Nov: a member adds one by name): a Crew on the server
	// here, where people work; a Mac Crew's owner's Mac when it applies the record (crew_team_apply.go).
	if input.On && !crewRelayTwin(project) {
		if roots, found, err := crewStorageRoots(crewProjectRootByID(project)); err == nil && found {
			for _, folder := range input.Folder.Folders {
				if err = os.MkdirAll(filepath.Join(roots.Files, filepath.FromSlash(folder)), 0o755); err != nil {
					log.Printf("[CREW_TEAM] project=%s event=team_folder_failed folder=%q reason=%q", project, folder, err)
				}
			}
		}
	}
	pathChanges, e := crewTeamPathRenameChanges(project, previous.Folder, input.Folder, claims)
	if e != nil {
		if errors.Is(e, errCrewTeamRenameForbidden) {
			externalError(w, 403, "team_folder_forbidden", e.Error())
			return
		}
		externalError(w, 409, "folder_rename_failed", e.Error())
		return
	}
	for _, change := range pathChanges {
		if !crewTeamGuardAllows(claims, change.Path, true) {
			externalError(w, 403, "team_folder_forbidden", "This connection cannot rename those shared files.")
			return
		}
	}
	if e = writeCrewTeam(input); e != nil {
		externalError(w, 409, "team_save_failed", e.Error())
		return
	}
	if e = applyCrewTeamPathRenames(r.Context(), project, claims.UserID, pathChanges); e != nil {
		externalError(w, 409, "folder_rename_failed", e.Error())
		return
	}
	log.Printf("[CREW_TEAM] project=%s actor=%s event=updated on=%t people=%d folder=%q revision=%d", project, logUsernameForUserID(claims.UserID), input.On, len(input.People), input.Folder.display(), input.Revision)
	if input.On != previous.On {
		event := map[bool]string{true: "team_started", false: "team_stopped"}[input.On]
		log.Printf("[CREW_TEAM] project=%s actor=%s event=%s people=%d revision=%d", project, logUsernameForUserID(claims.UserID), event, len(input.People), input.Revision)
	}
	if folderChanged && input.Folder.ID != "" && input.Folder.ID == previous.Folder.ID {
		if err := announceCrewTeamSharedAgain(project, claims.UserID, previous.Folder, input.Folder); err != nil {
			log.Printf("[CREW_TEAM] project=%s event=shared_again_failed reason=%q", project, err)
		}
	}
	api.stopRemovedCrewTeamSessions(previous, input)
	externalJSON(w, input.viewLocked(claims.UserID))
}

// answerCrewTeamInvite is the invited person's own answer: accept makes them a member, decline takes them off the roster.
func (api *StreamingAPI) answerCrewTeamInvite(w http.ResponseWriter, r *http.Request, claims *UserClaims, project string) {
	var input struct {
		Accept bool `json:"accept"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&input) != nil {
		externalError(w, 400, "invalid_request", "Accept or decline the invite.")
		return
	}
	dir, e := crewTeamDir(project)
	if e != nil {
		externalError(w, 400, "invalid_team", e.Error())
		return
	}
	unlock, e := wf.LockWorkspace(r.Context(), dir)
	if e != nil {
		externalError(w, 409, "team_save_failed", e.Error())
		return
	}
	defer unlock()
	t, e := readCrewTeam(project)
	if e == nil && input.Accept && claims.UserID != t.OwnerID && t.member(claims.UserID) && ownerOfCrewProjectID(project) == t.OwnerID {
		// A retry after an interrupted accept (#8644): already in, so it is the same answer, not an error.
		log.Printf("[CREW_TEAM] event=accepted_again project=%s actor=%s", project, logUsernameForUserID(claims.UserID))
		externalJSON(w, t.viewLocked(claims.UserID))
		return
	}
	if e != nil || ownerOfCrewProjectID(project) != t.OwnerID || !crewTeamAccountActive(t.OwnerID) || !t.invited(claims.UserID) {
		log.Printf("[CREW_TEAM] event=answer_refused project=%s actor=%s accept=%t reason=invite_not_found", project, logUsernameForUserID(claims.UserID), input.Accept)
		externalError(w, 404, "invite_not_found", "This invitation is no longer open. Nothing was connected. Ask the project owner for a new invitation.")
		return
	}
	at := slices.IndexFunc(t.People, func(p crewTeamPerson) bool { return p.UserID == claims.UserID })
	event := "declined"
	if input.Accept {
		t.People[at].Invited = false
		event = "accepted"
	} else {
		t.People = slices.Delete(t.People, at, at+1)
	}
	t.Revision++
	if e = writeCrewTeam(t); e != nil {
		externalError(w, 409, "team_save_failed", e.Error())
		return
	}
	log.Printf("[CREW_TEAM] event=%s project=%s actor=%s revision=%d", event, project, logUsernameForUserID(claims.UserID), t.Revision)
	if !input.Accept {
		externalJSON(w, map[string]any{"declined": true})
		return
	}
	// A new member's own copy of the shared folder is made now, so it is in their Crew's attached folders before
	// their first turn (owner, 5 Nov: the shared folder shows where folders already show). After the reply: the copy
	// syncs through this same server.
	if t.Folder.ID != "" && !IsLocalMode() {
		member := claims.UserID
		go func() {
			round, done := context.WithTimeout(context.WithValue(context.WithoutCancel(r.Context()), crewTeamCopyReasonKey{}, "accepted"), 2*time.Minute)
			defer done()
			_, _ = api.syncCrewTeamServerCopy(round, member, project, true)
		}()
	}
	// The person's own agent gets the one Team setup request, as a Mac or native join does (#8644). Someone with no
	// agent here yet gets nothing now; Team › Onboarding shows what is left and starts their first chat.
	go api.crewTeamOnlineJoinSetup(context.WithoutCancel(r.Context()), claims, t)
	externalJSON(w, t.viewLocked(claims.UserID))
}

func (api *StreamingAPI) listCrewTeams(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	claims := GetUserFromContext(r.Context())
	if !crewTeamClaims(claims, "", false) {
		externalError(w, 403, "team_forbidden", "Sign in with your own account to see your teams.")
		return
	}
	root, e := crewroot.StateRoot()
	if e != nil {
		externalError(w, 500, "team_unavailable", "Teams could not be loaded.")
		return
	}
	entries, e := os.ReadDir(filepath.Join(root, "team-folders"))
	if e != nil && !os.IsNotExist(e) {
		externalError(w, 500, "team_unavailable", "Teams could not be loaded.")
		return
	}
	out := []crewTeam{}
	invites := []crewTeamInvite{}
	fullDecodes, headerSkipped, earlyStops, oldOrder := 0, 0, 0, 0
	var headerBytes int64
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		// Header-first live streaming read: skip reading/decoding the trailing Agents
		// map for Teams where caller is neither a member nor invited (#7125, #7141).
		hdr, path, earlyStop, bytesRead, e := readCrewTeamHeaderStats(entry.Name())
		headerBytes += bytesRead
		if e == nil {
			if earlyStop {
				earlyStops++
			} else {
				oldOrder++
			}
		}
		if e != nil || ownerOfCrewProjectID(hdr.ProjectID) != hdr.OwnerID || !crewTeamAccountActive(hdr.OwnerID) || !crewTeamClaims(claims, hdr.ProjectID, false) {
			if e == nil {
				crewTeamRecordHeaderOnly.Add(1)
				headerSkipped++
			}
			continue
		}
		// Registry reads can create a Main-only record before Team setup. That
		// is not a Team to list; a configured but paused Team still is.
		if !hdr.On && strings.TrimSpace(hdr.Name) == "" && !hdr.Folder.shared() && len(hdr.People) == 0 {
			crewTeamRecordHeaderOnly.Add(1)
			headerSkipped++
			continue
		}
		isMember := hdr.member(claims.UserID)
		isInvited := !isMember && hdr.invited(claims.UserID)
		if !isMember && !isInvited {
			crewTeamRecordHeaderOnly.Add(1)
			headerSkipped++
			continue
		}
		t, e := decodeCrewTeamFull(entry.Name(), path, nil)
		if e != nil {
			continue
		}
		fullDecodes++
		if isMember {
			out = append(out, t.view(claims.UserID))
		} else {
			invites = append(invites, crewTeamInvite{userAvatarFields: avatarFieldsFor(t.OwnerID, t.ProjectID), ProjectID: t.ProjectID, Name: t.Name, OwnerName: shareOwnerLabel(t.OwnerID), CanAddToMac: t.Folder.shared(), Folder: t.Folder, Repos: t.Repos, Notice: crewTeamInvitePresentation(t), Onboarding: crewTeamInviteOnboarding(t)})
		}
	}
	logAtMostEvery("crew_team_list|"+claims.UserID, logOnChangeRepeat, "[CREW_TEAM_LIST] actor=%s total_dirs=%d full_decodes=%d header_skipped=%d early_stops=%d old_order=%d header_bytes=%d ms=%d", logUsernameForUserID(claims.UserID), len(entries), fullDecodes, headerSkipped, earlyStops, oldOrder, headerBytes, time.Since(started).Milliseconds())
	logOnChange("invites|"+claims.UserID, "[CREW_TEAM] event=invites_listed actor=%s teams=%d invites=%d", logUsernameForUserID(claims.UserID), len(out), len(invites))
	externalJSON(w, map[string]any{"teams": out, "invites": invites})
}

// Preserve the existing display text while letting callers distinguish a
// rejected operation from transport, authorization or temporary server failure.
type crewRemoteHTTPError struct {
	Status        int
	Code, Message string
}

func (e *crewRemoteHTTPError) Error() string { return e.Message }

// No response was received. Callers may distinguish offline local work from
// an actual server refusal without inspecting or weakening HTTP admission.
type crewRemoteTransportError struct{ Message string }

func (e *crewRemoteTransportError) Error() string { return e.Message }

func crewTeamRemoteJSON(ctx context.Context, localOwner string, c desktopConnection, method, route string, input, out any) error {
	var body io.Reader
	if input != nil {
		data, e := json.Marshal(input)
		if e != nil {
			return e
		}
		body = bytes.NewReader(data)
	}
	resp, e := crewTeamRemoteDo(ctx, localOwner, c, method, route, "application/json", body)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	if out != nil {
		// A copied agent's conversation is the largest reply (#3218).
		return json.NewDecoder(io.LimitReader(resp.Body, crewHandoffHistoryLimit+(1<<20))).Decode(out)
	}
	return nil
}

// crewTeamRemoteDo is one request to the team's server with the saved sign-in (renewed when the server says so); a
// non-2xx answer is an error with the server's plain message. The caller closes the body.
func crewTeamRemoteDo(ctx context.Context, localOwner string, c desktopConnection, method, route, contentType string, body io.Reader) (*http.Response, error) {
	req, e := http.NewRequestWithContext(ctx, method, c.Server+route, body)
	if e != nil {
		return nil, e
	}
	req.Header.Set("Content-Type", contentType)
	if caller := crewTeamCallerFromContext(ctx); caller != "" {
		req.Header.Set(crewTeamCallerHeader, caller)
	}
	setCrewMacPair(req.Header, localOwner, c, route)
	resp, e := desktopServerDo(crewTeamHTTPClient(ctx), localOwner, c, req)
	if e != nil {
		if errors.Is(e, errSSHConnectionNotReady) {
			return nil, &crewRemoteTransportError{Message: e.Error()}
		}
		if errors.Is(e, context.DeadlineExceeded) || os.IsTimeout(e) {
			return nil, &crewRemoteTransportError{Message: "the server took too long; retrying"}
		}
		return nil, &crewRemoteTransportError{Message: "cannot reach your company's server; local changes stay on this computer"}
	}
	if resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusGatewayTimeout {
		resp.Body.Close()
		return nil, fmt.Errorf("the server took too long; retrying")
	}
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		resp.Body.Close()
		var refusal struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if json.Unmarshal(b, &refusal) == nil && refusal.Error.Code == "team_history_catch_up" {
			return nil, errCrewTeamHistoryCatchUp
		}
		return nil, &crewRemoteHTTPError{Status: resp.StatusCode, Code: refusal.Error.Code, Message: laptopActionErrorText(string(b))}
	}
	return resp, nil
}

func (api *StreamingAPI) handleDesktopCrewTeam(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	api.runDesktopCrewTeam(w, r)
}

func (api *StreamingAPI) runDesktopCrewTeam(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	id := mux.Vars(r)["project"]
	roots, e := api.crewSyncRoots(r.Context(), claims, id)
	if e != nil {
		externalError(w, 403, "team_forbidden", e.Error())
		return
	}
	b, e := crewroot.ReadSync(roots.ID)
	if e != nil || b == nil || b.Side != "local" || b.ConnectionID != mux.Vars(r)["connection"] {
		externalError(w, 409, "team_connection_required", "Turn on this project's connection to your company first.")
		return
	}
	c, e := desktopConnectionFor(claims.UserID, b.ConnectionID)
	if e != nil {
		externalError(w, 409, "team_connection_required", e.Error())
		return
	}
	var input *crewTeam
	if r.Method != http.MethodGet {
		input = &crewTeam{}
		if json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(input) != nil {
			externalError(w, 400, "invalid_team", "Choose your team and what it shares.")
			return
		}
		if _, manifest, ok := api.resolveExternalWorkspace(r.Context(), claims, id); ok {
			input.Name = firstNonEmptyTrimmed(manifest.Title, manifest.Label)
		}
		// Each chosen folder is an ordinary folder inside this Crew, never its root.
		for _, rel := range input.Folder.Folders {
			if folder, err := crewTeamFolderPath(roots.Files, rel); err != nil || folder == roots.Files {
				externalError(w, 400, "invalid_folder", "Choose existing folders inside this project.")
				return
			}
		}
		// The code in this project, so an invited person's project with the same code is suggested first (#7510).
		input.Repos = crewFolderRepos(roots.Files)

	}
	var out crewTeam
	if e = crewTeamRemoteJSON(r.Context(), claims.UserID, c, r.Method, "/api/crew-teams/"+url.PathEscape(b.PeerProjectID), input, &out); e != nil {
		externalError(w, 409, "team_unavailable", e.Error())
		return
	}
	api.applyCrewTeamOnMac(r.Context(), roots.ID, out) // this Mac follows the server's record (crew_team_apply.go)
	externalJSON(w, out)
}

func crewTeamFolderPath(root, rel string) (string, error) {
	if _, err := publication.CleanPath(rel); err != nil {
		return "", err
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	for p := rel; p != "."; p = path.Dir(p) {
		info, e := dir.Lstat(p)
		if e != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("choose an ordinary folder inside this project")
		}
	}
	return filepath.Join(root, filepath.FromSlash(rel)), nil
}

// Team folder membership needs Crew access, not an AgentBridge product grant. A Mac app's own person has no row in
// the Mac's people list (it has one person), so on a Mac that person is always active (#3790).
func crewTeamAccountActive(user string) bool {
	if user != "" && IsLocalMode() && !IsMultiUserMode() && user == GetDefaultUserID() {
		return true
	}
	directory, err := loadUserDirectory()
	if err != nil || directory == nil {
		return false
	}
	record := directory.byID(user)
	return record != nil && !record.Disabled && userAllowedProduct(&UserClaims{UserID: user}, crewProfileID)
}

// Each folder selection has its own content/history and transfer identities.
// Changing a selection keeps previous bytes privately, without mixing folders.
// crewTeamContentDirFor resolves a Team's shared-folder content directory from
// an already-loaded live crewTeam record instead of re-reading team.json from
// disk (#7142). It enforces the exact same dir resolution and Folder checks as
// crewTeamContentDir.
func crewTeamContentDirFor(t crewTeam) (string, error) {
	d, err := crewTeamDir(t.ProjectID)
	if err != nil {
		return "", err
	}
	if t.Folder.ID == "" || !t.Folder.shared() {
		return "", fmt.Errorf("choose a shared folder first")
	}
	return filepath.Join(d, "folders", crewTransferDigest(t.Folder.ID+"\x00"+crewTeamSyncFormat)), nil
}

func crewTeamContentDir(project string) (string, error) {
	if _, err := crewTeamDir(project); err != nil {
		return "", err
	}
	// Live uncached header read: only Folder.ID/Folders are needed here, so
	// ledger opens never decode the full Agents map or run withProjectRecords (#7004).
	t, _, _, err := readCrewTeamHeaderRaw(project)
	if err != nil {
		return "", err
	}
	return crewTeamContentDirFor(t)
}
func crewTeamRequestAuthorize(r *http.Request, claims *UserClaims, project, rel string, write, folder bool) (crewTeam, error) {
	t, ok := crewTeamProjectAdmitted(r, claims, project)
	if !ok {
		var err error
		if t, err = crewTeamAuthorize(claims, project, rel, write, folder); err != nil {
			return t, err
		}
	}
	if id := r.URL.Query().Get("folder_id"); id != "" && id != t.Folder.ID || write && id == "" {
		return crewTeam{}, fmt.Errorf("the shared folder changed; reopen it before continuing")
	}
	return t, nil
}

// moveCrewTeamToTwin moves a Mac Crew's Team from its previous online copy to the new one when Mac online is turned on
// again (owner, 5 Nov: people and the shared folder survive Mac online off and on). Only the Team's own owner moves it,
// only from a copy that no longer exists, and never over a Team the new copy already has. It stays off; the owner turns
// it on again.
func moveCrewTeamToTwin(owner, previous, created string) {
	old, err := readCrewTeam(previous)
	if err != nil || old.OwnerID != owner || ownerOfCrewProjectID(previous) != "" || ownerOfCrewProjectID(created) != owner {
		return
	}
	from, err := crewTeamDir(previous)
	if err != nil {
		return
	}
	to, err := crewTeamDir(created)
	if err != nil {
		return
	}
	mu := crewTeamRecordMutex(to)
	mu.Lock()
	defer mu.Unlock()
	if _, err = os.Lstat(to); !os.IsNotExist(err) {
		return
	}
	if err = os.Rename(from, to); err != nil {
		log.Printf("[CREW_TEAM] project=%s event=moved_failed from=%s reason=%q", created, previous, err)
		return
	}
	evictCrewTeamParsed(filepath.Join(from, "team.json"))
	old.ProjectID, old.On = created, false
	for id, agent := range old.Agents {
		if agent.ChatKey == previous {
			agent.ChatKey = created
		} else if suffix, ok := strings.CutPrefix(agent.ChatKey, previous+codeChatSideMarker); ok {
			agent.ChatKey = created + codeChatSideMarker + suffix
		}
		old.Agents[id] = agent
	}
	// This is the explicit identity-preserving move. Ordinary writes correctly
	// reject a record belonging to a different project, including the renamed one.
	if err = writeCrewTeamFileAtomic(to, old); err != nil {
		log.Printf("[CREW_TEAM] project=%s event=moved_failed from=%s reason=%q", created, previous, err)
		return
	}
	log.Printf("[CREW_TEAM] project=%s event=moved from=%s people=%d folder=%q", created, previous, len(old.People), old.Folder.display())
}

// A Crew that lives on the server has co-owners and no Team (owner, 21 Nov): every Team change is refused there, with the
// one next step. Mac Crews and their online copies keep the Team.
const crewServerNoTeam = "A project on the server has co-owners instead of a Team. Add people under Access › Co-owners."

func refuseServerCrewTeam(w http.ResponseWriter, project string) bool {
	if !crewLivesOnServer(project) {
		return false
	}
	log.Printf("[CREW_TEAM] project=%s event=refused reason=server_crew", project)
	externalError(w, http.StatusConflict, "server_crew", crewServerNoTeam)
	return true
}

// deleteCrewTeamRecord: the owner's Mac deleted this Crew, so its Team goes too, synced chats included (owner,
// 24 Nov). Only the Crew's own owner may do it; a missing Team is already gone.
func deleteCrewTeamRecord(w http.ResponseWriter, caller, project, owner string) {
	dir, err := crewTeamDir(project)
	if err != nil {
		externalError(w, 400, "team_invalid", "Choose a valid team.")
		return
	}
	mu := crewTeamRecordMutex(dir)
	mu.Lock()
	t, err := readCrewTeam(project)
	if os.IsNotExist(err) {
		mu.Unlock()
		externalJSON(w, map[string]any{"deleted": false})
		return
	}
	if err != nil || caller != owner || t.OwnerID != caller {
		mu.Unlock()
		log.Printf("[CREW_TEAM] project=%s actor=%s event=delete_refused", project, logUsernameForUserID(caller))
		externalError(w, 403, "team_forbidden", "Only this project's owner can delete its Team.")
		return
	}
	err = os.RemoveAll(dir)
	evictCrewTeamParsed(filepath.Join(dir, "team.json"))
	mu.Unlock()
	if err != nil {
		externalError(w, 500, "team_delete_failed", "The Team could not be deleted now. Try again in a minute.")
		return
	}
	log.Printf("[CREW_TEAM] project=%s actor=%s event=deleted reason=crew_deleted agents=%d people=%d", project, logUsernameForUserID(caller), len(t.Agents), len(t.People))
	publishCrewPanelChanged(project)
	externalJSON(w, map[string]any{"deleted": true})
}

const crewTeamCallerHeader = "X-Crew-Team-Caller"

type crewTeamCallerKey struct{}
type crewTeamPrefetchedKey struct{}

func withCrewTeamCaller(ctx context.Context, caller string) context.Context {
	if caller == "" {
		return ctx
	}
	return context.WithValue(ctx, crewTeamCallerKey{}, caller)
}

func crewTeamCallerFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	caller, _ := ctx.Value(crewTeamCallerKey{}).(string)
	return caller
}

func withCrewTeamPrefetched(ctx context.Context, team crewTeam) context.Context {
	return context.WithValue(ctx, crewTeamPrefetchedKey{}, team)
}

func crewTeamPrefetchedFromContext(ctx context.Context, project string) (crewTeam, bool) {
	if ctx == nil || project == "" {
		return crewTeam{}, false
	}
	team, ok := ctx.Value(crewTeamPrefetchedKey{}).(crewTeam)
	if !ok || team.ProjectID != project {
		return crewTeam{}, false
	}
	return team, true
}

func sanitizeCrewTeamCallerLabel(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var b strings.Builder
	for i := 0; i < len(raw) && b.Len() < 32; i++ {
		c := raw[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			b.WriteByte(c)
		} else if c >= 'A' && c <= 'Z' {
			b.WriteByte(c + ('a' - 'A'))
		}
	}
	return b.String()
}

func classifyCrewTeamGetCaller(r *http.Request) string {
	if r == nil {
		return "unknown"
	}
	if label := sanitizeCrewTeamCallerLabel(r.Header.Get(crewTeamCallerHeader)); label != "" {
		return label
	}
	if r.RemoteAddr == "" && r.Host == "team-server-copy.invalid" {
		return "in_process"
	}
	ua := r.Header.Get("User-Agent")
	switch {
	case strings.HasPrefix(ua, "Go-http-client/"):
		return "go_client_legacy"
	case strings.Contains(ua, "Mozilla/"):
		return "browser"
	case ua == "":
		return "internal"
	default:
		return "other"
	}
}

const crewTeamGetLogWindow = time.Minute

var crewTeamGetStats = struct {
	mu      sync.Mutex
	since   time.Time
	total   int
	callers map[string]int
}{}

// noteCrewTeamGetRequest aggregates GET /api/crew-teams/{project} counts by
// caller and logs one summary line per minute when traffic occurs (#6917).
func noteCrewTeamGetRequest(r *http.Request) {
	caller := classifyCrewTeamGetCaller(r)
	now := time.Now()
	crewTeamGetStats.mu.Lock()
	if crewTeamGetStats.since.IsZero() {
		crewTeamGetStats.since = now
	}
	if crewTeamGetStats.callers == nil {
		crewTeamGetStats.callers = map[string]int{}
	}
	crewTeamGetStats.total++
	crewTeamGetStats.callers[caller]++
	if now.Sub(crewTeamGetStats.since) < crewTeamGetLogWindow {
		crewTeamGetStats.mu.Unlock()
		return
	}
	total := crewTeamGetStats.total
	elapsed := now.Sub(crewTeamGetStats.since).Round(time.Second)
	snapshot := crewTeamGetStats.callers
	crewTeamGetStats.total = 0
	crewTeamGetStats.callers = map[string]int{}
	crewTeamGetStats.since = now
	crewTeamGetStats.mu.Unlock()

	names := make([]string, 0, len(snapshot))
	for k := range snapshot {
		names = append(names, k)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, k := range names {
		parts = append(parts, fmt.Sprintf("%s=%d", k, snapshot[k]))
	}
	log.Printf("[CREW_TEAM] event=get window=%s total=%d callers=%s", elapsed, total, strings.Join(parts, ","))
}
