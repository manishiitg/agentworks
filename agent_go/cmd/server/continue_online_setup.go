package server

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

// Online Agents v1 §8 (#9057): the move installs the agent's memory and skills in the space and adds the Mac project's
// Brain repos. Instructions written for a Mac (its folders, its local app) are not copied into force online: they go
// as copies to read under from-mac/setup/, and the online agent writes its own version from them (owner, 19 Dec).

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
	total := int64(0)
	add := func(source, to string, size int64) {
		total += size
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
	for _, name := range []string{"PROJECT_INSTRUCTIONS.md", "AGENTS.md", "CLAUDE.md", "GEMINI.md"} {
		path := filepath.Join(roots.Files, name)
		info, ok := regular(path)
		if !ok || slices.ContainsFunc(seen, func(other os.FileInfo) bool { return os.SameFile(other, info) }) {
			continue // CLAUDE.md is often a link to AGENTS.md
		}
		seen = append(seen, info)
		// The server keeps AGENTS.md and the like private; the copy's name is one it lets the agent read.
		add(path, copies+strings.TrimSuffix(name, ".md")+".mac.md", info.Size())
	}
	if info, ok := regular(filepath.Join(roots.Files, "MEMORY.md")); ok {
		add(filepath.Join(roots.Files, "MEMORY.md"), "MEMORY.md", info.Size())
	}
	skills := map[string]bool{}
	for _, root := range []string{roots.Files, roots.Resources} {
		found, _ := filepath.Glob(filepath.Join(root, "skills", "*", "SKILL.md"))
		for _, main := range found {
			dir := filepath.Dir(main)
			name := filepath.Base(dir)
			if root == "" || skills[name] {
				continue
			}
			skills[name] = true
			files, left, size := skillSetupFiles(dir, name)
			switch {
			case len(files) == 0:
				plan.Skipped = append(plan.Skipped, "skill "+name+" (the server does not take its SKILL.md)")
				continue
			case len(plan.Setup)+len(files) > onlineSetupMaxFiles || total+size > continueOnlineTotalLimit:
				plan.Skipped = append(plan.Skipped, "skill "+name+" (too large to move)")
				continue
			}
			for _, f := range files {
				add(f.Source, f.To, f.Size)
			}
			if left > 0 {
				plan.Skipped = append(plan.Skipped, continueOnlineCount(left, "file")+" of skill "+name+" (may hold keys, too large, or private on the server)")
			}
		}
	}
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
Before the task, write the online version into PROJECT_INSTRUCTIONS.md at this project's root, and follow it from now on:
- Keep what applies here. Change folders, tools and places to the ones here.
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

// addSpaceBrainRepos adds each Mac project Brain repo to the space (adding one it already has changes nothing) and
// returns the ones added.
func addSpaceBrainRepos(repos []string, add func(repo string) error) []string {
	added := []string{}
	for _, repo := range repos {
		if err := add(repo); err != nil {
			logOnlineAgent("brain_repo", "repo", repo, "outcome", "failed", "reason", "add_refused")
			continue
		}
		added = append(added, repo)
	}
	return added
}
