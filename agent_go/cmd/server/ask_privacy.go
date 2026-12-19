package server

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// Raw runtime sessions are not the Ask transcript. Keep this privacy boundary
// across restarts, rollback and mailbox pruning, independently of live ownership.
func askPrivacyPath(session string) (string, error) {
	root, e := crewroot.StateRoot()
	if e != nil || root == "" || strings.TrimSpace(session) == "" {
		return "", fmt.Errorf("Ask storage unavailable")
	}
	return filepath.Join(root, "ask-threads", "private", fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSpace(session))))), nil
}
func markPrivateAsk(session string) error {
	path, e := askPrivacyPath(session)
	if e != nil {
		return e
	}
	if e = os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	return os.WriteFile(path, nil, 0600)
}
func privateAskSession(session string) bool {
	if session == "" || IsLocalMode() {
		return false
	}
	path, e := askPrivacyPath(session)
	if e != nil {
		return true
	}
	_, e = os.Stat(path)
	return !os.IsNotExist(e)
}
func refuseRawAsk(w http.ResponseWriter, session string) bool {
	if !privateAskSession(session) {
		return false
	}
	logOnChange("ask_raw|"+session, "[ASK_THREAD] event=refused session=%s reason=private_execution", session)
	http.Error(w, "Session not found or access denied", http.StatusNotFound)
	return true
}

// A provider may echo its input on failure. Keep the error classification
// for queue handling, but never the provider text in the mailbox or logs.
type askTurnError struct{ cause error }

func (e askTurnError) Error() string { return "The Ask could not finish." }
func (e askTurnError) Unwrap() error { return e.cause }

func askReplyAllowed(e agentMessageEndpoint, text string) bool {
	if !boundAskThread(e) {
		return true
	}
	b, err := readAskBackground(e.UserID, e.ChatKey, e.Session)
	if err != nil || b.Inbox != e.ReplyInbox || b.Asker != e.PublishedAsker || b.MainSession != e.AskMainSession {
		return false
	}
	normalize := func(v string) string { return strings.ToLower(strings.Join(strings.Fields(v), " ")) }
	out := normalize(text)
	if strings.Contains(out, "private read-only background.") {
		return false
	}
	for _, pair := range b.Tail {
		for _, v := range []string{pair.Question, pair.Answer} {
			if v != "" && strings.Contains(out, normalize(v)) {
				return false
			}
		}
	}
	return true
}

// Also protect views that read live state or diagnostic snapshots rather
// than saved history. Use the matched route variable, not the URL spelling.
func protectAskSessionReads(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && refuseRawAsk(w, mux.Vars(r)["session_id"]) {
			return
		}
		next.ServeHTTP(w, r)
	})
}
