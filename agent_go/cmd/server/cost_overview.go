package server

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/costledger"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspaceref"
)

// Consolidated cost view (Providers → Costs): recorded usage across workflows,
// Crews, and product projects the caller can see, split by scope and model.
// Ledger workflow IDs are folded into one row per work root. Totals are
// recomputed from visible rows; chat and unattributed activity is admin-only.

const (
	costOverviewKindWorkflow = "workflow"
	costOverviewKindCrew     = "crew"
	costOverviewKindProduct  = "product"
	costOverviewKindOther    = "other"

	costOverviewOtherID = "other"
	crewProjectsSegment = "Chats/Work/projects/"
)

type costOverviewItem struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	OwnerID    string `json:"owner_id,omitempty"`
	OwnerEmail string `json:"owner_email,omitempty"`
	costledger.WorkflowAggregate
	ByUser []*costOverviewActor `json:"by_user,omitempty"`
	ByBot  []*costOverviewBot   `json:"by_bot,omitempty"`
	ByMCP  []*costOverviewMCP   `json:"by_mcp,omitempty"`
}

type costOverviewUser struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind,omitempty"`
	costledger.UserAggregate
	ByWork []*costOverviewWork `json:"by_work,omitempty"`
}

type costOverviewActor struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind,omitempty"`
	costledger.UserAggregate
}

type costOverviewWork struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Name string `json:"name"`
	costledger.UserAggregate
}

type costOverviewBot struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Workflow string `json:"workflow"`
	costledger.BotAggregate
}

type costOverviewMCPUser struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email,omitempty"`
	costledger.MCPAggregate
}

type costOverviewMCP struct {
	ByUser []*costOverviewMCPUser `json:"by_user,omitempty"`
	Server string                 `json:"server"`
	costledger.MCPAggregate
}

type costOverviewResponse struct {
	ByConversation []*costledger.ConversationAggregate `json:"by_conversation,omitempty"`
	From           string                              `json:"from,omitempty"`
	To             string                              `json:"to,omitempty"`
	Total          costledger.Aggregate                `json:"total"`
	PrevTotal      *costledger.Aggregate               `json:"prev_total,omitempty"`
	ByDate         map[string]*costledger.Aggregate    `json:"by_date,omitempty"`
	ByProvider     map[string]*costledger.Aggregate    `json:"by_provider"`
	ByModel        map[string]*costledger.Aggregate    `json:"by_model"`
	Items          []*costOverviewItem                 `json:"items"`
	ByUser         []*costOverviewUser                 `json:"by_user"`
	ByBot          []*costOverviewBot                  `json:"by_bot"`
	ByMCP          []*costOverviewMCP                  `json:"by_mcp"`
	// IncludesOther reports whether chat/unattributed spend is in the view
	// (admins only), so the UI can say what the total covers.
	IncludesOther bool `json:"includes_other"`
	// ByAccount is LLM spend per provider and account within this report's
	// visible work, with account ownership rules (provider_account_costs.go).
	ByAccount []*providerCost `json:"by_account"`
}

// costOverviewRoot folds a ledger workflow_id into the row it belongs to.
func costOverviewRoot(workflowID string) (id, kind, name, ownerID string) {
	path := strings.Trim(strings.ReplaceAll(strings.TrimSpace(workflowID), "\\", "/"), "/")
	path = foldCrewRootForStoredReference(path)
	if rest, ok := strings.CutPrefix(path, "Workflow/"); ok {
		folder, _, _ := strings.Cut(rest, "/")
		if folder != "" {
			return "Workflow/" + folder, costOverviewKindWorkflow, folder, ""
		}
	}
	// A Crew at the shared root (PLAT-442 step 4): the row is its Crew/<folder>, owned by its registered owner.
	if folder, shared := workspaceref.MustParse(path).SharedProject(); shared {
		root := workspaceref.SharedProjectPath(folder)
		owner, _ := crewProjectOwnerID(root)

		return root, costOverviewKindCrew, folder, owner
	}

	// Product project usage can be recorded against its physical workspace,
	// e.g. _users/<owner>/Chats/Example/projects/<project>. Do not fold
	// these into the admin-only "other" bucket: their owner should see them.
	if ref := workspaceref.MustParse(path); ref.HasOwner() {
		if logical := strings.Split(ref.Logical(), "/"); len(logical) >= 4 && logical[0] == "Chats" && logical[1] != "" &&
			logical[2] == "projects" && logical[3] != "" {
			root := ref.WithLogical(strings.Join(logical[:4], "/")).String()
			return root, costOverviewKindProduct, logical[1] + " · " + logical[3], ref.Owner()
		}
	}
	return costOverviewOtherID, costOverviewKindOther, "Unattributed activity", ""
}

func costOverviewProductVisible(id, userID string, admin bool) bool {
	return costOverviewProductVisibleTo(id, userID, admin, false)
}

// costOverviewProductVisibleTo also lets a Code reviewer see every Code's
// row (and its per-person split), and no other product's.
func costOverviewProductVisibleTo(id, userID string, admin, codeReviewer bool) bool {
	root, kind, _, ownerID := costOverviewRoot(id)
	if kind != costOverviewKindProduct {
		return false
	}
	if admin || (userID != "" && ownerID == sanitizeUserIDForPath(userID)) {
		return true
	}
	return codeReviewer && costOverviewIsCode(root)
}

// costOverviewIsCode reports whether a product row is a Code workspace.
func costOverviewIsCode(root string) bool {
	return isProjectWorkspacePath(root)
}

func mergeWorkflowAggregate(target *costledger.WorkflowAggregate, source *costledger.WorkflowAggregate) {
	target.Aggregate.Merge(source.Aggregate)
	if target.ByScope == nil {
		target.ByScope = make(map[string]*costledger.Aggregate)
	}
	if target.ByModel == nil {
		target.ByModel = make(map[string]*costledger.Aggregate)
	}
	mergeAggregateMap(target.ByScope, source.ByScope)
	mergeAggregateMap(target.ByModel, source.ByModel)
	if len(source.BySource) > 0 && target.BySource == nil {
		target.BySource = make(map[string]*costledger.SourceAggregate)
	}
	for id, sourceUsage := range source.BySource {
		if sourceUsage == nil {
			continue
		}
		if target.BySource[id] == nil {
			target.BySource[id] = &costledger.SourceAggregate{}
		}
		target.BySource[id].Merge(sourceUsage)
	}
}

func mergeAggregateMap(target, source map[string]*costledger.Aggregate) {
	for key, aggregate := range source {
		if aggregate == nil {
			continue
		}
		bucket, ok := target[key]
		if !ok {
			bucket = &costledger.Aggregate{}
			target[key] = bucket
		}
		bucket.Merge(*aggregate)
	}
}

func mergeUserAggregate(target *costledger.UserAggregate, source *costledger.UserAggregate) {
	target.Aggregate.Merge(source.Aggregate)
	if target.ByScope == nil {
		target.ByScope = make(map[string]*costledger.Aggregate)
	}
	if target.ByModel == nil {
		target.ByModel = make(map[string]*costledger.Aggregate)
	}
	mergeAggregateMap(target.ByScope, source.ByScope)
	mergeAggregateMap(target.ByModel, source.ByModel)
}

func mergeMCPUsers(target *costOverviewMCP, users map[string]*costledger.MCPAggregate) {
	for id, usage := range users {
		if usage == nil {
			continue
		}
		var actor *costOverviewMCPUser
		for _, existing := range target.ByUser {
			if existing.ID == id {
				actor = existing
				break
			}
		}
		if actor == nil {
			actor = &costOverviewMCPUser{ID: id, Name: costOverviewUserName(id), Email: costOverviewOwnerEmail(id)}
			target.ByUser = append(target.ByUser, actor)
		}
		actor.Calls += usage.Calls
		actor.UnpricedCalls += usage.UnpricedCalls
		actor.RecordedCostUSD += usage.RecordedCostUSD
	}
	sort.Slice(target.ByUser, func(i, j int) bool {
		if target.ByUser[i].Calls != target.ByUser[j].Calls {
			return target.ByUser[i].Calls > target.ByUser[j].Calls
		}
		return target.ByUser[i].ID < target.ByUser[j].ID
	})
}

func costOverviewOwnerEmail(userID string) string {
	if userID == "" {
		return ""
	}
	if user := directoryUserFor(userID, "", ""); user != nil {
		if email := strings.TrimSpace(user.Email); email != "" {
			return email
		}
		if strings.Contains(user.Username, "@") {
			return strings.TrimSpace(user.Username)
		}
	}
	return ""
}

func costOverviewUserKind(userID string) string {
	if userID == "" {
		return "unattributed"
	}
	if strings.HasPrefix(userID, "bot-") {
		return "bot"
	}
	if strings.HasPrefix(userID, "team-") {
		return "team"
	}
	return "user"
}

func costOverviewUserName(userID string) string {
	if userID == "" {
		return "Unattributed"
	}
	if strings.HasPrefix(userID, "bot-") {
		return "Bot · " + userID
	}
	if projectID, ok := strings.CutPrefix(userID, "team-"); ok && projectID != "" {
		if name := strings.TrimSpace(crewTeamProjectName(projectID)); name != "" && name != "Project" {
			return "Team · " + name
		}
		short := projectID
		if len(short) > 8 {
			short = short[:8]
		}
		return "Team · " + short
	}
	return logUsernameForUserID(userID)
}

// buildCostOverview folds and filters a ledger summary. visible decides
// whether a workflow or Crew row is shown; includeOther gates chat and
// unattributed spend.
func buildCostOverview(summary *costledger.Summary, visible func(id, kind string) bool, includeOther bool) *costOverviewResponse {
	resp := &costOverviewResponse{
		ByDate:        make(map[string]*costledger.Aggregate),
		ByProvider:    make(map[string]*costledger.Aggregate),
		ByModel:       make(map[string]*costledger.Aggregate),
		Items:         []*costOverviewItem{},
		ByUser:        []*costOverviewUser{},
		ByBot:         []*costOverviewBot{},
		ByMCP:         []*costOverviewMCP{},
		IncludesOther: includeOther,
	}
	if summary == nil {
		return resp
	}
	resp.From, resp.To = summary.From, summary.To
	items := make(map[string]*costOverviewItem)
	users := make(map[string]*costOverviewUser)
	itemUsers := make(map[string]map[string]*costOverviewActor)
	userWorks := make(map[string]map[string]*costOverviewWork)
	bots := make(map[string]*costOverviewBot)
	servers := make(map[string]*costOverviewMCP)
	itemServers := make(map[string]map[string]*costOverviewMCP)
	allowed := make(map[string]bool)
	for workflowID, aggregate := range summary.ByWorkflow {
		if aggregate == nil {
			continue
		}
		id, kind, name, ownerID := costOverviewRoot(workflowID)
		ok, seen := allowed[id]
		if !seen {
			ok = includeOther
			if kind != costOverviewKindOther {
				ok = visible(id, kind)
			}
			allowed[id] = ok
		}
		if !ok {
			continue
		}
		item, exists := items[id]
		if !exists {
			item = &costOverviewItem{ID: id, Kind: kind, Name: name, OwnerID: ownerID, OwnerEmail: costOverviewOwnerEmail(ownerID)}
			items[id] = item
		}
		mergeWorkflowAggregate(&item.WorkflowAggregate, aggregate)
	}
	for _, conversation := range summary.ByConversation {
		root, _, _, _ := costOverviewRoot(conversation.WorkflowID)
		if allowed[root] {
			resp.ByConversation = append(resp.ByConversation, conversation)
		}
	}
	sort.Slice(resp.ByConversation, func(i, j int) bool {
		a, b := resp.ByConversation[i], resp.ByConversation[j]
		if a.TotalCostUSD != b.TotalCostUSD {
			return a.TotalCostUSD > b.TotalCostUSD
		}
		return a.SessionID < b.SessionID
	})
	for workflowID, byDate := range summary.ByWorkflowDate {
		root, _, _, _ := costOverviewRoot(workflowID)
		if !allowed[root] {
			continue
		}
		mergeAggregateMap(resp.ByDate, byDate)
	}
	for workflowID, byUser := range summary.ByWorkflowUser {
		id, kind, name, _ := costOverviewRoot(workflowID)
		if !allowed[id] {
			continue
		}
		for userID, aggregate := range byUser {
			if aggregate == nil {
				continue
			}
			user := users[userID]
			if user == nil {
				user = &costOverviewUser{ID: userID, Name: costOverviewUserName(userID), Kind: costOverviewUserKind(userID)}
				users[userID] = user
			}
			mergeUserAggregate(&user.UserAggregate, aggregate)
			if itemUsers[id] == nil {
				itemUsers[id] = make(map[string]*costOverviewActor)
			}
			actor := itemUsers[id][userID]
			if actor == nil {
				actor = &costOverviewActor{ID: userID, Name: user.Name, Kind: user.Kind}
				itemUsers[id][userID] = actor
			}
			mergeUserAggregate(&actor.UserAggregate, aggregate)
			if userWorks[userID] == nil {
				userWorks[userID] = make(map[string]*costOverviewWork)
			}
			work := userWorks[userID][id]
			if work == nil {
				work = &costOverviewWork{ID: id, Kind: kind, Name: name}
				userWorks[userID][id] = work
			}
			mergeUserAggregate(&work.UserAggregate, aggregate)
		}
	}
	for workflowID, byBot := range summary.ByWorkflowBot {
		root, _, workflowName, _ := costOverviewRoot(workflowID)
		if !allowed[root] {
			continue
		}
		for _, aggregate := range byBot {
			if aggregate == nil {
				continue
			}
			id := aggregate.Platform + ":" + aggregate.UserID + ":" + root
			bot := bots[id]
			if bot == nil {
				name := strings.ToUpper(aggregate.Platform[:1]) + aggregate.Platform[1:]
				if strings.HasPrefix(aggregate.UserID, "bot-") {
					routeID := strings.TrimPrefix(aggregate.UserID, "bot-"+aggregate.Platform+"-")
					if len(routeID) > 6 {
						routeID = routeID[len(routeID)-6:]
					}
					name += " · " + workflowName + " · " + routeID
				} else if aggregate.UserID != "" {
					name += " · " + logUsernameForUserID(aggregate.UserID) + " · " + workflowName
				} else {
					name += " · " + workflowName
				}
				bot = &costOverviewBot{ID: id, Name: name, Workflow: root, BotAggregate: costledger.BotAggregate{Platform: aggregate.Platform, UserID: aggregate.UserID}}
				bots[id] = bot
			}
			bot.Aggregate.Merge(aggregate.Aggregate)
		}
	}
	for workflowID, byServer := range summary.ByWorkflowMCP {
		root, _, _, _ := costOverviewRoot(workflowID)
		if !allowed[root] {
			continue
		}
		for server, aggregate := range byServer {
			if aggregate == nil {
				continue
			}
			bucket := servers[server]
			if bucket == nil {
				bucket = &costOverviewMCP{Server: server}
				servers[server] = bucket
			}
			bucket.Calls += aggregate.Calls
			bucket.UnpricedCalls += aggregate.UnpricedCalls
			bucket.RecordedCostUSD += aggregate.RecordedCostUSD
			mergeMCPUsers(bucket, aggregate.ByUser)
			if itemServers[root] == nil {
				itemServers[root] = make(map[string]*costOverviewMCP)
			}
			local := itemServers[root][server]
			if local == nil {
				local = &costOverviewMCP{Server: server}
				itemServers[root][server] = local
			}
			local.Calls += aggregate.Calls
			local.UnpricedCalls += aggregate.UnpricedCalls
			local.RecordedCostUSD += aggregate.RecordedCostUSD
			mergeMCPUsers(local, aggregate.ByUser)
		}
	}
	for _, user := range users {
		for _, work := range userWorks[user.ID] {
			user.ByWork = append(user.ByWork, work)
		}
		sort.Slice(user.ByWork, func(i, j int) bool {
			if user.ByWork[i].TotalCostUSD != user.ByWork[j].TotalCostUSD {
				return user.ByWork[i].TotalCostUSD > user.ByWork[j].TotalCostUSD
			}
			return user.ByWork[i].ID < user.ByWork[j].ID
		})
		resp.ByUser = append(resp.ByUser, user)
	}
	sort.Slice(resp.ByUser, func(i, j int) bool {
		if resp.ByUser[i].TotalCostUSD != resp.ByUser[j].TotalCostUSD {
			return resp.ByUser[i].TotalCostUSD > resp.ByUser[j].TotalCostUSD
		}
		return resp.ByUser[i].ID < resp.ByUser[j].ID
	})
	for _, bot := range bots {
		resp.ByBot = append(resp.ByBot, bot)
		if item := items[bot.Workflow]; item != nil {
			item.ByBot = append(item.ByBot, bot)
		}
	}
	sort.Slice(resp.ByBot, func(i, j int) bool {
		if resp.ByBot[i].TotalCostUSD != resp.ByBot[j].TotalCostUSD {
			return resp.ByBot[i].TotalCostUSD > resp.ByBot[j].TotalCostUSD
		}
		return resp.ByBot[i].ID < resp.ByBot[j].ID
	})
	for _, server := range servers {
		resp.ByMCP = append(resp.ByMCP, server)
	}
	sort.Slice(resp.ByMCP, func(i, j int) bool {
		if resp.ByMCP[i].Calls != resp.ByMCP[j].Calls {
			return resp.ByMCP[i].Calls > resp.ByMCP[j].Calls
		}
		return resp.ByMCP[i].Server < resp.ByMCP[j].Server
	})
	for _, item := range items {
		for _, actor := range itemUsers[item.ID] {
			item.ByUser = append(item.ByUser, actor)
		}
		sort.Slice(item.ByUser, func(i, j int) bool {
			if item.ByUser[i].TotalCostUSD != item.ByUser[j].TotalCostUSD {
				return item.ByUser[i].TotalCostUSD > item.ByUser[j].TotalCostUSD
			}
			return item.ByUser[i].ID < item.ByUser[j].ID
		})
		sort.Slice(item.ByBot, func(i, j int) bool {
			if item.ByBot[i].TotalCostUSD != item.ByBot[j].TotalCostUSD {
				return item.ByBot[i].TotalCostUSD > item.ByBot[j].TotalCostUSD
			}
			return item.ByBot[i].ID < item.ByBot[j].ID
		})
		for _, server := range itemServers[item.ID] {
			item.ByMCP = append(item.ByMCP, server)
		}
		sort.Slice(item.ByMCP, func(i, j int) bool {
			if item.ByMCP[i].Calls != item.ByMCP[j].Calls {
				return item.ByMCP[i].Calls > item.ByMCP[j].Calls
			}
			return item.ByMCP[i].Server < item.ByMCP[j].Server
		})
		resp.Items = append(resp.Items, item)
		resp.Total.Merge(item.Aggregate)
		mergeAggregateMap(resp.ByModel, item.ByModel)
		for _, aggregate := range item.ByModel {
			provider := aggregate.Provider
			if provider == "" {
				provider = "unknown"
			}
			bucket, ok := resp.ByProvider[provider]
			if !ok {
				bucket = &costledger.Aggregate{}
				resp.ByProvider[provider] = bucket
			}
			bucket.Merge(*aggregate)
		}
	}
	sort.Slice(resp.Items, func(i, j int) bool {
		if resp.Items[i].TotalCostUSD != resp.Items[j].TotalCostUSD {
			return resp.Items[i].TotalCostUSD > resp.Items[j].TotalCostUSD
		}
		return resp.Items[i].ID < resp.Items[j].ID
	})
	return resp
}

// costOverviewPreviousBounds returns the immediately preceding equal-length
// YYYY-MM-DD range for a bounded [from, to] window.
func costOverviewPreviousBounds(from, to string) (string, string, bool) {
	start, err := time.Parse("2006-01-02", strings.TrimSpace(from))
	if err != nil {
		return "", "", false
	}
	end, err := time.Parse("2006-01-02", strings.TrimSpace(to))
	if err != nil || end.Before(start) {
		return "", "", false
	}
	days := int(end.Sub(start)/(24*time.Hour)) + 1
	if days <= 0 || days > 366 {
		return "", "", false
	}
	prevEnd := start.AddDate(0, 0, -1)
	prevStart := prevEnd.AddDate(0, 0, -(days - 1))
	return prevStart.Format("2006-01-02"), prevEnd.Format("2006-01-02"), true
}

// handleCostOverview is GET /api/cost/overview. Optional `from` and `to`
// (YYYY-MM-DD, display timezone) bound the range, as for /api/cost/summary.
func (api *StreamingAPI) handleCostOverview(w http.ResponseWriter, r *http.Request) {
	if !currentUserCanReviewCode(r) {
		writeWorkflowPermissionDenied(w, "admin or project reviewer")
		return
	}
	if api.costLedger == nil {
		http.Error(w, `{"error":"cost ledger not initialized"}`, http.StatusServiceUnavailable)
		return
	}
	from := r.URL.Query().Get("from")
	to := r.URL.Query().Get("to")
	summary, err := api.costLedger.Summarize(from, to)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	visible := func(id, kind string) bool {
		if kind == costOverviewKindCrew {
			// Crew visibility is universal (see crew_directory.go).
			return true
		}
		if kind == costOverviewKindProduct {
			return costOverviewProductVisibleTo(id, GetUserIDFromContext(r.Context()), currentUserIsAdmin(r), currentUserCanReviewCode(r))
		}
		return currentUserWorkflowAccess(r, id) != WorkflowAccessNone
	}
	includeOther := currentUserIsAdmin(r)
	resp := buildCostOverview(summary, visible, includeOther)
	nameCostConversationRows(r.Context(), resp.ByConversation)
	if prevFrom, prevTo, ok := costOverviewPreviousBounds(from, to); ok {
		if prevSummary, prevErr := api.costLedger.Summarize(prevFrom, prevTo); prevErr == nil && prevSummary != nil {
			prev := buildCostOverview(prevSummary, visible, includeOther)
			total := prev.Total
			resp.PrevTotal = &total
		}
	}
	accounts, err := providerAccountsByID(r.Context())
	if err != nil {
		http.Error(w, "cannot load provider accounts", http.StatusInternalServerError)
		return
	}
	includedWork := func(id, kind string) bool {
		if kind == costOverviewKindOther {
			return includeOther
		}
		return visible(id, kind)
	}
	resp.ByAccount = buildProviderAccountCosts(summary, GetUserIDFromContext(r.Context()), includeOther, accounts, visible, includedWork).Providers
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}
