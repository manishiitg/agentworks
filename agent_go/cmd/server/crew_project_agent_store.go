package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
)

// The project owns the binding. Keep the original registry address solely to
// locate the existing conversation; a recycled tab must never inherit access.
type projectAgentBinding struct {
	StorageUser string
	Session     string
	Title       string
}

func readProjectAgents(project string) (map[string]projectAgentBinding, error) {
	dir, err := crewTeamDir(project)
	if err != nil {
		return nil, err
	}
	rows := map[string]projectAgentBinding{}
	data, err := os.ReadFile(filepath.Join(dir, "project-agents.json"))
	if os.IsNotExist(err) {
		return rows, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(data, &rows); err != nil || rows == nil {
		return nil, fmt.Errorf("cannot read project agents")
	}
	return rows, nil
}

func (api *StreamingAPI) saveProjectAgent(ctx context.Context, project, person string, record ProductConversationRecord) error {
	dir, err := crewTeamDir(project)
	if err != nil {
		return err
	}
	mu := crewTeamRecordMutex(dir)
	mu.Lock()
	defer mu.Unlock()
	rows, err := readProjectAgents(project)
	if err != nil {
		return err
	}
	key := record.ConversationKey
	if _, exists := rows[key]; exists {
		return fmt.Errorf("already shared")
	}
	if !crewServerProjectBuilder(project, person) || record.SessionID == "" || !strings.HasPrefix(key, project+codeChatSideMarker) {
		return errCrewTeamAgentNotYours
	}
	owner := ownerOfCrewProjectID(project)
	if !crewServerProjectBuilder(project, owner) {
		return errCrewTeamAgentNotYours
	}
	store := defaultProductConversationRegistryStore()
	source, identity, found, err := store.lookupEntryWithIdentity(ctx, person, crewProfileID, key)
	if err != nil || !found || source.SessionID != record.SessionID {
		return errCrewTeamAgentNotYours
	}
	// A co-owner's tab is anchored under the project's storage owner, just
	// like Main. This is the same session, not a fork. No personal connection,
	// worker ancestry or provider preferences are carried into the project.
	path := productConversationRegistryPath(owner)
	lock := productConversationRegistryMutex(path)
	lock.Lock()
	defer lock.Unlock()
	doc, err := store.loadDocument(ctx, path)
	if err != nil {
		return err
	}
	entry := productConversationRegistryEntryKey(crewProfileID, key)
	if current, exists := doc.Entries[entry]; exists && current.SessionID != record.SessionID {
		return fmt.Errorf("project tab already in use")
	}
	if doc.Agents == nil {
		doc.Agents = map[string]ProductAgentIdentity{}
	}
	source.EnabledServers = nil
	source.ConnectionID = ""
	source.WorkflowContextPaths = nil
	doc.Entries[entry] = source
	doc.Agents[entry] = ProductAgentIdentity{Name: record.Title, Purpose: identity.Purpose, Instructions: identity.Instructions, Examples: identity.Examples}
	rows[key] = projectAgentBinding{owner, record.SessionID, record.Title}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err = fsutil.WriteJSONAtomic(filepath.Join(dir, "project-agents.json"), rows, 0600); err != nil {
		return err
	}
	if err = store.writeDocument(ctx, path, doc); err != nil {
		delete(rows, key)
		if rollback := fsutil.WriteJSONAtomic(filepath.Join(dir, "project-agents.json"), rows, 0600); rollback != nil {
			return rollback
		}
		return err
	}
	if owner != person && api.eventStore != nil {
		if err = api.eventStore.ReassignDurableChatOwner(record.SessionID, owner); err != nil {
			return err
		}
		api.eventStore.SetSessionOwner(record.SessionID, owner)
	}
	return nil
}

func projectAgentSession(key, session string) (bool, error) {
	if IsLocalMode() || session == "" || !strings.Contains(key, codeChatSideMarker) {
		return false, nil
	}
	rows, err := readProjectAgents(crewResourceProjectID(key))
	if err != nil {
		return false, err
	}
	return rows[key].Session == session, nil
}

func projectAgentReviewKey(record ProductConversationRecord, people []string, out projectAgentReview) string {
	out.ReviewKey = ""
	data, _ := json.Marshal([]any{record.ConversationKey, record.SessionID, people, out})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func projectAgentForViewer(ctx context.Context, project, person, key string) (projectAgentBinding, bool) {
	if !slices.Contains(projectAgentAudience(project), person) {
		return projectAgentBinding{}, false
	}
	rows, err := readProjectAgents(project)
	a, ok := rows[key]
	if err != nil || !ok {
		return projectAgentBinding{}, false
	}
	return a, projectAgentBindingCurrent(ctx, project, key, a)
}

func projectAgentBindingCurrent(ctx context.Context, project, key string, a projectAgentBinding) bool {
	if a.Session == "" || !strings.HasPrefix(key, project+codeChatSideMarker) {
		return false
	}
	rec, _, found, err := defaultProductConversationRegistryStore().lookupEntryWithIdentity(ctx, a.StorageUser, crewProfileID, key)
	return err == nil && found && rec.SessionID == a.Session && canonicalCrewWorkspaceRoot(rec.WorkspacePath) == canonicalCrewWorkspaceRoot(crewProjectRootByID(project))
}
