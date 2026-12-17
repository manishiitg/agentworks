package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
)

// Team Catch up (#8829, approved 17 Dec 2026): one inline flow with 3-layer prompt precedence
// (built-in default -> Team default editable by owners/co-owners -> optional per-user override)
// and server-synced per-viewer, per-project, per-teammate caught_up_at timestamps.
// Safety/access guardrails stay code-owned; custom text only shapes focus and summary style.

const (
	teamCatchUpDefaultPrompt = "Focus on decisions made, meaningful progress, blockers, and anything that needs my attention. Keep it concise — not a raw activity log — and include dates and sources."
	teamCatchUpPromptMax     = 1000
	teamCatchUpSeenMax       = 200
	teamCatchUpTeamFile      = "catch_up.json"
	teamCatchUpUsersDir      = "catch_up_users"
)

type teamCatchUpTeamConfig struct {
	TeamPrompt string `json:"team_prompt,omitempty"`
	UpdatedBy  string `json:"updated_by,omitempty"`
	UpdatedAt  string `json:"updated_at,omitempty"`
}

type teamCatchUpUserState struct {
	Prompt    string           `json:"prompt,omitempty"`
	UpdatedAt string           `json:"updated_at,omitempty"`
	Seen      map[string]int64 `json:"seen,omitempty"`
}

type teamCatchUpView struct {
	DefaultPrompt   string           `json:"default_prompt"`
	TeamPrompt      string           `json:"team_prompt"`
	PersonalPrompt  string           `json:"personal_prompt"`
	EffectivePrompt string           `json:"effective_prompt"`
	PromptSource    string           `json:"prompt_source"` // "personal" | "team" | "default"
	CanEditTeam     bool             `json:"can_edit_team"`
	Seen            map[string]int64 `json:"seen"`
}

func isTeamCatchUpAction(action string) bool {
	return action == "catch_up_get" || action == "catch_up_save_prompt" || action == "catch_up_mark_seen"
}

func teamCatchUpAdmitted(claims *UserClaims, project string, write bool) (crewTeam, bool, error) {
	if claims == nil || strings.TrimSpace(claims.UserID) == "" || !crewTeamClaims(claims, project, write) {
		return crewTeam{}, false, crewChecklistRefusal{"token_scope", "Use your own account to access Team Catch up"}
	}
	if !crewTeamAccountActive(claims.UserID) {
		return crewTeam{}, false, crewChecklistRefusal{"account_inactive", "Join this Team to use Catch up"}
	}
	team, err := readCrewTeam(project)
	if err == nil {
		if crewTeamReachOpen(team, claims.UserID) || crewTeamOwnerReach(team, claims.UserID) || (team.On && crewChecklistProjectPerson(project, claims.UserID)) {
			return team, true, nil
		}
	}
	if crewServerOnlineTeamMember(project, claims.UserID) {
		return team, err == nil, nil
	}
	if err != nil {
		return crewTeam{}, false, crewChecklistRefusal{"no_team", "Join this Team to use Catch up"}
	}
	if !team.On {
		return crewTeam{}, false, crewChecklistRefusal{"team_off", "Turn on Team to use Catch up"}
	}
	return crewTeam{}, false, crewChecklistRefusal{"not_member", "Join this Team to use Catch up"}
}

// teamCatchUpCanEditTeam allows project owners and co-owners on online projects, and the Team owner on Mac Teams.
func teamCatchUpCanEditTeam(team crewTeam, hasTeam bool, project, user string) bool {
	user = strings.TrimSpace(user)
	if user == "" {
		return false
	}
	if crewLivesOnServer(project) {
		return ownerOfCrewProjectID(project) == user || crewServerProjectBuilder(project, user)
	}
	return hasTeam && team.OwnerID == user
}

func teamCatchUpUserFilePath(dir, userID string) string {
	sum := sha256.Sum256([]byte(userID))
	return filepath.Join(dir, teamCatchUpUsersDir, hex.EncodeToString(sum[:16])+".json")
}

func readTeamCatchUpTeamConfig(dir string) (teamCatchUpTeamConfig, error) {
	var cfg teamCatchUpTeamConfig
	raw, err := os.ReadFile(filepath.Join(dir, teamCatchUpTeamFile))
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if json.Unmarshal(raw, &cfg) != nil {
		return teamCatchUpTeamConfig{}, nil
	}
	cfg.TeamPrompt = strings.TrimSpace(cfg.TeamPrompt)
	return cfg, nil
}

func readTeamCatchUpUserState(dir, userID string) (teamCatchUpUserState, error) {
	state := teamCatchUpUserState{Seen: map[string]int64{}}
	raw, err := os.ReadFile(teamCatchUpUserFilePath(dir, userID))
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	if json.Unmarshal(raw, &state) != nil {
		return teamCatchUpUserState{Seen: map[string]int64{}}, nil
	}
	state.Prompt = strings.TrimSpace(state.Prompt)
	if state.Seen == nil {
		state.Seen = map[string]int64{}
	}
	return state, nil
}

func buildTeamCatchUpView(cfg teamCatchUpTeamConfig, state teamCatchUpUserState, canEditTeam bool) teamCatchUpView {
	effective := teamCatchUpDefaultPrompt
	source := "default"
	if cfg.TeamPrompt != "" {
		effective = cfg.TeamPrompt
		source = "team"
	}
	if state.Prompt != "" {
		effective = state.Prompt
		source = "personal"
	}
	seen := make(map[string]int64, len(state.Seen))
	for k, v := range state.Seen {
		if k != "" && v > 0 {
			seen[k] = v
		}
	}
	return teamCatchUpView{
		DefaultPrompt:   teamCatchUpDefaultPrompt,
		TeamPrompt:      cfg.TeamPrompt,
		PersonalPrompt:  state.Prompt,
		EffectivePrompt: effective,
		PromptSource:    source,
		CanEditTeam:     canEditTeam,
		Seen:            seen,
	}
}

func (api *StreamingAPI) teamCatchUpAction(_ context.Context, claims *UserClaims, project, action string, args map[string]any) (any, error) {
	write := action != "catch_up_get"
	team, hasTeam, err := teamCatchUpAdmitted(claims, project, write)
	if err != nil {
		return nil, err
	}
	dir, err := crewTeamDir(project)
	if err != nil {
		return nil, fmt.Errorf("Catch up storage is unavailable")
	}
	lock := crewTeamRecordMutex(dir)
	lock.Lock()
	defer lock.Unlock()

	userID := claims.UserID
	canEditTeam := teamCatchUpCanEditTeam(team, hasTeam, project, userID)

	switch action {
	case "catch_up_get":
		cfg, err := readTeamCatchUpTeamConfig(dir)
		if err != nil {
			return nil, fmt.Errorf("Couldn't read Catch up settings. Try again")
		}
		state, err := readTeamCatchUpUserState(dir, userID)
		if err != nil {
			return nil, fmt.Errorf("Couldn't read Catch up settings. Try again")
		}
		return buildTeamCatchUpView(cfg, state, canEditTeam), nil

	case "catch_up_save_prompt":
		scope := strings.ToLower(strings.TrimSpace(externalArg(args, "scope")))
		if scope == "" {
			scope = "personal"
		}
		if scope != "personal" && scope != "team" {
			log.Printf("[TEAM_CATCH_UP] event=prompt_refused scope=%q project=%s user=%s reason=invalid_scope", scope, teamLogID(project), logUsernameForUserID(userID))
			return nil, fmt.Errorf("Choose scope personal or team")
		}
		prompt := ""
		if raw, ok := args["prompt"]; ok && raw != nil {
			s, ok := raw.(string)
			if !ok {
				log.Printf("[TEAM_CATCH_UP] event=prompt_refused scope=%s project=%s user=%s reason=invalid_prompt", scope, teamLogID(project), logUsernameForUserID(userID))
				return nil, fmt.Errorf("Provide prompt as plain text")
			}
			prompt = strings.TrimSpace(s)
		}
		if utf8.RuneCountInString(prompt) > teamCatchUpPromptMax {
			log.Printf("[TEAM_CATCH_UP] event=prompt_refused scope=%s project=%s user=%s reason=too_long", scope, teamLogID(project), logUsernameForUserID(userID))
			return nil, fmt.Errorf("Keep the Catch up prompt under %d characters", teamCatchUpPromptMax)
		}
		if scope == "team" && !canEditTeam {
			log.Printf("[TEAM_CATCH_UP] event=prompt_refused scope=team project=%s user=%s reason=owner_or_co_owner_required", teamLogID(project), logUsernameForUserID(userID))
			return nil, crewChecklistRefusal{"owner_or_co_owner_required", "Only project owners and co-owners can edit the Team Catch up prompt"}
		}

		cfg, err := readTeamCatchUpTeamConfig(dir)
		if err != nil {
			return nil, fmt.Errorf("Couldn't read Catch up settings. Try again")
		}
		state, err := readTeamCatchUpUserState(dir, userID)
		if err != nil {
			return nil, fmt.Errorf("Couldn't read Catch up settings. Try again")
		}
		now := time.Now().UTC().Format(time.RFC3339)
		if scope == "team" {
			cfg.TeamPrompt = prompt
			cfg.UpdatedBy = userID
			cfg.UpdatedAt = now
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return nil, fmt.Errorf("Couldn't save the Team Catch up prompt. Try again")
			}
			if err := fsutil.WriteJSONAtomic(filepath.Join(dir, teamCatchUpTeamFile), cfg, 0o600); err != nil {
				return nil, fmt.Errorf("Couldn't save the Team Catch up prompt. Try again")
			}
		} else {
			state.Prompt = prompt
			state.UpdatedAt = now
			userPath := teamCatchUpUserFilePath(dir, userID)
			if err := os.MkdirAll(filepath.Dir(userPath), 0o700); err != nil {
				return nil, fmt.Errorf("Couldn't save your Catch up prompt. Try again")
			}
			if err := fsutil.WriteJSONAtomic(userPath, state, 0o600); err != nil {
				return nil, fmt.Errorf("Couldn't save your Catch up prompt. Try again")
			}
		}
		log.Printf("[TEAM_CATCH_UP] event=prompt_saved scope=%s project=%s user=%s reset=%t len=%d", scope, teamLogID(project), logUsernameForUserID(userID), prompt == "", utf8.RuneCountInString(prompt))
		return buildTeamCatchUpView(cfg, state, canEditTeam), nil

	case "catch_up_mark_seen":
		rawSeen, ok := args["seen"]
		if !ok || rawSeen == nil {
			return nil, fmt.Errorf("Give seen timestamps as a map of person ID to unix milliseconds")
		}
		encoded, err := json.Marshal(rawSeen)
		if err != nil {
			return nil, fmt.Errorf("Give seen timestamps as a map of person ID to unix milliseconds")
		}
		var updates map[string]int64
		if err := json.Unmarshal(encoded, &updates); err != nil || len(updates) == 0 || len(updates) > teamCatchUpSeenMax {
			return nil, fmt.Errorf("Give between 1 and %d seen timestamps", teamCatchUpSeenMax)
		}
		state, err := readTeamCatchUpUserState(dir, userID)
		if err != nil {
			return nil, fmt.Errorf("Couldn't read Catch up state. Try again")
		}
		if state.Seen == nil {
			state.Seen = map[string]int64{}
		}
		changed := 0
		for personID, ts := range updates {
			personID = strings.TrimSpace(personID)
			if personID == "" || len(personID) > 128 || ts <= 0 {
				continue
			}
			if ts > state.Seen[personID] {
				state.Seen[personID] = ts
				changed++
			}
		}
		if changed > 0 {
			state.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
			userPath := teamCatchUpUserFilePath(dir, userID)
			if err := os.MkdirAll(filepath.Dir(userPath), 0o700); err != nil {
				return nil, fmt.Errorf("Couldn't save Catch up progress. Try again")
			}
			if err := fsutil.WriteJSONAtomic(userPath, state, 0o600); err != nil {
				return nil, fmt.Errorf("Couldn't save Catch up progress. Try again")
			}
		}
		log.Printf("[TEAM_CATCH_UP] event=seen_updated project=%s user=%s people=%d changed=%d", teamLogID(project), logUsernameForUserID(userID), len(updates), changed)
		outSeen := make(map[string]int64, len(state.Seen))
		for k, v := range state.Seen {
			if k != "" && v > 0 {
				outSeen[k] = v
			}
		}
		return map[string]any{"seen": outSeen}, nil
	}
	return nil, fmt.Errorf("Unknown Catch up action")
}
