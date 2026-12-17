package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

const (
	continueAccessLevelNone  = "none"
	continueAccessLevelAsk   = "ask"
	continueAccessLevelRead  = "read"
	continueAccessLevelReply = "reply"

	continueAccessDraftTTL           = 15 * time.Minute
	continueAccessDraftMaxEntries    = 256
	continueAccessDraftMaxRequestLen = 2000
	continueAccessDraftMaxRequestID  = 128
	continueAccessDraftMaxExceptions = 200
)

type continueAccessDraftException struct {
	Name  string `json:"name"`
	Level string `json:"level"`
}

type continueAccessDraftResponse struct {
	Status       string                         `json:"status"`
	DraftRef     string                         `json:"draft_ref,omitempty"`
	DefaultLevel string                         `json:"default_level,omitempty"`
	Exceptions   []continueAccessDraftException `json:"exceptions,omitempty"`
	Error        string                         `json:"error,omitempty"`
}

type continueAccessDraftKey struct {
	user      string
	project   string
	chatKey   string
	requestID string
}

type continueAccessDraftRecord struct {
	key           continueAccessDraftKey
	status        string // "ready" or "error"
	draftRef      string
	connection    string
	team          string
	targetProject string
	defaultLevel  string
	exceptions    []continueAccessDraftException
	effective     map[string]string // eligible non-self server user_id => none|ask|read|reply
	errMsg        string
	createdAt     time.Time
	expiresAt     time.Time
}

type continueAccessDraftStore struct {
	mu        sync.Mutex
	now       func() time.Time
	byRequest map[continueAccessDraftKey]*continueAccessDraftRecord
	byRef     map[string]*continueAccessDraftRecord
}

var continueAccessDrafts = &continueAccessDraftStore{
	now:       time.Now,
	byRequest: map[continueAccessDraftKey]*continueAccessDraftRecord{},
	byRef:     map[string]*continueAccessDraftRecord{},
}

func (s *continueAccessDraftStore) currentTime() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *continueAccessDraftStore) pruneLocked(now time.Time) {
	for k, rec := range s.byRequest {
		if !now.Before(rec.expiresAt) {
			delete(s.byRequest, k)
			if rec.draftRef != "" {
				delete(s.byRef, rec.draftRef)
			}
		}
	}
	for ref, rec := range s.byRef {
		if !now.Before(rec.expiresAt) {
			delete(s.byRef, ref)
		}
	}
	for len(s.byRequest) >= continueAccessDraftMaxEntries {
		var oldestKey continueAccessDraftKey
		var oldest *continueAccessDraftRecord
		for k, rec := range s.byRequest {
			if oldest == nil || rec.createdAt.Before(oldest.createdAt) {
				oldestKey, oldest = k, rec
			}
		}
		if oldest == nil {
			break
		}
		delete(s.byRequest, oldestKey)
		if oldest.draftRef != "" {
			delete(s.byRef, oldest.draftRef)
		}
	}
}

func (s *continueAccessDraftStore) save(rec *continueAccessDraftRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.currentTime()
	if prev, ok := s.byRequest[rec.key]; ok && prev.draftRef != "" {
		delete(s.byRef, prev.draftRef)
	}
	s.pruneLocked(now)
	s.byRequest[rec.key] = rec
	if rec.status == "ready" && rec.draftRef != "" {
		s.byRef[rec.draftRef] = rec
	}
}

func (s *continueAccessDraftStore) getByRequest(key continueAccessDraftKey) *continueAccessDraftRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.currentTime()
	s.pruneLocked(now)
	rec := s.byRequest[key]
	if rec == nil || !now.Before(rec.expiresAt) {
		return nil
	}
	return rec
}

func (s *continueAccessDraftStore) getByRef(ref string) *continueAccessDraftRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.currentTime()
	s.pruneLocked(now)
	rec := s.byRef[ref]
	if rec == nil || !now.Before(rec.expiresAt) {
		return nil
	}
	return rec
}

func (s *continueAccessDraftStore) resetForTests() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = time.Now
	s.byRequest = map[continueAccessDraftKey]*continueAccessDraftRecord{}
	s.byRef = map[string]*continueAccessDraftRecord{}
}

func validContinueAccessLevel(level string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case continueAccessLevelNone:
		return continueAccessLevelNone, true
	case continueAccessLevelAsk:
		return continueAccessLevelAsk, true
	case continueAccessLevelRead:
		return continueAccessLevelRead, true
	case continueAccessLevelReply:
		return continueAccessLevelReply, true
	default:
		return "", false
	}
}

func validContinueAccessRequestID(id string) bool {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > continueAccessDraftMaxRequestID {
		return false
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

func normalizeAccessName(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(s)), " "))
}

func parseContinueAccessExceptions(raw any) ([]continueAccessDraftException, error) {
	if raw == nil {
		return nil, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, errors.New("access_exceptions must be a list of {name, level} entries")
	}
	if len(list) > continueAccessDraftMaxExceptions {
		return nil, errors.New("too many access exceptions")
	}
	out := make([]continueAccessDraftException, 0, len(list))
	for _, item := range list {
		row, ok := item.(map[string]any)
		if !ok {
			return nil, errors.New("each exception must have a teammate name and access level")
		}
		name := strings.TrimSpace(stringToolArg(row, "name"))
		level, ok := validContinueAccessLevel(stringToolArg(row, "level"))
		if name == "" || !ok {
			return nil, errors.New("each exception must have a teammate name and a valid level (none, ask, read, or reply)")
		}
		out = append(out, continueAccessDraftException{Name: name, Level: level})
	}
	return out, nil
}

type continueAccessTeamView struct {
	Team struct {
		On      bool   `json:"on"`
		Name    string `json:"name"`
		OwnerID string `json:"owner_id"`
	} `json:"team"`
	CanSwitch      bool                       `json:"can_switch"`
	CanLeave       bool                       `json:"can_leave"`
	People         []crewTeamTabPerson        `json:"people"`
	OnlineProjects []crewTeamTabOnlineProject `json:"online_projects"`
}

type continueAccessCandidate struct {
	id          string
	name        string
	email       string
	coOwnerRead bool
}

func candidateExactMatch(c continueAccessCandidate, rawQuery, normQuery string) bool {
	if c.id != "" && c.id == rawQuery {
		return true
	}
	if c.name != "" && normalizeAccessName(c.name) == normQuery {
		return true
	}
	if c.email != "" && strings.ToLower(strings.TrimSpace(c.email)) == normQuery {
		return true
	}
	return false
}

func candidateTokenMatch(c continueAccessCandidate, normQuery string) bool {
	if normQuery == "" {
		return false
	}
	if name := normalizeAccessName(c.name); name != "" {
		fields := strings.Fields(name)
		if len(fields) > 0 && fields[0] == normQuery {
			return true
		}
	}
	if email := strings.ToLower(strings.TrimSpace(c.email)); email != "" {
		if local, _, ok := strings.Cut(email, "@"); ok && local == normQuery {
			return true
		}
	}
	return false
}

type continueAccessMatchBuckets struct {
	eligible     []continueAccessCandidate
	self         []continueAccessCandidate
	invited      []continueAccessCandidate
	notInProject []continueAccessCandidate
}

func resolveAccessExceptionPerson(rawName string, buckets continueAccessMatchBuckets) (continueAccessCandidate, string, string) {
	rawTrimmed := strings.TrimSpace(rawName)
	norm := normalizeAccessName(rawTrimmed)
	if norm == "" {
		return continueAccessCandidate{}, "invalid_exceptions", "Each exception needs a teammate name and access level."
	}

	collect := func(match func(continueAccessCandidate) bool) (elig, self, invited, notProj []continueAccessCandidate) {
		for _, c := range buckets.eligible {
			if match(c) {
				elig = append(elig, c)
			}
		}
		for _, c := range buckets.self {
			if match(c) {
				self = append(self, c)
			}
		}
		for _, c := range buckets.invited {
			if match(c) {
				invited = append(invited, c)
			}
		}
		for _, c := range buckets.notInProject {
			if match(c) {
				notProj = append(notProj, c)
			}
		}
		return
	}

	evaluate := func(elig, self, invited, notProj []continueAccessCandidate) (continueAccessCandidate, string, string, bool) {
		total := len(elig) + len(self) + len(invited) + len(notProj)
		if total == 0 {
			return continueAccessCandidate{}, "", "", false
		}
		if total > 1 {
			return continueAccessCandidate{}, "ambiguous_person", "More than one teammate matches a name in the request. Use full names or emails and try again.", true
		}
		if len(self) == 1 {
			return continueAccessCandidate{}, "self_exception", "You always keep full access to your own online chat; list only teammates in exceptions.", true
		}
		if len(invited) == 1 {
			return continueAccessCandidate{}, "invited_person", "Invited teammates who haven't joined the Team yet can't be included in this draft.", true
		}
		if len(notProj) == 1 {
			return continueAccessCandidate{}, "not_in_project", "Someone named in the request doesn't have access to this online project.", true
		}
		return elig[0], "", "", true
	}

	// Pass 1: exact ID, full display name, or full email.
	elig, self, invited, notProj := collect(func(c continueAccessCandidate) bool {
		return candidateExactMatch(c, rawTrimmed, norm)
	})
	if cand, reason, msg, matched := evaluate(elig, self, invited, notProj); matched {
		return cand, reason, msg
	}

	// Pass 2: unambiguous first-name token or email local-part match.
	elig, self, invited, notProj = collect(func(c continueAccessCandidate) bool {
		return candidateTokenMatch(c, norm)
	})
	if cand, reason, msg, matched := evaluate(elig, self, invited, notProj); matched {
		return cand, reason, msg
	}

	return continueAccessCandidate{}, "unknown_person", "Someone named in the request isn't an active member of this Team."
}

// continueAccessDraftTool validates and stores a short-lived reviewed custom-access draft
// from the source Mac agent. It never grants access or modifies any Team/project record.
func (api *StreamingAPI) continueAccessDraftTool(ctx context.Context, userID, macProject, chatKey string, args map[string]any) (map[string]any, error) {
	requestID := strings.TrimSpace(stringToolArg(args, "request_id"))
	if !validContinueAccessRequestID(requestID) {
		log.Printf("[CONTINUE_ACCESS_DRAFT] event=draft_refused project=%s actor=%s reason=invalid_request_id", macProject, logUsernameForUserID(userID))
		return nil, errors.New("pass the exact request_id from the owner's custom access prompt")
	}

	chatKey = strings.TrimSpace(chatKey)
	if chatKey == "" || crewResourceProjectID(chatKey) != macProject || hiddenFromTabStrip(chatKey) {
		log.Printf("[CONTINUE_ACCESS_DRAFT] event=draft_refused project=%s actor=%s reason=invalid_source_chat", macProject, logUsernameForUserID(userID))
		return nil, errors.New("only your own chat in this project can draft online access")
	}

	key := continueAccessDraftKey{
		user:      userID,
		project:   macProject,
		chatKey:   chatKey,
		requestID: requestID,
	}

	recordErr := func(reason, safeMsg string) (map[string]any, error) {
		log.Printf("[CONTINUE_ACCESS_DRAFT] event=draft_refused project=%s actor=%s reason=%s", macProject, logUsernameForUserID(userID), reason)
		now := continueAccessDrafts.currentTime()
		continueAccessDrafts.save(&continueAccessDraftRecord{
			key:       key,
			status:    "error",
			errMsg:    safeMsg,
			createdAt: now,
			expiresAt: now.Add(continueAccessDraftTTL),
		})
		return nil, errors.New(safeMsg)
	}

	accessRequest := strings.TrimSpace(stringToolArg(args, "access_request"))
	if accessRequest == "" || utf8.RuneCountInString(accessRequest) > continueAccessDraftMaxRequestLen {
		return recordErr("invalid_access_request", "Include the owner's access request verbatim before drafting.")
	}

	defaultLevel, ok := validContinueAccessLevel(stringToolArg(args, "access_default"))
	if !ok {
		return recordErr("invalid_default", "Choose a valid default access level: none, ask, read, or reply.")
	}

	rawExceptions, err := parseContinueAccessExceptions(args["access_exceptions"])
	if err != nil {
		return recordErr("invalid_exceptions", "Each exception needs a teammate name and a valid access level (none, ask, read, or reply).")
	}

	local, binding, conn, err := api.desktopCrewChatBinding(ctx, macProject)
	if err != nil || local == nil || local.UserID != userID || binding == nil || strings.TrimSpace(binding.PeerProjectID) == "" || conn.ID == "" || conn.Kind == desktopConnectionKindSSH {
		return recordErr("binding_unavailable", "Turn on this project's Team and sign in to your company's server first.")
	}

	if serverArg := strings.TrimSpace(stringToolArg(args, "server")); serverArg != "" && serverArg != conn.ID && !strings.EqualFold(serverArg, conn.Name) {
		return recordErr("broader_project", "Custom access drafts apply only to this project's linked Team server.")
	}

	teamID := strings.TrimSpace(binding.PeerProjectID)
	var teamView continueAccessTeamView
	if err := crewTeamRemoteJSON(ctx, userID, conn, http.MethodGet, "/api/crew-teams/"+url.PathEscape(teamID)+"/tab", nil, &teamView); err != nil {
		return recordErr("team_unreachable", "Could not reach the linked Team server. Try again.")
	}

	if !teamView.Team.On || !(teamView.CanSwitch || teamView.CanLeave) {
		return recordErr("team_unavailable", "The linked Team isn't available for this chat.")
	}

	targetProject := ""
	switch len(teamView.OnlineProjects) {
	case 0:
		targetProject = ""
	case 1:
		p := teamView.OnlineProjects[0]
		if !p.CanMakeAgents || strings.TrimSpace(p.ProjectID) == "" {
			return recordErr("project_unavailable", "Ask the online project owner for access first.")
		}
		targetProject = strings.TrimSpace(p.ProjectID)
	default:
		return recordErr("multiple_online_projects", "Ask the owner to keep one Team online project.")
	}

	if projectArg := strings.TrimSpace(stringToolArg(args, "project")); projectArg != "" {
		allowed := (targetProject != "" && projectArg == targetProject) || (targetProject == "" && projectArg == teamID)
		if !allowed {
			return recordErr("broader_project", "Custom access can only target this project's linked Team destination.")
		}
	}

	var buckets continueAccessMatchBuckets
	teamAllIDs := map[string]bool{}
	teamByID := map[string]continueAccessCandidate{}
	selfID := ""
	for _, p := range teamView.People {
		id := strings.TrimSpace(p.UserID)
		name := strings.TrimSpace(p.Name)
		cand := continueAccessCandidate{id: id, name: name}
		if p.You || p.Note == apicontract.TeamTabPersonNoteYou {
			if id != "" {
				selfID = id
				teamAllIDs[id] = true
			}
			buckets.self = append(buckets.self, cand)
			continue
		}
		if p.Note == apicontract.TeamTabPersonNoteInvited {
			buckets.invited = append(buckets.invited, cand)
			continue
		}
		if id == "" {
			continue
		}
		teamAllIDs[id] = true
		teamByID[id] = cand
	}

	if targetProject != "" {
		var projView apicontract.CrewPeopleView
		if err := crewTeamRemoteJSON(ctx, userID, conn, http.MethodGet, "/api/crew-teams/"+url.PathEscape(targetProject)+"/people", nil, &projView); err != nil {
			return recordErr("project_people_unavailable", "Could not verify who has access to the online project. Try again.")
		}

		projByID := map[string]apicontract.CrewPeoplePerson{}
		addProjPerson := func(p apicontract.CrewPeoplePerson) {
			id := strings.TrimSpace(p.UserID)
			if id == "" || p.Invited {
				return
			}
			if _, exists := projByID[id]; !exists {
				projByID[id] = p
			}
		}
		addProjPerson(projView.Owner)
		for _, p := range projView.People {
			addProjPerson(p)
		}
		if len(projByID) == 0 {
			return recordErr("project_people_unavailable", "Could not verify who has access to the online project. Try again.")
		}

		callerRole := ""
		if projView.Owner.You || (selfID != "" && strings.TrimSpace(projView.Owner.UserID) == selfID) {
			callerRole = crewPeopleRoleOwner
			if id := strings.TrimSpace(projView.Owner.UserID); id != "" {
				selfID = id
				teamAllIDs[id] = true
			}
		}
		for _, p := range projView.People {
			id := strings.TrimSpace(p.UserID)
			if p.You || (selfID != "" && id == selfID) {
				if callerRole == "" {
					callerRole = strings.TrimSpace(p.Role)
				}
				if id != "" {
					selfID = id
					teamAllIDs[id] = true
				}
			}
		}
		callerIsBuilder := callerRole == crewPeopleRoleOwner || callerRole == crewPeopleRoleCoOwner

		for id, p := range projByID {
			if !teamAllIDs[id] {
				return recordErr("broader_project", "This online project includes people outside the linked Team. Adjust project access or use a standard option instead.")
			}
			if p.You || (selfID != "" && id == selfID) {
				buckets.self = append(buckets.self, continueAccessCandidate{
					id:    id,
					name:  firstNonEmptyTrimmed(p.Name, teamByID[id].name),
					email: strings.TrimSpace(p.Email),
				})
				continue
			}
			role := strings.TrimSpace(p.Role)
			coOwnerRead := callerIsBuilder && (role == crewPeopleRoleOwner || role == crewPeopleRoleCoOwner)
			buckets.eligible = append(buckets.eligible, continueAccessCandidate{
				id:          id,
				name:        firstNonEmptyTrimmed(p.Name, teamByID[id].name),
				email:       strings.TrimSpace(p.Email),
				coOwnerRead: coOwnerRead,
			})
		}

		for id, tc := range teamByID {
			if _, inProj := projByID[id]; !inProj {
				buckets.notInProject = append(buckets.notInProject, tc)
			}
		}
	} else {
		for _, tc := range teamByID {
			buckets.eligible = append(buckets.eligible, tc)
		}
	}

	// Deduplicate self bucket entries by ID so self-matching counts as one self entry.
	if len(buckets.self) > 1 {
		seenSelf := map[string]bool{}
		dedupSelf := make([]continueAccessCandidate, 0, len(buckets.self))
		for _, s := range buckets.self {
			k := s.id
			if k == "" {
				k = normalizeAccessName(s.name)
			}
			if seenSelf[k] {
				continue
			}
			seenSelf[k] = true
			dedupSelf = append(dedupSelf, s)
		}
		buckets.self = dedupSelf
	}

	if len(buckets.eligible) == 0 {
		return recordErr("no_eligible_teammates", "Add teammates to this Team before drafting custom access.")
	}

	sort.Slice(buckets.eligible, func(i, j int) bool {
		li, lj := strings.ToLower(buckets.eligible[i].name), strings.ToLower(buckets.eligible[j].name)
		if li != lj {
			return li < lj
		}
		return buckets.eligible[i].id < buckets.eligible[j].id
	})

	explicitByID := map[string]string{}
	for _, ex := range rawExceptions {
		cand, reason, msg := resolveAccessExceptionPerson(ex.Name, buckets)
		if reason != "" {
			return recordErr(reason, msg)
		}
		if prev, exists := explicitByID[cand.id]; exists && prev != ex.Level {
			return recordErr("conflicting_exception", "A teammate was listed more than once with different access levels.")
		}
		if cand.coOwnerRead && (ex.Level == continueAccessLevelNone || ex.Level == continueAccessLevelAsk) {
			return recordErr("co_owner_exclusion", "Project owners and co-owners automatically have read access in this online project and can't be set to none or ask.")
		}
		explicitByID[cand.id] = ex.Level
	}

	effective := make(map[string]string, len(buckets.eligible))
	exceptions := make([]continueAccessDraftException, 0, len(explicitByID))
	for _, cand := range buckets.eligible {
		level := defaultLevel
		explicitLevel, isExplicit := explicitByID[cand.id]
		if isExplicit {
			level = explicitLevel
		}
		// Include every eligible non-maker (including "none") so handoff verifies exact membership.
		// Never auto-elevate inherited owner/co-owner read to "read" (which grants Pair + Ask):
		// co-owners keep inherited read-only project access without silently gaining Ask.
		effective[cand.id] = level
		if isExplicit {
			exceptions = append(exceptions, continueAccessDraftException{
				Name:  firstNonEmptyTrimmed(cand.name, cand.id),
				Level: level,
			})
		}
	}

	now := continueAccessDrafts.currentTime()
	draftRef := "draft:" + uuid.NewString()
	rec := &continueAccessDraftRecord{
		key:           key,
		status:        "ready",
		draftRef:      draftRef,
		connection:    conn.ID,
		team:          teamID,
		targetProject: targetProject,
		defaultLevel:  defaultLevel,
		exceptions:    exceptions,
		effective:     effective,
		createdAt:     now,
		expiresAt:     now.Add(continueAccessDraftTTL),
	}
	continueAccessDrafts.save(rec)
	log.Printf("[CONTINUE_ACCESS_DRAFT] event=draft_ready project=%s team=%s target_project=%s actor=%s default=%s exceptions=%d effective=%d",
		macProject, teamID, targetProject, logUsernameForUserID(userID), defaultLevel, len(exceptions), len(effective))

	return map[string]any{
		"status":        "ready",
		"default_level": defaultLevel,
		"exceptions":    exceptions,
		"note":          "Access draft saved for owner review. No access was granted. Tell the person in one short line to review and confirm in the Run online panel.",
	}, nil
}

// handleContinueAccessDraft serves local-owner GET /continue-online/access-draft?key=<chatKey>&request_id=<uuid>.
func (api *StreamingAPI) handleContinueAccessDraft(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	project := mux.Vars(r)["project"]
	if !IsLocalMode() || claims == nil || !crewTeamClaims(claims, project, true) || ownerOfCrewProjectID(project) != claims.UserID || claims.Provider == "bot_route" {
		log.Printf("[CONTINUE_ACCESS_DRAFT] event=read_refused project=%s reason=not_local_owner", project)
		externalError(w, http.StatusForbidden, "owner_only", "Check access drafts from your own Mac project.")
		return
	}
	chatKey := strings.TrimSpace(r.URL.Query().Get("key"))
	requestID := strings.TrimSpace(r.URL.Query().Get("request_id"))
	if chatKey == "" || !validContinueAccessRequestID(requestID) || crewResourceProjectID(chatKey) != project || hiddenFromTabStrip(chatKey) {
		log.Printf("[CONTINUE_ACCESS_DRAFT] event=read_refused project=%s reason=invalid_arguments", project)
		externalError(w, http.StatusBadRequest, "invalid_arguments", "Pass this chat and request ID.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	rec := continueAccessDrafts.getByRequest(continueAccessDraftKey{
		user:      claims.UserID,
		project:   project,
		chatKey:   chatKey,
		requestID: requestID,
	})
	if rec == nil {
		externalJSON(w, continueAccessDraftResponse{Status: "pending"})
		return
	}
	if rec.status == "error" {
		externalJSON(w, continueAccessDraftResponse{
			Status: "error",
			Error:  rec.errMsg,
		})
		return
	}
	externalJSON(w, continueAccessDraftResponse{
		Status:       "ready",
		DraftRef:     rec.draftRef,
		DefaultLevel: rec.defaultLevel,
		Exceptions:   slices.Clone(rec.exceptions),
	})
}

// reviewedContinueAccess resolves a short-lived reviewed custom-access draft bound to the exact
// local actor, project, chat, server connection, linked Team, and destination online project.
// Returned map holds every eligible non-self server user ID mapped to none|ask|read|reply.
func reviewedContinueAccess(user, project, chatKey, connection, team, targetProject, draftRef string) (map[string]string, error) {
	user = strings.TrimSpace(user)
	project = strings.TrimSpace(project)
	chatKey = strings.TrimSpace(chatKey)
	connection = strings.TrimSpace(connection)
	team = strings.TrimSpace(team)
	targetProject = strings.TrimSpace(targetProject)
	draftRef = strings.TrimSpace(draftRef)
	if user == "" || project == "" || chatKey == "" || connection == "" || team == "" || draftRef == "" {
		log.Printf("[CONTINUE_ACCESS_DRAFT] event=resolve_refused project=%s reason=invalid_arguments", project)
		return nil, errors.New("review custom access before starting the online copy")
	}
	rec := continueAccessDrafts.getByRef(draftRef)
	if rec == nil || rec.status != "ready" {
		log.Printf("[CONTINUE_ACCESS_DRAFT] event=resolve_refused project=%s actor=%s reason=missing_or_expired", project, logUsernameForUserID(user))
		return nil, errors.New("the reviewed access draft expired or is missing; review access again")
	}
	if rec.key.user != user || rec.key.project != project || rec.key.chatKey != chatKey {
		log.Printf("[CONTINUE_ACCESS_DRAFT] event=resolve_refused project=%s actor=%s reason=source_mismatch", project, logUsernameForUserID(user))
		return nil, errors.New("the reviewed access draft belongs to a different chat; review access again")
	}
	if rec.connection != connection || rec.team != team || rec.targetProject != targetProject {
		log.Printf("[CONTINUE_ACCESS_DRAFT] event=resolve_refused project=%s actor=%s reason=destination_mismatch", project, logUsernameForUserID(user))
		return nil, errors.New("the destination changed since access was reviewed; review access again")
	}
	out := make(map[string]string, len(rec.effective))
	for id, level := range rec.effective {
		if validLevel, ok := validContinueAccessLevel(level); ok {
			out[id] = validLevel
		}
	}
	log.Printf("[CONTINUE_ACCESS_DRAFT] event=resolve_ready project=%s team=%s target_project=%s actor=%s effective=%d",
		project, team, targetProject, logUsernameForUserID(user), len(out))
	return out, nil
}
