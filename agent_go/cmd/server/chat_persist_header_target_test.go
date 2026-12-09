package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/chatlog"
	workspacehandlers "github.com/manishiitg/coding-agent-loop/workspace/handlers"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/spf13/viper"
)

func setupS1DocsEnv(t *testing.T) string {
	t.Helper()
	docs := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docs)
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	priorDocs := viper.Get("docs-dir")
	viper.Set("docs-dir", docs)
	t.Cleanup(func() { viper.Set("docs-dir", priorDocs) })
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","role":"creator"}]}`)
	return docs
}

func TestResolveRestoredPersistTargetHeaderOnlySkipsHistoryLog(t *testing.T) {
	docsRoot := setupS1DocsEnv(t)

	user := "owner"
	session := "product-s1-header-only"
	convPath := filepath.ToSlash(filepath.Join("_users", user, "chat_history", "2026-12-08", chatHistoryConversationFileName(session)))
	localPath, err := fsutil.WorkspacePath(docsRoot, convPath)
	if err != nil {
		t.Fatal(err)
	}

	rt := &ChatHistoryAgentRuntime{
		Kind:            "coding_agent",
		Provider:        "claude-code",
		WorkshopMode:    "builder",
		ResumeSupported: true,
		Transport:       "sdk",
	}
	history := []llmtypes.MessageContent{
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "turn 1"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeAI, "reply 1"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "turn 2"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeAI, "reply 2"),
	}
	raw, err := json.Marshal(map[string]any{
		"session_id":           session,
		"user_id":              user,
		"workshop_mode":        "builder",
		"runtime":              rt,
		"conversation_history": history,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(localPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := chatlog.Save(localPath, raw); err != nil {
		t.Fatal(err)
	}

	// Corrupt the append-only .history.jsonl file so any full history read fails:
	// header-only target resolution must never touch .history.jsonl.
	logPath := chatlog.HistoryLogPath(localPath)
	if err := os.WriteFile(logPath, []byte("{not-json\n"), 0600); err != nil {
		t.Fatal(err)
	}

	api := &StreamingAPI{
		conversationHistory:                map[string][]llmtypes.MessageContent{},
		resumeHistorySources:               map[string]*resumeHistorySource{},
		restoredConversationPersistTargets: map[string]restoredChatHistoryPersistTarget{},
	}

	target, ok, err := api.resolveRestoredCodingConversationPersistTargetHeader(user, session, convPath, "", "", "claude-code", "builder")
	if err != nil {
		t.Fatalf("expected header-only resolve to succeed without reading .history.jsonl, got err: %v", err)
	}
	if !ok || target == nil {
		t.Fatalf("expected target ok=true, got ok=%t target=%v", ok, target)
	}
	if target.SessionID != session || target.ConversationPath != convPath {
		t.Fatalf("unexpected target identity: %+v", target)
	}
	if len(target.History) != 0 {
		t.Fatalf("expected header-only target to leave History empty, got %d messages", len(target.History))
	}

	// Remembered target lookup also stays header-only.
	remembered, ok, err := api.resolveRestoredCodingConversationPersistTargetHeader(user, session, "", "", "", "claude-code", "builder")
	if err != nil || !ok || remembered == nil || len(remembered.History) != 0 {
		t.Fatalf("expected remembered header-only resolve, got ok=%t target=%+v err=%v", ok, remembered, err)
	}

	// Incompatible provider is rejected header-only without touching .history.jsonl.
	rejected, ok, err := api.resolveRestoredCodingConversationPersistTargetHeader(user, session, convPath, "", "", "codex-cli", "builder")
	if err != nil || ok || rejected != nil {
		t.Fatalf("expected provider mismatch refusal without error, got ok=%t target=%+v err=%v", ok, rejected, err)
	}
}

func TestWindowedRestoredSessionStaysOnTailAppendWithHeaderOnlyTarget(t *testing.T) {
	docsRoot := setupS1DocsEnv(t)

	user := "owner"
	session := "product-s1-window-tail"
	convPath := filepath.ToSlash(filepath.Join("_users", user, "chat_history", "2026-12-08", chatHistoryConversationFileName(session)))
	localPath, err := fsutil.WorkspacePath(docsRoot, convPath)
	if err != nil {
		t.Fatal(err)
	}

	rt := &ChatHistoryAgentRuntime{
		Kind:            "coding_agent",
		Provider:        "claude-code",
		WorkshopMode:    "builder",
		ResumeSupported: true,
		Transport:       "sdk",
	}
	// Disk has 6 messages (3 turns); live windowed session holds only the newest 2 messages (Base=4).
	diskHistory := []llmtypes.MessageContent{
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "old 1"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeAI, "old reply 1"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "old 2"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeAI, "old reply 2"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "recent 3"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeAI, "recent reply 3"),
	}
	raw, err := json.Marshal(map[string]any{
		"session_id":           session,
		"user_id":              user,
		"workshop_mode":        "builder",
		"runtime":              rt,
		"conversation_history": diskHistory,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(localPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := chatlog.Save(localPath, raw); err != nil {
		t.Fatal(err)
	}

	var fullReads, fullWrites, tailAppends atomic.Int64
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Any("/api/documents/*filepath", func(c *gin.Context) {
		p := strings.TrimPrefix(c.Param("filepath"), "/")
		if p == convPath && c.Request.Method == http.MethodGet && c.Query("header_only") != "true" {
			fullReads.Add(1)
		}
		if p == convPath && c.Request.Method == http.MethodPut {
			fullWrites.Add(1)
		}
		if p == convPath+"/append-history" {
			tailAppends.Add(1)
		}
		workspacehandlers.HandleDocumentRequest(c)
	})
	upstream := httptest.NewServer(router)
	defer upstream.Close()
	t.Setenv("WORKSPACE_API_URL", upstream.URL)

	stat := statResumeHistory(user, "", convPath)
	if stat == nil || stat.log == nil {
		t.Fatalf("expected jsonl-v1 stat for %s", convPath)
	}
	window := append([]llmtypes.MessageContent(nil), diskHistory[4:]...)
	api := &StreamingAPI{
		conversationHistory:                map[string][]llmtypes.MessageContent{session: window},
		resumeHistorySources:               map[string]*resumeHistorySource{},
		restoredConversationPersistTargets: map[string]restoredChatHistoryPersistTarget{},
	}
	api.conversationMux.Lock()
	api.rememberResumeHistorySourceLocked(session, &resolvedResumeTarget{
		SessionID:        session,
		ConversationPath: convPath,
		Runtime:          rt,
		WorkshopMode:     "builder",
		History:          window,
		Base:             4,
		BaseTurns:        2,
		source:           stat,
	})
	api.conversationMux.Unlock()
	api.rememberRestoredConversationPersistTarget(session, restoredChatHistoryPersistTarget{
		SessionID:        session,
		ConversationPath: convPath,
		Runtime:          rt,
		WorkshopMode:     "builder",
	})

	// Turn 4 appends onto the windowed history.
	nextHistory := append(append([]llmtypes.MessageContent(nil), window...),
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "turn 4"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeAI, "reply 4"),
	)

	target, ok, err := api.resolveRestoredCodingConversationPersistTargetHeader(user, session, "", "", "", "claude-code", "builder")
	if err != nil || !ok || target == nil {
		t.Fatalf("header target resolve failed: ok=%t err=%v", ok, err)
	}
	_, tail, _, reason, _, _ := api.persistableChatTailWithReason(user, session, target.SessionID, target.ConversationPath, nextHistory)
	if reason != "" || len(tail) != 2 {
		t.Fatalf("expected clean tail-append on windowed session (reason=\"\", tail=2), got reason=%q tail=%d", reason, len(tail))
	}

	// Persist without merging full disk history and verify all 8 rows exist on disk
	// with zero full reads/writes and a single tail-append request.
	api.persistChatConversationToPathWithTerminalSession(target.SessionID, session, "multi-agent", user, nextHistory, rt, nil, target.ConversationPath)
	if fullReads.Load() != 0 || fullWrites.Load() != 0 || tailAppends.Load() != 1 {
		t.Fatalf("expected tail-append only (fullReads=0 fullWrites=0 tailAppends=1), got fullReads=%d fullWrites=%d tailAppends=%d",
			fullReads.Load(), fullWrites.Load(), tailAppends.Load())
	}
	fullData, err := chatlog.Load(localPath)
	if err != nil {
		t.Fatal(err)
	}
	var saved struct {
		History []llmtypes.MessageContent `json:"conversation_history"`
	}
	if err := json.Unmarshal(fullData, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.History) != 8 {
		t.Fatalf("expected 8 total messages on disk after windowed tail append, got %d", len(saved.History))
	}
	if saved.History[0].Parts[0].(llmtypes.TextContent).Text != "old 1" || saved.History[7].Parts[0].(llmtypes.TextContent).Text != "reply 4" {
		t.Fatalf("unexpected first/last saved messages: %+v / %+v", saved.History[0], saved.History[7])
	}
}

func TestNoSourceIdleEvictedSessionSeedsFromHeaderAndTailAppends(t *testing.T) {
	_ = setupS1DocsEnv(t)
	t.Setenv("MULTI_USER_MODE", "true")

	const (
		user    = "owner"
		session = "sess-no-source-idle"
	)
	now := time.Now().UTC()
	convPath := chatHistoryConversationPath(user, session, now)
	localPath := resolvedChatHistoryPath(chatHistoryStoragePath(convPath))
	if err := os.MkdirAll(filepath.Dir(localPath), 0o755); err != nil {
		t.Fatal(err)
	}
	rt := &ChatHistoryAgentRuntime{
		Kind:            "coding_agent",
		Provider:        "claude-code",
		WorkshopMode:    "builder",
		ResumeSupported: true,
		Transport:       "sdk",
	}
	// Seed a 10-turn (20-message) jsonl-v1 conversation on disk.
	var diskHistory []llmtypes.MessageContent
	for i := 1; i <= 10; i++ {
		diskHistory = append(diskHistory,
			llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "prior user "+string(rune('a'+i))),
			llmtypes.TextPart(llmtypes.ChatMessageTypeAI, "prior reply "+string(rune('a'+i))),
		)
	}
	raw, err := json.Marshal(map[string]any{
		"session_id":           session,
		"user_id":              user,
		"workshop_mode":        "builder",
		"runtime":              rt,
		"conversation_history": diskHistory,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := chatlog.Save(localPath, raw); err != nil {
		t.Fatal(err)
	}

	var fullReads, fullWrites, tailAppends atomic.Int64
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Any("/api/documents/*filepath", func(c *gin.Context) {
		p := strings.TrimPrefix(c.Param("filepath"), "/")
		if p == convPath && c.Request.Method == http.MethodGet && c.Query("header_only") != "true" {
			fullReads.Add(1)
		}
		if p == convPath && c.Request.Method == http.MethodPut {
			fullWrites.Add(1)
		}
		if p == convPath+"/append-history" {
			tailAppends.Add(1)
		}
		workspacehandlers.HandleDocumentRequest(c)
	})
	upstream := httptest.NewServer(router)
	defer upstream.Close()
	t.Setenv("WORKSPACE_API_URL", upstream.URL)

	// Simulate post-idle-eviction / post-restart state: resumeHistorySources is EMPTY
	// and in-memory history holds only the brand-new turn's 2 messages.
	turn11 := []llmtypes.MessageContent{
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "fresh turn 11"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeAI, "fresh reply 11"),
	}
	api := &StreamingAPI{
		conversationHistory:                map[string][]llmtypes.MessageContent{session: turn11},
		resumeHistorySources:               map[string]*resumeHistorySource{},
		restoredConversationPersistTargets: map[string]restoredChatHistoryPersistTarget{},
	}

	seeded, diskCount, overlap := api.seedResumeSourceFromHeaderTail(user, session, session, convPath, turn11)
	if !seeded || diskCount != 20 || overlap != 0 {
		t.Fatalf("seedResumeSourceFromHeaderTail = (seeded=%t diskCount=%d overlap=%d), want (true, 20, 0)", seeded, diskCount, overlap)
	}
	_, tail, _, reason, _, _ := api.persistableChatTailWithReason(user, session, session, convPath, turn11)
	if reason != "" || len(tail) != 2 {
		t.Fatalf("expected tail-appendable after header seed, got reason=%q tail=%d", reason, len(tail))
	}

	// Persist Turn 11 via tail-append (zero full reads, zero full writes).
	api.persistChatConversationToPathWithTerminalSession(session, session, "multi-agent", user, turn11, rt, nil, convPath)
	if fullReads.Load() != 0 || fullWrites.Load() != 0 || tailAppends.Load() != 1 {
		t.Fatalf("turn 11 expected fullReads=0 fullWrites=0 tailAppends=1, got %d/%d/%d",
			fullReads.Load(), fullWrites.Load(), tailAppends.Load())
	}

	// Turn 12 extends Turn 11 in memory and must stay on tail-append with Base=20.
	turn12 := append(append([]llmtypes.MessageContent(nil), turn11...),
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "fresh turn 12"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeAI, "fresh reply 12"),
	)
	api.persistChatConversationToPathWithTerminalSession(session, session, "multi-agent", user, turn12, rt, nil, convPath)
	if fullReads.Load() != 0 || fullWrites.Load() != 0 || tailAppends.Load() != 2 {
		t.Fatalf("turn 12 expected fullReads=0 fullWrites=0 tailAppends=2, got %d/%d/%d",
			fullReads.Load(), fullWrites.Load(), tailAppends.Load())
	}

	fullData, err := chatlog.Load(localPath)
	if err != nil {
		t.Fatal(err)
	}
	var saved struct {
		History []llmtypes.MessageContent `json:"conversation_history"`
	}
	if err := json.Unmarshal(fullData, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.History) != 24 {
		t.Fatalf("expected 24 messages on disk (20 prior + 2 + 2), got %d", len(saved.History))
	}
	if saved.History[0].Parts[0].(llmtypes.TextContent).Text != "prior user b" ||
		saved.History[20].Parts[0].(llmtypes.TextContent).Text != "fresh turn 11" ||
		saved.History[23].Parts[0].(llmtypes.TextContent).Text != "fresh reply 12" {
		t.Fatalf("unexpected history boundaries: [0]=%+v [20]=%+v [23]=%+v", saved.History[0], saved.History[20], saved.History[23])
	}

	// Safety guard: if an unseeded caller arrives with a full history that starts
	// BEFORE the disk header tail and embeds the disk tail inside it, refuse to
	// seed (let full_merge align safely instead of duplicating).
	api2 := &StreamingAPI{
		conversationHistory:  map[string][]llmtypes.MessageContent{},
		resumeHistorySources: map[string]*resumeHistorySource{},
	}
	embedded := append(append([]llmtypes.MessageContent{
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "way earlier"),
	}, saved.History...), llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "turn 13"))
	if seeded2, _, _ := api2.seedResumeSourceFromHeaderTail(user, session, session, convPath, embedded); seeded2 {
		t.Fatalf("expected safety guard to reject unseeded history embedding disk tail")
	}
}
