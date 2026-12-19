package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
)

// Chat-area notices for Organization Vault keys (#8697):
// Follows the Company Skills Plugins notice pattern (crew_team_plugins.go + NewCompanySkillBanner.tsx):
//   - Per-user ledger tracks acknowledged revisions (never secret values) under <state>/company-key-notices/<user>.json.
//   - Only newly created, rotated, newly granted, or removed keys (revision >= 1) produce notices; pre-existing
//     legacy keys (revision == 0) never spam users on first visit.
//   - Event-driven via agentworks:team-updated (no polling).
//   - On Mac local mode, proxies transparently to the paired (or single signed-in) company server, returning an empty
//     list cleanly when unpaired (never a 502 error).

type companyKeyNoticeLedger struct {
	Acknowledged     map[string]uint64 `json:"acknowledged"`
	DismissedRemoved map[string]uint64 `json:"dismissed_removed,omitempty"`
}

var companyKeyNoticesMu sync.Mutex

func companyKeyNoticeLedgerPath(person string) string {
	state, err := workflowCLIStateRoot()
	if err != nil || strings.TrimSpace(state) == "" {
		return ""
	}
	safe := sanitizeUserIDForPath(strings.TrimSpace(person))
	if safe == "" {
		return ""
	}
	return filepath.Join(state, "company-key-notices", safe+".json")
}

func readCompanyKeyNoticeLedgerLocked(path string) companyKeyNoticeLedger {
	empty := companyKeyNoticeLedger{
		Acknowledged:     map[string]uint64{},
		DismissedRemoved: map[string]uint64{},
	}
	if path == "" {
		return empty
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return empty
	}
	var ledger companyKeyNoticeLedger
	if json.Unmarshal(raw, &ledger) != nil {
		return empty
	}
	if ledger.Acknowledged == nil {
		ledger.Acknowledged = map[string]uint64{}
	}
	if ledger.DismissedRemoved == nil {
		ledger.DismissedRemoved = map[string]uint64{}
	}
	return ledger
}

func writeCompanyKeyNoticeLedgerLocked(path string, ledger companyKeyNoticeLedger) {
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	_ = fsutil.WriteJSONAtomic(path, ledger, 0o600)
}

func companyKeyNoticeID(kind, name string, revision uint64) string {
	return fmt.Sprintf("%s:%s:%d", kind, name, revision)
}

func parseCompanyKeyNoticeID(id string) (kind, name string, revision uint64, ok bool) {
	parts := strings.SplitN(strings.TrimSpace(id), ":", 3)
	if len(parts) != 3 || (parts[0] != "available" && parts[0] != "removed") || parts[1] == "" {
		return "", "", 0, false
	}
	var rev uint64
	if _, err := fmt.Sscanf(parts[2], "%d", &rev); err != nil || rev == 0 {
		return "", "", 0, false
	}
	return parts[0], parts[1], rev, true
}

type companyRemoteWorkspaceContextKey struct{}

// withCompanyRemoteWorkspace attaches the current project workspace path to ctx so Mac local-mode
// org Vault/MCP/App calls resolve a paired project's company server even when multiple company
// servers are signed in.
func withCompanyRemoteWorkspace(ctx context.Context, workspace string) context.Context {
	workspace = strings.TrimSpace(workspace)
	if workspace == "" {
		return ctx
	}
	return context.WithValue(ctx, companyRemoteWorkspaceContextKey{}, workspace)
}

func companyRemoteWorkspaceFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	ws, _ := ctx.Value(companyRemoteWorkspaceContextKey{}).(string)
	return strings.TrimSpace(ws)
}

// companyKeysRemoteServerForCtx resolves the company server a Mac local-mode request proxies to,
// falling back to any project workspace carried in ctx.
func companyKeysRemoteServerForCtx(ctx context.Context, person, workspace string) (desktopConnection, bool) {
	if strings.TrimSpace(workspace) == "" {
		workspace = companyRemoteWorkspaceFromContext(ctx)
	}
	return companyKeysRemoteServerFor(person, workspace)
}

// companyKeysRemoteServerFor returns the company server connection a Mac local-mode request proxies to:
// paired project's server first, otherwise the single non-SSH company server connection (ignoring
// SSH-kind connections, matching companySkillsRemoteServerFor).
func companyKeysRemoteServerFor(person, workspace string) (desktopConnection, bool) {
	if !IsLocalMode() || strings.TrimSpace(person) == "" {
		return desktopConnection{}, false
	}
	if strings.TrimSpace(workspace) != "" {
		if p, paired, err := pairedServerCrewFor(person, workspace); err == nil && paired {
			return p.conn, true
		}
	}
	conns, err := teamServerConnections(person)
	if err != nil {
		return desktopConnection{}, false
	}
	if len(conns) == 1 {
		return conns[0], true
	}
	if len(conns) > 1 {
		logOnChange("company_keys_remote_ambiguous|"+person, "[COMPANY_KEYS] event=remote_server_skipped person=%s servers=%d reason=several_servers", logUsernameForUserID(person), len(conns))
	}
	return desktopConnection{}, false
}

func companyKeysRemoteDo(ctx context.Context, person string, conn desktopConnection, method, route string, payload any) (int, []byte, error) {
	round, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var bodyReader io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(round, method, strings.TrimRight(conn.Server, "/")+route, bodyReader)
	if err != nil {
		return 0, nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := desktopServerDo(crewTeamHTTPClient(round), person, conn, req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	return resp.StatusCode, data, err
}

// computeCompanyKeyNotices evaluates pending Organization Vault key notices for person and applies any dismiss/apply action.
func (api *StreamingAPI) computeCompanyKeyNotices(person string, req apicontract.CompanyKeyNoticesRequest) apicontract.CompanyKeyNoticesResponse {
	out := apicontract.CompanyKeyNoticesResponse{Notices: []apicontract.CompanyKeyNotice{}}
	if !companyKeysOn() || !companyKeyReader(person) {
		return out
	}
	st := readCompanyKeysPolicyState()
	teamMap, userMap := companyKeyTargetMaps()
	userTeams := personCompanyTeamIDs(person)
	liveKeys := map[string]bool{}
	for _, name := range companyKeyNames() {
		liveKeys[name] = true
	}

	companyKeyNoticesMu.Lock()
	defer companyKeyNoticesMu.Unlock()
	ledgerPath := companyKeyNoticeLedgerPath(person)
	ledger := readCompanyKeyNoticeLedgerLocked(ledgerPath)
	dirty := false

	// Process dismiss or apply on a single notice_id.
	for _, actionID := range []string{req.Dismiss, req.Apply} {
		if kind, name, rev, ok := parseCompanyKeyNoticeID(actionID); ok {
			if kind == "removed" {
				if ledger.DismissedRemoved[name] < rev {
					ledger.DismissedRemoved[name] = rev
					dirty = true
				}
			} else {
				if ledger.Acknowledged[name] < rev {
					ledger.Acknowledged[name] = rev
					dirty = true
				}
			}
		}
	}

	// Build pending available notices (only keys with revision >= 1 so pre-existing legacy keys never spam).
	isOnlineProject := strings.TrimSpace(req.WorkspacePath) != "" && serverCrewForPath(req.WorkspacePath) != ""
	pending := []apicontract.CompanyKeyNotice{}
	for name := range liveKeys {
		p, ok := st.Keys[name]
		if !ok || p.Revision == 0 {
			continue
		}
		if !companyKeyPolicyAllowsPerson(p, person, userTeams) {
			continue
		}
		// Never nag the admin who just added/edited the key themselves unless they are testing another account.
		if p.UpdatedBy == person {
			if ledger.Acknowledged[name] < p.Revision {
				ledger.Acknowledged[name] = p.Revision
				dirty = true
			}
			continue
		}
		if req.ApplyAll {
			if ledger.Acknowledged[name] < p.Revision {
				ledger.Acknowledged[name] = p.Revision
				dirty = true
			}
			continue
		}
		if ledger.Acknowledged[name] >= p.Revision {
			continue
		}
		audience := companyKeyAudienceLabel(p, person, userTeams, teamMap, userMap)
		pending = append(pending, apicontract.CompanyKeyNotice{
			NoticeID:  companyKeyNoticeID("available", name, p.Revision),
			Kind:      "available",
			Name:      name,
			Audience:  audience,
			UpdatedBy: logUsernameForUserID(p.UpdatedBy),
			Revision:  p.Revision,
			Automatic: isOnlineProject || p.Access != companyKeyAccessScoped,
		})
	}

	// Build pending removed notices for keys the person previously had access to.
	for name, rem := range st.Removed {
		if liveKeys[name] || rem.Revision == 0 {
			continue
		}
		if rem.RemovedBy == person {
			if ledger.DismissedRemoved[name] < rem.Revision {
				ledger.DismissedRemoved[name] = rem.Revision
				dirty = true
			}
			continue
		}
		priorPolicy := companyKeyPolicy{Access: rem.Access, AllowedTeams: rem.Teams, AllowedUsers: rem.Users}
		if !companyKeyPolicyAllowsPerson(priorPolicy, person, userTeams) {
			continue
		}
		if ledger.DismissedRemoved[name] >= rem.Revision {
			continue
		}
		pending = append(pending, apicontract.CompanyKeyNotice{
			NoticeID:  companyKeyNoticeID("removed", name, rem.Revision),
			Kind:      "removed",
			Name:      name,
			Audience:  "Organization Vault",
			UpdatedBy: logUsernameForUserID(rem.RemovedBy),
			Revision:  rem.Revision,
		})
	}

	if dirty {
		writeCompanyKeyNoticeLedgerLocked(ledgerPath, ledger)
	}

	// Sort: available Team/User-scoped first, then available org-wide, then removed; alphabetical within each tier.
	sort.Slice(pending, func(i, j int) bool {
		rank := func(n apicontract.CompanyKeyNotice) int {
			if n.Kind == "removed" {
				return 2
			}
			if n.Audience != "Everyone" {
				return 0
			}
			return 1
		}
		ri, rj := rank(pending[i]), rank(pending[j])
		if ri != rj {
			return ri < rj
		}
		return strings.ToLower(pending[i].Name) < strings.ToLower(pending[j].Name)
	})
	out.Notices = pending
	logOnChange("company_key_notices|"+person, "[COMPANY_KEYS] event=notices_checked person=%s count=%d", logUsernameForUserID(person), len(pending))
	return out
}

// POST /api/vault/company-keys/notices
func (api *StreamingAPI) handleCompanyKeyNotices(w http.ResponseWriter, r *http.Request) {
	person := GetUserIDFromContext(r.Context())
	if strings.TrimSpace(person) == "" {
		writeUsersError(w, http.StatusUnauthorized, "Sign in first.")
		return
	}
	var req apicontract.CompanyKeyNoticesRequest
	if r.Body != nil && r.ContentLength != 0 {
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req) != nil {
			writeUsersError(w, http.StatusBadRequest, "Invalid notice request.")
			return
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	if IsLocalMode() {
		conn, ok := companyKeysRemoteServerFor(person, req.WorkspacePath)
		if !ok {
			writeUsersJSON(w, http.StatusOK, apicontract.CompanyKeyNoticesResponse{Notices: []apicontract.CompanyKeyNotice{}})
			return
		}
		if req.Apply != "" || req.ApplyAll {
			invalidateMacCompanyKeysCache()
		}
		status, data, err := companyKeysRemoteDo(r.Context(), person, conn, http.MethodPost, "/api/vault/company-keys/notices", req)
		if err != nil || status != http.StatusOK {
			// Unreachable/unpaired Mac must degrade quietly to empty notices, never 502.
			writeUsersJSON(w, http.StatusOK, apicontract.CompanyKeyNoticesResponse{Notices: []apicontract.CompanyKeyNotice{}})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
		return
	}
	out := api.computeCompanyKeyNotices(person, req)
	writeUsersJSON(w, http.StatusOK, out)
}
