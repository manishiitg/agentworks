package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/projectinstructions"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// A Team works with one Crew setup (owner, 5 Nov): the Crew's chat instructions and selected skills travel in
// team-setup.json at the Crew folder's top, and its own skills in skills/. Both are always part of what a Team shares,
// PROJECT_INSTRUCTIONS.md, MEMORY.md and memory/ stay personal (crewTeamPrivatePath).
// Whatever folders it chose, every copy has them and edits by anyone sync both ways with the store's history and
// clash handling. Each copy (the owner's Mac, a member's Mac, a web member's server copy) writes the file when its
// Crew's setup changes and applies it when someone else's edit arrives, so a web member's edit reaches the owner's Mac.
// The model, apps and secrets stay as they are (the owner's, lent to the Team).
// Chat instructions are the owner's (owner, 16 Nov): only the owner changes them in settings, so the owner's own Crew
// never takes a teammate's edit of chat_instructions from the file once it has its setup; it writes its own back on
// the next round. Selected skills still sync both ways.

const crewTeamSetupFile = crewroot.TeamSetupFile

type crewTeamSetup struct {
	ChatInstructions string   `json:"chat_instructions"`
	SelectedSkills   []string `json:"selected_skills"`
}

// crewTeamSetupPath: always shared with the Team (crewTeamFolder.holds).
func crewTeamSetupPath(rel string) bool {
	return rel == crewTeamSetupFile ||
		rel == crewTeamInstructionsFile ||
		rel == crewTeamMemoryFile ||
		rel == crewTeamDecisionsFile ||
		rel == crewTeamDigestInstructionsFile ||
		rel == crewTeamDigestsDir ||
		strings.HasPrefix(rel, crewTeamDigestsDir+"/") ||
		rel == "skills" ||
		strings.HasPrefix(rel, "skills/")
}

// crewTeamInstructionsFile is the Team part of every agent's instructions (#3041): one file at the Crew root, always
// shared, read live into each agent's prompt in the Team's Crews. Every Team member may change it like any other Team
// file (owner, 18 Nov); history keeps each version and who saved it.
const crewTeamInstructionsFile = projectinstructions.TeamFileName

// crewTeamMemoryFile is the Team's shared durable memory (#5116): synced with every Team and injected live on every
// turn alongside TEAM_INSTRUCTIONS.md, while root MEMORY.md and memory/ stay strictly personal (crewTeamPrivatePath).
const crewTeamMemoryFile = projectinstructions.TeamMemoryFileName

// crewTeamDecisionsFile, crewTeamDigestInstructionsFile, and crewTeamDigestsDir hold the daily team digest,
// optional team digest instructions (#5183), and shared decisions log (#5143), always shared with every Team.
const (
	crewTeamDecisionsFile          = "team/DECISIONS.md"
	crewTeamDigestInstructionsFile = "team/DIGEST.md"
	crewTeamDigestsDir             = "team/digests"
)

func (s crewTeamSetup) encode() []byte {
	s.SelectedSkills = slices.Clone(s.SelectedSkills)
	if s.SelectedSkills == nil {
		s.SelectedSkills = []string{}
	}
	slices.Sort(s.SelectedSkills)
	s.SelectedSkills = slices.Compact(s.SelectedSkills)
	raw, _ := json.MarshalIndent(s, "", "  ")
	return append(raw, '\n')
}

func crewTeamSetupHash(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// crewSetupOf reads this Crew's setup as the person given (its owner where it lives).
func (api *StreamingAPI) crewSetupOf(ctx context.Context, person, project string) (crewTeamSetup, string, context.Context, bool) {
	claims := &UserClaims{UserID: person, Username: person}
	ctx = context.WithValue(ctx, UserContextKey, claims)
	binding, manifest, ok := api.resolveExternalWorkspace(ctx, claims, project)
	if !ok {
		return crewTeamSetup{}, "", ctx, false
	}
	return crewTeamSetup{ChatInstructions: manifest.ChatInstructions, SelectedSkills: manifest.Capabilities.SelectedSkills}, binding.Binding.WorkspacePath, ctx, true
}

// reconcileCrewTeamSetup brings this Crew and its team-setup.json together. state is where the last applied version
// is kept; write is false until a copy has received the team folder, so a new copy never replaces the Team's setup.
// ownerCrew is true for the owner's own Crew (on the Mac or the server), which keeps its own chat instructions.
func (api *StreamingAPI) reconcileCrewTeamSetup(ctx context.Context, person, project, root, state string, write, ownerCrew bool) {
	api.reconcileCrewTeamSetupMapped(ctx, person, project, root, state, write, ownerCrew, nil)
}

func (api *StreamingAPI) reconcileCrewTeamSetupMapped(ctx context.Context, person, project, root, state string, write, ownerCrew bool, copy *crewTeamLocal) {
	if project == "" || root == "" || state == "" {
		return
	}
	setup, workspace, ctx, ok := api.crewSetupOf(ctx, person, project)
	if !ok {
		return
	}
	mark := filepath.Join(state, "setup-applied")
	last, _ := os.ReadFile(mark)
	path := filepath.Join(root, crewTeamSetupFile)
	file, err := os.ReadFile(path)
	currentSetup := setup
	if copy != nil && copy.Mounted {
		var shared crewTeamSetup
		if err == nil {
			_ = json.Unmarshal(file, &shared)
		}
		currentSetup.SelectedSkills = copy.exportSelectedSkills(setup.SelectedSkills, shared.SelectedSkills)
	}
	current := currentSetup.encode()

	switch {
	case os.IsNotExist(err):
		if !write {
			return
		}
		if err = os.WriteFile(path, current, 0o600); err == nil {
			_ = os.WriteFile(mark, []byte(crewTeamSetupHash(current)), 0o600)
			log.Printf("[CREW_TEAM] project=%s event=setup_written reason=first", project)
		}
	case err != nil:
		return
	case crewTeamSetupHash(file) != strings.TrimSpace(string(last)):
		// Someone's edit arrived (or this copy is new): the Crew takes it.
		var in crewTeamSetup
		if json.Unmarshal(file, &in) != nil {
			log.Printf("[CREW_TEAM] project=%s event=setup_unreadable", project)
			return
		}
		next := crewTeamSetup{ChatInstructions: in.ChatInstructions, SelectedSkills: in.SelectedSkills}
		// The owner's Crew takes the Team's chat instructions only the first time (a new copy of its own Crew); after
		// that a change in the file is a teammate's, and the owner's own instructions stay and go back out.
		if ownerCrew && len(last) > 0 && next.ChatInstructions != setup.ChatInstructions {
			log.Printf("[CREW_TEAM] project=%s event=setup_instructions_kept reason=owner_only", project)
			next.ChatInstructions = setup.ChatInstructions
		}
		localSkills := next.SelectedSkills
		if copy != nil && copy.Mounted {
			localSkills = copy.importSelectedSkills(in.SelectedSkills, setup.SelectedSkills)
		}
		if next.ChatInstructions != setup.ChatInstructions || !slices.Equal(localSkills, setup.SelectedSkills) {
			if next.ChatInstructions != setup.ChatInstructions {
				if err = updateCrewChatInstructions(ctx, workspace, next.ChatInstructions); err != nil {
					log.Printf("[CREW_TEAM] project=%s event=setup_apply_failed reason=%q", project, err)
					return
				}
			}
			if err = updateProductSelectedSkills(ctx, crewProfileID, workspace, func([]string) []string { return localSkills }); err != nil {
				log.Printf("[CREW_TEAM] project=%s event=setup_apply_failed reason=%q", project, err)
				return
			}
			log.Printf("[CREW_TEAM] project=%s event=setup_applied skills=%d", project, len(next.SelectedSkills))
		}
		_ = os.WriteFile(mark, []byte(crewTeamSetupHash(file)), 0o600)
	case write && string(file) != string(current):
		// This Crew's setup changed here: the Team gets it with the next upload.
		if err = os.WriteFile(path, current, 0o600); err == nil {
			_ = os.WriteFile(mark, []byte(crewTeamSetupHash(current)), 0o600)
			log.Printf("[CREW_TEAM] project=%s event=setup_written reason=changed", project)
		}
	}
}

// crewTeamLocalCrew is the Crew on this Mac that a Team folder copy belongs to: the owner's own Crew, or the member's
// working copy (crew_team_where.go).
func crewTeamLocalCrew(b crewTeamLocal) string {
	if b.LocalProject != "" {
		return b.LocalProject
	}
	return crewTeamMemberCopy(b.Project)
}

func (b crewTeamLocal) privateSkill(name string) bool {
	if filepath.Base(name) != name {
		return false
	}
	if b.remoteRel("skills/"+name) != "" {
		return false
	}
	_, err := os.Lstat(filepath.Join(b.diskRoot("skills/"+name), "skills", name))
	return err == nil
}

func (b crewTeamLocal) exportSelectedSkills(local []string, shared ...[]string) []string {
	common := []string{}
	if len(shared) > 0 {
		common = shared[0]
	}
	out := []string{}
	for _, name := range local {
		if remote := b.remoteRel("skills/" + name); remote != "" {
			out = append(out, strings.TrimPrefix(remote, "skills/"))
		} else if slices.Contains(common, name) && !b.privateSkill(name) {
			out = append(out, name)
		}
	}
	return out
}

func (b crewTeamLocal) importSelectedSkills(team, local []string) []string {
	out := []string{}
	for _, name := range local {
		if b.remoteRel("skills/"+name) == "" {
			out = append(out, name)
		}
	}
	for _, name := range team {
		if disk := b.diskRel("skills/" + name); disk != "" {
			out = append(out, strings.TrimPrefix(disk, "skills/"))
		} else {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// committedTeamInstructions reads TEAM_INSTRUCTIONS.md from the Team's own store on this server, the version the
// commit admitted (only the owner's), never a working folder: web members share a server Crew's folder, so a file
// written there directly must not reach any prompt (#3041 review). found=false when the Team has none or is off.
func committedTeamInstructions(project string) (text string, found bool) {
	return committedTeamFile(project, crewTeamInstructionsFile)
}

// committedTeamMemory reads team/MEMORY.md from the Team's own committed store on this server, never an uncommitted
// working folder (#5116). found=false when the Team has none or is off.
func committedTeamMemory(project string) (text string, found bool) {
	return committedTeamFile(project, crewTeamMemoryFile)
}

func committedTeamFile(project, rel string) (text string, found bool) {
	team, err := readCrewTeam(project)
	if err != nil {
		return "", false
	}
	if !team.On {
		return "", false
	}
	root, err := crewTeamFilesRoot(team.ProjectID)
	if err != nil {
		return "", false
	}
	f, err := openCrewTeamFile(root, rel)
	if err != nil {
		return "", false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		return "", false
	}
	return string(raw), true
}
