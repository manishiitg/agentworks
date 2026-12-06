package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/slack-go/slack"
)

// Owner-only Slack target picker and link resolver for assigning an agent to a Slack DM,
// group DM, channel, or thread (#5963). Reads only with the project owner's own Vault Slack
// connection; teammates and non-owners are refused with an explicit reason.

const (
	slackPickerMaxDMs      = 15
	slackPickerMaxChannels = 20
)

type slackPickerTarget struct {
	Kind        string `json:"kind"` // "dm", "group_dm", "thread", "channel"
	ChannelID   string `json:"channel_id"`
	ThreadTS    string `json:"thread_ts,omitempty"`
	Label       string `json:"label"`
	ChannelName string `json:"channel_name,omitempty"`
	Preview     string `json:"preview,omitempty"`
	Link        string `json:"link,omitempty"`
}

type slackPickerResponse struct {
	Connected    bool                `json:"connected"`
	Reason       string              `json:"reason,omitempty"`
	OwnerName    string              `json:"owner_name,omitempty"`
	Error        string              `json:"error,omitempty"`
	ConnectionID string              `json:"connection_id,omitempty"`
	TeamName     string              `json:"team_name,omitempty"`
	Resolved     *slackPickerTarget  `json:"resolved,omitempty"`
	Targets      []slackPickerTarget `json:"targets"`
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

// slackPickerLinkTarget parses a Slack message, thread, or channel/DM archive URL:
//   - https://<team>.slack.com/archives/<channel>/p<ts>[?thread_ts=...]
//   - https://<team>.slack.com/archives/<channel>
// For a DM/group DM message link without ?thread_ts=..., threadTS is empty so watching follows
// the whole DM instead of only threaded replies under that one bubble.
func slackPickerLinkTarget(raw string) (channel, messageTS, threadTS, link string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if ch, ts, th, found := slackLinkTarget(trimmed); found {
		if th != "" {
			return ch, ts, th, trimmed, true
		}
		if strings.HasPrefix(ch, "D") || strings.HasPrefix(ch, "G") {
			return ch, ts, "", trimmed, true
		}
		return ch, ts, ts, trimmed, true
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme != "https" || !(u.Host == "slack.com" || strings.HasSuffix(u.Host, ".slack.com")) {
		return "", "", "", "", false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) == 2 && parts[0] == "archives" && slackChannelID.MatchString(parts[1]) {
		return parts[1], "", "", trimmed, true
	}
	return "", "", "", "", false
}

// formatSlackMpimName converts Slack's synthetic group-DM name ("mpdm-alice--bob-1") into "alice, bob".
func formatSlackMpimName(name string) string {
	s := strings.TrimSpace(name)
	if !strings.HasPrefix(s, "mpdm-") {
		return s
	}
	s = strings.TrimPrefix(s, "mpdm-")
	if idx := strings.LastIndex(s, "-"); idx > 0 {
		s = s[:idx]
	}
	parts := strings.Split(s, "--")
	clean := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			clean = append(clean, p)
		}
	}
	if len(clean) == 0 {
		return "Group DM"
	}
	return strings.Join(clean, ", ")
}

func slackPickerTargetFromChannel(ctx context.Context, reader slackWaitReader, ch slack.Channel, teamURL string) (slackPickerTarget, bool) {
	link := ""
	if teamURL != "" {
		link = teamURL + "/archives/" + ch.ID
	}
	switch {
	case ch.IsIM:
		label := "Direct message"
		if ch.User != "" {
			if name, _ := reader.userName(ctx, ch.User); name != "" {
				label = name
			}
		}
		return slackPickerTarget{
			Kind:      "dm",
			ChannelID: ch.ID,
			Label:     label,
			Link:      link,
		}, true
	case ch.IsMpIM:
		label := formatSlackMpimName(firstNonEmptyTrimmed(ch.Name, ch.NameNormalized))
		if label == "" {
			label = "Group DM"
		}
		return slackPickerTarget{
			Kind:      "group_dm",
			ChannelID: ch.ID,
			Label:     label,
			Link:      link,
		}, true
	case ch.Name != "":
		label := "#" + strings.TrimPrefix(ch.Name, "#")
		return slackPickerTarget{
			Kind:        "channel",
			ChannelID:   ch.ID,
			Label:       label,
			ChannelName: label,
			Preview:     slackWaitPreview(map[string]interface{}{"text": firstNonEmptyTrimmed(ch.Topic.Value, ch.Purpose.Value)}),
			Link:        link,
		}, true
	}
	return slackPickerTarget{}, false
}

func slackPickerResolveURL(ctx context.Context, reader slackWaitReader, rawURL string) (slackPickerTarget, bool) {
	chID, msgTS, threadTS, link, ok := slackPickerLinkTarget(rawURL)
	if !ok {
		return slackPickerTarget{}, false
	}
	target := slackPickerTarget{
		Kind:      "channel",
		ChannelID: chID,
		ThreadTS:  threadTS,
		Label:     slackWaitLabel(chID, ""),
		Link:      link,
	}
	if strings.HasPrefix(chID, "D") {
		target.Kind = "dm"
	} else if strings.HasPrefix(chID, "G") {
		target.Kind = "group_dm"
	}
	if ch, err := reader.ChannelInfo(ctx, chID); err == nil && ch != nil {
		switch {
		case ch.IsIM:
			target.Kind = "dm"
			if ch.User != "" {
				if name, _ := reader.userName(ctx, ch.User); name != "" {
					target.Label = name
				}
			}
		case ch.IsMpIM:
			target.Kind = "group_dm"
			if label := formatSlackMpimName(firstNonEmptyTrimmed(ch.Name, ch.NameNormalized)); label != "" {
				target.Label = label
			}
		case ch.Name != "":
			chName := "#" + strings.TrimPrefix(ch.Name, "#")
			target.ChannelName = chName
			target.Label = chName
		}
	}
	if threadTS != "" {
		target.Kind = "thread"
	}
	if msgTS != "" {
		if preview := reader.SingleMessage(ctx, chID, msgTS, threadTS); preview != "" {
			target.Preview = preview
		}
	}
	return target, true
}

func slackPickerListTargets(ctx context.Context, reader slackWaitReader, query string) ([]slackPickerTarget, string, int, int, error) {
	meta, _ := reader.TeamMeta(ctx)
	channels, err := reader.RecentConversations(ctx, 80)
	if err != nil {
		return nil, meta.TeamName, 0, 0, err
	}
	needle := strings.ToLower(strings.TrimSpace(query))
	dms := make([]slackPickerTarget, 0, slackPickerMaxDMs)
	chans := make([]slackPickerTarget, 0, slackPickerMaxChannels)
	for _, ch := range channels {
		if ch.IsIM || ch.IsMpIM {
			if len(dms) >= slackPickerMaxDMs && needle == "" {
				continue
			}
			item, ok := slackPickerTargetFromChannel(ctx, reader, ch, meta.TeamURL)
			if !ok {
				continue
			}
			if needle != "" && !strings.Contains(strings.ToLower(item.Label+" "+item.ChannelID), needle) {
				continue
			}
			if len(dms) < slackPickerMaxDMs {
				dms = append(dms, item)
			}
		} else {
			if len(chans) >= slackPickerMaxChannels && needle == "" {
				continue
			}
			item, ok := slackPickerTargetFromChannel(ctx, reader, ch, meta.TeamURL)
			if !ok {
				continue
			}
			if needle != "" && !strings.Contains(strings.ToLower(item.Label+" "+item.Preview+" "+item.ChannelID), needle) {
				continue
			}
			if len(chans) < slackPickerMaxChannels {
				chans = append(chans, item)
			}
		}
	}
	targets := make([]slackPickerTarget, 0, len(dms)+len(chans))
	targets = append(targets, dms...)
	targets = append(targets, chans...)
	return targets, meta.TeamName, len(dms), len(chans), nil
}

func (s *ProjectActionDispatcher) conditionSlackTargetsHTTP(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if claims == nil {
		http.Error(w, "sign in first", http.StatusUnauthorized)
		return
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if projectID == "" {
		http.Error(w, "project_id is required", http.StatusBadRequest)
		return
	}
	ctx := internalBotRequestContext(r.Context(), claims.UserID)
	owner, err := s.projectBuilderOwner(ctx, claims.UserID, crewProfileID, projectID)
	if err != nil || owner != claims.UserID {
		ownerName := ""
		if owner != "" {
			ownerName = crewPersonShortName(owner)
		}
		log.Printf("[SLACK_WAIT] event=picker_refused project=%s actor=%s owner=%s reason=not_project_owner", projectID, claims.UserID, owner)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(slackPickerResponse{
			Connected: false,
			Reason:    "not_project_owner",
			OwnerName: ownerName,
			Error:     "Only the project owner can watch Slack conversations here.",
			Targets:   []slackPickerTarget{},
		})
		return
	}
	workspace := ""
	if base, srcErr := s.conditionService().source(ctx, owner, crewProfileID, projectID); srcErr == nil && base.WatcherSource != nil {
		workspace = base.WatcherSource.Path
	}
	serverName, connID, token, reason, connErr := s.api.projectPersonalSlackConnection(ctx, owner, workspace)
	if connErr != nil {
		log.Printf("[SLACK_WAIT] event=picker_refused project=%s actor=%s reason=%s", projectID, claims.UserID, reason)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(slackPickerResponse{
			Connected: false,
			Reason:    reason,
			Error:     connErr.Error(),
			Targets:   []slackPickerTarget{},
		})
		return
	}
	readCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	reader := slackWaitReader{client: slackWaitClient(token), conn: connID}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	started := time.Now()
	if target, isLink := slackPickerResolveURL(readCtx, reader, q); isLink {
		meta, _ := reader.TeamMeta(readCtx)
		log.Printf("[SLACK_WAIT] event=picker_resolved project=%s connection=%s channel=%s thread=%s kind=%s duration_ms=%d", projectID, connID, target.ChannelID, target.ThreadTS, target.Kind, time.Since(started).Milliseconds())
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(slackPickerResponse{
			Connected:    true,
			ConnectionID: serverName,
			TeamName:     meta.TeamName,
			Resolved:     &target,
			Targets:      []slackPickerTarget{target},
		})
		return
	}
	targets, teamName, dms, chans, listErr := slackPickerListTargets(readCtx, reader, q)
	if listErr != nil {
		apiReason := slackWaitAPIError(listErr)
		log.Printf("[SLACK_WAIT] event=picker_error project=%s connection=%s reason=%s", projectID, connID, apiReason)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(slackPickerResponse{
			Connected:    true,
			ConnectionID: serverName,
			Reason:       apiReason,
			Error:        "Couldn't load your Slack conversations right now. Try again or paste a Slack link.",
			Targets:      []slackPickerTarget{},
		})
		return
	}
	log.Printf("[SLACK_WAIT] event=picker_loaded project=%s connection=%s dms=%d channels=%d duration_ms=%d", projectID, connID, dms, chans, time.Since(started).Milliseconds())
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(slackPickerResponse{
		Connected:    true,
		ConnectionID: serverName,
		TeamName:     teamName,
		Targets:      targets,
	})
}
