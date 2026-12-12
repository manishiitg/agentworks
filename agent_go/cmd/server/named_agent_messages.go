package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

// agentMailCall is a messages call that uses an AgentBridge agent name; talking to a Crew or workflow
// (ask_crew, chat, send with crew_id) stays open to MCP clients.
func agentMailCall(args map[string]any) bool {
	target := strings.ToLower(strings.TrimSpace(externalArg(args, "target")))
	switch externalArg(args, "action") {
	case crewTeamChatReadAction, crewTeamBtwAction:
		return false // reading or side-checking a teammate's chat is the signed-in person's read, not a peer message (#3194, #7215)
	case "register", "unregister", "list_agents", "ack", "update_purpose", "ping_person", "get_file", "count", "delete", "clear":
		return true
	}
	return externalArg(args, "agent_name") != "" || strings.HasPrefix(target, "agent:")
}

// Names are account-owned addresses, not device identities or access grants.
// A registration survives reconnects; deleting and recreating a name gets a new
// ID so old conversations cannot silently reach a replacement agent.
type namedMessageAgent struct {
	Hosted           *hostedBridgeBinding  `json:"hosted_chat,omitempty"`
	ID               string                `json:"agent_id"`
	UserID           string                `json:"user_id"`
	Name             string                `json:"name"`
	Label            string                `json:"label,omitempty"`
	Connections      []string              `json:"allowed_connection_ids"`
	CreatedAt        time.Time             `json:"created_at"`
	LastOnlineAt     time.Time             `json:"last_online_at,omitempty"`
	Purpose          string                `json:"purpose,omitempty"`
	Examples         []string              `json:"examples,omitempty"`
	PurposeUpdatedAt time.Time             `json:"purpose_updated_at,omitempty"`
	Attachment       *namedAgentAttachment `json:"attachment,omitempty"`
	// EverAttached: the CLI attached a chat to this name at some point (it may be detached or closed now).
	EverAttached bool `json:"ever_attached,omitempty"`
}

func normalizeMessageAgentName(name string) (string, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if len(name) < 1 || len(name) > 64 {
		return "", fmt.Errorf("agent_name must contain 1 to 64 ASCII letters, digits, dots, underscores or hyphens")
	}
	for i, c := range name {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || i > 0 && (c == '.' || c == '_' || c == '-') {
			continue
		}
		return "", fmt.Errorf("agent_name must start with a letter or digit and contain only letters, digits, dots, underscores or hyphens")
	}
	return name, nil
}

func namedAgentConnectionAllowed(a namedMessageAgent, claims *UserClaims) bool {
	return namedAgentConnectionAllowedWithDirectory(a, claims, nil)
}

func namedAgentConnectionAllowedWithDirectory(a namedMessageAgent, claims *UserClaims, dir *userDirectory) bool {
	if claims == nil || claims.UserID != a.UserID || userAccessForClaimsWithDirectory(claims, dir).Disabled {
		return false
	}
	if claims.AccessToken == nil {
		return true
	} // signed-in account owner
	if claims.AccessToken.BoundAgentID != "" && (claims.AccessToken.BoundAgentID != a.ID || claims.AccessToken.BoundAgentName != a.Name) {
		return false
	}
	for _, id := range a.Connections {
		if id == claims.AccessToken.ID && id != "" {
			return true
		}
	}
	return false
}

func namedAgentOperationAllowed(claims *UserClaims, send bool) bool {
	return namedAgentOperationAllowedWithDirectory(claims, send, nil)
}

func namedAgentOperationAllowedWithDirectory(claims *UserClaims, send bool, dir *userDirectory) bool {
	if claims == nil || userAccessForClaimsWithDirectory(claims, dir).Disabled {
		return false
	}
	if claims.AccessToken == nil {
		return true
	}
	t := claims.AccessToken
	if t.ProjectKind != "" {
		return false
	}
	if t.BoundAgentID != "" {
		return t.Allows("messages:send") || !send && t.Allows("messages:read")
	}
	return t.Allows("messages:send") || !send && t.Allows("messages:read") || t.Allows("crews:run") || t.Allows("runs:execute") || externalCodeRunAllowed(claims) || !send && (t.Allows("crews:read") || t.Allows("workflows:read"))
}

// Read the committed agent row. Mutation callers already hold agentMessageMu;
// authorization fails closed if storage is unavailable.
func namedAgentByID(ctx context.Context, userID, id string) (namedMessageAgent, error) {
	s, err := readAgentMessageSnapshot(ctx)
	if err != nil {
		return namedMessageAgent{}, err
	}
	for _, a := range s.Agents {
		if a.ID == id && a.UserID == userID {
			return cloneNamedAgent(a), nil
		}
	}
	return namedMessageAgent{}, fmt.Errorf("named agent unavailable or access denied")
}

func namedAgentForClaims(ctx context.Context, claims *UserClaims, name string) (namedMessageAgent, error) {
	name, err := normalizeMessageAgentName(name)
	if err != nil {
		return namedMessageAgent{}, err
	}
	s, err := readAgentMessageSnapshot(ctx)
	if err != nil {
		return namedMessageAgent{}, err
	}
	for _, a := range s.Agents {
		if a.UserID == claims.UserID && a.Name == name && namedAgentConnectionAllowed(a, claims) {
			return cloneNamedAgent(a), nil
		}
	}
	return namedMessageAgent{}, fmt.Errorf("named agent unavailable or access denied")
}

func resolveNamedMessageAgent(ctx context.Context, userID, name, senderAgentID string) (triggerTarget, error) {
	if strings.Contains(name, "/") {
		return resolveSharedMessageAgent(ctx, userID, senderAgentID, name)
	}
	name, err := normalizeMessageAgentName(name)
	if err != nil {
		return triggerTarget{}, err
	}
	s, err := readAgentMessageSnapshot(ctx)
	if err != nil {
		return triggerTarget{}, err
	}
	if userAccessForClaims(&UserClaims{UserID: userID}).Disabled {
		return triggerTarget{}, fmt.Errorf("named agent unavailable or access denied")
	}
	for _, a := range s.Agents {
		if a.UserID == userID && a.Name == name {
			return triggerTarget{NamedAgentID: a.ID, Hosted: a.Hosted, Kind: triggerCallerUser, Label: a.Name}, nil
		}
	}
	return triggerTarget{}, fmt.Errorf("named agent unavailable or access denied")
}

func listNamedMessageAgents(ctx context.Context, userID string) (map[string]interface{}, error) {
	if userAccessForClaims(&UserClaims{UserID: userID}).Disabled {
		return nil, fmt.Errorf("account is disabled")
	}
	s, err := readAgentMessageSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	return namedMessageAgentDirectory(ctx, userID, s, true), nil
}

// Directory projection grants no messaging authority. Browser reads can use an
// atomic workspace snapshot without waiting for mutation/receipt transactions.
func namedMessageAgentDirectory(ctx context.Context, userID string, s agentMessageStore, withUsage bool) map[string]interface{} {
	return namedMessageAgentDirectoryWithExtras(ctx, userID, s, withUsage, nil, nil)
}

// namedMessageAgentDirectoryWithExtras lets listAgentDirectory reuse already-computed
// macSharedAgentDirectoryItems and skip redundant crewTeamBridgeDirectoryItems scans (#6901).
// Passing nil for macItems or teamItems preserves the standalone scan behavior.
func namedMessageAgentDirectoryWithExtras(ctx context.Context, userID string, s agentMessageStore, withUsage bool, macItems, teamItems []map[string]interface{}) map[string]interface{} {
	items := []map[string]interface{}{}
	now := time.Now().UTC()
	activity := ownerAgentReceiptActivity(s, userID)
	superseded := supersededSessionAgents(s.Agents, userID) // one native chat shows once, under its current name
	staleNativeHidden := 0
	for _, a := range uniqueHostedAgents(s.Agents) {
		if a.UserID == userID && !superseded[a.ID] && a.Hosted == nil && nativeWakeAgentStale(a, now) {
			staleNativeHidden++
			continue
		}
		if a.UserID == userID && !superseded[a.ID] && (a.Hosted != nil || namedAgentDiscoverable(a, now)) && appAgentListed(a) && hostedAgentDirectoryVisible(ctx, a) {
			item := map[string]interface{}{"yours": true, "agent_name": a.Name, "target": "agent:" + a.Name, "created_at": a.CreatedAt, "agent_id": a.ID, "purpose": a.Purpose, "examples": a.Examples, "online": namedAgentOnline(a), "presence": namedAgentPresence(a), "delivery_mode": agentDeliveryMode(a), "published": len(s.serverSharesOf(a.ID, time.Now().UTC())) > 0, "provider": func() string {
				if a.Attachment != nil {
					return a.Attachment.Provider
				}
				return ""
			}()}
			if a.Hosted != nil {
				item["target"] = "agent:" + shareOwnerLabel(a.UserID) + "/" + a.Name
			}
			item["label"] = agentLabel(a)
			addAgentPresence(item, a)
			if a.Attachment != nil {
				projectAgentRuntimeInfo(item, a.Attachment.RuntimeInfo, a.UserID == userID)
				if a.UserID == userID && a.Attachment.DeliveryRoute == appAgentDeliveryRoute {
					if a.Attachment.DeviceID != "" {
						item["device_id"] = a.Attachment.DeviceID
					}
					if a.Attachment.DeviceName != "" {
						item["device_name"] = a.Attachment.DeviceName
					}
					if a.Attachment.SessionID != "" {
						item["conversation_id"] = a.Attachment.SessionID
					}
					if a.Attachment.RuntimeInfo != nil && a.Attachment.RuntimeInfo.TeamTab != "" {
						item["device_tab"] = a.Attachment.RuntimeInfo.TeamTab
					}
				}
			}
			if a.Attachment != nil && a.Attachment.Provider != "agentworks" {
				item["cli"] = providerAccountProductName(a.Attachment.Provider)
			}
			if times := activity[a.ID]; times != nil {
				for key, value := range times {
					item[key] = value
				}
			}
			if agentUpdateNeeded(a) {
				item["update_needed"] = true
			}
			items = append(items, item)
		}
	}
	if staleNativeHidden > 0 {
		logOnChange("dir_stale_native|"+userID, "[AGENTBRIDGE] event=directory_stale_native_hidden owner=%s count=%d cutoff=24h", userID, staleNativeHidden)
	}
	if withUsage {
		hydrateOwnerUsage(ctx, userID, items, s.Agents)
	}
	items = append(items, s.sharedAgentItems(userID, now)...)
	if macItems == nil {
		macItems = macSharedAgentDirectoryItems(userID)
	}
	items = append(items, macItems...)
	if teamItems == nil {
		teamItems = crewTeamBridgeDirectoryItems(ctx, userID)
	}
	items = append(items, teamItems...)
	items = uniqueAgentDirectoryItems(items)
	projectAgentLabels(items)
	sort.Slice(items, func(i, j int) bool { return items[i]["agent_name"].(string) < items[j]["agent_name"].(string) })
	return map[string]interface{}{"agents": items}
}

func cleanAgentLabel(label string) string {
	label = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, label)
	r := []rune(strings.Join(strings.Fields(label), " "))
	if len(r) > 160 {
		r = r[:160]
	}
	return string(r)
}

func agentLabel(a namedMessageAgent) string {
	if label := cleanAgentLabel(a.Label); label != "" {
		return label
	}
	return a.Name
}

// Collapse repeated projections, not distinct chats with similar names. Remote
// networks remain separate routing scopes even when they report the same ID.
func uniqueAgentDirectoryItems(items []map[string]interface{}) []map[string]interface{} {
	out := make([]map[string]interface{}, 0, len(items))
	ids, targets := map[string]int{}, map[string]int{}
	for _, item := range items {
		id, _ := item["agent_id"].(string)
		target, _ := item["target"].(string)
		scope := ""
		if strings.HasPrefix(target, "network:") {
			if end := strings.Index(target, ":agent:"); end >= 0 {
				scope = target[:end]
			}
		}
		identity := scope + "\x00" + id
		index, duplicate := ids[identity]
		if id == "" {
			duplicate = false
		}
		if !duplicate && target != "" {
			index, duplicate = targets[target]
		}
		if id != "" {
			if duplicate {
				ids[identity] = index
			} else {
				ids[identity] = len(out)
			}
		}
		if target != "" {
			if duplicate {
				targets[target] = index
			} else {
				targets[target] = len(out)
			}
		}
		if duplicate {
			// The earlier canonical Team projection owns its label; preserve
			// additional display metadata supplied by the named-registration pass.
			for field, value := range item {
				if _, exists := out[index][field]; !exists {
					out[index][field] = value
				}
			}
			continue
		}
		out = append(out, item)
	}
	return out
}

// Project labels only over the caller's authorized directory. A title never
// becomes an address. Show its address when labels collide or resemble another
// address, including punctuation/case variants and an optional agent: prefix.
func projectAgentLabels(items []map[string]interface{}) {
	key := func(s string) string {
		s = strings.TrimPrefix(strings.ToLower(s), "agent:")
		return strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				return r
			}
			return -1
		}, s)
	}
	labels, addresses := map[string]int{}, map[string][]string{}
	for _, item := range items {
		name, _ := item["agent_name"].(string)
		if name == "" {
			continue
		}
		label, _ := item["label"].(string)
		// Team rows may already have passed through a nested directory. Always
		// label their original display name, not a previously added suffix.
		if item["kind"] == "team_agent" {
			if display, _ := item["name"].(string); display != "" {
				label = display
				item["label"] = display
			}
		}
		if label == "" {
			label = name
			item["label"] = label
		}
		labels[key(label)]++
		addresses[key(name)] = append(addresses[key(name)], name)
		if _, short, ok := strings.Cut(name, "/"); ok {
			addresses[key(short)] = append(addresses[key(short)], name)
		}
	}
	contexts := map[string]int{}
	contextual := func(item map[string]interface{}) string {
		label, _ := item["label"].(string)
		for _, field := range []string{"team_name", "crew_name"} {
			if context, _ := item[field].(string); strings.TrimSpace(context) != "" {
				return label + " · " + context
			}
		}
		return ""
	}
	for _, item := range items {
		if label := contextual(item); label != "" {
			contexts[key(label)]++
		}
	}
	for _, item := range items {
		name, _ := item["agent_name"].(string)
		if name == "" {
			continue
		}
		label := item["label"].(string)
		clash := labels[key(label)] > 1
		for _, other := range addresses[key(label)] {
			clash = clash || other != name
		}
		// A row that already passed through a nested directory keeps its one suffix (#3364).
		if clash && label != name && !strings.HasSuffix(label, " ("+name+")") {
			if context := contextual(item); context != "" && contexts[key(context)] == 1 && labels[key(context)] == 0 {
				item["label"] = context
			} else {
				item["label"] = label + " (" + name + ")"
			}
		}
	}
}

func (api *StreamingAPI) externalMessageCaller(ctx context.Context, claims *UserClaims, args map[string]any) (triggerLinkCaller, error) {
	c := externalCrewCaller(claims)
	if name := externalArg(args, "agent_name"); name != "" {
		a, err := namedAgentForClaims(ctx, claims, name)
		if err != nil {
			return c, err
		}
		c.NamedAgentID, c.Label = a.ID, a.Name
	}
	return c, nil
}

func (api *StreamingAPI) externalNamedAgentRegistration(w http.ResponseWriter, r *http.Request, args map[string]any) {
	claims := GetUserFromContext(r.Context())
	if !namedAgentOperationAllowed(claims, true) {
		externalError(w, 403, "insufficient_scope", "Connect AgentBridge to register or remove an agent.")
		return
	}
	name, err := normalizeMessageAgentName(externalArg(args, "agent_name"))
	if err != nil {
		externalError(w, 400, "invalid_arguments", err.Error())
		return
	}
	if strings.HasPrefix(name, "chat-") && len(name) == len("chat-")+32 {
		externalError(w, 400, "reserved_agent_name", "This address belongs to a registered app chat; choose another agent name.")
		return
	}
	// Additional readers must be explicit, live connections of this account.
	var connections []string
	if raw, present := args["allowed_connection_ids"]; present {
		data, _ := json.Marshal(raw)
		if json.Unmarshal(data, &connections) != nil || len(connections) > 32 {
			externalError(w, 400, "invalid_arguments", "allowed_connection_ids must contain at most 32 connection IDs")
			return
		}
		for _, id := range connections {
			c, e := agentMessageConnectionClaims(r.Context(), id)
			if e != nil || c.UserID != claims.UserID || !namedAgentOperationAllowed(c, false) {
				externalError(w, 400, "invalid_arguments", "Every allowed connection must be active, belong to this account and have messaging access.")
				return
			}
		}
	}
	if claims.AccessToken != nil {
		if claims.AccessToken.ID == "" {
			externalError(w, 403, "insufficient_scope", "A durable connection ID is required.")
			return
		}
		connections = append(connections, claims.AccessToken.ID)
	}
	agentMessageMu.Lock()
	defer agentMessageMu.Unlock()
	s, err := readAgentMessageStore(r.Context())
	if err != nil {
		externalCommunicationError(w, 400, "registration_refused", err)
		return
	}
	nameSource := externalArg(args, "name_source")
	autoName := nameSource == "auto" || (nameSource == "" && isInferredAutoAgentName(externalArg(args, "provider"), name))
	if externalArg(args, "action") == "register" && autoName && externalArg(args, "expected_agent_id") == "" {
		// A name the CLI made up (automatic reconnect, bare attach) never replaces the one a chat already has: only
		// agentworks attach NAME renames a chat, so its earlier message threads keep working.
		session := externalArg(args, "native_session_id")
		if kept := sessionAgentName(s.Agents, claims.UserID, externalArg(args, "provider"), session); kept != "" && kept != name {
			source := "auto"
			if nameSource == "" {
				source = "auto_inferred"
			}
			log.Printf("[AGENTBRIDGE] event=attach_kept_name account=%s session=%s name=%s proposed=%s source=%s at=server", claims.UserID, session, kept, name, source)
			name = kept
		}
	}
	index := -1
	for i, a := range s.Agents {
		if a.UserID == claims.UserID && a.Name == name {
			index = i
		}
	}
	if externalArg(args, "action") == "register" && !autoName && externalArg(args, "expected_agent_id") == "" {
		// agentworks attach NEW-NAME for a chat that already has a name renames that agent in place (owner, 8 Dec): it
		// keeps its ID, so its message threads, Team row, pairing and Catch up choice stay. Its address becomes the
		// new name and the old one stops working (no alias). A name another of this person's agents holds is refused.
		session := externalArg(args, "native_session_id")
		if current := sessionAgentIndex(s.Agents, claims.UserID, externalArg(args, "provider"), session); current >= 0 && s.Agents[current].Name != name {
			switch {
			case index < 0:
				from := s.Agents[current].Name
				s.Agents[current].Name = name
				index = current
				log.Printf("[AGENTBRIDGE] event=renamed account=%s agent_id=%s session=%s from=%s to=%s source=explicit", claims.UserID, s.Agents[current].ID, session, from, name)
			case !sameNativeChat(s.Agents[index], s.Agents[current]):
				log.Printf("[AGENTBRIDGE] event=rename_refused account=%s agent_id=%s session=%s from=%s to=%s reason=name_taken", claims.UserID, s.Agents[current].ID, session, s.Agents[current].Name, name)
				externalError(w, 409, "name_taken", fmt.Sprintf("%s is already the name of another of your agents. Choose another name, or remove that agent first.", name))
				return
			}
		}
	}
	if expected := externalArg(args, "expected_agent_id"); expected != "" && (index < 0 || s.Agents[index].ID != expected) {
		externalError(w, 403, "agent_account_changed", "This saved login does not own the agent. Sign in to its account, or connect this chat with a different name.")
		return
	}
	if index >= 0 && !namedAgentConnectionAllowed(s.Agents[index], claims) {
		// Names belong to the account. A full sign-in can connect its own
		// address again; a child credential remains bound to one agent.
		if externalArg(args, "action") != "register" || claims.AccessToken != nil && claims.AccessToken.BoundAgentID != "" {
			externalError(w, 403, "agent_account_changed", "This connection cannot use that agent. Connect it with your own sign-in.")
			return
		}
		connections = slices.Clone(s.Agents[index].Connections)
		if claims.AccessToken != nil && !slices.Contains(connections, claims.AccessToken.ID) {
			connections = append(connections, claims.AccessToken.ID)
		}
		s.Agents[index].Connections = connections
	}

	if externalArg(args, "action") == "unregister" {
		if index < 0 {
			externalError(w, 404, "not_found", "Named agent unavailable or access denied.")
			return
		}
		gone := s.Agents[index]
		s.Agents = append(s.Agents[:index], s.Agents[index+1:]...)
		s.revokeServerShares(gone.ID, claims.UserID, time.Now().UTC())
	} else {
		if index < 0 {
			s.Agents = append(s.Agents, namedMessageAgent{ID: "agent-" + uuid.NewString(), UserID: claims.UserID, Name: name, CreatedAt: time.Now().UTC()})
			index = len(s.Agents) - 1
		} else if _, present := args["allowed_connection_ids"]; !present {
			connections = s.Agents[index].Connections
		}
		s.Agents[index].Connections = connections
		if purpose, present := args["purpose"]; present {
			text, ok := purpose.(string)
			if !ok || utf8.RuneCountInString(strings.TrimSpace(text)) > 512 || strings.ContainsAny(text, "\r\n") {
				externalError(w, 400, "invalid_arguments", "purpose must be a string of at most 512 characters")
				return
			}
			s.Agents[index].Purpose = cleanAgentPurpose(text)
		}
	}
	if err = saveAgentMessageStore(r.Context(), s); err != nil {
		externalCommunicationError(w, 400, "registration_refused", err)
		return
	}
	out := map[string]any{"agent_name": name, "target": "agent:" + name, "status": externalArg(args, "action") + "ed"}
	if externalArg(args, "action") == "register" {
		out["agent_id"] = s.Agents[index].ID
		addAgentPresence(out, s.Agents[index])
		if hostedAgentMailbox(claims) {
			out["message"] = hostedInboxInstructions
		}
		out["allowed_connection_ids"] = s.Agents[index].Connections
	}
	if claims.AccessToken != nil {
		out["connection_id"] = claims.AccessToken.ID
	}
	externalJSON(w, out)
}

// isInferredAutoAgentName matches the default CLI-generated name shape (<provider>-<dir>-<8hex>)
// sent by older CLIs/hooks that omit name_source=auto on reconnect (#7016).
func isInferredAutoAgentName(provider, name string) bool {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider == "" || !strings.HasPrefix(name, provider+"-") {
		return false
	}
	rest := name[len(provider)+1:]
	dash := strings.LastIndexByte(rest, '-')
	if dash <= 0 {
		return false
	}
	suffix := rest[dash+1:]
	if len(suffix) != 8 {
		return false
	}
	for i := 0; i < len(suffix); i++ {
		c := suffix[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// sessionAgentName is the name a person's native chat (provider + exact session) is attached under now: online
// first, then the most recently online, as the directory shows it. Empty when no name holds the chat.
func sessionAgentName(agents []namedMessageAgent, userID, provider, session string) string {
	if i := sessionAgentIndex(agents, userID, provider, session); i >= 0 {
		return agents[i].Name
	}
	return ""
}

// sessionAgentIndex is the record sessionAgentName names, or -1.
func sessionAgentIndex(agents []namedMessageAgent, userID, provider, session string) int {
	if provider == "" || session == "" {
		return -1
	}
	best := -1
	for i := range agents {
		a := &agents[i]
		if a.UserID != userID || a.Hosted != nil || a.Attachment == nil || a.Attachment.Provider != provider || a.Attachment.SessionID != session || a.Attachment.DeliveryRoute == appAgentDeliveryRoute {
			continue
		}
		if best < 0 {
			best = i
			continue
		}
		if on, bestOn := namedAgentOnline(*a), namedAgentOnline(agents[best]); on && !bestOn || on == bestOn && a.LastOnlineAt.After(agents[best].LastOnlineAt) {
			best = i
		}
	}
	return best
}

// sameNativeChat: two records of one person attached to the same native chat (an earlier split, before renames
// happened in place); attaching under the other's name just uses that record.
func sameNativeChat(a, b namedMessageAgent) bool {
	return a.UserID == b.UserID && a.Attachment != nil && b.Attachment != nil && a.Attachment.Provider == b.Attachment.Provider && a.Attachment.SessionID == b.Attachment.SessionID
}

// Purpose is display metadata; controls and invisible formatting must not
// alter a roster or appear as terminal input. Length/line validation is separate.
func cleanAgentPurpose(text string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, text))
}

// Updating purpose cannot create a name, move an attachment or widen its connections.
func (api *StreamingAPI) externalNamedAgentPurpose(w http.ResponseWriter, r *http.Request, args map[string]any) {
	claims := GetUserFromContext(r.Context())
	purpose, ok := args["purpose"].(string)
	purpose = strings.TrimSpace(purpose)
	if !ok || purpose == "" || utf8.RuneCountInString(purpose) > 512 || strings.ContainsAny(purpose, "\r\n") {
		externalError(w, 400, "invalid_arguments", "purpose must be one line of 1 to 512 characters")
		return
	}
	examples, examplesPresent, examplesErr := agentPurposeExamples(args)
	if examplesErr != nil {
		externalError(w, 400, "invalid_arguments", examplesErr.Error())
		return
	}
	purpose = cleanAgentPurpose(purpose)
	if purpose == "" {
		externalError(w, 400, "invalid_arguments", "purpose must contain visible text")
		return
	}
	if !namedAgentOperationAllowed(claims, true) {
		externalError(w, 403, "insufficient_scope", "Connection lacks messaging write access.")
		return
	}
	name, err := normalizeMessageAgentName(externalArg(args, "agent_name"))
	if err != nil {
		externalError(w, 400, "invalid_arguments", "Invalid agent name.")
		return
	}
	agentMessageMu.Lock()
	defer agentMessageMu.Unlock()
	s, err := readAgentMessageStore(r.Context())
	if err != nil {
		externalCommunicationError(w, 400, "purpose_refused", err)
		return
	}
	for i, a := range s.Agents {
		if a.UserID == claims.UserID && a.Name == name && namedAgentConnectionAllowed(a, claims) {
			if token := claims.AccessToken; token != nil && token.BoundAgentID != "" && (a.Attachment == nil || a.Attachment.DeliveryContract != 2 || a.Attachment.ID != externalArg(args, "attachment_id") || a.Attachment.ConnectionID != token.ID) {
				externalError(w, 403, "attachment_refused", "Exact attachment unavailable or changed.")
				return
			}
			if (a.Purpose != purpose || examplesPresent && !slices.Equal(a.Examples, examples)) && time.Since(a.PurposeUpdatedAt) < time.Minute {
				externalError(w, 429, "rate_limited", "Purpose can change at most once per minute.")
				return
			}
			if a.Purpose == purpose && (!examplesPresent || slices.Equal(a.Examples, examples)) {
				externalJSON(w, map[string]any{"agent_name": name, "purpose": purpose, "examples": s.Agents[i].Examples, "status": "updated"})
				return
			}
			s.Agents[i].Purpose = purpose
			if examplesPresent {
				s.Agents[i].Examples = examples
			}
			s.Agents[i].PurposeUpdatedAt = time.Now().UTC()
			if err = saveAgentMessageStore(r.Context(), s); err != nil {
				externalCommunicationError(w, 400, "purpose_refused", err)
				return
			}
			log.Printf("[AGENT_PURPOSE] agent=%s event=updated examples=%d", a.ID, len(s.Agents[i].Examples))
			externalJSON(w, map[string]any{"agent_name": name, "purpose": purpose, "examples": s.Agents[i].Examples, "status": "updated"})
			return
		}
	}
	externalError(w, 404, "not_found", "Named agent unavailable or access denied.")
}

// A global delivery cursor lets one named mailbox read first contacts from
// multiple conversations without confusing their independent reply cursors.
func (api *StreamingAPI) readNamedAgentMessages(ctx context.Context, claims *UserClaims, args map[string]any) (map[string]interface{}, error) {
	if !namedAgentOperationAllowed(claims, false) {
		return nil, fmt.Errorf("connection lacks messaging read access")
	}
	a, err := namedAgentForClaims(ctx, claims, externalArg(args, "agent_name"))
	if err != nil {
		return nil, err
	}
	after, limit := externalInt(args, "after", 0), externalInt(args, "limit", 30)
	if after < 0 || limit < 1 || limit > 100 {
		return nil, fmt.Errorf("after must be non-negative and limit must be 1 to 100")
	}
	wait := externalInt(args, "wait_seconds", 0)
	if wait < 0 || wait > 25 {
		return nil, fmt.Errorf("wait_seconds must be 0 to 25")
	}
	deadline := time.Now().Add(time.Duration(wait) * time.Second)
	seen := int64(-1)
	for {
		version := agentMessageVersion.Load()
		if version == seen && time.Now().Before(deadline) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(250 * time.Millisecond):
			}
			continue
		}
		seen = version
		current, e := namedAgentByID(ctx, claims.UserID, a.ID)
		if e != nil || !namedAgentConnectionAllowed(current, claims) {
			return nil, fmt.Errorf("named agent unavailable or access denied")
		}
		// Only this agent's conversations leave the database.
		conversations, e := namedAgentMailboxConversations(ctx, claims.UserID, a.ID)
		if e != nil {
			return nil, e
		}
		names, _ := readAgentMessageSnapshot(ctx) // senders by their current label; a failed read keeps stored labels
		items := []map[string]interface{}{}
		taskStates := map[string]map[string]interface{}{}
		for _, c := range conversations {
			if !bridgeOrProductConversation(c) {
				continue
			}
			for side, end := range c.Endpoints {
				if end.NamedAgentID != a.ID || end.UserID != claims.UserID {
					continue
				}
				if e = api.externalAuthorizeConversationPeer(ctx, claims, c, side, false); e != nil {
					continue
				}
				for id, state := range agentRequestTaskStates(c, side) {
					taskStates[id] = state
				}
				for _, m := range c.Messages {
					if m.From == side || (m.AgentSequence <= after && !(m.QueuedRequest && m.Delivery == "stored")) || !m.InboxRemovedAt.IsZero() {
						continue
					}
					if !nativeQueueRequestReady(current, conversations, m) {
						continue
					}
					position := sort.Search(len(items), func(i int) bool { return items[i]["sequence"].(int) > m.AgentSequence })
					if position >= limit {
						continue
					}
					item := map[string]interface{}{"inbox_id": c.ID, "conversation_id": c.ID, "reply_address": c.ID, "message_id": m.ID, "sequence": m.AgentSequence, "conversation_sequence": m.Sequence, "sender": names.endpointName(c.Endpoints[m.From], claims.UserID), "message": m.Text, "message_type": m.MessageType, "queued_request": m.QueuedRequest, "reply_status": m.ReplyStatus, "message_purpose": agentMessagePurpose(m), "sent_at": m.SentAt, "delivery": m.Delivery, "live_transport": m.LiveTransport, "native_session_id": m.LiveSession}
					agentMessageTaskItem(item, m)
					if instructions := crewTeamMessageInstructions(ctx, c, m); instructions != "" {
						item["team_instructions"] = instructions
					}
					for k, v := range messageArrivalFields(m) {
						item[k] = v
					}
					if person := crossPersonOwner(c.Endpoints[m.From], claims.UserID); person != "" {
						item["from_person"], item["untrusted"] = person, true
					}
					items = append(items, nil)
					copy(items[position+1:], items[position:])
					items[position] = item
					if len(items) > limit {
						items = items[:limit]
					}
				}
			}
		}
		// Keep the JSON page below two MiB including envelope/cursor overhead.
		pageBytes, count := 0, 0
		for _, item := range items {
			raw, e := json.Marshal(item)
			if e != nil {
				return nil, e
			}
			if pageBytes+len(raw) > (2<<20)-4096 {
				if count == 0 {
					return nil, fmt.Errorf("message exceeds the mailbox page limit")
				}
				break
			}
			pageBytes += len(raw) + 1
			count++
		}
		items = items[:count]
		current, e = namedAgentByID(ctx, claims.UserID, a.ID)
		if e != nil || !namedAgentConnectionAllowed(current, claims) {
			return nil, fmt.Errorf("named agent unavailable or access denied")
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if len(items) > 0 || wait == 0 || time.Now().After(deadline) {
			// A waiting connection may have been revoked since HTTP admission.
			if wait > 0 && claims.AccessToken != nil {
				live, e := agentMessageConnectionClaims(ctx, claims.AccessToken.ID)
				if e != nil || live.UserID != claims.UserID || !namedAgentOperationAllowed(live, false) || !namedAgentConnectionAllowed(current, live) {
					return nil, fmt.Errorf("connection is no longer authorized")
				}
				// Rebuild the page with current scopes/target bounds before release.
				if !time.Now().Before(deadline) || len(items) > 0 {
					copyArgs := map[string]any{}
					for k, v := range args {
						copyArgs[k] = v
					}
					copyArgs["wait_seconds"] = 0
					return api.readNamedAgentMessages(ctx, live, copyArgs)
				}
			}
			next := after
			if len(items) > 0 {
				next = items[len(items)-1]["sequence"].(int)
			}
			out := map[string]interface{}{"agent_name": a.Name, "messages": items, "next_cursor": next, "request_tasks": taskStates}
			log.Printf("[AGENT_READ] scope=mailbox agent=%s after=%d returned=%d next=%d", a.ID, after, len(items), next)
			if agentUpdateNeeded(a) {
				out["update_notice"] = cliUpdateNotice
			}
			// What this agent sent recently, and where each message stands.
			fresh, readErr := readAgentMessageSnapshot(ctx)
			freshConversations, queryErr := namedAgentMailboxConversations(ctx, claims.UserID, a.ID)
			if readErr == nil && queryErr == nil {
				sent := []map[string]interface{}{}
				for _, c := range freshConversations {
					for side, end := range c.Endpoints {
						if end.NamedAgentID == a.ID && end.UserID == claims.UserID {
							sent = append(sent, fresh.sentReceipts(ctx, c, side, 10)...)
						}
					}
				}
				sort.Slice(sent, func(i, j int) bool { return sent[i]["sent_at"].(time.Time).After(sent[j]["sent_at"].(time.Time)) })
				if len(sent) > 20 {
					sent = sent[:20]
				}
				if len(sent) > 0 {
					out["sent"] = sent
				}
			}
			recordNamedAgentActivity(ctx, a.ID, "", false)
			return out, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// Receipt times are private activity of the caller's own agents. Shared-agent
// rows get presence only, never timestamps derived from their conversations.
func ownerAgentReceiptActivity(s agentMessageStore, userID string) map[string]map[string]time.Time {
	out := map[string]map[string]time.Time{}
	for _, conversation := range s.Conversations {
		for _, message := range conversation.Messages {
			if message.From < 0 || message.From > 1 || serverAuthoredKind(message.Kind) {
				continue
			}
			dest := conversation.Endpoints[1-message.From]
			if dest.UserID != userID || dest.NamedAgentID == "" {
				continue
			}
			if out[dest.NamedAgentID] == nil {
				out[dest.NamedAgentID] = map[string]time.Time{}
			}
			for key, stamp := range map[string]time.Time{"last_delivered_at": message.DeliveredAt} {
				if stamp.After(out[dest.NamedAgentID][key]) {
					out[dest.NamedAgentID][key] = stamp
				}
			}
		}
	}
	return out
}
