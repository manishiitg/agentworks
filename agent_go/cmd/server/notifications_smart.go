package server

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

var (
	notifyPhoneFallbackDelay     = 45 * time.Second
	notifyFinishedCoalesceGap    = 20 * time.Second
	notifyFinishedCoalesceWindow = 15 * time.Second
	notifyNowFn                  = time.Now
)

func notifyNormalizePhoneMode(raw string) apicontract.NotifyPhoneMode {
	switch apicontract.NotifyPhoneMode(strings.TrimSpace(raw)) {
	case apicontract.NotifyPhoneModeApprovalsOnly:
		return apicontract.NotifyPhoneModeApprovalsOnly
	case apicontract.NotifyPhoneModeAlways:
		return apicontract.NotifyPhoneModeAlways
	default:
		return apicontract.NotifyPhoneModeAwayOnly
	}
}

func notifyValidPhoneModeInput(mode apicontract.NotifyPhoneMode) bool {
	switch mode {
	case "", apicontract.NotifyPhoneModeAwayOnly, apicontract.NotifyPhoneModeApprovalsOnly, apicontract.NotifyPhoneModeAlways:
		return true
	default:
		return false
	}
}

func notifyParseClockMinutes(hhmm string) (int, bool) {
	hhmm = strings.TrimSpace(hhmm)
	if len(hhmm) != 5 || hhmm[2] != ':' {
		return 0, false
	}
	h, errH := strconv.Atoi(hhmm[:2])
	m, errM := strconv.Atoi(hhmm[3:])
	if errH != nil || errM != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

func notifyValidQuietClockInput(hhmm string) bool {
	if strings.TrimSpace(hhmm) == "" {
		return true
	}
	_, ok := notifyParseClockMinutes(hhmm)
	return ok
}

func notifyValidTimezoneInput(tz string) bool {
	tz = strings.TrimSpace(tz)
	if tz == "" {
		return true
	}
	if len(tz) > 64 {
		return false
	}
	_, err := time.LoadLocation(tz)
	return err == nil
}

// notifyInQuietHours reports whether now falls inside the user's configured quiet window.
// Supports both daytime windows (13:00-14:00) and overnight windows (23:00-08:00).
func notifyInQuietHours(prefs notifyPrefs, now time.Time) bool {
	start, okStart := notifyParseClockMinutes(prefs.QuietStart)
	end, okEnd := notifyParseClockMinutes(prefs.QuietEnd)
	if !okStart || !okEnd || start == end {
		return false
	}
	loc := time.UTC
	if tz := strings.TrimSpace(prefs.Timezone); tz != "" {
		if loaded, err := time.LoadLocation(tz); err == nil {
			loc = loaded
		}
	}
	local := now.In(loc)
	cur := local.Hour()*60 + local.Minute()
	if start < end {
		return cur >= start && cur < end
	}
	return cur >= start || cur < end
}

// notifyUserActiveOnMac checks whether the user is actively at their Mac in both
// local Direct Remote Control mode (OS HIDIdleTime) and server relay mode (#6972).
func notifyUserActiveOnMac(ctx context.Context, user string) bool {
	if IsLocalMode() {
		return desktopUserActiveOnMac(ctx)
	}
	return crewUserActiveOnMac(user)
}

// notifyUserActiveOnPhone reports whether user recently focused a chat on an actual mobile device
// (not a desktop browser tab or the Mac app).
func notifyUserActiveOnPhone(user string) bool {
	if user == "" {
		return false
	}
	now := notifyNowFn()
	active := false
	notifyFocus.Range(func(_, value any) bool {
		entry, ok := value.(notifyFocusEntry)
		if !ok {
			return true
		}
		if entry.user == user && !entry.isMac && entry.isMobile && entry.session != "" && now.Sub(entry.at) < notifyFocusTTL {
			active = true
			return false
		}
		return true
	})
	return active
}

func notifyPhoneFocusedOnSession(user, session string) bool {
	if user == "" || session == "" {
		return false
	}
	now := notifyNowFn()
	focused := false
	notifyFocus.Range(func(_, value any) bool {
		entry, ok := value.(notifyFocusEntry)
		if !ok {
			return true
		}
		if entry.user == user && !entry.isMac && entry.isMobile && entry.session == session && now.Sub(entry.at) < notifyFocusTTL {
			focused = true
			return false
		}
		return true
	})
	return focused
}

func notifyAnyMacFocusedOnSession(user, session string) bool {
	if user == "" || session == "" {
		return false
	}
	now := notifyNowFn()
	focused := false
	notifyFocus.Range(func(_, value any) bool {
		entry, ok := value.(notifyFocusEntry)
		if !ok {
			return true
		}
		if entry.user == user && entry.isMac && entry.session == session && now.Sub(entry.at) < notifyFocusTTL {
			focused = true
			return false
		}
		return true
	})
	return focused
}

// --- Slack-style delayed phone fallback for unanswered Needs-you / Failed alerts ---

// notifyChatScope carries original chat/request identity across delayed notification paths
// so access and pending state are re-verified right before delivery.
type notifyChatScope struct {
	chatScoped bool
	chatOwner  string
	teamNeedID string
}

func notifyTeamNeedSession(projectID, requestID string) string {
	projectID = strings.TrimSpace(projectID)
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return "team-need:" + projectID
	}
	return "team-need:" + projectID + ":" + requestID
}

func notifyTeamNeedStillPending(ctx context.Context, userID, requestID string) bool {
	userID = strings.TrimSpace(userID)
	requestID = strings.TrimSpace(requestID)
	if userID == "" || requestID == "" {
		return false
	}
	store, err := readAgentMessageSnapshot(ctx)
	if err != nil {
		return false
	}
	now := notifyNowFn().UTC()
	for _, c := range store.Conversations {
		if len(c.Messages) == 0 || c.Messages[0].ID != requestID {
			continue
		}
		dest := c.Endpoints[1]
		if !agentTeamEndpoint(dest) || dest.UserID != userID {
			return false
		}
		state, _ := agentTaskState(c, c.Messages[0], now)
		if state != "open" {
			return false
		}
		if dest.Kind == agentTeamPersonKind {
			t, teamErr := readCrewTeam(dest.ID)
			if teamErr != nil || !t.On || !t.member(userID) {
				return false
			}
		}
		return true
	}
	return false
}

func (api *StreamingAPI) notifyRecipientStillAllowed(ctx context.Context, rec notifyRecord, session string, scope notifyChatScope) (bool, string) {
	if scope.teamNeedID != "" {
		if !notifyTeamNeedStillPending(ctx, rec.UserID, scope.teamNeedID) {
			return false, "need_resolved"
		}
	}
	if !scope.chatScoped {
		return true, ""
	}
	chat := api.notifyChatFor(ctx, notifyJob{session: session, owner: scope.chatOwner})
	if chat.owner == "" {
		chat.owner = scope.chatOwner
	}
	if rec.UserID != chat.owner && rec.Prefs.Chats != "all" {
		return false, "chats_mine"
	}
	if !api.notifyCanSee(ctx, rec.UserID, chat, session) {
		return false, "no_access"
	}
	return true, ""
}

type notifyPendingFallback struct {
	gen   uint64
	timer *time.Timer
}

var (
	notifyFallbackMu      sync.Mutex
	notifyFallbackSeq     uint64
	notifyFallbackEntries = map[string]*notifyPendingFallback{}
)

func notifyFallbackKey(user, session string) string {
	return user + "\x00" + session
}

// notifySchedulePhoneFallback defers a needs_you or failed phone push while the user is
// active on Mac; if unanswered and unfocused after notifyPhoneFallbackDelay, it escalates to phone.
func notifySchedulePhoneFallback(api *StreamingAPI, user, session, event string, msg notifyMessage, scope notifyChatScope) {
	if api == nil || user == "" || session == "" {
		return
	}
	delay := notifyPhoneFallbackDelay
	if delay <= 0 {
		return
	}
	key := notifyFallbackKey(user, session)
	notifyFallbackMu.Lock()
	if prev, ok := notifyFallbackEntries[key]; ok && prev.timer != nil {
		prev.timer.Stop()
	}
	notifyFallbackSeq++
	gen := notifyFallbackSeq
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		notifyFallbackMu.Lock()
		cur, ok := notifyFallbackEntries[key]
		if !ok || cur.gen != gen {
			notifyFallbackMu.Unlock()
			return
		}
		delete(notifyFallbackEntries, key)
		notifyFallbackMu.Unlock()
		api.notifyFirePhoneFallback(user, session, event, msg, scope)
	})
	notifyFallbackEntries[key] = &notifyPendingFallback{gen: gen, timer: timer}
	notifyFallbackMu.Unlock()
	log.Printf("[NOTIFY] user=%s event=%s session=%s result=deferred reason=mac_active_fallback delay_ms=%d", loggedUsernameForUserID(user), event, session, delay.Milliseconds())
}

func notifyCancelPhoneFallback(user, session, reason string) bool {
	if user == "" || session == "" {
		return false
	}
	key := notifyFallbackKey(user, session)
	notifyFallbackMu.Lock()
	entry, ok := notifyFallbackEntries[key]
	if ok {
		if entry.timer != nil {
			entry.timer.Stop()
		}
		delete(notifyFallbackEntries, key)
	}
	notifyFallbackMu.Unlock()
	if ok {
		log.Printf("[NOTIFY] user=%s session=%s event=phone_fallback_cancelled reason=%s", loggedUsernameForUserID(user), session, reason)
	}
	return ok
}

func (api *StreamingAPI) notifyFirePhoneFallback(user, session, event string, msg notifyMessage, scope notifyChatScope) {
	rec, err := readNotifyRecord(user)
	if err != nil {
		return
	}
	if event == notifyEventNeedsYou && rec.Prefs.NeedsMeOff {
		log.Printf("[NOTIFY] user=%s event=%s session=%s result=skipped reason=needs_me_off", loggedUsernameForUserID(user), event, session)
		return
	}
	if !msg.Urgent && notifyInQuietHours(rec.Prefs, notifyNowFn()) {
		log.Printf("[NOTIFY] user=%s event=%s session=%s result=skipped reason=quiet_hours", loggedUsernameForUserID(user), event, session)
		return
	}
	if notifyAnyMacFocusedOnSession(user, session) {
		log.Printf("[NOTIFY] user=%s event=%s session=%s result=skipped reason=mac_focused", loggedUsernameForUserID(user), event, session)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if allowed, skipReason := api.notifyRecipientStillAllowed(ctx, rec, session, scope); !allowed {
		log.Printf("[NOTIFY] user=%s event=%s session=%s result=skipped reason=%s", loggedUsernameForUserID(user), event, session, skipReason)
		return
	}
	job := notifyJob{event: event, session: session, owner: firstNonEmptyTrimmed(scope.chatOwner, user)}
	for _, device := range rec.Devices {
		if device.Kind != notifyKindWeb {
			continue
		}
		m := msg
		m.Event = event
		m.Sound = device.Sound
		api.notifyDeliverWebWithReason(ctx, user, device, job, m, "mac_unanswered_fallback")
	}
}

// --- Multi-agent finished burst coalescing (away-from-Mac digest) ---

type notifyFinishedBatchItem struct {
	session    string
	agentLabel string
	msg        notifyMessage
	scope      notifyChatScope
}

type notifyFinishedBatch struct {
	lastSentAt time.Time
	items      []notifyFinishedBatchItem
	timer      *time.Timer
	gen        uint64
}

var (
	notifyFinishedBatchMu      sync.Mutex
	notifyFinishedBatchSeq     uint64
	notifyFinishedBatches      = map[string]*notifyFinishedBatch{}
)

func notifyBatchAgentLabel(title string) string {
	t := strings.TrimSpace(title)
	if t == "" {
		return "An agent"
	}
	for _, sep := range []string{" · ", " finished", " has next steps"} {
		if idx := strings.Index(t, sep); idx > 0 {
			t = strings.TrimSpace(t[:idx])
		}
	}
	return firstNonEmptyTrimmed(t, "An agent")
}

func notifyFinishedBatchBody(items []notifyFinishedBatchItem) string {
	names := make([]string, 0, len(items))
	seen := map[string]bool{}
	for _, it := range items {
		label := it.agentLabel
		if label == "" || seen[label] {
			continue
		}
		seen[label] = true
		names = append(names, label)
	}
	if len(names) == 0 {
		return "Tap to open Needs you."
	}
	if len(names) <= 3 {
		return strings.Join(names, ", ") + " — tap to open Needs you."
	}
	return fmt.Sprintf("%s and %d more — tap to open Needs you.", strings.Join(names[:3], ", "), len(names)-3)
}

// notifyTryCoalesceWebFinished sends the first finished push in a quiet window immediately
// and coalesces additional finished turns within notifyFinishedCoalesceGap into a single summary push.
func notifyTryCoalesceWebFinished(api *StreamingAPI, user string, job notifyJob, msg notifyMessage, scope notifyChatScope) bool {
	if api == nil || user == "" || msg.Urgent || job.event != notifyEventFinished {
		return false
	}
	if notifyFinishedCoalesceGap <= 0 || notifyFinishedCoalesceWindow <= 0 {
		return false
	}
	now := notifyNowFn()
	notifyFinishedBatchMu.Lock()
	batch := notifyFinishedBatches[user]
	if batch == nil {
		batch = &notifyFinishedBatch{}
		notifyFinishedBatches[user] = batch
	}
	if batch.timer == nil && (batch.lastSentAt.IsZero() || now.Sub(batch.lastSentAt) >= notifyFinishedCoalesceGap) {
		batch.lastSentAt = now
		notifyFinishedBatchMu.Unlock()
		return false
	}
	item := notifyFinishedBatchItem{
		session:    job.session,
		agentLabel: notifyBatchAgentLabel(msg.Title),
		msg:        msg,
		scope:      scope,
	}
	replaced := false
	for i := range batch.items {
		if batch.items[i].session == item.session {
			batch.items[i] = item
			replaced = true
			break
		}
	}
	if !replaced {
		batch.items = append(batch.items, item)
	}
	pending := len(batch.items)
	if batch.timer == nil {
		notifyFinishedBatchSeq++
		gen := notifyFinishedBatchSeq
		batch.gen = gen
		batch.timer = time.AfterFunc(notifyFinishedCoalesceWindow, func() {
			api.notifyFlushFinishedBatch(user, gen)
		})
	}
	notifyFinishedBatchMu.Unlock()
	log.Printf("[NOTIFY] user=%s event=finished session=%s result=coalesced pending=%d", loggedUsernameForUserID(user), job.session, pending)
	return true
}

func (api *StreamingAPI) notifyFlushFinishedBatch(user string, gen uint64) {
	notifyFinishedBatchMu.Lock()
	batch := notifyFinishedBatches[user]
	if batch == nil || batch.gen != gen {
		notifyFinishedBatchMu.Unlock()
		return
	}
	items := batch.items
	batch.items = nil
	batch.timer = nil
	batch.lastSentAt = notifyNowFn()
	notifyFinishedBatchMu.Unlock()
	if len(items) == 0 {
		return
	}
	rec, err := readNotifyRecord(user)
	if err != nil {
		return
	}
	if notifyInQuietHours(rec.Prefs, notifyNowFn()) || notifyNormalizePhoneMode(rec.Prefs.PhoneMode) == apicontract.NotifyPhoneModeApprovalsOnly {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if notifyNormalizePhoneMode(rec.Prefs.PhoneMode) != apicontract.NotifyPhoneModeAlways && notifyUserActiveOnMac(ctx, user) && !notifyUserActiveOnPhone(user) {
		return
	}
	allowed := make([]notifyFinishedBatchItem, 0, len(items))
	for _, it := range items {
		if ok, skipReason := api.notifyRecipientStillAllowed(ctx, rec, it.session, it.scope); !ok {
			log.Printf("[NOTIFY] user=%s event=finished session=%s result=skipped reason=%s", loggedUsernameForUserID(user), it.session, skipReason)
			continue
		}
		allowed = append(allowed, it)
	}
	if len(allowed) == 0 {
		return
	}
	var outMsg notifyMessage
	var reason string
	var jobOwner string
	if len(allowed) == 1 {
		outMsg = allowed[0].msg
		outMsg.Event = notifyEventFinished
		reason = "finished_batch_single"
		jobOwner = firstNonEmptyTrimmed(allowed[0].scope.chatOwner, user)
	} else {
		outMsg = notifyMessage{
			Title:   fmt.Sprintf("%d agents finished", len(allowed)),
			Body:    notifyFinishedBatchBody(allowed),
			Route:   "/?mobile_tab=needs",
			Session: "aw:finished-batch",
			Event:   notifyEventFinished,
		}
		reason = "finished_batch"
		jobOwner = user
	}
	job := notifyJob{event: notifyEventFinished, session: outMsg.Session, owner: jobOwner}
	for _, device := range rec.Devices {
		if device.Kind != notifyKindWeb {
			continue
		}
		m := outMsg
		m.Sound = device.Sound
		api.notifyDeliverWebWithReason(ctx, user, device, job, m, reason)
	}
}

func resetNotifySmartStateForTest() {
	notifyFallbackMu.Lock()
	for k, e := range notifyFallbackEntries {
		if e.timer != nil {
			e.timer.Stop()
		}
		delete(notifyFallbackEntries, k)
	}
	notifyFallbackMu.Unlock()

	notifyFinishedBatchMu.Lock()
	for k, b := range notifyFinishedBatches {
		if b.timer != nil {
			b.timer.Stop()
		}
		delete(notifyFinishedBatches, k)
	}
	notifyFinishedBatchMu.Unlock()
}
