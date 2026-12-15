package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/livefeed"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// What the server notifies about, decided here and only here (notifications.go).

type notifyJob struct {
	event        string // finished | failed | needs_you | team_clash
	session      string
	owner        string // who started the turn, when the caller knows
	snippet      string // cleaned 1-line preview of the reply, next-step question, or approval prompt (#6892)
	hasNextSteps bool
	turnCount    int
	macActive    *bool  // optional Mac presence override from relay turn metadata (#6972)
	teamNeedID   string // original Team/solo Needs-you request ID for pending-state recheck
	// direct: a message for named people, not about a chat (a Team clash): each gets their own text on their devices.
	direct []notifyDirect
}

type notifyDirect struct {
	user    string
	msg     notifyMessage
	webOnly bool
}

var notifyQueue = make(chan notifyJob, 512)

// notifyTurnEnded: a chat turn went from running to completed or error. A person's own stop sends nothing; scheduled
// runs and bot conversations are not chats someone waits on.
func (api *StreamingAPI) notifyTurnEnded(sessionID, previous, status string, info *ActiveSessionInfo) {
	if previous != "running" || status != "completed" && status != "error" || info == nil {
		return
	}
	if strings.HasPrefix(info.TurnProvider, "bot_") {
		return
	}
	// An agent asks its person in the chat (#8206): a turn ending with a high-priority card alerts them, even on a
	// scheduled or agent-message turn nobody is watching. That card replaces the Needs-you card.
	if status == "completed" && api.notifyAskPerson(sessionID, info) {
		return
	}
	if isScheduledSessionIdentity(sessionID, info.TriggeredBy) {
		return
	}
	if status == "completed" {
		if reason := info.silentCompletionReason(); reason != "" {
			log.Printf("[NOTIFY] session=%s event=finished result=skipped reason=%s", sessionID, reason)
			return
		}
	}
	event := notifyEventFinished
	if status == "error" {
		event = notifyEventFailed
	}
	snippet, hasNextSteps := api.sessionNotifyPreview(sessionID)
	notifyEnqueue(notifyJob{
		event:        event,
		session:      sessionID,
		owner:        info.UserID,
		snippet:      snippet,
		hasNextSteps: hasNextSteps,
		turnCount:    info.TurnCount,
	})
}

// notifyAskPerson sends "<agent> needs you" when the turn that just ended asked the person with a high-priority card,
// and reports whether it did. A worker's card goes to its parent instead (worker_forward_next.go).
func (api *StreamingAPI) notifyAskPerson(sessionID string, info *ActiveSessionInfo) bool {
	if api == nil || api.eventStore == nil {
		return false
	}
	if _, worker := workerTurnOf(sessionID); worker {
		return false
	}
	card := latestTurnNextCard(api.eventStore.LastEventsRaw(sessionID, 60))
	// A card for a teammate alerts them, through their request (next_card_ask_teammate.go), not this chat's person.
	if card == nil || card.Priority != nextCardPriorityHigh || card.For != "" && !isSoloOwnerTarget(card.For, info.UserID) {
		return false
	}
	source := "person"
	switch {
	case isScheduledSessionIdentity(sessionID, info.TriggeredBy):
		source = "schedule"
	case info.AgentMessageOnlyTurn:
		source = "agent_message"
	case info.CompactionOnlyTurn:
		source = "compaction"
	}
	// On a turn the person typed they were just here, so the card keeps the usual "has next steps" alert; with cards
	// high by default (#8210) "needs you" there would be noise. It fires only on turns they didn't type (TMM, 15 Dec).
	alert := notifyEventNeedsYou
	if source == "person" {
		alert = "next_steps"
	}
	owner := info.UserID
	go func() { // the tab lookup is for the log only; the turn's end never waits on it
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		project, tabKey, settingOff := "", "", false
		if tab, ok := chatContextTabForSession(ctx, owner, sessionID); ok {
			tabKey = tab.Record.ConversationKey
			if tab.ProfileID == crewProfileID {
				project = crewResourceProjectID(tabKey)
			}
			settingOff = !chatNextStepsOn(chatRepliesFor(ctx, owner, tab.Identity))
		}
		log.Printf("[CHAT] event=ask_person project=%s tab=%s session=%s turn_source=%s high=true alert=%s setting_off=%t event_id=%s", project, tabKey, sessionID, source, alert, settingOff, card.EventID)
	}()
	if alert != notifyEventNeedsYou {
		return false // the turn's usual finished alert says it has next steps
	}
	notifyEnqueue(notifyJob{
		event:   notifyEventNeedsYou,
		session: sessionID,
		owner:   owner,
		snippet: cleanNotificationSnippet(firstNonEmptyTrimmed(card.Question, card.Summary), notifySnippetMaxRunes),
	})
	return true
}

func (api *StreamingAPI) sessionNotifyPreview(sessionID string) (string, bool) {
	if api == nil || api.eventStore == nil || sessionID == "" {
		return "", false
	}
	var replyText string
	api.eventStore.VisitLastEventsNoHydrate(sessionID, 30, func(event events.Event) bool {
		switch event.Type {
		case "unified_completion", "conversation_end", "agent_end", "llm_generation_end", "assistant_message":
			if event.Data == nil || event.Data.Data == nil {
				return true
			}
			raw, err := json.Marshal(event.Data.Data)
			if err != nil {
				return true
			}
			var decoded any
			if json.Unmarshal(raw, &decoded) != nil {
				return true
			}
			if text := crewEventText(decoded, 0); text != "" {
				replyText = text
				return false
			}
		}
		return true
	})
	if replyText == "" {
		return "", false
	}
	question, summary, hasNext := extractNextFenceCard(replyText)
	if hasNext {
		if prompt := cleanNotificationSnippet(firstNonEmptyTrimmed(question, summary), notifySnippetMaxRunes); prompt != "" {
			return prompt, true
		}
	}
	return cleanNotificationSnippet(replyText, notifySnippetMaxRunes), hasNext
}

// notifyNeedsYou: an agent asked the person something (a question, a choice, an approval). Once per request; a
// replayed old event sends nothing.
var notifyAsked sync.Map // event id -> time

func (api *StreamingAPI) notifyNeedsYou(sessionID string, event events.Event) {
	if event.Type != "blocking_human_feedback" && event.Type != "request_human_feedback" && event.Type != "coding_agent_question" {
		return
	}
	if !event.Timestamp.IsZero() && time.Since(event.Timestamp) > 2*time.Minute {
		return
	}
	if workerForwardedEvent(event) {
		return // a worker's question went to its parent chat, not to the person (worker_chats.go)
	}
	var snippet string
	if event.Type == "coding_agent_question" {
		if q, ok := museQuestionEvent(event); ok {
			if q.Kind == "settled" {
				if active, ok := api.getActiveSession(sessionID); ok && active.UserID != "" {
					notifyCancelPhoneFallback(active.UserID, sessionID, "settled")
				}
				return
			}
			snippet = cleanNotificationSnippet(museQuestionText(q), notifySnippetMaxRunes)
		}
	} else {
		snippet = cleanNotificationSnippet(summarizeWaitingEvent(event), notifySnippetMaxRunes)
	}
	if _, seen := notifyAsked.LoadOrStore(event.ID, time.Now()); seen {
		return
	}
	owner := ""
	if active, ok := api.getActiveSession(sessionID); ok {
		owner = active.UserID
	}
	notifyEnqueue(notifyJob{event: notifyEventNeedsYou, session: sessionID, owner: owner, snippet: snippet})
}

func notifyEnqueue(job notifyJob) {
	select {
	case notifyQueue <- job:
	default:
		log.Printf("[NOTIFY] session=%s event=%s result=skipped reason=queue_full", job.session, job.event)
	}
}

// startNotifier sends from one worker, so a turn never waits on a push service; in a Mac app it also relays the
// company servers' messages for this Mac.
func (api *StreamingAPI) startNotifier(ctx context.Context) {
	go func() {
		cleanup := time.NewTicker(10 * time.Minute)
		defer cleanup.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case job := <-notifyQueue:
				api.notifySend(ctx, job)
			case <-cleanup.C:
				notifyAsked.Range(func(key, value any) bool {
					if time.Since(value.(time.Time)) > time.Hour {
						notifyAsked.Delete(key)
					}
					return true
				})
			}
		}
	}()
	if IsLocalMode() {
		go api.runNotifyRelays(ctx)
	}
}

// notifyChat is what a notification says about a chat: which agent, which Crew, where tapping goes. Never content.
type notifyChat struct {
	owner, agent, crew, route, project string
	tab                                chatContextTab
	found                              bool
}

func (api *StreamingAPI) notifyChatFor(ctx context.Context, job notifyJob) notifyChat {
	owner := api.idleCompactOwner(job.session, job.owner)
	chat := notifyChat{owner: owner, agent: "AgentWorks", route: "/"}
	tab, ok := chatContextTabForSession(ctx, owner, job.session)
	if !ok {
		return chat
	}
	chat.tab, chat.found = tab, true
	key := tab.Record.ConversationKey
	if tab.ProfileID != crewProfileID {
		return chat
	}
	chat.project = crewResourceProjectID(key)
	chat.agent = "Default agent"
	chat.route = notifyChatRouteForEvent(chat.project, key, job.event)
	if isSideChatConversationKey(key) {
		chat.agent = firstNonEmptyTrimmed(tab.Identity.Name, "An agent")
	}
	if raw, exists, err := readFileFromWorkspace(ctx, strings.TrimRight(tab.Record.WorkspacePath, "/")+"/product.json"); err == nil && exists {
		var manifest productProjectManifest
		if json.Unmarshal([]byte(raw), &manifest) == nil {
			chat.crew = strings.TrimSpace(manifest.Title)
		}
	}
	return chat
}

// notifyCanSee: the person can watch this chat now, by the same rules as watching it: their own, a co-owner's tab
// they may view, or a Team's chat (Team on, joined, not Only me).
func (api *StreamingAPI) notifyCanSee(ctx context.Context, user string, chat notifyChat, session string) bool {
	if user == chat.owner {
		return true
	}
	if !chat.found || chat.project == "" || !crewTeamAccountActive(user) {
		return false
	}
	claims := &UserClaims{UserID: user, Username: user}
	r := (&http.Request{}).WithContext(context.WithValue(ctx, UserContextKey, claims))
	if api.crewSessionTabView(r, session) {
		return true
	}
	t, err := readCrewTeam(chat.project)
	if err != nil || !t.On || !t.member(user) {
		return false
	}
	if chat.owner == t.OwnerID {
		return t.seesAgent(user, chat.owner, crewTeamAgentKey(ctx, t, chat.owner, chat.tab.Record.ConversationKey))
	}
	return slices.ContainsFunc(crewTeamMacMemberTabs(ctx, chat.project, user), func(tab AgentProfileSideChat) bool { return tab.SessionID == session })
}

func notifyPluralTurn(n int) string {
	if n == 1 {
		return "turn"
	}
	return "turns"
}

func notifyCompactTitle(agent, project string) string {
	agent = strings.TrimSpace(agent)
	project = strings.TrimSpace(project)
	if agent == "" {
		return firstNonEmptyTrimmed(project, "AgentWorks")
	}
	if project != "" && !strings.EqualFold(project, agent) {
		return agent + " · " + project
	}
	return agent
}

func notifyText(event string, chat notifyChat, snippet string, hasNextSteps bool, turnCount int) (string, string) {
	snippet = cleanNotificationSnippet(snippet, notifySnippetMaxRunes)
	switch event {
	case notifyEventFailed:
		title := chat.agent + " couldn't finish"
		if chat.crew != "" && !strings.EqualFold(chat.crew, chat.agent) {
			title += " · " + chat.crew
		}
		return title, firstNonEmptyTrimmed(snippet, "Tap to see what happened.")
	case notifyEventNeedsYou:
		title := chat.agent + " needs you"
		if chat.crew != "" && !strings.EqualFold(chat.crew, chat.agent) {
			title += " · " + chat.crew
		}
		return title, firstNonEmptyTrimmed(snippet, "It's asking you something.")
	default:
		if snippet != "" {
			return notifyCompactTitle(chat.agent, chat.crew), snippet
		}
		what, body := " finished", "Tap to open the chat."
		if hasNextSteps {
			what, body = " has next steps", "Tap to pick a next step."
		} else if turnCount > 0 {
			body = fmt.Sprintf("Finished in %d %s. Tap to open chat.", turnCount, notifyPluralTurn(turnCount))
		}
		title := chat.agent + what
		if chat.crew != "" && !strings.EqualFold(chat.crew, chat.agent) {
			title += " · " + chat.crew
		}
		return title, body
	}
}

func (api *StreamingAPI) notifySend(ctx context.Context, job notifyJob) {
	if len(job.direct) > 0 {
		for _, d := range job.direct {
			rec, err := readNotifyRecord(d.user)
			if err == nil && job.event == notifyEventNeedsYou && rec.Prefs.NeedsMeOff {
				log.Printf("[NOTIFY] user=%s event=%s session=%s result=skipped reason=needs_me_off", logUsernameForUserID(d.user), job.event, job.session)
				continue
			}
			// Emit a lightweight in-app sound alert to the user's live stream for regular direct alerts
			// (e.g. Team Needs-you cards), even when OS/Web Push is off. Skip webOnly Mac-relay jobs so
			// desktop browser tabs sitting behind the Mac app do not chime for local Mac turns.
			if !d.webOnly {
				livefeed.Default.PublishSoundAlert(d.user, job.session, "", job.event)
			}
			if err != nil {
				continue
			}
			msg := d.msg
			msg.Event = job.event
			api.notifyDeliverUser(ctx, rec, job, msg, d.webOnly, notifyChatScope{teamNeedID: job.teamNeedID})
		}
		return
	}
	chat := api.notifyChatFor(ctx, job)
	title, body := notifyText(job.event, chat, job.snippet, job.hasNextSteps, job.turnCount)
	// Emit in-app sound alert to the chat owner's live stream regardless of whether OS/Web Push devices are registered.
	if chat.owner != "" {
		ownerRec, err := readNotifyRecord(chat.owner)
		if err != nil || job.event != notifyEventNeedsYou || !ownerRec.Prefs.NeedsMeOff {
			livefeed.Default.PublishSoundAlert(chat.owner, job.session, chat.project, job.event)
		}
	}
	for _, rec := range notifyRecordsWithDevices() {
		user := rec.UserID
		if user != chat.owner && rec.Prefs.Chats != "all" {
			continue
		}
		if job.event == notifyEventNeedsYou && rec.Prefs.NeedsMeOff {
			log.Printf("[NOTIFY] user=%s event=%s session=%s result=skipped reason=needs_me_off", logUsernameForUserID(user), job.event, job.session)
			continue
		}
		if !api.notifyCanSee(ctx, user, chat, job.session) {
			if user == chat.owner || rec.Prefs.Chats == "all" && chat.found && chat.project != "" {
				log.Printf("[NOTIFY] user=%s event=%s session=%s result=skipped reason=no_access", logUsernameForUserID(user), job.event, job.session)
			}
			continue
		}
		if user != chat.owner {
			livefeed.Default.PublishSoundAlert(user, job.session, chat.project, job.event)
		}
		if job.event == notifyEventFinished && notifyShouldSkipFinishedBurst(user, job.session, title, body) {
			log.Printf("[NOTIFY] user=%s event=%s session=%s result=skipped reason=recent_duplicate", logUsernameForUserID(user), job.event, job.session)
			continue
		}
		api.notifyDeliverUser(ctx, rec, job, notifyMessage{Title: title, Body: body, Route: chat.route, Session: job.session, Event: job.event}, false, notifyChatScope{chatScoped: true, chatOwner: chat.owner})
	}
}

// notifyDeliverUser applies a single coherent Mac-vs-Phone routing decision per user
// (phone_mode, quiet hours, mobile-active Mac mute, Mac-active with 45s fallback, and
// finished burst coalescing) so a required alert is never suppressed on both destinations.
func (api *StreamingAPI) notifyDeliverUser(ctx context.Context, rec notifyRecord, job notifyJob, baseMsg notifyMessage, webOnly bool, scope notifyChatScope) {
	user := rec.UserID
	var macDevices []notifyDevice
	var webDevices []notifyDevice
	for _, device := range rec.Devices {
		if device.Kind == notifyKindWeb {
			webDevices = append(webDevices, device)
		} else if !webOnly {
			macDevices = append(macDevices, device)
		}
	}

	inQuietHours := !baseMsg.Urgent && notifyInQuietHours(rec.Prefs, notifyNowFn())
	phoneMode := notifyNormalizePhoneMode(rec.Prefs.PhoneMode)
	phoneBlockedByPrefs := !baseMsg.Urgent && (inQuietHours || (phoneMode == apicontract.NotifyPhoneModeApprovalsOnly && job.event == notifyEventFinished))
	phoneEligible := len(webDevices) > 0 && !phoneBlockedByPrefs

	phoneActive := !baseMsg.Urgent && notifyUserActiveOnPhone(user)
	phoneFocusedHere := !baseMsg.Urgent && notifyPhoneFocusedOnSession(user, job.session)
	activeOnMac := notifyUserActiveOnMac(ctx, user)
	if job.macActive != nil {
		activeOnMac = *job.macActive
	}
	macFocusedHere := !baseMsg.Urgent && notifyAnyMacFocusedOnSession(user, job.session)

	// 1. User is actively on a mobile device and phone can handle this alert (or is focused on
	//    this exact chat): mute Mac and route directly to phone without mac_active suppression.
	if phoneActive && (phoneEligible || phoneFocusedHere) {
		for _, device := range macDevices {
			m := baseMsg
			m.Sound = device.Sound
			api.notifyDeliverMac(ctx, user, device, job, m, true)
		}
		if !phoneEligible {
			return
		}
		if !baseMsg.Urgent && notifyTryCoalesceWebFinished(api, user, job, baseMsg, scope) {
			return
		}
		for _, device := range webDevices {
			m := baseMsg
			m.Sound = device.Sound
			api.notifyDeliverWebWithReason(ctx, user, device, job, m, "")
		}
		return
	}

	// 2. Deliver to Mac devices first and observe whether Mac actually handled the alert.
	macSentAny := false
	macFocusedAny := false
	for _, device := range macDevices {
		m := baseMsg
		m.Sound = device.Sound
		outcome := api.notifyDeliverMac(ctx, user, device, job, m, false)
		if outcome == "sent" {
			macSentAny = true
		} else if outcome == "focused" {
			macFocusedAny = true
		}
	}

	if len(webDevices) == 0 {
		return
	}

	// 3. Evaluate web/phone delivery.
	webSentReason := ""
	if !baseMsg.Urgent {
		if inQuietHours {
			log.Printf("[NOTIFY] user=%s event=%s session=%s result=skipped reason=quiet_hours", logUsernameForUserID(user), job.event, job.session)
			return
		}
		if phoneMode == apicontract.NotifyPhoneModeApprovalsOnly && job.event == notifyEventFinished {
			log.Printf("[NOTIFY] user=%s event=%s session=%s result=skipped reason=approvals_only", logUsernameForUserID(user), job.event, job.session)
			return
		}
		// webOnly jobs come from the Mac relay where the local Mac app already handles its own desktop alert.
		macHandled := webOnly || macSentAny || macFocusedAny || macFocusedHere
		if phoneMode != apicontract.NotifyPhoneModeAlways && activeOnMac {
			if macHandled {
				if job.event == notifyEventNeedsYou || job.event == notifyEventFailed {
					if macFocusedAny || macFocusedHere {
						log.Printf("[NOTIFY] user=%s event=%s session=%s result=skipped reason=mac_focused", logUsernameForUserID(user), job.event, job.session)
					} else {
						notifySchedulePhoneFallback(api, user, job.session, job.event, baseMsg, scope)
					}
				} else {
					log.Printf("[NOTIFY] user=%s event=%s session=%s result=skipped reason=mac_active", logUsernameForUserID(user), job.event, job.session)
				}
				return
			}
			// No Mac device was online to receive the alert — fall through to phone instead of dropping both.
			webSentReason = "mac_offline_fallback"
		}
		if notifyTryCoalesceWebFinished(api, user, job, baseMsg, scope) {
			return
		}
	}
	for _, device := range webDevices {
		m := baseMsg
		m.Sound = device.Sound
		api.notifyDeliverWebWithReason(ctx, user, device, job, m, webSentReason)
	}
}

func (api *StreamingAPI) notifyDeliver(ctx context.Context, user string, device notifyDevice, job notifyJob, msg notifyMessage) {
	if device.Kind == notifyKindWeb {
		if !msg.Urgent && notifyUserActiveOnMac(ctx, user) && !notifyUserActiveOnPhone(user) {
			log.Printf("[NOTIFY] user=%s device=%.8s kind=%s event=%s session=%s result=skipped reason=mac_active", logUsernameForUserID(user), device.ID, device.Kind, job.event, job.session)
			return
		}
		api.notifyDeliverWebWithReason(ctx, user, device, job, msg, "")
		return
	}
	muteForPhone := !msg.Urgent && notifyUserActiveOnPhone(user)
	api.notifyDeliverMac(ctx, user, device, job, msg, muteForPhone)
}

func (api *StreamingAPI) notifyDeliverMac(ctx context.Context, user string, device notifyDevice, job notifyJob, msg notifyMessage, muteForPhone bool) string {
	result, reason := "sent", ""
	defer func() {
		log.Printf("[NOTIFY] user=%s device=%.8s kind=%s event=%s session=%s result=%s reason=%s", logUsernameForUserID(user), device.ID, device.Kind, job.event, job.session, result, firstNonEmptyTrimmed(reason, "-"))
		if result == "sent" {
			_, _ = updateNotifyRecord(user, func(rec *notifyRecord) error {
				if at := slices.IndexFunc(rec.Devices, func(d notifyDevice) bool { return d.ID == device.ID }); at >= 0 {
					rec.Devices[at].LastSent = time.Now().UTC().Format(time.RFC3339)
				}
				return nil
			})
		}
	}()
	if !msg.Urgent && notifyFocused(device.ID, user, job.session, true) {
		result, reason = "skipped", "focused"
		return "focused"
	}
	if !msg.Urgent && muteForPhone {
		result, reason = "skipped", "phone_active"
		return "phone_active"
	}
	target := device.ID
	if IsLocalMode() {
		target = notifyMacAppDevice
	}
	if !notifyStreamSend(target, msg) {
		result, reason = "skipped", "offline"
		return "offline"
	}
	return "sent"
}

func (api *StreamingAPI) notifyDeliverWebWithReason(ctx context.Context, user string, device notifyDevice, job notifyJob, msg notifyMessage, sentReason string) {
	result, reason := "sent", sentReason
	defer func() {
		log.Printf("[NOTIFY] user=%s device=%.8s kind=%s event=%s session=%s result=%s reason=%s", logUsernameForUserID(user), device.ID, device.Kind, job.event, job.session, result, firstNonEmptyTrimmed(reason, "-"))
		if result == "sent" {
			_, _ = updateNotifyRecord(user, func(rec *notifyRecord) error {
				if at := slices.IndexFunc(rec.Devices, func(d notifyDevice) bool { return d.ID == device.ID }); at >= 0 {
					rec.Devices[at].LastSent = time.Now().UTC().Format(time.RFC3339)
				}
				return nil
			})
		}
	}()
	if !msg.Urgent && notifyFocused(device.ID, user, job.session, false) {
		result, reason = "skipped", "focused"
		return
	}
	status, err := notifyWebPushFn(ctx, device, msg)
	switch {
	case status == http.StatusNotFound || status == http.StatusGone:
		result, reason = "skipped", "gone"
		_, _ = updateNotifyRecord(user, func(rec *notifyRecord) error {
			rec.Devices = slices.DeleteFunc(rec.Devices, func(d notifyDevice) bool { return d.ID == device.ID })
			return nil
		})
	case err != nil || status >= 300:
		result, reason = "error", fmt.Sprintf("status_%d", status)
		if err != nil {
			reason = "unreachable"
		}
	}
}

var notifyWebPushFn = notifyWebPush

func notifyWebPush(ctx context.Context, device notifyDevice, msg notifyMessage) (int, error) {
	vapid, err := notifyVAPIDPair()
	if err != nil {
		return 0, err
	}
	payload, _ := json.Marshal(msg)
	subscriber := "notifications@example.com" // the library adds mailto: unless it is an https URL
	if public := strings.TrimRight(os.Getenv("PUBLIC_URL"), "/"); strings.HasPrefix(public, "https://") {
		subscriber = public
	}
	send, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, err := webpush.SendNotificationWithContext(send, payload, &webpush.Subscription{Endpoint: device.Endpoint, Keys: webpush.Keys{P256dh: device.P256dh, Auth: device.Auth}},
		&webpush.Options{Subscriber: subscriber, VAPIDPublicKey: vapid.Public, VAPIDPrivateKey: vapid.Private, TTL: 3600, Urgency: webpush.UrgencyHigh})
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}

// --- The Mac app's relay of its company servers ---

var notifyRelayKick = make(chan struct{}, 1)

func (api *StreamingAPI) kickNotifyRelays() {
	select {
	case notifyRelayKick <- struct{}{}:
	default:
	}
}

// runNotifyRelays keeps, for this Mac's person while a Mac device is on, its device registered on each company server
// it is signed in to and one stream from each, forwarding their messages to the Mac app; turning the bell off removes
// the device there too.
func (api *StreamingAPI) runNotifyRelays(ctx context.Context) {
	type relay struct {
		device string
		stop   context.CancelFunc
	}
	relays := map[string]relay{} // connection id -> its stream
	registered := map[string]string{}
	for ctx.Err() == nil {
		owner := GetDefaultUserID()
		rec, _ := readNotifyRecord(owner)
		var mac *notifyDevice
		for i := range rec.Devices {
			if rec.Devices[i].Kind == notifyKindMac {
				mac = &rec.Devices[i]
				break
			}
		}
		connections, _ := readDesktopConnections(owner)
		live := map[string]bool{}
		for _, c := range connections {
			live[c.ID] = true
			if mac == nil {
				if device := registered[c.ID]; device != "" {
					call, done := context.WithTimeout(ctx, 15*time.Second)
					if resp, err := crewTeamRemoteDo(call, owner, c, http.MethodDelete, "/api/notifications/devices/"+url.PathEscape(device), "application/json", nil); err == nil {
						resp.Body.Close()
						delete(registered, c.ID)
					}
					done()
				}
				continue
			}
			if registered[c.ID] != mac.ID {
				body, _ := json.Marshal(map[string]any{"id": mac.ID, "kind": notifyKindMac, "label": mac.Label, "sound": mac.Sound})
				call, done := context.WithTimeout(ctx, 15*time.Second)
				resp, err := crewTeamRemoteDo(call, owner, c, http.MethodPost, "/api/notifications/devices", "application/json", bytes.NewReader(body))
				done()
				if err != nil {
					log.Printf("[NOTIFY] relay connection=%.8s event=register_failed reason=%q", c.ID, err)
					continue
				}
				resp.Body.Close()
				registered[c.ID] = mac.ID
			}
			if r, ok := relays[c.ID]; !ok || r.device != mac.ID {
				if ok {
					r.stop()
				}
				streamCtx, stop := context.WithCancel(ctx)
				relays[c.ID] = relay{device: mac.ID, stop: stop}
				go notifyRelayStream(streamCtx, owner, c, mac.ID)
			}
		}
		for id, r := range relays {
			if mac == nil || !live[id] {
				r.stop()
				delete(relays, id)
			}
		}
		select {
		case <-ctx.Done():
		case <-notifyRelayKick:
		case <-time.After(30 * time.Second):
		}
	}
}

// notifyRelayStream reads one connected server's stream for this Mac and forwards each message, reconnecting.
func notifyRelayStream(ctx context.Context, owner string, c desktopConnection, device string) {
	_, streamTransport := desktopProxyTransports()
	client := &http.Client{
		Transport:     streamTransport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	for ctx.Err() == nil {
		// The token may have been renewed since this stream started (and SSH connections keep their JWT in memory).
		if fresh, lookupErr := desktopConnectionFor(owner, c.ID); lookupErr == nil {
			c = fresh
		}
		if c.Server != "" && c.Token != "" {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Server+"/api/notifications/stream?device="+url.QueryEscape(device), nil)
			if err == nil {
				req.Header.Set("Accept", "text/event-stream")
				var resp *http.Response
				if resp, err = desktopServerDo(client, owner, c, req); err == nil {
					if resp.StatusCode == http.StatusOK {
						scanner := bufio.NewScanner(resp.Body)
						event := ""
						for scanner.Scan() {
							line := scanner.Text()
							switch {
							case strings.HasPrefix(line, "event: "):
								event = strings.TrimPrefix(line, "event: ")
							case strings.HasPrefix(line, "data: ") && event == "notify":
								var msg notifyMessage
								if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &msg) == nil {
									msg.Connection = c.ID
									notifyStreamSend(notifyMacAppDevice, msg)
									log.Printf("[NOTIFY] relay connection=%.8s event=%s session=%s result=forwarded", c.ID, msg.Event, msg.Session)
								}
							case line == "":
								event = ""
							}
						}
					}
					resp.Body.Close()
				}
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(15 * time.Second):
		}
	}
}

// An explicit Main matters too: a project-only route restores the last agent.
func notifyChatRoute(project, key string) string {
	agent := "main"
	if isSideChatConversationKey(key) {
		_, agent, _ = strings.Cut(key, codeChatSideMarker)
	}
	return "/projects/" + url.PathEscape(project) + "?agent=" + url.QueryEscape(agent)
}

func notifyChatRouteForEvent(project, key, event string) string {
	base := notifyChatRoute(project, key)
	if event == notifyEventNeedsYou {
		return base + "&mobile_tab=needs"
	}
	return base + "&mobile_tab=chat"
}

const (
	notifyFinishedBurstWindow     = 15 * time.Second
	notifyFinishedSameBodyWindow  = 2 * time.Minute
	notifyRecentFinishedMaxEntries = 512
)

type notifyRecentFinishedEntry struct {
	at    time.Time
	title string
	body  string
}

var (
	notifyRecentFinishedMu sync.Mutex
	notifyRecentFinished   = map[string]notifyRecentFinishedEntry{}
)

func resetNotifyRecentFinished() {
	notifyRecentFinishedMu.Lock()
	notifyRecentFinished = map[string]notifyRecentFinishedEntry{}
	notifyRecentFinishedMu.Unlock()
}

// notifyShouldSkipFinishedBurst suppresses rapid duplicate finished pushes for the same (user, session)
// (e.g., back-to-back running->idle flickers within 15s or identical replay within 2m) without touching
// needs_you or failed alerts (#6892).
func notifyShouldSkipFinishedBurst(user, session, title, body string) bool {
	if user == "" || session == "" {
		return false
	}
	now := time.Now()
	key := user + "|" + session
	notifyRecentFinishedMu.Lock()
	defer notifyRecentFinishedMu.Unlock()
	if prev, ok := notifyRecentFinished[key]; ok {
		age := now.Sub(prev.at)
		if age < notifyFinishedBurstWindow {
			return true
		}
		if age < notifyFinishedSameBodyWindow && prev.title == title && prev.body == body {
			return true
		}
	}
	if len(notifyRecentFinished) >= notifyRecentFinishedMaxEntries {
		for k, v := range notifyRecentFinished {
			if now.Sub(v.at) >= notifyFinishedSameBodyWindow {
				delete(notifyRecentFinished, k)
			}
		}
	}
	notifyRecentFinished[key] = notifyRecentFinishedEntry{at: now, title: title, body: body}
	return false
}

func notifyMacRelayAgentParam(owner, project, tabID string) string {
	tabID = strings.TrimSpace(tabID)
	if tabID == "" || (tabID != macDefaultTab && !crewMacTabID(tabID)) {
		return ""
	}
	if crewRelayTwin(project) && owner == ownerOfCrewProjectID(project) {
		return tabID
	}
	row := crewMacTabRow(project, crewMacTeamTab{Person: owner, Tab: tabID})
	_, agentParam, _ := strings.Cut(row.ConversationKey, codeChatSideMarker)
	return agentParam
}

func notifyMacRelayRoute(owner, project, tabID, event string) string {
	base := "/projects/" + url.PathEscape(project)
	agentParam := notifyMacRelayAgentParam(owner, project, tabID)
	if event == notifyEventNeedsYou {
		if agentParam != "" {
			return base + "?agent=" + url.QueryEscape(agentParam) + "&mobile_tab=needs"
		}
		return base + "?mobile_tab=needs"
	}
	if agentParam != "" {
		return base + "?agent=" + url.QueryEscape(agentParam) + "&mobile_tab=chat"
	}
	return base + "?mobile_tab=needs"
}

func notifyMacRelayFallbackAgentName(owner, project, tabID string) string {
	if owner == "" || project == "" || tabID == "" {
		return ""
	}
	t, err := readCrewTeam(project)
	if err != nil {
		return ""
	}
	for _, a := range t.Agents {
		if a.OwnerID == owner && a.Tab == tabID && strings.TrimSpace(a.Name) != "" {
			return strings.TrimSpace(a.Name)
		}
	}
	return ""
}

func crewProjectDisplayName(ctx context.Context, project string) string {
	if project == "" {
		return ""
	}
	root := crewProjectRootByID(project)
	if root == "" {
		if route, ok := remoteRouteByID(project); ok {
			return strings.TrimSpace(route.Title)
		}
		return ""
	}
	manifest, err := readCrewProjectMetadata(ctx, crewProfileID, root)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(manifest.Title)
}

func notifyMacRelayTitle(agentName, projectName, verb string) string {
	agentName = strings.TrimSpace(agentName)
	projectName = strings.TrimSpace(projectName)
	if agentName == "" {
		return firstNonEmptyTrimmed(projectName, "Your Mac agent") + " " + verb
	}
	title := agentName + " " + verb
	if projectName != "" && !strings.EqualFold(projectName, agentName) {
		title += " · " + projectName
	}
	return title
}

// notifyMacRelayTurn notifies the owner's web/phone devices about Mac agent approvals,
// failures, and finished/next-step turns when the user is away from their Mac (#6881, #6892).
// Suppressed whenever the user is actively working on their Mac (mac_active=true).
// Includes the agent name, a cleaned 1-line snippet, and a direct route to that agent's chat;
// Mac devices are skipped to avoid duplicate local alerts.
func notifyMacRelayTurn(owner, project, conversation, prevState, nextState string, meta crewRelayTurnMeta) {
	if IsLocalMode() || owner == "" || project == "" || conversation == "" {
		return
	}
	session := crewChatSessionID(project, conversation)
	if prevState == "waiting" && nextState != "waiting" {
		notifyCancelPhoneFallback(owner, session, "state_"+nextState)
	}
	activeOnMac := crewUserActiveOnMac(owner)
	if meta.macActive != nil {
		activeOnMac = *meta.macActive
	}
	agentName := strings.TrimSpace(meta.agentName)
	if agentName == "" && meta.tabID != "" {
		agentName = notifyMacRelayFallbackAgentName(owner, project, meta.tabID)
	}
	projectName := firstNonEmptyTrimmed(crewProjectDisplayName(context.Background(), project), "Your Mac")
	var event, title, body string
	switch {
	case nextState == "waiting" && prevState != "waiting":
		event = notifyEventNeedsYou
		title = notifyMacRelayTitle(agentName, projectName, "needs you")
		body = firstNonEmptyTrimmed(cleanNotificationSnippet(meta.prompt, notifySnippetMaxRunes), "Waiting for your approval on your Mac.")
	case nextState == "idle" && (prevState == "running" || prevState == "waiting"):
		outcome := normalizeCrewRelayOutcome(meta.outcome)
		if outcome == "stopped" {
			log.Printf("[NOTIFY] user=%s project=%s session=%s event=finished result=skipped reason=stopped", logUsernameForUserID(owner), project, session)
			return
		}
		if meta.agentMessageOnlyTurn {
			log.Printf("[NOTIFY] user=%s project=%s session=%s event=finished result=skipped reason=agent_message_only", logUsernameForUserID(owner), project, session)
			return
		}
		if outcome == "failed" {
			event = notifyEventFailed
			title = notifyMacRelayTitle(agentName, projectName, "couldn't finish")
			body = firstNonEmptyTrimmed(cleanNotificationSnippet(meta.lastLine, notifySnippetMaxRunes), "Tap to see what happened.")
		} else if meta.hasNextSteps {
			event = notifyEventFinished
			snippet := firstNonEmptyTrimmed(cleanNotificationSnippet(meta.prompt, notifySnippetMaxRunes), cleanNotificationSnippet(meta.lastLine, notifySnippetMaxRunes))
			if snippet != "" {
				title = notifyCompactTitle(firstNonEmptyTrimmed(agentName, projectName), projectName)
				body = snippet
			} else {
				title = notifyMacRelayTitle(agentName, projectName, "has next steps")
				body = "Tap to pick a next step."
			}
		} else {
			event = notifyEventFinished
			snippet := cleanNotificationSnippet(meta.lastLine, notifySnippetMaxRunes)
			if snippet != "" {
				title = notifyCompactTitle(firstNonEmptyTrimmed(agentName, projectName), projectName)
				body = snippet
			} else {
				title = notifyMacRelayTitle(agentName, projectName, "finished")
				if meta.turnCount > 0 {
					body = fmt.Sprintf("Finished in %d %s. Tap to open chat.", meta.turnCount, notifyPluralTurn(meta.turnCount))
				} else {
					body = "Tap to open the chat."
				}
			}
		}
	default:
		return
	}
	if event == notifyEventFinished && notifyShouldSkipFinishedBurst(owner, session, title, body) {
		log.Printf("[NOTIFY] user=%s project=%s session=%s event=%s result=skipped reason=recent_duplicate", logUsernameForUserID(owner), project, session, event)
		return
	}
	route := notifyMacRelayRoute(owner, project, meta.tabID, event)
	activeFlag := activeOnMac
	notifyEnqueue(notifyJob{
		event:     event,
		session:   session,
		owner:     owner,
		macActive: &activeFlag,
		direct: []notifyDirect{{
			user:    owner,
			webOnly: true,
			msg:     notifyMessage{Title: title, Body: body, Route: route, Session: session},
		}},
	})
}

// notifyTeamNeedCreated sends a privacy-safe Needs-you notification when an agent posts a Team or solo Needs-you card for a person.
func notifyTeamNeedCreated(forUserID, projectID, requestID, agentName string) {
	if forUserID == "" || projectID == "" {
		return
	}
	projectName := crewProjectDisplayName(context.Background(), projectID)
	title := firstNonEmptyTrimmed(agentName, "An agent") + " needs you"
	if projectName != "" && projectName != agentName {
		title += " · " + projectName
	}
	route := "/projects/" + url.PathEscape(projectID) + "?mobile_tab=needs"
	needSession := notifyTeamNeedSession(projectID, requestID)
	notifyEnqueue(notifyJob{
		event:      notifyEventNeedsYou,
		session:    needSession,
		owner:      forUserID,
		teamNeedID: strings.TrimSpace(requestID),
		direct: []notifyDirect{{
			user: forUserID,
			msg:  notifyMessage{Title: title, Body: "Tap to review and answer.", Route: route, Session: needSession},
		}},
	})
}
