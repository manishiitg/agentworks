package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/mcpagent/netguard"
	"github.com/slack-go/slack"
)

// A Slack reply wait reads Slack's own JSON (#5704): conversations.replies / history / info / open and users.info
// with the person's own Slack sign-in, instead of scraping the formatted text Slack's MCP read tools return (that
// text changed shape often enough to need eleven parser fixes in two days). Only reads are ever called here, only
// with the token of a Slack connection the wait's owner owns in their own Vault, the same account the send used.

// slackWaitAPIURL is Slack's Web API base and slackWaitHTTP its client (public internet only); tests point them at a
// fake Slack.
var (
	slackWaitAPIURL = "https://slack.com/api/"
	slackWaitHTTP   = func() *http.Client { return netguard.Client(20 * time.Second) }
)

// errSlackWaitNoToken: the connection the send used cannot be read from here (not the owner's own Vault connection,
// a connection on the Mac's linked server, or a sign-in that needs renewing). The reason names which.
type errSlackWaitNoToken struct{ reason string }

func (e errSlackWaitNoToken) Error() string {
	switch e.reason {
	case "server_vault":
		return "this Slack account is connected on your server, so replies cannot be read from this computer; connect Slack in this computer's Vault"
	case "not_owner_connection":
		return "the Slack account that sent the message is not one you connected yourself"
	}
	return "the Slack sign-in needs renewing; reconnect it in Vault"
}

// slackWaitToken finds the access token of the Slack connection named server (as the send used it), only when it is
// a Slack connection in a vault the owner owns. Reads are the owner's alone (personal Slack rule, 2026-10-16).
func (api *StreamingAPI) slackWaitToken(ctx context.Context, owner, server string) (string, string, error) {
	server = strings.TrimSpace(server)
	if strings.HasPrefix(server, serverVaultPrefix) {
		return "", "", errSlackWaitNoToken{"server_vault"}
	}
	if api == nil || owner == "" || !activeMCPPerson(owner) {
		return "", "", errSlackWaitNoToken{"not_owner_connection"}
	}
	rows, err := vaultServersFor(ctx, owner)
	if err != nil {
		return "", "", fmt.Errorf("Vault unavailable: %w", err)
	}
	id := ""
	for _, row := range rows {
		if strings.EqualFold(row.Provider, "slack") && vaultRowMatchesServer(rows, row, server) {
			if id != "" && id != row.ID {
				return "", "", errSlackWaitNoToken{"not_owner_connection"} // ambiguous name: read nothing
			}
			id = row.ID
		}
	}
	if id == "" {
		return "", "", errSlackWaitNoToken{"not_owner_connection"}
	}
	conn, err := vaultSavedConnection(ctx, id)
	if err != nil || conn.VaultID == "" || !vaultOwnerOf(ctx, owner, conn.VaultID) {
		return "", id, errSlackWaitNoToken{"not_owner_connection"}
	}
	token := api.vaultSlackAccessToken(ctx, id)
	if token == "" {
		return "", id, errSlackWaitNoToken{"no_token"}
	}
	return token, id, nil
}

// projectPersonalSlackConnection finds the project owner's active personal Slack connection
// and returns its bridge server name (vault_<id>), connection ID, and access token.
// Reads are strictly limited to vaults the project owner owns (personal Slack rule, 2026-10-16).
func (api *StreamingAPI) projectPersonalSlackConnection(ctx context.Context, owner, workspace string) (serverName, connID, token, reason string, err error) {
	if api == nil || owner == "" || !activeMCPPerson(owner) {
		return "", "", "", "not_owner_connection", errors.New("connect Slack as you in Connections before watching a Slack conversation")
	}
	ownAll, err := ownVaultSlacks(ctx, owner)
	if err != nil {
		return "", "", "", "vault_unavailable", fmt.Errorf("could not read your Slack connections: %w", err)
	}
	var active []personalSlackConnection
	for _, c := range ownAll {
		if c.Status == "active" {
			active = append(active, c)
		}
	}
	if len(active) == 0 {
		return "", "", "", "not_connected", errors.New("connect Slack as you in Connections before watching a Slack conversation")
	}
	chosen := personalSlackConnection{}
	if workspace != "" {
		if servers, chosenOnly, selErr := projectAppSelection(ctx, workspace); selErr == nil {
			for _, c := range active {
				if projectVaultAppInUse(ctx, servers, chosenOnly, c.ID) {
					chosen = c
					break
				}
			}
		}
	}
	if chosen.ID == "" {
		chosen = active[0]
	}
	serverName = vaultServerName(chosen.ID)
	token, connID, err = api.slackWaitToken(ctx, owner, serverName)
	if err != nil {
		var no errSlackWaitNoToken
		if errors.As(err, &no) {
			return "", "", "", no.reason, err
		}
		return "", "", "", "vault_unavailable", err
	}
	return serverName, connID, token, "", nil
}

func slackWaitClient(token string) *slack.Client {
	return slack.New(token, slack.OptionAPIURL(slackWaitAPIURL), slack.OptionHTTPClient(slackWaitHTTP()))
}

// slackWaitReader reads one conversation for a wait. People's and bots' names are looked up once and kept.
type slackWaitReader struct {
	client *slack.Client
	conn   string // the connection ID, for the caches
	// imageDir is the project folder (workspace path) where shared images are saved for the agent to open; empty
	// saves nothing.
	imageDir string
}

// slackNames caches user id -> display name, DM channel id -> peer display name, and connection -> own user id.
var (
	slackNames     sync.Map
	slackSelfUIDs  sync.Map
	slackChanNames sync.Map
	slackDMNames   sync.Map
)

const (
	slackWaitMaxPages           = 5
	slackWaitRecentHistoryLimit = 50
	slackWaitMaxActiveThreads   = 10
)

// SelfUID is the user the token signs in as: the person's own Slack account.
func (r slackWaitReader) SelfUID(ctx context.Context) (string, error) {
	if uid, ok := slackSelfUIDs.Load(r.conn); ok && r.conn != "" {
		return uid.(string), nil
	}
	res, err := r.client.AuthTestContext(ctx)
	if err != nil {
		return "", err
	}
	if r.conn != "" {
		slackSelfUIDs.Store(r.conn, res.UserID)
	}
	return res.UserID, nil
}

// Replies reads a thread's messages from oldest (inclusive; "" for the whole thread), parent included.
func (r slackWaitReader) Replies(ctx context.Context, channel, thread, oldest string) ([]slackMsg, error) {
	var out []slackMsg
	cursor := ""
	for page := 0; page < slackWaitMaxPages; page++ {
		msgs, more, next, err := r.client.GetConversationRepliesContext(ctx, &slack.GetConversationRepliesParameters{
			ChannelID: channel, Timestamp: thread, Oldest: oldest, Inclusive: true, Limit: 100, Cursor: cursor,
		})
		if err != nil {
			return nil, err
		}
		out = append(out, r.convert(ctx, msgs)...)
		if !more || next == "" {
			break
		}
		cursor = next
	}
	return out, nil
}

// History reads a conversation's top-level messages from oldest (inclusive).
func (r slackWaitReader) History(ctx context.Context, channel, oldest string) ([]slackMsg, error) {
	var out []slackMsg
	cursor := ""
	for page := 0; page < slackWaitMaxPages; page++ {
		res, err := r.client.GetConversationHistoryContext(ctx, &slack.GetConversationHistoryParameters{
			ChannelID: channel, Oldest: oldest, Inclusive: true, Limit: 100, Cursor: cursor,
		})
		if err != nil {
			return nil, err
		}
		out = append(out, r.convert(ctx, res.Messages)...)
		if !res.HasMore || res.ResponseMetaData.NextCursor == "" {
			break
		}
		cursor = res.ResponseMetaData.NextCursor
	}
	return out, nil
}

// RecentHistory reads recent top-level messages (newest first) without passing oldest to Slack,
// so older parent messages with new thread replies (latest_reply > since) stay visible (#6124).
// Quiet ticks take 1 API call and 0 users.info calls: messages at or before since are skipped
// unless latest_reply > since, and paging stops as soon as a page reaches since.
func (r slackWaitReader) RecentHistory(ctx context.Context, channel, since string) ([]slackMsg, error) {
	var out []slackMsg
	cursor := ""
	for page := 0; page < slackWaitMaxPages; page++ {
		res, err := r.client.GetConversationHistoryContext(ctx, &slack.GetConversationHistoryParameters{
			ChannelID: channel, Limit: slackWaitRecentHistoryLimit, Cursor: cursor,
		})
		if err != nil {
			return nil, err
		}
		if since == "" {
			out = append(out, r.convert(ctx, res.Messages)...)
		} else {
			var newer []slack.Message
			for _, m := range res.Messages {
				if m.Timestamp == "" || slackWaitSkippedSubtypes[m.SubType] {
					continue
				}
				if m.Timestamp > since {
					newer = append(newer, m)
					continue
				}
				if m.LatestReply > since {
					out = append(out, slackThreadStub(m))
				}
			}
			if len(newer) > 0 {
				out = append(out, r.convert(ctx, newer)...)
			}
		}
		if !res.HasMore || res.ResponseMetaData.NextCursor == "" || len(res.Messages) == 0 {
			break
		}
		if since == "" || res.Messages[len(res.Messages)-1].Timestamp <= since {
			break
		}
		cursor = res.ResponseMetaData.NextCursor
	}
	return out, nil
}

// PreviewHistory reads up to limit recent top-level messages (single Slack API page, no cursor mutation)
// for read-only Smart Watcher preview (#8433).
func (r slackWaitReader) PreviewHistory(ctx context.Context, channel string, limit int) ([]slackMsg, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > slackWaitRecentHistoryLimit {
		limit = slackWaitRecentHistoryLimit
	}
	res, err := r.client.GetConversationHistoryContext(ctx, &slack.GetConversationHistoryParameters{
		ChannelID: channel, Limit: limit,
	})
	if err != nil {
		return nil, err
	}
	return r.convert(ctx, res.Messages), nil
}

// slackThreadStub captures an older parent message whose thread has replies newer than the cursor,
// without calling users.info because the parent itself will not be delivered again.
func slackThreadStub(m slack.Message) slackMsg {
	msg := slackMsg{
		TS:          m.Timestamp,
		ThreadTS:    m.ThreadTimestamp,
		LatestReply: m.LatestReply,
		Text:        m.Text,
	}
	msg.Text = withSlackFiles(msg.Text, m.Files, nil)
	return msg
}

// withSlackFiles puts a line per shared file before the message text: a watch event cuts long text, and the file
// line must survive the cut.
func withSlackFiles(text string, files []slack.File, save func(slack.File) string) string {
	if len(files) == 0 {
		return text
	}
	lines := make([]string, 0, len(files)+1)
	for _, f := range files {
		saved := ""
		if save != nil {
			saved = save(f)
		}
		lines = append(lines, slackFileMarker(f, saved))
	}
	if text != "" {
		lines = append(lines, text)
	}
	return strings.Join(lines, "\n")
}

// slackFileMarker names a shared file with its type and Slack file ID, and for an image the local copy the agent
// opens to see it. The name alone left an agent unable to see a teammate's screenshot.
func slackFileMarker(f slack.File, saved string) string {
	parts := []string{firstNonEmptyTrimmed(f.Name, f.Title, f.ID)}
	if t := strings.TrimSpace(f.Mimetype); t != "" {
		parts = append(parts, t)
	}
	if id := strings.TrimSpace(f.ID); id != "" {
		parts = append(parts, "file_id "+id)
	}
	if saved != "" {
		return "[image: " + strings.Join(parts, ", ") + "; saved at " + saved + ". Open this file to see the image before you answer.]"
	}
	return "[file: " + strings.Join(parts, ", ") + "]"
}

// slackImageMaxBytes is the largest shared image a watch saves for the agent.
const slackImageMaxBytes = 5 << 20

// saveImage saves a shared image into the project's incoming/slack folder and returns the path the agent opens; ""
// for other files or when it cannot be saved. A file already saved (same Slack file ID) is not downloaded again.
func (r slackWaitReader) saveImage(ctx context.Context) func(slack.File) string {
	if strings.TrimSpace(r.imageDir) == "" {
		return nil
	}
	return func(f slack.File) string {
		if !strings.HasPrefix(strings.ToLower(f.Mimetype), "image/") || strings.TrimSpace(f.ID) == "" {
			return ""
		}
		skip := func(reason string) string {
			log.Printf("[SLACK_WAIT] event=image_not_saved conn=%s file=%s bytes=%d reason=%s", r.conn, f.ID, f.Size, reason)
			return ""
		}
		if f.Size > slackImageMaxBytes {
			return skip("too_big")
		}
		url := firstNonEmptyTrimmed(f.URLPrivateDownload, f.URLPrivate)
		if url == "" {
			return skip("no_download_url")
		}
		name := agentMessageFileName(firstNonEmptyTrimmed(f.Name, f.Title, "image"))
		if name == "" {
			name = "image"
		}
		rel := path.Join(r.imageDir, "incoming", "slack", f.ID+"-"+name)
		abs, err := fsutil.WorkspacePath(fsutil.WorkspaceDocsRoot(), rel)
		if err != nil {
			return skip("bad_path")
		}
		if st, err := os.Stat(abs); err == nil && st.Size() > 0 {
			return abs
		}
		var buf bytes.Buffer
		if err := r.client.GetFileContext(ctx, url, &buf); err != nil {
			return skip("download_failed:" + slackWaitAPIError(err))
		}
		if buf.Len() == 0 || buf.Len() > slackImageMaxBytes {
			return skip("bad_size")
		}
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return skip("mkdir_failed")
		}
		if err := os.WriteFile(abs, buf.Bytes(), 0o644); err != nil {
			return skip("write_failed")
		}
		log.Printf("[SLACK_WAIT] event=image_saved conn=%s file=%s bytes=%d dir=%s", r.conn, f.ID, buf.Len(), r.imageDir)
		return abs
	}
}

// DirectChannel is the direct-message conversation with a user id (a message sent to "U…" lands there).
func (r slackWaitReader) DirectChannel(ctx context.Context, user string) (string, error) {
	ch, _, _, err := r.client.OpenConversationContext(ctx, &slack.OpenConversationParameters{Users: []string{user}, ReturnIM: true})
	if err != nil {
		return "", err
	}
	if ch == nil || ch.ID == "" {
		return "", errSlackDMUnresolved
	}
	return ch.ID, nil
}

// ChannelName is a channel's name, "" when Slack does not say.
func (r slackWaitReader) ChannelName(ctx context.Context, channel string) (string, error) {
	if name, ok := slackChanNames.Load(channel); ok {
		return name.(string), nil
	}
	ch, err := r.client.GetConversationInfoContext(ctx, &slack.GetConversationInfoInput{ChannelID: channel})
	if err != nil {
		return "", err
	}
	if ch == nil || ch.IsIM || ch.IsMpIM || ch.Name == "" {
		return "", nil
	}
	slackChanNames.Store(channel, ch.Name)
	return ch.Name, nil
}

// TargetName resolves a Slack target ID to a human-readable display name: a person's
// display name for user IDs (U/W…) and 1:1 DM channels (D…), or the channel name for C/G… (#7102).
func (r slackWaitReader) TargetName(ctx context.Context, targetID string) (string, error) {
	targetID = strings.TrimSpace(targetID)
	if targetID == "" {
		return "", nil
	}
	if slackUserChannel(targetID) {
		name, _ := r.userName(ctx, targetID)
		if name != "" && name != targetID {
			return name, nil
		}
		return "", nil
	}
	if strings.HasPrefix(targetID, "D") {
		cacheKey := r.conn + "|" + targetID
		if r.conn != "" {
			if name, ok := slackDMNames.Load(cacheKey); ok {
				return name.(string), nil
			}
		}
		ch, err := r.client.GetConversationInfoContext(ctx, &slack.GetConversationInfoInput{ChannelID: targetID})
		if err != nil {
			return "", err
		}
		if ch != nil && ch.IsIM && strings.TrimSpace(ch.User) != "" {
			name, _ := r.userName(ctx, ch.User)
			if name != "" && name != ch.User {
				if r.conn != "" {
					slackDMNames.Store(cacheKey, name)
				}
				return name, nil
			}
		}
		return "", nil
	}
	if strings.HasPrefix(targetID, "C") || strings.HasPrefix(targetID, "G") {
		return r.ChannelName(ctx, targetID)
	}
	return "", nil
}

// userName is a person's display name from users.info, cached; their id when Slack does not answer.
func (r slackWaitReader) userName(ctx context.Context, uid string) (string, bool) {
	if v, ok := slackNames.Load(r.conn + "|" + uid); ok {
		n := v.(slackUserName)
		return n.name, n.bot
	}
	u, err := r.client.GetUserInfoContext(ctx, uid)
	if err != nil || u == nil {
		return uid, false
	}
	name := firstNonEmptyTrimmed(u.Profile.DisplayName, u.RealName, u.Profile.RealName, u.Name, uid)
	slackNames.Store(r.conn+"|"+uid, slackUserName{name: name, bot: u.IsBot})
	return name, u.IsBot
}

type slackUserName struct {
	name string
	bot  bool
}

// slackWaitSkippedSubtypes are channel notices, not messages anyone wrote.
var slackWaitSkippedSubtypes = map[string]bool{
	"channel_join": true, "channel_leave": true, "channel_topic": true, "channel_purpose": true, "channel_name": true,
	"group_join": true, "group_leave": true, "message_changed": true, "message_deleted": true,
}

func (r slackWaitReader) convert(ctx context.Context, msgs []slack.Message) []slackMsg {
	out := make([]slackMsg, 0, len(msgs))
	for _, m := range msgs {
		if m.Timestamp == "" || slackWaitSkippedSubtypes[m.SubType] {
			continue
		}
		msg := slackMsg{
			UID:         m.User,
			TS:          m.Timestamp,
			ThreadTS:    m.ThreadTimestamp,
			LatestReply: m.LatestReply,
			Text:        m.Text,
			Time:        slackTSTime(m.Timestamp),
		}
		msg.IsBot = m.BotID != "" || m.SubType == "bot_message"
		switch {
		case m.User != "":
			name, bot := r.userName(ctx, m.User)
			msg.Name, msg.IsBot = name, msg.IsBot || bot
		case m.BotProfile != nil && m.BotProfile.Name != "":
			msg.Name, msg.UID = m.BotProfile.Name, m.BotID
		default:
			msg.Name, msg.UID = firstNonEmptyTrimmed(m.Username, "a Slack app"), m.BotID
		}
		msg.Text = withSlackFiles(msg.Text, m.Files, r.saveImage(ctx))
		out = append(out, msg)
	}
	return out
}

// slackTSTime turns a Slack ts into the time it was posted (UTC).
func slackTSTime(ts string) string {
	sec, _, _ := strings.Cut(ts, ".")
	n, err := strconv.ParseInt(sec, 10, 64)
	if err != nil {
		return ""
	}
	return time.Unix(n, 0).UTC().Format(time.RFC3339)
}

// slackWaitAPIError names a Slack refusal for the log ("missing_scope", "channel_not_found", "ratelimited").
func slackWaitAPIError(err error) string {
	var rate *slack.RateLimitedError
	if errors.As(err, &rate) {
		return "ratelimited"
	}
	var resp slack.SlackErrorResponse
	if errors.As(err, &resp) && resp.Err != "" {
		return resp.Err
	}
	msg := strings.TrimSpace(err.Error())
	if i := strings.IndexAny(msg, " :"); i > 0 && !strings.Contains(msg[:i], "/") {
		return msg[:i]
	}
	return "request_failed"
}
