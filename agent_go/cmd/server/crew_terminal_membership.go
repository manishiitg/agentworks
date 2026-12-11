package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// Serializes native join/leave only, so two simultaneous joins cannot bind one
// private native context to different Crews. The existing registry is the store.
var crewTerminalJoinMu sync.Mutex

// terminalCrewFullScans counts full team-folders directory scans performed by
// terminalCrewMemberships (used for observability and tests, #7140).
var terminalCrewFullScans atomic.Int64

// errTerminalDuplicateMembership is returned whenever a named terminal agent
// is listed in more than one Team's team.json. Both full-scan and hinted lookup
// paths must return this identical refusal (#7140).
var errTerminalDuplicateMembership = errors.New("This native agent is listed in more than one project; leave the extra project first.")

// terminalCrewDupWatch tracks ONLY which named terminal IDs appear in more than
// one team.json for the current (stateRoot, crewTeamWriteGen, team-folders dir
// stat) snapshot. It is deny-only (never grants access, never returns a Team,
// and never skips live team.json verification): it only ensures a hinted lookup
// falls back to the full scan whenever any duplicate membership exists (#7140).
var terminalCrewDupWatch struct {
	mu         sync.Mutex
	ready      bool
	stateRoot  string
	writeGen   uint64
	dirExists  bool
	dirModNano int64
	dirSize    int64
	duplicates map[string]bool
}

func terminalCrewHasDuplicate(ctx context.Context, named string) (bool, map[string]string, int, error) {
	root, err := crewroot.StateRoot()
	if err != nil {
		return false, nil, 0, err
	}
	gen := crewTeamWriteGen.Load()
	var dirExists bool
	var dirModNano, dirSize int64
	if info, statErr := os.Stat(filepath.Join(root, "team-folders")); statErr == nil {
		dirExists = true
		dirModNano = info.ModTime().UnixNano()
		dirSize = info.Size()
	} else if !os.IsNotExist(statErr) {
		return false, nil, 0, statErr
	}

	terminalCrewDupWatch.mu.Lock()
	if terminalCrewDupWatch.ready &&
		terminalCrewDupWatch.stateRoot == root &&
		terminalCrewDupWatch.writeGen == gen &&
		terminalCrewDupWatch.dirExists == dirExists &&
		terminalCrewDupWatch.dirModNano == dirModNano &&
		terminalCrewDupWatch.dirSize == dirSize {
		dup := terminalCrewDupWatch.duplicates[named]
		terminalCrewDupWatch.mu.Unlock()
		return dup, nil, 0, nil
	}
	terminalCrewDupWatch.mu.Unlock()

	joined, scans, err := terminalCrewMembershipsCtxWithCount(ctx)
	if err != nil {
		return false, nil, scans, err
	}
	dups := map[string]bool{}
	for id, project := range joined {
		if project == "" {
			dups[id] = true
		}
	}
	terminalCrewDupWatch.mu.Lock()
	// Record only if no newer write raced with our scan.
	if crewTeamWriteGen.Load() == gen {
		terminalCrewDupWatch.ready = true
		terminalCrewDupWatch.stateRoot = root
		terminalCrewDupWatch.writeGen = gen
		terminalCrewDupWatch.dirExists = dirExists
		terminalCrewDupWatch.dirModNano = dirModNano
		terminalCrewDupWatch.dirSize = dirSize
		terminalCrewDupWatch.duplicates = dups
	}
	terminalCrewDupWatch.mu.Unlock()
	return dups[named], joined, scans, nil
}

// terminalCrewScanScope is strictly scoped to a single wake scan or mailbox
// query (never persisted or shared across scans/requests). It avoids repeating
// the same full 97-Team directory scan or identical conversation contact check
// for every pending message in one pass (#7140).
type terminalCrewScanScope struct {
	mu             sync.Mutex
	joinedLoaded   bool
	joined         map[string]string
	joinedErr      error
	contactChecked map[string]error
	scans          int
	hintHits       int
	hintMisses     int
	hintStale      int
	admissions     int
	contactDeduped int
}

type terminalCrewScanScopeKey struct{}

func withTerminalCrewScanScope(ctx context.Context) (context.Context, *terminalCrewScanScope) {
	if ctx == nil {
		ctx = context.Background()
	}
	scope := &terminalCrewScanScope{
		contactChecked: map[string]error{},
	}
	return context.WithValue(ctx, terminalCrewScanScopeKey{}, scope), scope
}

func terminalCrewScanScopeFrom(ctx context.Context) *terminalCrewScanScope {
	if ctx == nil {
		return nil
	}
	scope, _ := ctx.Value(terminalCrewScanScopeKey{}).(*terminalCrewScanScope)
	return scope
}

func (s *terminalCrewScanScope) stats() (admissions, scans, hintHits, hintMisses, hintStale, contactDeduped int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.admissions, s.scans, s.hintHits, s.hintMisses, s.hintStale, s.contactDeduped
}

// A request-local index, not a persisted grant or cross-request cache. One
// filesystem scan is shared by all shares/participants in that operation.
func terminalCrewMemberships() (map[string]string, error) {
	terminalCrewFullScans.Add(1)
	root, err := crewroot.StateRoot()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(root, "team-folders"))
	if os.IsNotExist(err) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	joined := map[string]string{}
	var terminalMarker = []byte(`"terminal"`)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		// Header-first live validation: corrupt team.json still fails closed,
		// while Teams with no terminal rows skip decoding Agents completely (#7125, #7141).
		dir, err := crewTeamDir(entry.Name())
		if err != nil {
			return nil, err
		}
		raw, err := os.ReadFile(filepath.Join(dir, "team.json"))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		hdr, _, err := decodeCrewTeamHeaderStream(bytes.NewReader(raw), entry.Name())
		if err != nil {
			return nil, err
		}
		if !bytes.Contains(raw, terminalMarker) {
			crewTeamRecordHeaderOnly.Add(1)
			continue
		}
		var partial struct {
			Agents map[string]struct {
				Kind     string `json:"kind"`
				Terminal *struct {
					NamedAgentID string `json:"named_agent_id"`
				} `json:"terminal"`
			} `json:"agents"`
		}
		if err := json.Unmarshal(raw, &partial); err != nil {
			return nil, err
		}
		for _, row := range partial.Agents {
			if row.Kind != "terminal" || row.Terminal == nil {
				continue
			}
			id := row.Terminal.NamedAgentID
			if _, exists := joined[id]; exists {
				joined[id] = ""
			} else {
				joined[id] = hdr.ProjectID
			}
		}
	}
	return joined, nil
}

func terminalCrewMembershipsCtxWithCount(ctx context.Context) (map[string]string, int, error) {
	scope := terminalCrewScanScopeFrom(ctx)
	if scope == nil {
		joined, err := terminalCrewMemberships()
		return joined, 1, err
	}
	scope.mu.Lock()
	defer scope.mu.Unlock()
	if scope.joinedLoaded {
		return scope.joined, 0, scope.joinedErr
	}
	joined, err := terminalCrewMemberships()
	scope.joined = joined
	scope.joinedErr = err
	scope.joinedLoaded = true
	scope.scans++
	return joined, 1, err
}

func terminalCrewForNamed(named string) (crewTeam, crewTeamRegisteredAgent, bool, error) {
	t, row, found, _, _, err := terminalCrewForNamedWithHint(nil, named, "")
	return t, row, found, err
}

// terminalCrewForNamedWithHint locates named's Team record. hintProject is
// strictly a locator hint, never authority: we always re-read that Team's
// team.json live from disk and verify a matching terminal row (Kind ==
// "terminal" && Terminal != nil && Terminal.NamedAgentID == named). On empty,
// missing, or mismatched hint it falls back to the full scan with reason
// "hint_miss" or "hint_stale". A corrupt team.json at hintProject fails closed
// immediately (#7140).
func terminalCrewForNamedWithHint(ctx context.Context, named, hintProject string) (crewTeam, crewTeamRegisteredAgent, bool, string, int, error) {
	scope := terminalCrewScanScopeFrom(ctx)
	fallbackReason := "hint_miss"
	dupScans := 0
	var freshJoined map[string]string
	if hintProject != "" {
		hasDup, scanned, scans, dupErr := terminalCrewHasDuplicate(ctx, named)
		freshJoined = scanned
		dupScans = scans
		if dupErr != nil {
			return crewTeam{}, crewTeamRegisteredAgent{}, false, "hint_error", scans, dupErr
		}
		if hasDup {
			fallbackReason = "duplicate_membership"
		} else {
			fallbackReason = "hint_stale"
			if _, dirErr := crewTeamDir(hintProject); dirErr == nil {
				t, err := readCrewTeamCtx(ctx, hintProject)
				if err == nil {
					for _, row := range t.Agents {
						if row.Kind == "terminal" && row.Terminal != nil && row.Terminal.NamedAgentID == named {
							if scope != nil {
								scope.mu.Lock()
								scope.hintHits++
								scope.mu.Unlock()
							}
							return t, row, true, "hint_hit", dupScans, nil
						}
					}
				} else if !os.IsNotExist(err) {
					return crewTeam{}, crewTeamRegisteredAgent{}, false, "hint_error", dupScans, err
				}
			}
		}
	}
	if scope != nil {
		scope.mu.Lock()
		switch fallbackReason {
		case "hint_stale":
			scope.hintStale++
		case "hint_miss":
			scope.hintMisses++
		}
		scope.mu.Unlock()
	}
	joined := freshJoined
	totalScans := dupScans
	if joined == nil {
		var scans int
		var err error
		joined, scans, err = terminalCrewMembershipsCtxWithCount(ctx)
		totalScans += scans
		if err != nil {
			return crewTeam{}, crewTeamRegisteredAgent{}, false, fallbackReason, totalScans, err
		}
	}
	project, found := joined[named]
	if !found {
		return crewTeam{}, crewTeamRegisteredAgent{}, false, fallbackReason, totalScans, nil
	}
	if project == "" {
		return crewTeam{}, crewTeamRegisteredAgent{}, false, "duplicate_membership", totalScans, errTerminalDuplicateMembership
	}
	t, err := readCrewTeamCtx(ctx, project)
	if err != nil {
		return crewTeam{}, crewTeamRegisteredAgent{}, false, fallbackReason, totalScans, err
	}
	for _, row := range t.Agents {
		if row.Kind == "terminal" && row.Terminal != nil && row.Terminal.NamedAgentID == named {
			return t, row, true, fallbackReason, totalScans, nil
		}
	}
	return crewTeam{}, crewTeamRegisteredAgent{}, false, fallbackReason, totalScans, nil
}

// A joined terminal's old public-share inbox cannot retain that audience.
// An outgoing private ask does retain its exact reply inbox: its caller is not
// the published recipient of the saved share, so that is not a discovery grant.
func terminalCrewConversationFence(ctx context.Context, c agentConversation) error {
	var shares []agentShare
	var joined map[string]string
	loaded := false
	for i, e := range c.Endpoints {
		if e.NamedAgentID == "" || e.TeamAgentID != "" || e.ShareID == "" || publishedAsker(c.Endpoints[1-i]) == e.UserID {
			continue
		}
		if !loaded {
			snapshot, err := readAgentMessageSnapshot(ctx)
			if err != nil {
				return admissionRefused("This agent's sharing is unavailable.")
			}
			shares, loaded = snapshot.Shares, true
		}
		recipient := false
		for _, sh := range shares {
			if sh.ID == e.ShareID && sh.OwnerUserID == e.UserID && sh.AgentID == e.NamedAgentID {
				recipient = true
				break
			}
		}
		if !recipient {
			continue
		}
		if joined == nil {
			var err error
			joined, _, err = terminalCrewMembershipsCtxWithCount(ctx)
			if err != nil {
				return admissionRefused("This agent's project membership is unavailable.")
			}
		}
		if _, exists := joined[e.NamedAgentID]; exists {
			return agentAdmissionRefusal{err: crewTeamReachRefusal{reason: "crew_joined"}}
		}
	}
	return nil
}
