package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// Conversation is deliberately the portable history/native descriptor, not a
// ProductConversationRecord: account IDs, runtime handles and grants stay home.
type crewAgentForkPayload struct {
	Conversation *crewHandoffConversation `json:"conversation"`
	NativeFiles  map[string]chunkedFile   `json:"native_files,omitempty"`
}

func readCrewAgentFork(project, id string) (crewAgentFork, error) {
	var offer crewAgentFork
	dir, err := crewAgentForkDirectory(project, id)
	if err != nil {
		return offer, err
	}
	raw, err := os.ReadFile(filepath.Join(dir, "fork.json"))
	if err != nil {
		return offer, err
	}
	if err = json.Unmarshal(raw, &offer); err != nil {
		return offer, err
	}
	if offer.Project != project || offer.ID != id {
		return offer, fmt.Errorf("agent fork record is unavailable")
	}
	return offer, nil
}

// Staging bytes never travel through the Team's shared-folder namespace. Each
// fork has its own chunk store, removable together with the private chat.
func crewAgentForkChunkStore(offer crewAgentFork) (string, error) {
	dir, err := crewAgentForkDirectory(offer.Project, offer.ID)
	if err != nil {
		return "", err
	}
	store := filepath.Join(dir, "chunks")
	return store, os.MkdirAll(store, 0700)
}

func validateCrewAgentForkPayload(payload crewAgentForkPayload) error {
	if err := validateCrewHandoffConversation(payload.Conversation); err != nil {
		return err
	}
	if payload.Conversation.Native == nil {
		if len(payload.NativeFiles) != 0 {
			return fmt.Errorf("native files need their session descriptor")
		}
		return nil
	}
	if err := payload.Conversation.Native.Validate(); err != nil {
		return err
	}
	return crewNativeFilesMatch(payload.Conversation.Native, payload.NativeFiles)
}

// Caller holds the Team record lock across admission and commit. Metadata is
// published as ready only after every chunk and assembled native file checks.
func stageCrewAgentFork(team crewTeam, offer crewAgentFork, person string, payload crewAgentForkPayload, now time.Time) error {
	if person != offer.Sender {
		return fmt.Errorf("only the maker can upload this agent")
	}
	if err := offer.admit(team, person, false, now); err != nil {
		return err
	}
	if err := validateCrewAgentForkPayload(payload); err != nil {
		return err
	}
	dir, err := crewAgentForkDirectory(offer.Project, offer.ID)
	if err != nil {
		return err
	}
	if payload.Conversation.Native != nil {
		store, err := crewAgentForkChunkStore(offer)
		if err != nil {
			return err
		}
		stage := filepath.Join(dir, "native")
		if err = os.MkdirAll(stage, 0700); err != nil {
			return err
		}
		if err = crewNativeAssembleInto(stage, payload.NativeFiles, func(c transferChunk) ([]byte, error) { return readChunk(store, c) }); err != nil {
			return err
		}
		bundle := *payload.Conversation.Native
		bundle.Root = stage
		if err = bundle.ValidateFiles(); err != nil {
			return err
		}
	}
	if err = fsutil.WriteJSONAtomic(filepath.Join(dir, "conversation.json"), payload, 0600); err != nil {
		return err
	}
	offer.Ready = true
	return saveCrewAgentFork(offer)
}

func downloadCrewAgentFork(team crewTeam, offer crewAgentFork, person string, now time.Time) (crewAgentForkPayload, error) {
	var payload crewAgentForkPayload
	if err := offer.admit(team, person, true, now); err != nil {
		return payload, err
	}
	dir, err := crewAgentForkDirectory(offer.Project, offer.ID)
	if err != nil {
		return payload, err
	}
	raw, err := os.ReadFile(filepath.Join(dir, "conversation.json"))
	if err != nil {
		return payload, err
	}
	if len(raw) > crewHandoffHistoryLimit {
		return payload, fmt.Errorf("the staged conversation is too large")
	}
	if err = json.Unmarshal(raw, &payload); err != nil {
		return payload, err
	}
	return payload, validateCrewAgentForkPayload(payload)
}

// openCrewAgentForkDownload admits the recipient and opens the staged conversation.json for direct streaming
// without loading or re-encoding the whole conversation in RAM (#4890).
func openCrewAgentForkDownload(team crewTeam, offer crewAgentFork, person string, now time.Time) (*os.File, error) {
	if err := offer.admit(team, person, true, now); err != nil {
		return nil, err
	}
	dir, err := crewAgentForkDirectory(offer.Project, offer.ID)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(filepath.Join(dir, "conversation.json"))
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > crewHandoffHistoryLimit {
		f.Close()
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("the staged conversation is too large")
	}
	return f, nil
}

// readCrewAgentForkNativeFiles reads only the native_files manifest from conversation.json so /chunks batches
// don't unmarshal the whole conversation history on every batch (#4890).
func readCrewAgentForkNativeFiles(team crewTeam, offer crewAgentFork, person string, now time.Time) (map[string]chunkedFile, error) {
	f, err := openCrewAgentForkDownload(team, offer, person, now)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var meta struct {
		NativeFiles map[string]chunkedFile `json:"native_files,omitempty"`
	}
	if err := json.NewDecoder(f).Decode(&meta); err != nil {
		return nil, err
	}
	return meta.NativeFiles, nil
}

func cancelCrewAgentFork(team crewTeam, offer crewAgentFork, person string, now time.Time) error {
	if err := offer.admit(team, person, false, now); err != nil {
		return err
	}
	if err := removeCrewAgentFork(offer); err != nil {
		return err
	}
	event := "declined"
	if person == offer.Sender {
		event = "cancelled"
	}
	log.Printf("[AGENT_FORK] project=%s fork=%s actor=%s event=%s", offer.Project, offer.ID, person, event)
	return nil
}

// Used by every pending-fork surface. Expiry cleanup also runs on the
// server maintenance tick, so unattended private uploads do not live forever.
func listCrewAgentForks(project, person string, now time.Time) ([]crewAgentFork, error) {
	team, err := readCrewTeam(project)
	if err != nil {
		return []crewAgentFork{}, err
	}
	return listCrewAgentForksOf(team, person, now)
}

// listCrewAgentForksOf lists with a Team record the caller already read (the Team monitor, #8148), so a poll with no
// pending copies costs one folder read and no second Team read.
func listCrewAgentForksOf(team crewTeam, person string, now time.Time) ([]crewAgentFork, error) {
	out := []crewAgentFork{}
	project := team.ProjectID
	dir, err := crewTeamDir(project)
	if err != nil {
		return out, err
	}
	entries, err := os.ReadDir(filepath.Join(dir, "agent-forks"))
	if os.IsNotExist(err) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		offer, err := readCrewAgentFork(project, entry.Name())
		if err != nil {
			return out, err
		}
		if !now.Before(offer.Expires) {
			if err = removeCrewAgentFork(offer); err != nil {
				return out, err
			}
			continue
		}
		if offer.Ready && offer.admit(team, person, false, now) == nil {
			out = append(out, offer)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out, nil
}

// supersedePendingSelfForks removes older pending self-forks of the same source agent for the same recipient
// so a retried Fork to my Mac doesn't leave a stale failed attempt behind in Agent copies (#6009).
// Caller holds the Team record lock.
func supersedePendingSelfForks(project, recipient, sourceAgentID, keepForkID string) int {
	if project == "" || recipient == "" || sourceAgentID == "" {
		return 0
	}
	dir, err := crewTeamDir(project)
	if err != nil {
		return 0
	}
	entries, err := os.ReadDir(filepath.Join(dir, "agent-forks"))
	if err != nil {
		return 0
	}
	removed := 0
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == keepForkID {
			continue
		}
		offer, err := readCrewAgentFork(project, entry.Name())
		if err != nil {
			continue
		}
		if !offer.SelfFork || offer.Recipient != recipient || offer.Agent.ID != sourceAgentID {
			continue
		}
		if err := removeCrewAgentFork(offer); err != nil {
			continue
		}
		removed++
		log.Printf("[AGENT_FORK] project=%s fork=%s replaced_by=%s source=%s recipient=%s event=superseded", project, offer.ID, keepForkID, sourceAgentID, recipient)
	}
	return removed
}

// Maintenance has no viewing identity; this scans only fork metadata in
// private Team state. It never reads or logs the staged conversation itself.
func expireCrewAgentForks(ctx context.Context, project string, now time.Time) error {
	dir, err := crewTeamDir(project)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(filepath.Join(dir, "agent-forks"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err = ctx.Err(); err != nil {
			return err
		}
		if !entry.IsDir() {
			continue
		}
		offer, err := readCrewAgentFork(project, entry.Name())
		if err != nil {
			return err
		}
		if !now.Before(offer.Expires) {
			if err = removeCrewAgentFork(offer); err != nil {
				return err
			}
			log.Printf("[AGENT_FORK] project=%s fork=%s event=expired reason=seven_days", project, offer.ID)
		}
	}
	return nil
}

// Include Team-off Crews too: turning a Team off must not retain an upload.
func expireAllCrewAgentForks(ctx context.Context, now time.Time) {
	root, err := crewroot.StateRoot()
	if err != nil {
		return
	}
	entries, err := os.ReadDir(filepath.Join(root, "team-folders"))
	if err != nil {
		return
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			return
		}
		if !entry.IsDir() {
			continue
		}
		dir, err := crewTeamDir(entry.Name())
		if err != nil {
			continue
		}
		mu := crewTeamRecordMutex(dir)
		mu.Lock()
		_ = expireCrewAgentForks(ctx, entry.Name(), now)
		mu.Unlock()
	}
}

// pendingCrewAgentForkCopyIDs returns CopyAgentIDs reserved by non-expired pending fork offers
// so Mac tab refreshes running mid-download never prune an in-flight fork copy (#5904).
// Caller holds the Team record lock.
func pendingCrewAgentForkCopyIDs(project string, now time.Time) map[string]bool {
	dir, err := crewTeamDir(project)
	if err != nil {
		return nil
	}
	entries, err := os.ReadDir(filepath.Join(dir, "agent-forks"))
	if err != nil {
		return nil
	}
	reserved := map[string]bool{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		offer, err := readCrewAgentFork(project, entry.Name())
		if err != nil || !now.Before(offer.Expires) || offer.CopyAgentID == "" {
			continue
		}
		reserved[offer.CopyAgentID] = true
	}
	return reserved
}

// The named recipient starts acceptance by reserving the copy's identity as
// Only me, before creating a local/server chat can trigger normal discovery.
// Caller holds the Team record lock. Repeated acceptance addresses the same
// copy; it never allocates another agent or changes the maker's row.
// place is where the copy runs (mac or server); a copy saved without one failed the Team check.
func prepareCrewAgentForkCopy(team crewTeam, offer crewAgentFork, person, place string, now time.Time) (crewTeamRegisteredAgent, error) {
	if err := offer.admit(team, person, true, now); err != nil {
		return crewTeamRegisteredAgent{}, err
	}
	key := crewAgentForkChatKey(offer)
	copy := crewTeamRegisteredAgent{ID: offer.CopyAgentID, OwnerID: person, Tab: "fork-" + offer.ID,
		ChatKey: key, Name: offer.Agent.Name + " (fork)", Place: place, InTeam: false,
		ForkedFromAgentID: offer.Agent.ID, ForkedFromOwnerID: offer.Sender, ForkedFromName: offer.Agent.Name}
	if existing, ok := team.Agents[copy.ID]; ok {
		if !crewAgentForkCopyMatches(offer, person, existing) {
			return crewTeamRegisteredAgent{}, fmt.Errorf("this fork's private copy identity changed")
		}
		return existing, nil
	}
	for _, existing := range team.Agents {
		if existing.OwnerID == person && (existing.ChatKey == key || existing.Tab == copy.Tab) {
			return crewTeamRegisteredAgent{}, fmt.Errorf("this fork's chat is already bound to another agent")
		}
	}
	if team.Agents == nil {
		team.Agents = map[string]crewTeamRegisteredAgent{}
	}
	team.Agents[copy.ID] = copy
	dir, err := crewTeamDir(team.ProjectID)
	if err != nil {
		return crewTeamRegisteredAgent{}, err
	}
	if err = writeCrewTeamFileAtomic(dir, team); err != nil {
		return crewTeamRegisteredAgent{}, err
	}
	return copy, nil
}
