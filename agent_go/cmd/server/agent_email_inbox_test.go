package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/services"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/gmailinbound"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
)

// Exercise the current Crew root and owner registry, not the retired Code paths.
func agentEmailCrewFixture(t *testing.T) (triggerLinkEnv, context.Context, string) {
	t.Helper()
	env := newTriggerLinkEnv(t)
	env.api.agentProfiles = env.svc.registry
	root := "Crew/mail-checks"
	env.mock.mu.Lock()
	env.mock.files[root+"/product.json"] = `{"schema_version":1,"product":"work","id":"mail-checks","title":"Mail checks","session_id":"sess-mail-checks"}`
	env.mock.mu.Unlock()
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "mail-checks", ProjectID: "mail-checks", OwnerID: "owner", Shared: true, Private: true, AudienceConfigured: true}); err != nil {
		t.Fatal(err)
	}
	shareCrewUsersForTest(t, root, "other")
	stubCrewLookups(t, map[string]string{root: "owner"}, nil)
	return env, internalBotRequestContext(context.Background(), "owner"), root
}

func TestInboxWatcherCheckpointAndNoPublicEventSecret(t *testing.T) {
	cfg := conditiontrigger.Config{CheckMode: "inbox", Script: "watchers/mail.py", SHA256: conditiontrigger.Hash("source"), Target: conditiontrigger.Target{Kind: "agent", Message: "Summarize the email data"}}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if !cfg.WakesOnChanges() || cfg.WakesOnEvents() {
		t.Fatal("inbox needs an internal wake, never a public unauthenticated webhook")
	}
	raw, err := inboxWatcherOutput([]byte(`{"events":[{"id":"email-1","payload":{"message":"email data"}}],"state":{"custom":1}}`), 21)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		State map[string]any `json:"state"`
	}
	if json.Unmarshal(raw, &out) != nil || out.State["inbox_cursor"] != float64(21) || out.State["custom"] != float64(1) {
		t.Fatalf("checkpoint %s", raw)
	}
}

func TestRetiredAgentEmailInboxIgnoredAndNonPersonalWatcherRejected(t *testing.T) {
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	env, ctx, root := agentEmailCrewFixture(t)
	store, err := gmailinbound.Open(filepath.Join(t.TempDir(), "mail.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	// Seed a legacy non-personal agent inbox row; startup reconciliation must deactivate it without deleting stored rows.
	legacy, err := store.EnsureInbox(ctx, gmailinbound.Inbox{
		ID:            "legacy-agent-inbox",
		ProfileID:     "work",
		ProjectID:     "mail-checks",
		WorkspacePath: root,
		OwnerID:       "owner",
		ConnectionID:  "personal",
		Address:       "owner+agent-legacy@example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	if count, err := store.NonPersonalInboxCount(ctx); err != nil || count != 1 {
		t.Fatalf("NonPersonalInboxCount = %d, %v; want 1", count, err)
	}
	if err := store.Reconcile(ctx, map[string]bool{}); err != nil {
		t.Fatal(err)
	}
	if active, err := store.Inboxes(ctx); err != nil || len(active) != 0 {
		t.Fatalf("legacy inbox remained active after reconcile: %+v %v", active, err)
	}
	if count, err := store.NonPersonalInboxCount(ctx); err != nil || count != 1 {
		t.Fatalf("legacy inbox row should be kept (not deleted): count=%d err=%v", count, err)
	}
	env.api.gmailInbound = &gmailinbound.Service{Store: store}
	// Non-personal check_mode=inbox Watchers are refused; only personal_gmail is allowed.
	c := env.svc.conditionService()
	job := productScheduleJob{
		UserID:        "owner",
		Profile:       agentprofiles.Profile{ID: "work"},
		ProjectID:     "mail-checks",
		WorkspacePath: root,
		Schedule: productschedule.Schedule{
			ID:        "legacy-inbox-watcher",
			Condition: &conditiontrigger.Config{CheckMode: "inbox", Script: "watchers/mail.py", SHA256: conditiontrigger.Hash("source"), Target: conditiontrigger.Target{Kind: "agent", Message: "Summarize"}},
		},
	}
	if err := c.authorize(ctx, job, *job.Schedule.Condition); err == nil {
		t.Fatal("non-personal inbox Watcher was allowed after Agent Email Inbox retirement")
	}
	if _, err := c.inboxSnapshot(ctx, job, nil); err == nil {
		t.Fatal("non-personal inbox snapshot succeeded after Agent Email Inbox retirement")
	}
	if err := env.api.wakeAgentInboxWatchers(ctx, legacy); err != nil {
		t.Fatalf("wakeAgentInboxWatchers ignored non-personal inbox with error: %v", err)
	}
}

type personalWatcherMailClient struct{ fetched *int }

func (c personalWatcherMailClient) List(context.Context, int64, []string, bool) ([]string, error) {
	return nil, nil
}
func (c personalWatcherMailClient) Message(ctx context.Context, id string) (gmailinbound.RawMessage, error) {
	*c.fetched++
	raw := gmailinbound.RawMessage{ID: id, ThreadID: "thread", InternalDate: fmt.Sprint(time.Now().UnixMilli())}
	raw.Payload.MimeType = "text/plain"
	raw.Payload.Body.Data = base64.RawURLEncoding.EncodeToString([]byte("PRIVATE_BODY"))
	raw.Payload.Headers = append(raw.Payload.Headers, struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}{"From", "sender@example.com"})
	return raw, nil
}
func TestPersonalGmailWatcherKeepsMailPrivateAndPinsOwnerSource(t *testing.T) {
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	env, ctx, root := agentEmailCrewFixture(t)
	env.mock.mu.Lock()
	env.mock.files["config/gmail-config.json"] = `{"connections":[{"id":"personal","personal":true,"owner_id":"owner","agent_inbox":true,"email":"owner@example.com","allow_read_access":true,"enabled":true}]}`
	env.mock.mu.Unlock()
	old := services.GetGmailService()
	t.Cleanup(func() { services.SetGmailService(old) })
	if _, err := services.InitGmailService(); err != nil {
		t.Fatal(err)
	}
	store, err := gmailinbound.Open(filepath.Join(t.TempDir(), "mail.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	fetched := 0
	env.api.gmailInbound = &gmailinbound.Service{Store: store, Client: func(context.Context, gmailinbound.Mailbox) (gmailinbound.Client, error) {
		return personalWatcherMailClient{&fetched}, nil
	}}
	c := env.svc.conditionService()
	id := "cond-" + conditiontrigger.Hash("owner\x00work\x00mail-checks\x00personal-watch")[:32]
	blocked := productScheduleJob{UserID: "owner", Profile: agentprofiles.Profile{ID: "work"}, ProjectID: "mail-checks", Schedule: productschedule.Schedule{ID: id}}
	c.wakeWorkers.Store(conditionWakeID(blocked), true)
	// A Watcher names its agent; the project chat is no stand-in for Main (#4046).
	profile, err := env.svc.registry.Resolve("work", 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	binding, _, err := resolveConversationBindingForUser(ctx, "owner", profile, "mail-checks:chat:mail")
	if err != nil {
		t.Fatal(err)
	}
	agentChat, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, "owner", profile, binding, "")
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]interface{}{"action": "create", "request_id": "personal-watch", "trigger": map[string]interface{}{"name": "Personal Gmail", "check_mode": "inbox", "email_source": "personal_gmail", "script_content": "import json\nprint(json.dumps({'events':[],'state':{}}))\n", "target": map[string]interface{}{"kind": "agent", "chat_id": "mail", "message": "Summarize selected email data"}}}
	out, err := c.manage(ctx, "owner", "work", "mail-checks", args)
	if err != nil {
		t.Fatal(err)
	}
	job, err := env.svc.Job(ctx, "owner", projectScheduleJobID("work", "mail-checks", out.(apicontract.ConditionTrigger).ID))
	if err != nil {
		t.Fatal(err)
	}
	cfg := *job.Schedule.Condition
	if retry, err := c.manage(ctx, "owner", "work", "mail-checks", args); err != nil || retry.(apicontract.ConditionTrigger).ID != id {
		t.Fatal("create retry changed pinned start", retry, err)
	}
	if !cfg.PersonalGmail() || cfg.EmailAccountID != "personal" || cfg.EmailSince == 0 || !strings.HasPrefix(job.WorkspacePath, "_users/owner/watchers/") {
		t.Fatal("source not private and server-pinned", job)
	}
	if err := c.validateTarget(ctx, job, cfg); err != nil {
		t.Fatal("Crew chat target refused", err)
	}
	source, err := c.personalGmailSource(ctx, job, cfg)
	if err != nil {
		t.Fatal(err)
	}
	source, err = c.ensurePersonalGmailSource(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	for n := 0; n < 22; n++ {
		at := time.Now().UnixMilli()
		if n == 0 {
			at = cfg.EmailSince - 1
		}
		_, err = store.StoreMessage(ctx, source, gmailinbound.Message{ID: fmt.Sprint(n), ThreadID: "thread", ReceivedAt: at, Body: "PRIVATE_BODY", Subject: "PRIVATE_SUBJECT", From: "private@example.com"})
		if err != nil {
			t.Fatal(err)
		}
	}
	saved, _ := store.Message(ctx, source.ID, "1")
	if saved.Body != "" || saved.Subject != "" || saved.From != "" {
		t.Fatal("personal content persisted", saved)
	}
	page, err := c.inboxSnapshot(ctx, job, nil)
	if err != nil || len(page.Messages) != 19 || fetched != 19 || !page.HasMore || page.Messages[0].Body != "PRIVATE_BODY" {
		t.Fatal("snapshot cutoff, page bound or body lookup failed", len(page.Messages), fetched, err)
	}
	for _, admin := range []bool{false, true} {
		setDirectoryAdmin(t, "other", admin)
		other := job
		other.UserID = "other"
		if _, err := c.personalGmailSource(context.WithValue(ctx, UserContextKey, &UserClaims{UserID: "other"}), other, cfg); err == nil {
			t.Fatal("other person or admin read owner Gmail")
		}
	}
	setDirectoryAdmin(t, "other", false)
	if _, err := c.manage(context.WithValue(ctx, UserContextKey, &UserClaims{UserID: "other"}), "other", "work", "mail-checks", map[string]interface{}{"action": "history", "id": id}); err == nil {
		t.Fatal("Run person read private Watcher history")
	}
	// The detector selects a short payload. Its source snapshot isn't the event.
	data, _ := json.Marshal(page)
	cmd := exec.CommandContext(ctx, "python3", "-c", `import json,sys
page=json.load(sys.stdin)
print(json.dumps({"events":[{"id":page["messages"][0]["id"],"payload":{"summary":"Selected information"}}],"state":{}}))`)
	cmd.Stdin = strings.NewReader(string(data))
	raw, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	raw, err = inboxWatcherOutput(raw, page.NextCursor)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "PRIVATE_BODY") || strings.Contains(string(raw), "PRIVATE_SUBJECT") {
		t.Fatal("unselected personal content reached events")
	}
	// Replace only the model turn; the real message/session adapter still runs.
	env.api.eventStore = openClientIdentityTestStore(t, "gmail-personal-watcher")
	previousTurn := agentMessageTurn
	turn := make(chan string, 1)
	agentMessageTurn = func(api *StreamingAPI, turnCtx context.Context, request map[string]interface{}, session, _ string) (internalSessionTurnResult, error) {
		select {
		case turn <- session:
		default:
		}
		return internalSessionTurnResult{}, nil
	}
	t.Cleanup(func() { agentMessageTurn = previousTurn })
	// The real chat adapter addresses the creator's Crew conversation, never a
	// Run person's chat or the private detector folder.
	if _, err = c.dispatch(conditionContext(ctx, job), cfg, conditiontrigger.Event{ID: "selected", Payload: map[string]interface{}{"summary": "Selected information"}}, "personal-selected"); err != nil {
		t.Fatal("selected chat delivery refused", err)
	}
	select {
	case session := <-turn:
		if session != agentChat.SessionID {
			t.Fatal("selected mail reached another chat", session)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("selected message did not reach model adapter")
	}
	var messages agentMessageStore
	deadline := time.Now().Add(5 * time.Second)
	for {
		messages, err = readAgentMessageStore(ctx)
		if err != nil {
			t.Fatal(err)
		}
		pending := false
		for _, conv := range messages.Conversations {
			for _, message := range conv.Messages {
				if message.Delivery == "pending" || message.Delivery == "delivering" {
					pending = true
				}
				if message.Delivery == "undeliverable" {
					t.Fatal("chat adapter delivery failed", message.Error)
				}
			}
		}
		if !pending {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("message worker did not finish before fixture cleanup")
		}
		time.Sleep(10 * time.Millisecond)
	}
	delivered := false
	for _, conv := range messages.Conversations {
		for _, ep := range conv.Endpoints {
			if ep.Kind == triggerCallerCrew && ep.ID == job.ProjectID {
				if ep.UserID != "owner" || ep.Guest != "" || !workspacePathsMatchForUser("owner", ep.Path, root) {
					t.Fatal("personal output addressed another conversation", ep)
				}
				delivered = true
			}
		}
	}
	if !delivered {
		t.Fatal("selected output did not reach creator's Crew conversation")
	}
	// Removing the last personal Watcher immediately stops broad polling.
	if _, err = c.manage(ctx, "owner", "work", "mail-checks", map[string]interface{}{"action": "update", "id": id, "expected_revision": conditionView(job.Schedule).Revision, "trigger": map[string]interface{}{"enabled": false}}); err != nil {
		t.Fatal(err)
	}
	active, _ := store.Inboxes(ctx)
	if len(active) != 0 {
		t.Fatal("paused private Watcher kept full-mailbox source", active)
	}
	// Restore the saved definition for the queued-source access assertion below.
	if _, err = c.saveCaller(ctx, job, job.Schedule); err != nil {
		t.Fatal(err)
	}
	// Account loss is checked before both another snapshot and queued dispatch.
	svc := services.GetGmailService()
	settings := svc.GetConfig()
	settings.Connections[0].AgentInbox = false
	if err = svc.SaveConfig(ctx, settings); err != nil {
		t.Fatal(err)
	}
	if _, err = c.inboxSnapshot(ctx, job, nil); err == nil {
		t.Fatal("disconnected account still read")
	}
	if _, err = c.dispatch(conditionContext(ctx, job), cfg, conditiontrigger.Event{ID: "1", Payload: map[string]interface{}{"summary": "Selected information"}}, "queued"); err == nil {
		t.Fatal("queued dispatch ignored current Gmail selection")
	}
}
