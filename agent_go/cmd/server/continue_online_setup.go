package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// Online Agents v1 §8 (#9057): the move installs the agent's memory and skills in the space and adds the Mac project's
// Brain repos. Instructions written for a Mac (its folders, its local app) are not copied into force online: they go
// as copies to read under from-mac/setup/, and the online agent writes its own version from them (owner, 19 Dec). An
// agent counts as ready only when its instructions, skills and Knowledge Bases are really there (onlineSetupGaps).

const (
	setupCopies         = "from-mac/setup/"
	onlineSetupMaxFiles = 300 // whole skills, so more than the work files' limit
)

// setupSkill is the skill a project path belongs to ("" for anything else).
func setupSkill(path string) string {
	rest, ok := strings.CutPrefix(path, "skills/")
	name, _, inside := strings.Cut(rest, "/")
	if !ok || !inside {
		return ""
	}
	return name
}

// splitOnlineSetup separates the instruction copies the online agent reads from what is installed as it is.
func splitOnlineSetup(setup []continueOnlineFile) (copies, install []continueOnlineFile) {
	for _, f := range setup {
		if strings.HasPrefix(f.To, setupCopies) {
			copies = append(copies, f)
		} else {
			install = append(install, f)
		}
	}
	return copies, install
}

// collectOnlineSetup lists the Mac project's setup: instruction files as copies to read (per agent, so two agents in
// one space do not overwrite each other's), the memory file, and every skill with all its files. What stays on the Mac
// is named in plan.Skipped, which the card shows the person.
func collectOnlineSetup(plan *continueOnlinePlan, roots crewroot.Roots) {
	add := func(source, to string, size int64) {
		plan.Setup = append(plan.Setup, continueOnlineFile{Source: source, Path: continueOnlineShow(source, roots), To: to, Size: size})
	}
	regular := func(path string) (os.FileInfo, bool) {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, false
		}
		if info.Size() > continueOnlineFileLimit {
			plan.Skipped = append(plan.Skipped, continueOnlineShow(path, roots)+" (larger than 10 MB)")
			return nil, false
		}
		return info, true
	}
	copies, seen := setupCopies+continueOnlineSlug(plan.Chat)+"/", []os.FileInfo{}
	for _, name := range []string{"PROJECT_INSTRUCTIONS.md", "AGENTS.md", "CLAUDE.md", ".claude/CLAUDE.md", "GEMINI.md"} {
		path := filepath.Join(roots.Files, name)
		info, ok := regular(path)
		if !ok || slices.ContainsFunc(seen, func(other os.FileInfo) bool { return os.SameFile(other, info) }) {
			continue // CLAUDE.md is often a link to AGENTS.md
		}
		seen = append(seen, info)
		// The server keeps AGENTS.md and the like private; the copy's name is one it lets the agent read.
		add(path, copies+strings.ReplaceAll(strings.TrimPrefix(strings.TrimSuffix(name, ".md"), "."), "/", "-")+".mac.md", info.Size())
	}
	if info, ok := regular(filepath.Join(roots.Files, "MEMORY.md")); ok {
		add(filepath.Join(roots.Files, "MEMORY.md"), "MEMORY.md", info.Size())
	}
	// The project's own skills, then the ones its coding apps read from the same folder.
	for _, root := range []string{filepath.Join(roots.Files, "skills"), filepath.Join(roots.Resources, "skills"), filepath.Join(roots.Files, ".claude", "skills"), filepath.Join(roots.Files, ".agents", "skills")} {
		native := strings.HasPrefix(filepath.Base(filepath.Dir(root)), ".") && root != filepath.Join(roots.Resources, "skills")
		found, _ := filepath.Glob(filepath.Join(root, "*", "SKILL.md"))
		for _, main := range found {
			dir := filepath.Dir(main)
			if !filepath.IsAbs(dir) || (native && platformSkill(dir)) {
				continue
			}
			plan.addSkill(dir)
		}
	}
}

// platformSkill is a skill AgentWorks put there itself; the server has its own.
func platformSkill(dir string) bool {
	if skills.IsBuiltinSkill(filepath.Base(dir)) {
		return true
	}
	_, err := os.Stat(filepath.Join(dir, ".agentworks-managed"))
	return err == nil
}

// addSkill puts one skill with all its files in the plan, unless a skill of that name is already there. What stays on
// the Mac is named in Skipped.
func (p *continueOnlinePlan) addSkill(dir string) bool {
	name := filepath.Base(dir)
	if slices.Contains(skillNames(p.Setup), name) {
		return false
	}
	files, left, size := skillSetupFiles(dir, name)
	_, total := p.uploadsSoFar()
	switch {
	case len(files) == 0:
		p.Skipped = append(p.Skipped, "skill "+name+" (the server does not take its SKILL.md)")
		return false
	case len(p.Setup)+len(files) > onlineSetupMaxFiles || total+size > continueOnlineTotalLimit:
		p.Skipped = append(p.Skipped, "skill "+name+" (too large to move)")
		return false
	}
	for i := range files {
		files[i].Path = continueOnlineShow(files[i].Source, crewroot.Roots{Files: p.files})
	}
	p.Setup = append(p.Setup, files...)
	if left > 0 {
		p.Skipped = append(p.Skipped, continueOnlineCount(left, "file")+" of skill "+name+" (may hold keys, too large, or private on the server)")
	}
	return true
}

// skillNames are the skills in a setup list whose SKILL.md goes.
func skillNames(setup []continueOnlineFile) []string {
	out := []string{}
	for _, f := range setup {
		if skill := setupSkill(f.To); skill != "" && !f.Dropped && f.To == "skills/"+skill+"/SKILL.md" {
			out = append(out, skill)
		}
	}
	return out
}

// collectUsedSkills adds the person's own skills (their skills folder and Claude Code plugins) that this chat used: on
// the Mac the coding app loads them from the person's account, which the server does not have. Unused ones stay.
func (p *continueOnlinePlan) collectUsedSkills(personal []claudePluginSkill) {
	used := usedPersonalSkills(p.history, p.requirements.selected, personal)
	added := 0
	for _, skill := range used {
		plugin := func(r *transferChoice) bool {
			return r.kind == "plugin" && skill.Plugin != "" && strings.EqualFold(r.Label, skill.Plugin) && r.Selected
		}
		if slices.ContainsFunc(p.Review, plugin) || p.wants("skill", skill.Name) {
			continue // moves as a plugin or company skill
		}
		if p.addSkill(filepath.Dir(skill.Path)) {
			added++
		}
	}
	logOnlineAgent("used_skills", "project", p.macProject, "agent", p.sourceKey, "used", len(used), "added", added)
}

// usedPersonalSkills are the skills the chat chose, called by name, or whose file it read.
func usedPersonalSkills(history []llmtypes.MessageContent, selected []string, personal []claudePluginSkill) []claudePluginSkill {
	names, calls := map[string]bool{}, strings.Builder{}
	for _, name := range selected {
		names[name] = true
	}
	for _, message := range history {
		for _, part := range message.Parts {
			var call *llmtypes.ToolCall
			switch c := part.(type) {
			case llmtypes.ToolCall:
				call = &c
			case *llmtypes.ToolCall:
				call = c
			}
			if call == nil || call.FunctionCall == nil {
				continue
			}
			calls.WriteString(call.FunctionCall.Arguments + "\n")
			var args map[string]any
			if strings.EqualFold(call.FunctionCall.Name, "skill") && json.Unmarshal([]byte(call.FunctionCall.Arguments), &args) == nil {
				name, _ := args["skill"].(string)
				names[strings.TrimPrefix(strings.TrimSpace(name), "/")] = true
			}
		}
	}
	text, out := calls.String(), []claudePluginSkill{}
	for _, skill := range personal {
		if names[skill.Name] || strings.Contains(text, skill.Path) {
			out = append(out, skill)
		}
	}
	return out
}

// skillSetupFiles is one skill's files, SKILL.md first, and how many stay on the Mac. No files means SKILL.md itself
// cannot go.
func skillSetupFiles(dir, name string) (files []continueOnlineFile, left int, size int64) {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	take := func(rel string, info os.FileInfo) bool {
		to := "skills/" + name + "/" + filepath.ToSlash(rel)
		if !info.Mode().IsRegular() || info.Size() > continueOnlineFileLimit || looseFileStays("/"+rel) != "" || wf.ProtectedWrite(to) {
			return false
		}
		files, size = append(files, continueOnlineFile{Source: filepath.Join(dir, rel), To: to, Size: info.Size()}), size+info.Size()
		return true
	}
	if info, err := os.Stat(filepath.Join(dir, "SKILL.md")); err != nil || !take("SKILL.md", info) {
		return nil, 0, 0
	}
	_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		rel, relErr := filepath.Rel(dir, path)
		if err != nil || relErr != nil || rel == "." || rel == "SKILL.md" || entry.Name() == ".DS_Store" {
			return nil
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", "node_modules", "__pycache__", "venv", ".venv", "site-packages":
				return fs.SkipDir // installed again where it runs
			}
			if strings.HasPrefix(entry.Name(), ".") {
				left++
				return fs.SkipDir
			}
			return nil
		}
		if len(files) > onlineSetupMaxFiles {
			return fs.SkipAll // already too large to move
		}
		if info, err := entry.Info(); err != nil || !take(rel, info) {
			left++
		}
		return nil
	})
	return files, left, size
}

// onlineInstructionsTask tells the online agent to write its own instructions from the Mac's. What works on a Mac is
// often wrong online, and only the agent can tell which is which.
func onlineInstructionsTask(agentName string, copies []string) string {
	if len(copies) == 0 {
		return ""
	}
	return "\nThe Mac project's instructions, as copies to read. They are not in force here:\n- " + strings.Join(copies, "\n- ") + `
Before the task, write the online version into PROJECT_INSTRUCTIONS.md at this project's root, and follow it from now on. It decides how well every agent here works, so write it for someone who has never seen the Mac project: what this agent is for, where things are here, how to work, the rules, which skill to use for what, and which Knowledge Base holds what. Keep it short.
- Keep what applies here. Change folders, tools and places to the ones here.
- Check that every folder, skill, tool and Knowledge Base you name exists here.
- Leave out what only makes sense on the Mac: its folder paths, its local app or checkouts, its logins, and any agentworks-session-instructions block.
- Keep every rule about approvals, permissions, sharing, privacy, secrets, spending and deleting with the same meaning. If you are unsure whether a rule applies here, keep it.
- If PROJECT_INSTRUCTIONS.md already has rules, other agents here use them. Add only what is missing, under "## From ` + firstNonEmptyTrimmed(agentName, "the Mac") + `", and never change or remove theirs. If two rules conflict, the one already here stands; tell the person.
- If you may not change that file, follow the copies as above and say so.
In your reply, say in one line what you kept and what you left out.
`
}

// spaceFiles reads and writes one online project's files as the person moving the agent.
type spaceFiles interface {
	read(ctx context.Context, path string) (content string, exists bool, err error)
	write(ctx context.Context, path, content string) error
}

type serverSpaceFiles struct {
	owner, project string
	conn           desktopConnection
}

func (s serverSpaceFiles) read(ctx context.Context, path string) (string, bool, error) {
	out, err := callServerTool(ctx, s.owner, s.conn, "files", map[string]any{"action": "read", "crew_id": s.project, "path": path})
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "not found") {
			return "", false, nil
		}
		return "", false, err
	}
	if b64, _ := out["content_base64"].(string); b64 != "" {
		data, err := base64.StdEncoding.DecodeString(b64)
		return string(data), true, err
	}
	content, _ := out["content"].(string)
	return content, true, nil
}

func (s serverSpaceFiles) write(ctx context.Context, path, content string) error {
	_, err := callServerTool(ctx, s.owner, s.conn, "files", map[string]any{"action": "write", "crew_id": s.project, "path": path, "content_base64": base64.StdEncoding.EncodeToString([]byte(content))})
	return err
}

// installSetupInSpace installs the memory file and the skills at their real paths. A memory file that already differs
// gets a "## From <agent>" section (once). A skill goes whole: when the space has a different one with the same name,
// the online one stays and is reported in kept. What the space refuses is in err and the rest is still installed.
func installSetupInSpace(ctx context.Context, space spaceFiles, agentName string, setup []continueOnlineFile) (installed, kept []string, err error) {
	failed := []error{}
	for i := 0; i < len(setup); {
		f, skill, end := setup[i], setupSkill(setup[i].To), i+1
		for skill != "" && end < len(setup) && setupSkill(setup[end].To) == skill {
			end++
		}
		group := setup[i:end]
		i = end
		if f.Dropped {
			continue // for a skill this is its SKILL.md: without it the skill stays on the Mac
		}
		if skill != "" {
			done, differs, err := installSkillInSpace(ctx, space, group)
			installed = append(installed, done...)
			if differs {
				kept = append(kept, "skills/"+skill)
			}
			if err != nil {
				failed = append(failed, err)
			}
			continue
		}
		data, err := os.ReadFile(f.Source)
		if err != nil {
			failed = append(failed, fmt.Errorf("%s: could not be read on this Mac", f.To))
			continue
		}
		next := string(data)
		current, exists, err := space.read(ctx, f.To)
		if err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", f.To, err))
			continue
		}
		if exists {
			section := "## From " + firstNonEmptyTrimmed(agentName, "the Mac") + "\n\n" + strings.TrimSpace(next)
			if strings.TrimSpace(current) == strings.TrimSpace(next) || strings.Contains(current, section) {
				continue
			}
			next = strings.TrimRight(current, "\n") + "\n\n" + section + "\n"
		}
		if err := space.write(ctx, f.To, next); err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", f.To, err))
			continue
		}
		installed = append(installed, f.To)
	}
	return installed, kept, errors.Join(failed...)
}

// installSkillInSpace writes the files of one skill the space does not have. Nothing is written when any file differs,
// so two versions never mix. SKILL.md goes last: a skill that stops half way is not found by the agent.
func installSkillInSpace(ctx context.Context, space spaceFiles, files []continueOnlineFile) (installed []string, differs bool, err error) {
	missing := map[string]string{}
	for _, f := range files {
		if f.Dropped {
			continue
		}
		data, err := os.ReadFile(f.Source)
		if err != nil {
			return nil, false, fmt.Errorf("%s: could not be read on this Mac", f.To)
		}
		current, exists, err := space.read(ctx, f.To)
		switch {
		case err != nil:
			return nil, false, fmt.Errorf("%s: %w", f.To, err)
		case !exists:
			missing[f.To] = string(data)
		case strings.TrimSpace(current) != strings.TrimSpace(string(data)):
			return nil, true, nil
		}
	}
	for _, f := range slices.Backward(files) { // files starts with SKILL.md
		content, ok := missing[f.To]
		if !ok {
			continue
		}
		if err := space.write(ctx, f.To, content); err != nil {
			return installed, false, fmt.Errorf("%s: %w", f.To, err)
		}
		installed = append(installed, f.To)
	}
	return installed, false, nil
}

// movingBrainRepos are the Knowledge Bases the move links itself: the project's own and its Team's. The company's reach
// every online project through the server, with the company's own rules on who reads them.
func movingBrainRepos(effective []effectiveBrainRepo) []effectiveBrainRepo {
	return slices.DeleteFunc(slices.Clone(effective), func(r effectiveBrainRepo) bool {
		return !slices.Contains(r.Sources, brainSourceProject) && !slices.Contains(r.Sources, brainSourceTeam)
	})
}

// brainCalls lists and adds an online project's Knowledge Bases.
type brainCalls struct {
	list func() ([]brainRepoUIItem, error)
	add  func(repo string) error
}

type serverBrain struct {
	owner, project string
	conn           desktopConnection
}

func (s serverBrain) calls(ctx context.Context) brainCalls {
	call := func(args map[string]any) (map[string]any, error) {
		args["crew_id"] = s.project
		return callServerTool(ctx, s.owner, s.conn, toolBrainRepos, args)
	}
	return brainCalls{
		list: func() ([]brainRepoUIItem, error) {
			out, err := call(map[string]any{"action": "list"})
			if err != nil {
				return nil, err
			}
			var repos []brainRepoUIItem
			raw, err := json.Marshal(out["repos"])
			if err == nil {
				err = json.Unmarshal(raw, &repos)
			}
			return repos, err
		},
		add: func(repo string) error { _, err := call(map[string]any{"action": "add", "repo": repo}); return err },
	}
}

// linkBrainRepos makes sure the online agent can read every wanted Knowledge Base. linked are all it can read, the
// company's included; missing are wanted ones it can't; company are the company's it can't, which is worth saying but
// is the company's to decide, so it does not hold up the agent.
func linkBrainRepos(wanted []effectiveBrainRepo, online brainCalls) (linked, missing, company []string) {
	readable := func() (map[string]bool, []brainRepoUIItem, error) {
		items, err := online.list()
		can := map[string]bool{}
		for _, item := range items {
			if item.Access.Pull {
				can[strings.ToLower(item.Repo)] = true
			}
		}
		return can, items, err
	}
	can, items, err := readable()
	if err != nil {
		if len(wanted) > 0 {
			missing = append(missing, "Knowledge Bases could not be checked online: "+err.Error())
		}
		return nil, missing, nil
	}
	why := map[string]string{}
	for _, repo := range wanted {
		if can[strings.ToLower(repo.Repo)] {
			continue
		}
		if err := online.add(repo.Repo); err != nil {
			why[strings.ToLower(repo.Repo)] = err.Error()
			logOnlineAgent("brain_repo", "repo", repo.Repo, "outcome", "failed", "reason", "add_refused")
		}
	}
	if len(wanted) > 0 {
		if again, list, err := readable(); err == nil {
			can, items = again, list
		}
	}
	seen := map[string]bool{}
	settle := func(repo, reason string, unreadable *[]string) {
		key := strings.ToLower(repo)
		if seen[key] {
			return
		}
		seen[key] = true
		if can[key] {
			linked = append(linked, repo)
			return
		}
		reason = firstNonEmptyTrimmed(why[key], reason, "not linked")
		if reason == "no_github_token" || reason == "no GitHub token" {
			reason = "no GitHub login online; connect GitHub in the online project's Vault"
		}
		*unreadable = append(*unreadable, "Knowledge Base "+repo+" can't be read online ("+reason+")")
	}
	for _, repo := range wanted {
		settle(repo.Repo, "", &missing)
	}
	for _, item := range items {
		settle(item.Repo, item.Access.Reason, &company)
	}
	return linked, missing, company
}

// onlineSetupCheck is the Mac agent's part of the check: it knows the project, so it compares what the online agent
// wrote with the original.
func onlineSetupCheck(project string, instructions bool, skills, brains []string) string {
	var b strings.Builder
	if instructions {
		fmt.Fprintf(&b, " Once it has replied, read its PROJECT_INSTRUCTIONS.md (server_project_files action=read project=%q) next to this project's own instructions. If a rule that applies online is missing or weaker, or a path, tool or agent named there exists only on this Mac, tell it exactly what to change.", project)
	}
	if len(skills) > 0 {
		b.WriteString(" Have it confirm it can open these skills: " + strings.Join(skills, ", ") + ".")
	}
	if len(brains) > 0 {
		b.WriteString(" Have it confirm it can read these Knowledge Bases: " + strings.Join(brains, ", ") + ".")
	}
	return b.String()
}

// onlineSetupGaps checks on the server, not from anyone's word, that a moved agent has what makes it useful: its own
// instructions, its memory, its skills and its Knowledge Bases. "ready" is refused while anything is missing.
func (api *StreamingAPI) onlineSetupGaps(ctx context.Context, userID, sessionID, project, chatID string) []string {
	continueOnlineCards.Lock()
	plan := continueOnlineCards.plans[continueOnlineCardKey(userID, sessionID)]
	if plan == nil || plan.Machine || plan.Done == nil || plan.ProjectID != project || plan.Done.ChatID != chatID || !featureflags.On("online_agents_v1") {
		continueOnlineCards.Unlock()
		return nil // recordContinueSetup refuses a report for another move
	}
	setup, conn, root, source, agent := slices.Clone(plan.Setup), plan.conn, plan.macRoot, plan.macProject, plan.sourceKey
	continueOnlineCards.Unlock()
	ctx = context.WithValue(ctx, UserContextKey, &UserClaims{UserID: userID, Username: userID})
	gaps := setupFileGaps(ctx, serverSpaceFiles{owner: userID, project: project, conn: conn}, setup)
	files := len(gaps)
	_, missing, _ := linkBrainRepos(movingBrainRepos(effectiveBrainRepos(ctx, userID, root)), serverBrain{owner: userID, project: project, conn: conn}.calls(ctx))
	gaps = append(gaps, missing...)
	logOnlineAgent("setup_checked", "project", source, "agent", agent, "files_missing", files, "brain_missing", len(missing), "ready", len(gaps) == 0)
	return gaps
}

// setupFileGaps names the moved setup files the space does not have.
func setupFileGaps(ctx context.Context, space spaceFiles, setup []continueOnlineFile) []string {
	gaps := []string{}
	check := func(path, gap string) {
		content, exists, err := space.read(ctx, path)
		if err != nil {
			gaps = append(gaps, path+" could not be checked ("+err.Error()+")")
		} else if !exists || strings.TrimSpace(content) == "" {
			gaps = append(gaps, gap)
		}
	}
	copies, install := splitOnlineSetup(setup)
	if slices.ContainsFunc(copies, func(f continueOnlineFile) bool { return !f.Dropped }) {
		check("PROJECT_INSTRUCTIONS.md", "the online agent has not written its PROJECT_INSTRUCTIONS.md")
	}
	for _, f := range install {
		if f.To == "MEMORY.md" && !f.Dropped && f.Size > 0 {
			check(f.To, "MEMORY.md did not arrive")
		}
	}
	for _, name := range skillNames(install) {
		check("skills/"+name+"/SKILL.md", "skill "+name+" did not arrive")
	}
	return gaps
}
