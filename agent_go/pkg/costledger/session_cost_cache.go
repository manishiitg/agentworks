package costledger

import (
	"strings"
	"sync"
)

const (
	sessionCostCacheMaxEntries     = 512
	sessionActivityCacheMaxEntries = 1024
)

type cachedSessionCost struct {
	rev    uint64
	dayKey string
	cost   *SessionCost
}

type sessionActivityCacheKey struct {
	sessionID string
	cutoff    string
}

type cachedSessionActivity struct {
	rev     uint64
	summary SessionActivitySummary
}

type sessionCostCache struct {
	mu            sync.RWMutex
	nextRev       uint64
	globalRev     uint64
	sessionRev    map[string]uint64
	costBySession map[string]cachedSessionCost
	activityByKey map[sessionActivityCacheKey]cachedSessionActivity
}

func (c *sessionCostCache) revisionLocked(sessionID string) uint64 {
	rev := c.globalRev
	if sr := c.sessionRev[sessionID]; sr > rev {
		rev = sr
	}
	return rev
}

func (c *sessionCostCache) revision(sessionID string) uint64 {
	sessionID = strings.TrimSpace(sessionID)
	if c == nil || sessionID == "" {
		return 0
	}
	c.mu.RLock()
	rev := c.revisionLocked(sessionID)
	c.mu.RUnlock()
	return rev
}

func (c *sessionCostCache) invalidateSessions(ids ...string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sessionRev == nil {
		c.sessionRev = make(map[string]uint64)
	}
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		c.nextRev++
		c.sessionRev[id] = c.nextRev
		delete(c.costBySession, id)
	}
}

func (c *sessionCostCache) invalidateAll() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextRev++
	c.globalRev = c.nextRev
	c.costBySession = nil
	c.activityByKey = nil
}

func (c *sessionCostCache) getCost(sessionID, dayKey string) (*SessionCost, uint64, bool) {
	if c == nil {
		return nil, 0, false
	}
	c.mu.RLock()
	rev := c.revisionLocked(sessionID)
	entry, ok := c.costBySession[sessionID]
	c.mu.RUnlock()
	if !ok || entry.rev != rev || entry.dayKey != dayKey || entry.cost == nil {
		return nil, rev, false
	}
	return cloneSessionCost(entry.cost), rev, true
}

func (c *sessionCostCache) putCost(sessionID, dayKey string, rev uint64, cost *SessionCost) {
	if c == nil || cost == nil {
		return
	}
	cloned := cloneSessionCost(cost)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.revisionLocked(sessionID) != rev {
		return
	}
	if c.costBySession == nil {
		c.costBySession = make(map[string]cachedSessionCost)
	}
	if len(c.costBySession) >= sessionCostCacheMaxEntries {
		if _, exists := c.costBySession[sessionID]; !exists {
			for k := range c.costBySession {
				delete(c.costBySession, k)
				break
			}
		}
	}
	c.costBySession[sessionID] = cachedSessionCost{
		rev:    rev,
		dayKey: dayKey,
		cost:   cloned,
	}
}

func (c *sessionCostCache) getActivity(sessionID, cutoff string) (SessionActivitySummary, uint64, bool) {
	if c == nil {
		return SessionActivitySummary{}, 0, false
	}
	key := sessionActivityCacheKey{sessionID: sessionID, cutoff: cutoff}
	c.mu.RLock()
	rev := c.revisionLocked(sessionID)
	entry, ok := c.activityByKey[key]
	c.mu.RUnlock()
	if !ok || entry.rev != rev {
		return SessionActivitySummary{}, rev, false
	}
	return entry.summary, rev, true
}

func (c *sessionCostCache) putActivity(sessionID, cutoff string, rev uint64, summary SessionActivitySummary) {
	if c == nil {
		return
	}
	key := sessionActivityCacheKey{sessionID: sessionID, cutoff: cutoff}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.revisionLocked(sessionID) != rev {
		return
	}
	if c.activityByKey == nil {
		c.activityByKey = make(map[sessionActivityCacheKey]cachedSessionActivity)
	}
	if len(c.activityByKey) >= sessionActivityCacheMaxEntries {
		if _, exists := c.activityByKey[key]; !exists {
			for k := range c.activityByKey {
				delete(c.activityByKey, k)
				break
			}
		}
	}
	c.activityByKey[key] = cachedSessionActivity{
		rev:     rev,
		summary: summary,
	}
}

func cloneSessionCost(in *SessionCost) *SessionCost {
	if in == nil {
		return nil
	}
	out := *in
	out.Current = cloneSessionCostPeriod(in.Current)
	if in.Earlier != nil {
		earlier := cloneSessionCostPeriod(*in.Earlier)
		out.Earlier = &earlier
	}
	return &out
}

func cloneSessionCostPeriod(in SessionCostPeriod) SessionCostPeriod {
	out := in
	if in.Providers != nil {
		out.Providers = append([]string(nil), in.Providers...)
	} else {
		out.Providers = []string{}
	}
	if in.Apps != nil {
		out.Apps = append([]string(nil), in.Apps...)
	}
	if in.Models != nil {
		out.Models = append([]SessionModelCost(nil), in.Models...)
	} else {
		out.Models = []SessionModelCost{}
	}
	return out
}

// SessionRevision returns a monotonically increasing revision token for a
// session's cost rows (including helper rows via parent_session_id). Callers
// that cache per-session cost telemetry can key on this instead of busting on
// unrelated streaming event sequence numbers.
func (l *Ledger) SessionRevision(sessionID string) uint64 {
	if l == nil {
		return 0
	}
	store, ok := l.db.(*sqliteLedger)
	if !ok || store == nil {
		return 0
	}
	return store.cache.revision(sessionID)
}
