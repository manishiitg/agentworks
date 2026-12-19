package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
)

// The flag controls new bindings only. Never redirect an existing thread back
// into the owner's chat on a rolling restart.
func askThreadsEnabled() bool { return os.Getenv("AGENTWORKS_ASK_THREADS") == "1" }

type askThreadMainKey struct{}

const askThreadPrefix = "ask-v2-"

func isAskThreadKey(key string) bool {
	_, id, ok := strings.Cut(key, codeChatSideMarker)
	return ok && strings.HasPrefix(id, askThreadPrefix)
}

// Publication identity is immutable. Execution identity includes both ends
// and the admitted inbox, not a human label, a request id or message text.
func askThreadKey(e agentMessageEndpoint) string {
	if e.ID == "" || e.UserID == "" || e.ReplyInbox == "" || e.PublishedAsker == "" || e.PublishedAgent == "" || crewResourceProjectID(e.PublishedAgent) != e.ID {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{e.ID, e.UserID, e.PublishedAgent, e.PublishedAsker, e.ReplyInbox}, "\x00")))
	return e.ID + codeChatSideMarker + askThreadPrefix + hex.EncodeToString(sum[:16])
}

func boundAskThread(e agentMessageEndpoint) bool {
	return isAskThreadKey(e.ChatKey) && e.ChatKey == askThreadKey(e)
}

func startsAskThread(source, dest agentMessageEndpoint, m agentMessage) bool {
	return askThreadsEnabled() && !IsLocalMode() && m.MessageType == "request" && m.Kind == "" &&
		source.PublishedAgent == "" && publishedAsker(source) != "" && publishedAsker(source) != dest.UserID &&
		dest.Kind == triggerCallerCrew && !dest.External && dest.Hosted == nil && dest.NamedAgentID == ""
}

// At the first delivery the destination can still point to Main. Do not wait
// for Main's mutex or live turn before publication admission. Once bound,
// subsequent deliveries use the normal per-session queue.
func askLaneDestination(c agentConversation, m agentMessage) agentMessageEndpoint {
	d := c.Endpoints[1-m.From]
	if boundAskThread(d) && !askThreadsEnabled() {
		d.Session = d.AskMainSession
		d.ChatKey = d.PublishedAgent
	}
	if !boundAskThread(d) && startsAskThread(c.Endpoints[m.From], d, m) {
		d.Session = ""
	}
	return d
}

// A reserved-looking key alone never supplies a parent's permissions. Only
// the mailbox's exact persisted key/session pair can identify the publisher.
func askThreadParent(key, session string) string {
	k, _ := askThreadHome(key, session)
	return k
}
func askThreadHome(key, session string) (string, string) {
	if !isAskThreadKey(key) || session == "" {
		return key, session
	}
	s, err := readAgentMessageSnapshot(context.Background())
	if err != nil {
		return "", ""
	}
	for _, c := range s.Conversations {
		for _, e := range c.Endpoints {
			if e.ChatKey == key && e.Session == session && e.ReplyInbox == c.ID && boundAskThread(e) {
				return e.PublishedAgent, e.AskMainSession
			}
		}
	}
	return "", ""
}

func askThreadSource(e agentMessageEndpoint) string {
	if e.ProductAsk || (e.External && e.NamedAgentID == "" && e.Hosted == nil) {
		return "org_ask"
	}
	return "agentbridge"
}
