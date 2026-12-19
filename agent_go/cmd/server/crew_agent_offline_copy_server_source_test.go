package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/chatlog"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// #9123: every server turn sync checked the source chat by reading and decoding its whole history. The owner check now
// reads the header alone, and the history log only when returns wait. The log here is a directory, so reading it fails.
func TestCrewOfflineSourceFileReadsHistoryOnlyForWaitingReturns(t *testing.T) {
	full := filepath.Join(t.TempDir(), "chat.json")
	header := `{"user_id":"owner","session_id":"s1","history_log":"jsonl-v1","history_count":3,"history_tail":true,"conversation_history":[]}`
	if err := os.WriteFile(full, []byte(header), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(chatlog.HistoryLogPath(full), 0700); err != nil {
		t.Fatal(err)
	}
	if accepted, read, err := crewOfflineSourceFileAccepted(full, "owner", "s1", "", ""); err != nil || accepted || read != "header" {
		t.Fatal("owner check read past the header", accepted, read, err)
	}
	if _, _, err := crewOfflineSourceFileAccepted(full, "teammate", "s1", "", ""); !errors.Is(err, errCrewOfflineSourceChanged) {
		t.Fatal("another person's chat passed the owner check", err)
	}
	if _, read, err := crewOfflineSourceFileAccepted(full, "owner", "s1", "returned answer", "receipt"); err == nil || read != "header+log" {
		t.Fatal("waiting returns did not read the history log", read, err)
	}
}

// The real persisted server source is captured privately only after explicit
// intent; retries append no duplicate bytes and a foreign/corrupt owner refuses.
func TestCrewOfflineServerSourceSharedOnlyAndDeltaCapture(t *testing.T) {
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	env := newTriggerLinkEnv(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	ctx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner"})
	root := crewProjectRootByID("alpha")
	record := ProductConversationRecord{ProfileID: crewProfileID, ConversationKey: "alpha:chat:source", ConversationID: "conversation-server-source", SessionID: "server-source-session", WorkspacePath: root}
	key := productConversationRegistryEntryKey(crewProfileID, record.ConversationKey)
	store := defaultProductConversationRegistryStore()
	if err := store.writeDocument(ctx, productConversationRegistryPath("owner"), productConversationRegistryDocument{Entries: map[string]ProductConversationRecord{key: record}, Agents: map[string]ProductAgentIdentity{key: {Name: "Source"}}}); err != nil {
		t.Fatal(err)
	}
	// The source starts Only me, as the Team registry lists a new server agent.
	private := false
	blank, err := readCrewTeamOrNew("alpha", "owner")
	if err != nil {
		t.Fatal(err)
	}
	if err := assignCrewTeamAgentIDs(blank, []crewTeamAgentsPerson{{UserID: "owner", Agents: []crewTeamAgent{{Tab: crewAgentKeyTab(record.ConversationKey), ChatKey: record.ConversationKey, Name: "Source", Place: "server", initialInTeam: &private}}}}); err != nil {
		t.Fatal(err)
	}
	team, err := readCrewTeam("alpha")
	source, found := team.registeredAgent("owner", record.ConversationKey)
	if err != nil || !found || source.InTeam {
		t.Fatal("source registration", err)
	}
	id := source.ID
	message := func(role llmtypes.ChatMessageType, text string) llmtypes.MessageContent {
		return llmtypes.MessageContent{Role: role, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: text}}}
	}
	history := []llmtypes.MessageContent{message(llmtypes.ChatMessageTypeSystem, "PRIVATE SYSTEM FIXTURE"), message(llmtypes.ChatMessageTypeHuman, "source question")}
	path, ok := workProjectChatHistoryConversationPath("owner", root, record.SessionID, time.Now())
	if !ok {
		t.Fatal("no source history path")
	}
	persist := func(person string) {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"user_id": person, "session_id": record.SessionID, "conversation_history": history})
		if err := writeRawFileToWorkspace(ctx, path, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	persist("owner")
	if err := env.api.syncCrewOfflineServerTurn(ctx, "owner", record.SessionID, root); err != nil {
		t.Fatal(err)
	}
	dir, err := crewOfflineDirectory("alpha", id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "history.json")); !os.IsNotExist(err) {
		t.Fatal("Only me source copied online", err)
	}
	// Sharing it with the Team (Team on) is what turns on its online copy.
	team.On = true
	source.InTeam = true
	team.Agents[id] = source
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	if err := env.api.syncCrewOfflineServerTurn(ctx, "owner", record.SessionID, root); err != nil {
		t.Fatal("capture", err)
	}
	binding := crewOfflineBinding{Provider: "agentworks", Session: record.SessionID, Attachment: record.ConversationID}
	first, err := readCrewOfflineHistory(dir, binding)
	if err != nil || first.Revision != 1 || first.Offset == 0 || first.Offset != first.SourceSize {
		t.Fatal("incomplete initial source", err)
	}
	var projected bytes.Buffer
	for _, batch := range first.Batches {
		if err := assembleChunked(filepath.Join(dir, "chunks"), batch, &projected); err != nil {
			t.Fatal(err)
		}
	}
	if bytes.Contains(projected.Bytes(), []byte("PRIVATE SYSTEM FIXTURE")) || !bytes.Contains(projected.Bytes(), []byte("source question")) {
		t.Fatal("incorrect source projection")
	}
	if err := env.api.syncCrewOfflineServerTurn(ctx, "owner", record.SessionID, root); err != nil {
		t.Fatal(err)
	}
	unchanged, err := readCrewOfflineHistory(dir, binding)
	if err != nil || unchanged.Revision != first.Revision || unchanged.Offset != first.Offset {
		t.Fatal("retry duplicated bytes", err)
	}
	history = append(history, message(llmtypes.ChatMessageTypeAI, "source answer"))
	persist("owner")
	if err := env.api.syncCrewOfflineServerTurn(ctx, "owner", record.SessionID, root); err != nil {
		t.Fatal("append", err)
	}
	appended, err := readCrewOfflineHistory(dir, binding)
	if err != nil || appended.Revision != first.Revision+1 || appended.Offset <= first.Offset || appended.Batches[0].Hash != first.Batches[0].Hash {
		t.Fatal("not an appended delta", err)
	}
	// #7895: once every copy has the journal, the source keeps only the 4 KB before the confirmed offset.
	journal := crewOfflineSourceJournalDir(record)
	history = append(history, message(llmtypes.ChatMessageTypeAI, strings.Repeat("long answer ", 1200)))
	persist("owner")
	if err := env.api.syncCrewOfflineServerTurn(ctx, "owner", record.SessionID, root); err != nil {
		t.Fatal("large append", err)
	}
	long, err := readCrewOfflineHistory(dir, binding)
	kept, _ := os.Stat(filepath.Join(journal, "messages.jsonl"))
	base, _ := crewOfflineJournalBase(journal)
	if err != nil || kept == nil || kept.Size() != crewOfflineTailKeep || base != long.Offset-crewOfflineTailKeep {
		t.Fatal("journal not trimmed to the confirmed tail", err, base)
	}
	history = append(history, message(llmtypes.ChatMessageTypeHuman, "after trim"))
	persist("owner")
	if err := env.api.syncCrewOfflineServerTurn(ctx, "owner", record.SessionID, root); err != nil {
		t.Fatal("append after trim", err)
	}
	if after, err := readCrewOfflineHistory(dir, binding); err != nil || after.Revision != long.Revision+1 || after.Offset != after.SourceSize {
		t.Fatal("trimmed journal did not keep appending", err)
	}
	// #8541: ending the pair removes the copy at once (pruneCrewSyncedChats) and nothing is copied while unpaired.
	source.InTeam = false
	team.Agents[id] = source
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := env.api.syncCrewOfflineServerTurn(ctx, "owner", record.SessionID, root); err != nil {
		t.Fatal("unpaired capture", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "history.json")); !os.IsNotExist(err) {
		t.Fatal("an unpaired chat was copied again", err)
	}
	// Pairing again needs bytes before the kept tail. The same capture resets the copy and uploads the whole chat:
	// a re-pair runs no turn, so waiting for the next one left the teammate refused with not_synced.
	source.InTeam = true
	team.Agents[id] = source
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	if err := env.api.syncCrewOfflineServerTurn(ctx, "owner", record.SessionID, root); err != nil {
		t.Fatal("re-pair upload", err)
	}
	appended, err = readCrewOfflineHistory(dir, binding)
	projected.Reset()
	for _, batch := range appended.Batches {
		if err := assembleChunked(filepath.Join(dir, "chunks"), batch, &projected); err != nil {
			t.Fatal(err)
		}
	}
	if err != nil || appended.Offset != appended.SourceSize || crewOfflineRewindPending(record) || !bytes.Contains(projected.Bytes(), []byte("source question")) || !bytes.Contains(projected.Bytes(), []byte("after trim")) {
		t.Fatal("reset did not upload the whole chat again", err)
	}
	persist("other")
	if err := env.api.syncCrewOfflineServerTurn(ctx, "owner", record.SessionID, root); err == nil {
		t.Fatal("foreign history imported")
	}
	final, err := readCrewOfflineHistory(dir, binding)
	if err != nil || final.Revision != appended.Revision {
		t.Fatal("refusal changed source", err)
	}
	// Cloud handback uses the same durable human receipt, not capture selection.
	persist("owner")
	firstReturn := crewOfflineReturnedAnswer{ID: "cloud-reply-1", At: time.Now().UTC(), Asker: "other", Question: "source question", Answer: "cloud reply"}
	if err := appendCrewOfflineReturn("alpha", id, dir, binding, firstReturn); err != nil {
		t.Fatal(err)
	}
	// Unsharing stops capture; the handback still reaches the owner.
	source.InTeam = false
	team.Agents[id] = source
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	literal := crewOfflineAppHandbackInput(ctx, "owner", record, "owner's next request")
	if literal == "owner's next request" || !strings.Contains(literal, "source question") {
		t.Fatal("cloud return not injected")
	}
	foreignCtx := context.WithValue(ctx, UserContextKey, &UserClaims{UserID: "other"})
	if got := crewOfflineAppHandbackInput(foreignCtx, "other", record, "unchanged"); got != "unchanged" {
		t.Fatal("foreign turn read return")
	}
	scopedCtx := context.WithValue(ctx, UserContextKey, &UserClaims{UserID: "owner", Scope: "run"})
	if got := crewOfflineAppHandbackInput(scopedCtx, "owner", record, "unchanged"); got != "unchanged" {
		t.Fatal("scoped turn read return")
	}
	block := crewOfflineAppReturnsText([]crewOfflineReturnedAnswer{firstReturn})
	history = append(history, message(llmtypes.ChatMessageTypeAI, block))
	persist("owner")
	if _, err := crewOfflineCloudHandback(ctx, "owner", record); err != nil {
		t.Fatal(err)
	}
	state, err := readCrewOfflineReturns(dir, binding)
	if err != nil || len(state.Pending) != 1 {
		t.Fatal("assistant echo acknowledged return", err)
	}
	secondReturn := crewOfflineReturnedAnswer{ID: "cloud-reply-2", At: time.Now().UTC(), Asker: "other", Question: "later source question", Answer: "later cloud reply"}
	if err := appendCrewOfflineReturn("alpha", id, dir, binding, secondReturn); err != nil {
		t.Fatal(err)
	}
	if got := crewOfflineAppHandbackInput(ctx, "owner", record, "next"); strings.Contains(got, "later source question") {
		t.Fatal("pending batch receipt changed under unaccepted input")
	}
	history = append(history, message(llmtypes.ChatMessageTypeHuman, block+"\nowner's next request"))
	persist("owner")
	if err := env.api.syncCrewOfflineServerTurn(ctx, "owner", record.SessionID, root); err != nil {
		t.Fatal("cloud receipt worker", err)
	}
	state, err = readCrewOfflineReturns(dir, binding)
	if err != nil || len(state.Pending) != 1 || state.Pending[0].ID != secondReturn.ID || len(state.Acknowledged) != 1 || state.Acknowledged[0] != firstReturn.ID {
		t.Fatal("wrong return acknowledgment", err)
	}
	// #9123: the hand-back's source check keeps its answers (header-only reading is pinned in the test below).
	if accepted, _, err := crewOfflineCloudSourceAccepted("owner", record, "", ""); err != nil || accepted {
		t.Fatal("nothing waiting was accepted", accepted, err)
	}
	if accepted, _, err := crewOfflineCloudSourceAccepted("owner", record, block, crewOfflineAppReturnsReceipt([]crewOfflineReturnedAnswer{firstReturn})); err != nil || !accepted {
		t.Fatal("saved human receipt not found", accepted, err)
	}
	afterReceipt, err := readCrewOfflineHistory(dir, binding)
	if err != nil || afterReceipt.Revision != appended.Revision {
		t.Fatal("handback required upload selection", err)
	}
	// A deleted chat's journal goes with it; a week-old folder of a conversation no chat has is swept.
	orphan := filepath.Join(filepath.Dir(filepath.Dir(journal)), "conversation-deleted-earlier", "0123456789abcdef")
	if err := os.MkdirAll(orphan, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphan, "messages.jsonl"), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if removed, _, _ := sweepCrewOfflineSourceJournals(ctx, "alpha", time.Now().Add(crewOfflineOrphanAge+time.Hour)); removed != 1 {
		t.Fatal("orphan journal not swept", removed)
	}
	if _, err := os.Stat(filepath.Dir(orphan)); !os.IsNotExist(err) || !crewChatHasTeamCopy(record) {
		t.Fatal("sweep removed the wrong folder", err)
	}
	removeCrewOfflineSourceJournals([]ProductConversationRecord{record})
	if crewChatHasTeamCopy(record) {
		t.Fatal("deleted chat kept its journal")
	}

}
