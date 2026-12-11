package server

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

type crewTeamRequestScopeKey struct{}

// crewTeamRequestScope carries immutable, request-scoped live reads shared
// across the sub-steps of ONE crewTeamMonitorFor or crewTeamTabFor request
// (#7142). It lives only on that request's context, is never stored globally,
// is never reused across requests, and is never shared between viewers.
type crewTeamRequestScope struct {
	viewer string

	snapOnce sync.Once
	snap     agentMessageStore
	snapErr  error

	termLookup *crewTeamTerminalLookup

	reqStateOnce sync.Once
	reqStateIdx  *crewAgentRequestStateIndex

	convIndexOnce sync.Once
	bridgeConvs   map[string][]int // stamp.Project -> distinct conversation indices
	teamReqConvs  map[string][]int // dest.ID -> conversation indices with agentTeamEndpoint(dest)
	crewWaitConvs map[string][]int // project -> conversation indices with both internal crew endpoints in project

	terminalPreloads atomic.Int64
	snapshotReads    atomic.Int64
	activityReads    atomic.Int64
	defaultKeyReads  atomic.Int64
	registryDocReads atomic.Int64

	mu               sync.Mutex
	registryDocs     map[string]*crewTeamScopedRegistryDoc
	ownerDefaultKeys map[string]*crewTeamScopedString
}

type crewTeamScopedRegistryDoc struct {
	once sync.Once
	doc  productConversationRegistryDocument
	err  error
}

type crewTeamScopedString struct {
	once sync.Once
	val  string
}

func newCrewTeamRequestScope(viewer string) *crewTeamRequestScope {
	s := &crewTeamRequestScope{viewer: viewer}
	s.termLookup = &crewTeamTerminalLookup{
		mu:           new(sync.RWMutex),
		readSnapshot: s.snapshot,
	}
	return s
}

func withCrewTeamRequestScope(ctx context.Context, s *crewTeamRequestScope) context.Context {
	if s == nil {
		return ctx
	}
	return context.WithValue(ctx, crewTeamRequestScopeKey{}, s)
}

// crewTeamRequestScopeFrom returns the active request scope only when it
// belongs to this viewer (or when viewer is empty for viewer-independent
// committed-snapshot lookups). Never shares state across viewers.
func crewTeamRequestScopeFrom(ctx context.Context, viewer string) *crewTeamRequestScope {
	if ctx == nil {
		return nil
	}
	s, _ := ctx.Value(crewTeamRequestScopeKey{}).(*crewTeamRequestScope)
	if s == nil {
		return nil
	}
	if viewer != "" && s.viewer != viewer {
		return nil
	}
	return s
}

func (s *crewTeamRequestScope) snapshot(ctx context.Context) (agentMessageStore, error) {
	s.snapOnce.Do(func() {
		s.snapshotReads.Add(1)
		s.snap, s.snapErr = readAgentMessageSnapshot(ctx)
	})
	return s.snap, s.snapErr
}

// readAgentMessageSnapshotScoped returns the request's single live snapshot
// when running inside crewTeamMonitorFor/crewTeamTabFor, or reads directly.
func readAgentMessageSnapshotScoped(ctx context.Context) (agentMessageStore, error) {
	if scope := crewTeamRequestScopeFrom(ctx, ""); scope != nil {
		return scope.snapshot(ctx)
	}
	return readAgentMessageSnapshot(ctx)
}

// preloadTerminals collects all candidate terminal rows across the admitted
// Teams of this request and runs one batched OAuth/PAT/directory preload before
// per-Team goroutines start.
func (s *crewTeamRequestScope) preloadTerminals(ctx context.Context, teams []crewTeam) {
	var all []crewTeamRegisteredAgent
	for _, t := range teams {
		for _, a := range t.Agents {
			if a.Kind == "terminal" && a.Terminal != nil && a.Terminal.NamedAgentID != "" {
				all = append(all, a)
			}
		}
	}
	if len(all) == 0 {
		return
	}
	s.terminalPreloads.Add(1)
	s.termLookup.preloadForTerminals(ctx, all)
}

func (s *crewTeamRequestScope) ensureConvIndexes(ctx context.Context) {
	s.convIndexOnce.Do(func() {
		store, err := s.snapshot(ctx)
		if err != nil {
			return
		}
		bridge := map[string][]int{}
		teamReq := map[string][]int{}
		crewWait := map[string][]int{}
		for ci := range store.Conversations {
			c := &store.Conversations[ci]
			if len(c.Messages) > 0 && agentTeamEndpoint(c.Endpoints[1]) && c.Endpoints[1].ID != "" {
				teamReq[c.Endpoints[1].ID] = append(teamReq[c.Endpoints[1].ID], ci)
			}
			e0, e1 := &c.Endpoints[0], &c.Endpoints[1]
			if e0.Kind == triggerCallerCrew && e1.Kind == triggerCallerCrew &&
				!e0.External && !e1.External &&
				e0.NamedAgentID == "" && e1.NamedAgentID == "" &&
				e0.ID != "" && e0.ID == e1.ID {
				crewWait[e0.ID] = append(crewWait[e0.ID], ci)
			}
			var seenSingle string
			var seenMulti map[string]struct{}
			for mi := range c.Messages {
				m := &c.Messages[mi]
				if m.MessageType == "notification" {
					continue
				}
				stamp := m.TeamActivity
				if stamp == nil || stamp.Project == "" || m.From < 0 || m.From > 1 || m.Kind != "" || m.SenderNonOwnerTurn || m.SenderWebsiteSession != "" {
					continue
				}
				p := stamp.Project
				if seenSingle == "" {
					seenSingle = p
					bridge[p] = append(bridge[p], ci)
				} else if seenSingle != p {
					if seenMulti == nil {
						seenMulti = map[string]struct{}{seenSingle: {}}
					}
					if _, dup := seenMulti[p]; !dup {
						seenMulti[p] = struct{}{}
						bridge[p] = append(bridge[p], ci)
					}
				}
			}
		}
		s.bridgeConvs = bridge
		s.teamReqConvs = teamReq
		s.crewWaitConvs = crewWait
	})
}

func (s *crewTeamRequestScope) matchesStore(store agentMessageStore) bool {
	if s == nil {
		return false
	}
	snap, err := s.snapshot(context.Background())
	if err != nil || len(snap.Conversations) != len(store.Conversations) {
		return false
	}
	if len(snap.Conversations) == 0 {
		return true
	}
	return &snap.Conversations[0] == &store.Conversations[0]
}

func (s *crewTeamRequestScope) bridgeConversationIndices(ctx context.Context, project string) ([]int, bool) {
	s.ensureConvIndexes(ctx)
	if s.bridgeConvs == nil {
		return nil, false
	}
	return s.bridgeConvs[project], true
}

func (s *crewTeamRequestScope) teamRequestConversationIndices(ctx context.Context, project string) ([]int, bool) {
	s.ensureConvIndexes(ctx)
	if s.teamReqConvs == nil {
		return nil, false
	}
	return s.teamReqConvs[project], true
}

func (s *crewTeamRequestScope) crewWaitConversationIndices(ctx context.Context, project string) ([]int, bool) {
	s.ensureConvIndexes(ctx)
	if s.crewWaitConvs == nil {
		return nil, false
	}
	return s.crewWaitConvs[project], true
}

type crewAgentRequestStateKey struct {
	userID string
	key    string
}

// crewAgentRequestStateIndex summarizes open request states across one
// request's committed snapshot in a single pass so crewAgentRequestState runs
// in O(1) per agent instead of O(N_agents * N_messages) (#7142).
type crewAgentRequestStateIndex struct {
	byTeamAgent map[crewAgentRequestStateKey]string
	byChatKey   map[crewAgentRequestStateKey]string
	byNamed     map[crewAgentRequestStateKey]string
}

func crewAgentRequestStateMerge(cur, next string) string {
	if cur == "needs_you" || next == "needs_you" {
		return "needs_you"
	}
	if cur == "blocked" || next == "blocked" {
		return "blocked"
	}
	if cur == "stalled" || next == "stalled" {
		return "stalled"
	}
	return ""
}

func buildCrewAgentRequestStateIndex(store agentMessageStore, now time.Time) *crewAgentRequestStateIndex {
	idx := &crewAgentRequestStateIndex{
		byTeamAgent: map[crewAgentRequestStateKey]string{},
		byChatKey:   map[crewAgentRequestStateKey]string{},
		byNamed:     map[crewAgentRequestStateKey]string{},
	}
	for _, c := range store.Conversations {
		for _, task := range c.Messages {
			if task.MessageType != "request" || task.Kind != "" || task.From < 0 || task.From > 1 {
				continue
			}
			state, _ := agentTaskState(c, task, now)
			if state != "needs_you" && state != "blocked" && state != "stalled" {
				continue
			}
			dest := c.Endpoints[1-task.From]
			kAgent := crewAgentRequestStateKey{userID: dest.UserID, key: dest.TeamAgentID}
			idx.byTeamAgent[kAgent] = crewAgentRequestStateMerge(idx.byTeamAgent[kAgent], state)
			if dest.ChatKey != "" {
				kChat := crewAgentRequestStateKey{userID: dest.UserID, key: dest.ChatKey}
				idx.byChatKey[kChat] = crewAgentRequestStateMerge(idx.byChatKey[kChat], state)
			}
			kNamed := crewAgentRequestStateKey{userID: dest.UserID, key: dest.NamedAgentID}
			idx.byNamed[kNamed] = crewAgentRequestStateMerge(idx.byNamed[kNamed], state)
		}
	}
	return idx
}

func (idx *crewAgentRequestStateIndex) stateFor(row crewTeamRegisteredAgent) string {
	if idx == nil {
		return ""
	}
	res := idx.byTeamAgent[crewAgentRequestStateKey{userID: row.OwnerID, key: row.ID}]
	if res == "needs_you" {
		return res
	}
	if row.ChatKey != "" {
		res = crewAgentRequestStateMerge(res, idx.byChatKey[crewAgentRequestStateKey{userID: row.OwnerID, key: row.ChatKey}])
		if res == "needs_you" {
			return res
		}
	}
	if row.Terminal != nil {
		res = crewAgentRequestStateMerge(res, idx.byNamed[crewAgentRequestStateKey{userID: row.OwnerID, key: row.Terminal.NamedAgentID}])
	}
	return res
}

func (s *crewTeamRequestScope) requestStateFor(ctx context.Context, row crewTeamRegisteredAgent) string {
	s.reqStateOnce.Do(func() {
		store, err := s.snapshot(ctx)
		if err != nil {
			return
		}
		s.reqStateIdx = buildCrewAgentRequestStateIndex(store, time.Now())
	})
	return s.reqStateIdx.stateFor(row)
}

// registryDoc reads one user's product conversation registry at most once
// within this single request (#7142). The returned document is read-only and
// never retained after the request finishes.
func (s *crewTeamRequestScope) registryDoc(ctx context.Context, userID string) (productConversationRegistryDocument, error) {
	s.mu.Lock()
	if s.registryDocs == nil {
		s.registryDocs = map[string]*crewTeamScopedRegistryDoc{}
	}
	cell, ok := s.registryDocs[userID]
	if !ok {
		cell = &crewTeamScopedRegistryDoc{}
		s.registryDocs[userID] = cell
	}
	s.mu.Unlock()
	cell.once.Do(func() {
		s.registryDocReads.Add(1)
		path := productConversationRegistryPath(userID)
		mu := productConversationRegistryMutex(path)
		mu.RLock()
		cell.doc, cell.err = defaultProductConversationRegistryStore().sharedDocument(ctx, path)
		mu.RUnlock()
	})
	return cell.doc, cell.err
}

// readCrewConversationRegistryDocScoped returns the request-scoped registry
// document for userID when inside a crewTeamRequestScope, or reads directly.
func readCrewConversationRegistryDocScoped(ctx context.Context, userID string) (productConversationRegistryDocument, error) {
	if scope := crewTeamRequestScopeFrom(ctx, ""); scope != nil {
		return scope.registryDoc(ctx, userID)
	}
	path := productConversationRegistryPath(userID)
	mu := productConversationRegistryMutex(path)
	mu.RLock()
	doc, err := defaultProductConversationRegistryStore().directoryReadDocument(ctx, path)
	mu.RUnlock()
	return doc, err
}

// ownerDefaultKey resolves a project's verified default agent key at most once
// within this single request (#7142).
func (s *crewTeamRequestScope) ownerDefaultKey(ctx context.Context, project string) string {
	s.mu.Lock()
	if s.ownerDefaultKeys == nil {
		s.ownerDefaultKeys = map[string]*crewTeamScopedString{}
	}
	cell, ok := s.ownerDefaultKeys[project]
	if !ok {
		cell = &crewTeamScopedString{}
		s.ownerDefaultKeys[project] = cell
	}
	s.mu.Unlock()
	cell.once.Do(func() {
		s.defaultKeyReads.Add(1)
		cell.val = resolveCrewOwnerDefaultAgentKey(ctx, project)
	})
	return cell.val
}
