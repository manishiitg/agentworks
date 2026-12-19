package server

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

const (
	crewPairTimerNone           = "none"
	crewPairTimer30m            = "30m"
	crewPairTimer60m            = "60m"
	crewPairTimerExtend30m      = "extend_30m"
	crewPairTimerEnd            = "end"
	crewPairTimerMaxDuration    = 24 * time.Hour
	crewPairExpirySweepInterval = 30 * time.Second
)

var (
	errCrewPairTimerDisabled  = errors.New("timed chat sharing is not enabled on this server")
	errCrewPairTimerInvalid   = errors.New("choose none, 30m, 60m, extend_30m or end for pair_timer")
	errCrewPairSessionExpired = errors.New("this shared session ended")

	// crewPairNow returns the current UTC clock; overridden only in unit tests.
	crewPairNow = func() time.Time { return time.Now().UTC() }

	// Post-save I/O hooks; overridden only in unit tests to assert workspace lock release (#9087).
	reconcileClaudeMirrorsForTeamAgentFn = reconcileClaudeMirrorsForTeamAgent
	purgeExpiredHeldPairSendsFn          = purgeExpiredHeldPairSends
	noteCrewTeamAgentChangedFn           = noteCrewTeamAgentChanged
)

// crewPairTimerEnabled gates creation and extension of temporary full-chat timers.
// Enforcement, clearing ("none"), and ending ("end" / pair="only_me") always run
// whenever pair_expires_at is present on a saved record.
func crewPairTimerEnabled() bool {
	return featureflags.On("unified_share")
}

func validCrewPairTimer(action string) bool {
	switch action {
	case crewPairTimerNone, crewPairTimer30m, crewPairTimer60m, crewPairTimerExtend30m, crewPairTimerEnd:
		return true
	}
	return false
}

func pairTimerCreatesOrExtends(action string) bool {
	return action == crewPairTimer30m || action == crewPairTimer60m || action == crewPairTimerExtend30m
}

// pairExpiresAtTime parses PairExpiresAt. A non-empty malformed value returns (zero, true)
// so callers fail closed rather than treating corrupted expiry state as permanent access.
func (a crewTeamRegisteredAgent) pairExpiresAtTime() (time.Time, bool) {
	raw := strings.TrimSpace(a.PairExpiresAt)
	if raw == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		t, err = time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return time.Time{}, true
		}
	}
	return t.UTC(), true
}

// pairExpiredAt reports whether a saved pair_expires_at deadline has passed at now.
func (a crewTeamRegisteredAgent) pairExpiredAt(now time.Time) bool {
	exp, has := a.pairExpiresAtTime()
	if !has {
		return false
	}
	if exp.IsZero() {
		return true
	}
	return !now.Before(exp)
}

func (a crewTeamRegisteredAgent) pairExpiredNow() bool {
	return a.pairExpiredAt(crewPairNow())
}

// hadTimedPairExpiredAt distinguishes an expired timed full-chat session (prior to sweep
// cleanup) from an agent that was never paired.
func (a crewTeamRegisteredAgent) hadTimedPairExpiredAt(now time.Time) bool {
	return strings.TrimSpace(a.PairExpiresAt) != "" && a.pairExpiredAt(now)
}

// activePairExpiresAt returns canonical RFC3339 UTC pair_expires_at only when Full chat
// is currently active and has a future deadline.
func (a crewTeamRegisteredAgent) activePairExpiresAt(now time.Time) string {
	if a.audienceAt(now) == crewTeamAudienceOnlyMe {
		return ""
	}
	exp, has := a.pairExpiresAtTime()
	if !has || exp.IsZero() || !now.Before(exp) {
		return ""
	}
	return exp.UTC().Format(time.RFC3339)
}

func crewPairAccessLogLabel(access *crewPairAccess) string {
	if access == nil {
		return "type"
	}
	if strings.TrimSpace(access.Default) != "" {
		return access.Default
	}
	return "type"
}

// logTeamShareDecision writes structured [TEAM_SHARE] decision logs using actor IDs
// (never message content or email addresses).
func logTeamShareDecision(event, project, agent, actor, audience, pairAccess, expiresAt, reason string) {
	actorID := teamLogID(strings.TrimSpace(actor))
	if actorID == "" {
		actorID = "system"
	}
	if audience == "" {
		audience = crewTeamAudienceOnlyMe
	}
	if pairAccess == "" {
		pairAccess = "none"
	}
	if expiresAt == "" {
		expiresAt = "none"
	}
	if reason != "" {
		log.Printf("[TEAM_SHARE] event=%s project=%s agent=%s actor=%s audience=%s pair_access=%s expires_at=%s reason=%s",
			event, project, agent, actorID, audience, pairAccess, expiresAt, reason)
		return
	}
	log.Printf("[TEAM_SHARE] event=%s project=%s agent=%s actor=%s audience=%s pair_access=%s expires_at=%s",
		event, project, agent, actorID, audience, pairAccess, expiresAt)
}

func validateCrewPairTimerRequest(share string, raw *string) (string, error) {
	if raw == nil {
		return "", nil
	}
	action := strings.TrimSpace(*raw)
	if !validCrewPairTimer(action) {
		return "", errCrewPairTimerInvalid
	}
	if pairTimerCreatesOrExtends(action) && !crewPairTimerEnabled() {
		return "", errCrewPairTimerDisabled
	}
	if share == crewTeamAudienceOnlyMe && pairTimerCreatesOrExtends(action) {
		return "", errCrewPairTimerInvalid
	}
	if action == crewPairTimerEnd && share != "" && share != crewTeamAudienceOnlyMe {
		return "", errCrewPairTimerInvalid
	}
	return action, nil
}

// resolveCrewPairExpiresAt computes the persisted pair_expires_at for a Pair save.
// Omitting timerAction preserves an active non-expired timer and defaults fresh pairs to no timer.
func resolveCrewPairExpiresAt(before crewTeamRegisteredAgent, nextAudience, timerAction string, now time.Time) (string, string, error) {
	if nextAudience == crewTeamAudienceOnlyMe || timerAction == crewPairTimerEnd {
		if timerAction == crewPairTimerEnd {
			return "", "end_session", nil
		}
		return "", "", nil
	}
	switch timerAction {
	case "":
		if before.audienceAt(now) != crewTeamAudienceOnlyMe {
			return before.activePairExpiresAt(now), "", nil
		}
		return "", "", nil
	case crewPairTimerNone:
		return "", "clear_timer", nil
	case crewPairTimer30m:
		return now.UTC().Add(30 * time.Minute).Format(time.RFC3339), "set_timer", nil
	case crewPairTimer60m:
		return now.UTC().Add(60 * time.Minute).Format(time.RFC3339), "set_timer", nil
	case crewPairTimerExtend30m:
		if before.hadTimedPairExpiredAt(now) {
			return "", "", errCrewPairSessionExpired
		}
		if before.audienceAt(now) == crewTeamAudienceOnlyMe {
			return "", "", errCrewPairTimerInvalid
		}
		exp, has := before.pairExpiresAtTime()
		if !has || exp.IsZero() || !now.Before(exp) {
			return "", "", errCrewPairTimerInvalid
		}
		next := exp.Add(30 * time.Minute)
		maxExp := now.UTC().Add(crewPairTimerMaxDuration)
		if next.After(maxExp) {
			next = maxExp
		}
		return next.UTC().Format(time.RFC3339), "extend_timer", nil
	default:
		return "", "", errCrewPairTimerInvalid
	}
}

// applyCrewTeamPairTimer handles standalone pair_timer changes ("30m", "60m", "none",
// "extend_30m", "end") when pair audience is not being rewritten in the same call.
func applyCrewTeamPairTimer(ctx context.Context, project, person, key, timerAction string) error {
	if !validCrewPairTimer(timerAction) {
		return errCrewPairTimerInvalid
	}
	if pairTimerCreatesOrExtends(timerAction) && !crewPairTimerEnabled() {
		logTeamShareDecision("refused", project, key, person, "", "", "", "pair_timer_disabled")
		return errCrewPairTimerDisabled
	}
	project, person, key = crewTeamProjectRecordTarget(ctx, project, person, key)
	dir, err := crewTeamDir(project)
	if err != nil {
		return err
	}
	if err = agentworksclient.EnsurePrivateDirectory(dir); err != nil {
		return err
	}
	unlock, err := wf.LockWorkspace(ctx, dir)
	if err != nil {
		return err
	}
	unlocked := false
	releaseLock := func() {
		if !unlocked {
			unlocked = true
			unlock()
		}
	}
	defer releaseLock()
	t, stored, err := crewTeamOwnAgent(ctx, project, person, key)
	if err != nil {
		return err
	}
	now := crewPairNow()
	before := t.withProjectRecord(t.Agents[stored])
	if timerAction == crewPairTimerEnd {
		wasAudience := before.audienceAt(now)
		wasAccess := crewPairAccessLogLabel(before.PairAccess)
		wasExpires := before.activePairExpiresAt(now)
		hadRawPair := before.InTeam || len(before.People) > 0 || before.PairAccess != nil || strings.TrimSpace(before.PairExpiresAt) != ""
		if err := updateCrewTeamRegisteredAgent(project, person, stored, func(a *crewTeamRegisteredAgent) {
			a.setAudience(crewTeamAudienceOnlyMe, nil)
			a.PairExpiresAt = ""
			a.AccessEdited = true
		}); err != nil {
			return err
		}
		releaseLock()
		crewMacTeamTabsCache.Delete(project + "\x00" + person)
		purgeExpiredHeldPairSendsFn(project, stored, "This shared session ended.")
		if hadRawPair {
			noteCrewTeamAgentChangedFn(project, person, stored)
		}
		logTeamShareDecision("end_session", project, stored, person, wasAudience, wasAccess, wasExpires, "")
		return nil
	}

	if timerAction == crewPairTimerNone {
		// Clearing an already-expired pair cleans up the stale Pair fields without resurrecting access.
		if before.hadTimedPairExpiredAt(now) {
			if err := updateCrewTeamRegisteredAgent(project, person, stored, func(a *crewTeamRegisteredAgent) {
				a.setAudience(crewTeamAudienceOnlyMe, nil)
				a.PairExpiresAt = ""
			}); err != nil {
				return err
			}
			releaseLock()
			crewMacTeamTabsCache.Delete(project + "\x00" + person)
			purgeExpiredHeldPairSendsFn(project, stored, "This shared session ended.")
			logTeamShareDecision("clear_timer", project, stored, person, crewTeamAudienceOnlyMe, "none", "", "")
			return nil
		}
		if before.audienceAt(now) == crewTeamAudienceOnlyMe && strings.TrimSpace(before.PairExpiresAt) == "" {
			return nil
		}
		if err := updateCrewTeamRegisteredAgent(project, person, stored, func(a *crewTeamRegisteredAgent) {
			a.PairExpiresAt = ""
		}); err != nil {
			return err
		}
		releaseLock()
		crewMacTeamTabsCache.Delete(project + "\x00" + person)
		logTeamShareDecision("clear_timer", project, stored, person, before.audienceAt(now), crewPairAccessLogLabel(before.PairAccess), "", "")
		return nil
	}

	// Setting 30m/60m or extending +30m standalone requires an active non-expired Full chat.
	if before.hadTimedPairExpiredAt(now) {
		logTeamShareDecision("refused", project, stored, person, crewTeamAudienceOnlyMe, "none", before.PairExpiresAt, "pair_expired")
		return errCrewPairSessionExpired
	}
	curAudience := before.audienceAt(now)
	if curAudience == crewTeamAudienceOnlyMe {
		logTeamShareDecision("refused", project, stored, person, curAudience, "none", "", "pair_not_active")
		return errCrewPairTimerInvalid
	}
	nextExpiresAt, eventName, err := resolveCrewPairExpiresAt(before, curAudience, timerAction, now)
	if err != nil {
		reason := "invalid_pair_timer"
		if errors.Is(err, errCrewPairSessionExpired) {
			reason = "pair_expired"
		}
		logTeamShareDecision("refused", project, stored, person, curAudience, crewPairAccessLogLabel(before.PairAccess), before.activePairExpiresAt(now), reason)
		return err
	}
	if err := updateCrewTeamRegisteredAgent(project, person, stored, func(a *crewTeamRegisteredAgent) {
		a.PairExpiresAt = nextExpiresAt
	}); err != nil {
		return err
	}
	releaseLock()
	crewMacTeamTabsCache.Delete(project + "\x00" + person)
	logTeamShareDecision(eventName, project, stored, person, curAudience, crewPairAccessLogLabel(before.PairAccess), nextExpiresAt, "")
	return nil
}

// purgeExpiredHeldPairSends removes any offline-Mac held pair_send messages for agentID
// and records a refusal notice so they are never delivered after the timed session ends.
func purgeExpiredHeldPairSends(project, agentID, notice string) int {
	if IsLocalMode() || strings.TrimSpace(project) == "" || strings.TrimSpace(agentID) == "" {
		return 0
	}
	s, err := readCrewMacWaiting(project)
	if err != nil || len(s.Waiting) == 0 {
		return 0
	}
	var toDrop []crewMacWaitingMessage
	for _, w := range s.Waiting {
		if w.Operation == crewPairHeldOperation && w.AgentID == agentID {
			toDrop = append(toDrop, w)
		}
	}
	if len(toDrop) == 0 {
		return 0
	}
	dropIDs := make(map[string]bool, len(toDrop))
	for _, w := range toDrop {
		dropIDs[w.ID] = true
		refuseHeldAsk(project, w, notice)
	}
	_, _ = updateCrewMacWaiting(project, func(st *crewMacWaitingState) {
		st.Waiting = slices.DeleteFunc(st.Waiting, func(w crewMacWaitingMessage) bool {
			return dropIDs[w.ID]
		})
	})
	log.Printf("[CREW_PAIR] event=held_pair_purged project=%s agent=%s count=%d reason=pair_expired", project, agentID, len(toDrop))
	return len(toDrop)
}

// startCrewPairExpirySweep runs a periodic server-side cleanup sweep so expired full-chat
// timers are reverted to Off, mirrors are torn down, held writes are purged, and open
// panels refresh even while the owner's Mac is asleep or offline.
func (api *StreamingAPI) startCrewPairExpirySweep() context.CancelFunc {
	ctx, cancel := context.WithCancel(context.Background())
	if IsLocalMode() {
		return cancel
	}
	go func() {
		sweepExpiredCrewTeamPairs(ctx, crewPairNow())
		tick := time.NewTicker(crewPairExpirySweepInterval)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				sweepExpiredCrewTeamPairs(ctx, crewPairNow())
			}
		}
	}()
	return cancel
}

// sweepExpiredCrewTeamPairs scans server team records and reverts every expired timed Pair.
func sweepExpiredCrewTeamPairs(ctx context.Context, now time.Time) int {
	if IsLocalMode() {
		return 0
	}
	state, err := crewroot.StateRoot()
	if err != nil {
		return 0
	}
	entries, err := os.ReadDir(filepath.Join(state, "team-folders"))
	if err != nil {
		return 0
	}
	total := 0
	for _, entry := range entries {
		if ctx.Err() != nil {
			break
		}
		if !entry.IsDir() {
			continue
		}
		total += expireCrewTeamPairsForProject(ctx, entry.Name(), now)
	}
	return total
}

type expiredCrewTeamPairRecord struct {
	agentID    string
	ownerID    string
	audience   string
	pairAccess string
	expiresAt  string
}

// expireCrewTeamPairsForProject reverts all expired pair_expires_at agents in one project's
// canonical team.json while preserving Ask (Shared/OrgShared/AskPeople), Places, and co-owner reads.
func expireCrewTeamPairsForProject(ctx context.Context, project string, now time.Time) int {
	if IsLocalMode() || strings.TrimSpace(project) == "" {
		return 0
	}
	dir, err := crewTeamDir(project)
	if err != nil {
		return 0
	}
	// Fast read-only precheck avoids locking or writing teams with no expired timers.
	rawTeam, ok := readCrewTeamRecordUnchanged(filepath.Join(dir, "team.json"), project)
	if !ok {
		return 0
	}
	hasExpired := false
	for _, a := range rawTeam.Agents {
		if a.savedInTeam == nil && a.hadTimedPairExpiredAt(now) {
			hasExpired = true
			break
		}
	}
	if !hasExpired {
		return 0
	}
	unlock, err := wf.LockWorkspace(ctx, dir)
	if err != nil {
		return 0
	}
	unlocked := false
	releaseLock := func() {
		if !unlocked {
			unlocked = true
			unlock()
		}
	}
	defer releaseLock()
	mu := crewTeamRecordMutex(dir)
	mu.Lock()
	t, err := readCrewTeamRecord(project)
	if err != nil {
		mu.Unlock()
		return 0
	}
	var expired []expiredCrewTeamPairRecord
	for id, a := range t.Agents {
		if a.savedInTeam != nil || !a.hadTimedPairExpiredAt(now) {
			continue
		}
		prevAudience := crewTeamAudienceOnlyMe
		if a.InTeam {
			prevAudience = crewTeamAudienceWholeTeam
		} else if len(a.People) > 0 {
			prevAudience = crewTeamAudienceChosen
		}
		expired = append(expired, expiredCrewTeamPairRecord{
			agentID:    id,
			ownerID:    a.OwnerID,
			audience:   prevAudience,
			pairAccess: crewPairAccessLogLabel(a.PairAccess),
			expiresAt:  a.PairExpiresAt,
		})
		a.setAudience(crewTeamAudienceOnlyMe, nil)
		a.PairExpiresAt = ""
		t.Agents[id] = a
	}
	if len(expired) == 0 {
		mu.Unlock()
		return 0
	}
	t.Revision++
	err = writeCrewTeamFileAtomic(dir, t)
	mu.Unlock()
	releaseLock()
	if err != nil {
		log.Printf("[TEAM_SHARE] event=expire_full_chat_failed project=%s count=%d reason=write_failed", project, len(expired))
		return 0
	}
	for _, rec := range expired {
		crewMacTeamTabsCache.Delete(project + "\x00" + rec.ownerID)
		logTeamShareDecision("expire_full_chat", project, rec.agentID, rec.ownerID, rec.audience, rec.pairAccess, rec.expiresAt, "")
		reconcileClaudeMirrorsForTeamAgentFn(ctx, project, rec.ownerID, rec.agentID)
		purgeExpiredHeldPairSendsFn(project, rec.agentID, "This shared session ended.")
		noteCrewTeamAgentChangedFn(project, rec.ownerID, rec.agentID)
	}
	publishCrewPanelChanged(project)
	go pushCrewTeamRecordChanged(t)
	go crewServerNotifyLinkedTeams(project)
	return len(expired)
}
