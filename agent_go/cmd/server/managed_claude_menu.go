package server

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
)

// Before #7424 the personal Claude hook registered SDK children as terminal
// agents. Keep the routes intact. Only suppress the generated alias, never a
// renamed agent, a desktop chat or an unverified session.
var generatedClaudeName = regexp.MustCompile(`^claude-[a-z0-9-]{1,12}-[0-9a-f]{8}$`)

func generatedClaudeRow(row crewOwnTerminalAgent) bool {
	return row.Provider == "claude-code" && row.App != "desktop" &&
		generatedClaudeName.MatchString(row.Name) && row.Address == "agent:"+row.Name
}

func claudeSDKOrigin(r io.Reader, session string) bool {
	// A fork can start with copied records. Use only the first entrypoint
	// belonging to this exact UUID. Never inspect message text.
	s := bufio.NewScanner(io.LimitReader(r, 64<<10))
	for s.Scan() {
		var meta struct {
			Session    string `json:"sessionId"`
			Entrypoint string `json:"entrypoint"`
		}
		if json.Unmarshal(s.Bytes(), &meta) == nil && meta.Session == session && meta.Entrypoint != "" {
			return meta.Entrypoint == "sdk-ts"
		}
	}
	return false
}

func logHiddenClaudeAlias(project, id string) {
	logOnChange("menu_managed|"+project+"|"+id, "[TEAM_TERMINAL_AGENT] project=%s agent=%s event=menu_hidden reason=managed_claude", project, id)
}

func legacyClaudeAlias(name, session string) bool {
	sum := sha256.Sum256([]byte(session))
	if !strings.HasSuffix(name, "-"+hex.EncodeToString(sum[:4])) {
		return false
	}
	path, err := crewTeamTerminalJournal("claude", session)
	if err != nil {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	return claudeSDKOrigin(f, session)
}

// A paired project's menu comes from its server but the Claude registration
// lives on this computer. Resolve the existing aliases once per bridge origin
// and row set, without asking the helper to probe or wake any terminal.
type claudeMenuKey struct{ owner, server, project string }
type claudeMenuMatch struct {
	rows   string
	hidden map[string]bool
	until  time.Time
}

var claudeMenuAliases sync.Map

func pairedClaudeAliases(ctx context.Context, owner, server, project string, rows []crewOwnTerminalAgent) map[string]bool {
	names := map[string]bool{}
	var ids strings.Builder
	for _, row := range rows {
		if generatedClaudeRow(row) {
			names[row.Name] = true
			ids.WriteString(row.ID + "=" + row.Name + "\x00")
		}
	}
	if len(names) == 0 {
		return nil
	}
	server = strings.TrimRight(server, "/")
	key := claudeMenuKey{owner, server, project}
	if hit, ok := claudeMenuAliases.Load(key); ok {
		match := hit.(claudeMenuMatch)
		if match.rows == ids.String() && time.Now().Before(match.until) {
			return match.hidden
		}
	}
	root, err := agentworksclient.DefaultLocalBridgeRoot()
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	reply, err := agentworksclient.CallLocalBridge(ctx, root, agentworksclient.LocalBridgeRequest{Action: "attachments"})
	if err != nil {
		return nil
	}
	hidden := map[string]bool{}
	for _, state := range reply.AgentStates {
		if state.Provider != "claude" || state.ClientApp == "desktop" || state.ServerClosed || !names[state.AgentName] || strings.TrimRight(state.Server, "/") != server {
			continue
		}
		if legacyClaudeAlias(state.AgentName, state.SessionID) {
			hidden[state.AgentName] = true
		}
	}
	if len(reply.AgentStates) > 0 {
		claudeMenuAliases.Store(key, claudeMenuMatch{ids.String(), hidden, time.Now().Add(10 * time.Minute)})
	}
	return hidden
}

func filterPairedClaudeMenu(ctx context.Context, owner, server, project string, body []byte) []byte {
	var data struct {
		Agents []crewOwnTerminalAgent `json:"agents"`
	}
	if json.Unmarshal(body, &data) != nil {
		return body
	}
	hidden := pairedClaudeAliases(ctx, owner, server, project, data.Agents)
	if len(hidden) == 0 {
		return body
	}
	rows := data.Agents[:0]
	for _, row := range data.Agents {
		if generatedClaudeRow(row) && hidden[row.Name] {
			logHiddenClaudeAlias(project, row.ID)
			continue
		}
		rows = append(rows, row)
	}
	data.Agents = rows
	out, err := json.Marshal(data)
	if err != nil {
		return body
	}
	return out
}
