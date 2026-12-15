package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/commands"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/dotenv"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
)

// Bring in a folder's setup (#6160): one scan of a folder on this Mac for what Claude Code, Codex and Cursor already
// have there, and one import into the project. Nothing in the folder changes: rules go to the project's own
// PROJECT_INSTRUCTIONS.md, memory to its MEMORY.md, commands and prompts become its skills, subagents its agents,
// package.json scripts its saved commands, .env keys its Vault secrets (only when chosen), MCP servers through the
// existing MCP import. CLAUDE.md, AGENTS.md and GEMINI.md are read natively already, so they are only listed.

type folderSetupItem struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"` // rules, agent, command, prompt, mcp, env, memory, scripts
	Name    string `json:"name"`
	Detail  string `json:"detail,omitempty"`
	Source  string `json:"source"`
	Checked bool   `json:"checked"`
	Note    string `json:"note,omitempty"`
}

type folderSetupScan struct {
	Items []folderSetupItem `json:"items"`
	// Native lists the instruction files every coding app here already reads from the folder.
	Native  []string `json:"native,omitempty"`
	Summary string   `json:"summary,omitempty"`
	// SchedulesNote says why no schedules were found, when none were.
	SchedulesNote string `json:"schedules_note,omitempty"`
	// Folder is the scanned folder's path on this machine; a project on an SSH machine maps the Mac's Claude
	// schedules onto it (#7280).
	Folder string `json:"folder,omitempty"`
	// ClaudeAINote asks the person to sign in with a Claude subscription when no Claude login on this Mac
	// can show their claude.ai sessions (#8241).
	ClaudeAINote string `json:"claude_ai_note,omitempty"`
}

// claudeAISessionsNote decides the sheet's sign-in line: on a Mac with the claude_ai_link flag on and no
// eligible personal Claude subscription login. Chats from this Mac still come in either way.
func (api *StreamingAPI) claudeAISessionsNote(ctx context.Context, userID string) string {
	if !featureflags.On(claudeAILinkFlag) || !IsLocalMode() || IsMultiUserMode() {
		return ""
	}
	accounts, err := api.listClaudeAILinkAccounts(ctx, userID)
	reason := "eligible"
	if err != nil {
		reason = "store_error"
	} else if len(accounts) == 0 {
		reason = "no_subscription_login"
	}
	logOnChange("claude_sync_note|"+userID, "[CLAUDE_SYNC] event=sign_in_note user=%s shown=%t accounts=%d reason=%s", userID, reason != "eligible", len(accounts), reason)
	if reason == "eligible" {
		return ""
	}
	return "Sign in with your Claude subscription to see your claude.ai sessions too."
}

type folderSetupPayload struct {
	text        string
	description string
	values      map[string]string
	scripts     []string
	runner      string
	mcp         localMCPCandidate
	schedule    folderSchedule
	files       map[string][]byte // a whole skill folder
}

type folderSetupResult struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Status  string `json:"status"` // added, needs_key, failed
	Message string `json:"message,omitempty"`
}

const folderSetupFileLimit = 64 << 10

func readSetupFile(file string) (string, bool) {
	info, err := os.Stat(file)
	if err != nil || info.IsDir() || info.Size() > folderSetupFileLimit {
		return "", false
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return "", false
	}
	return string(data), true
}

// splitFrontmatter returns simple "key: value" frontmatter fields and the body after it.
func splitFrontmatter(text string) (map[string]string, string) {
	fields := map[string]string{}
	text = strings.TrimPrefix(text, "\ufeff")
	if !strings.HasPrefix(text, "---\n") && !strings.HasPrefix(text, "---\r\n") {
		return fields, strings.TrimSpace(text)
	}
	rest := text[strings.Index(text, "\n")+1:]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return fields, strings.TrimSpace(text)
	}
	for _, line := range strings.Split(rest[:end], "\n") {
		if key, value, ok := strings.Cut(line, ":"); ok {
			fields[strings.TrimSpace(strings.ToLower(key))] = strings.Trim(strings.TrimSpace(value), `"'`)
		}
	}
	body := rest[end+4:]
	if nl := strings.Index(body, "\n"); nl >= 0 {
		body = body[nl+1:]
	} else {
		body = ""
	}
	return fields, strings.TrimSpace(body)
}

func firstLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#")); line != "" {
			if len(line) > 120 {
				line = line[:120] + "…"
			}
			return line
		}
	}
	return ""
}

var setupNameUnsafe = regexp.MustCompile(`[^a-z0-9-]+`)

func setupSlug(name string) string {
	slug := strings.Trim(setupNameUnsafe.ReplaceAllString(strings.ToLower(strings.TrimSpace(name)), "-"), "-")
	if len(slug) > 60 {
		slug = strings.Trim(slug[:60], "-")
	}
	return slug
}

func markdownFiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := []string{}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() && (strings.HasSuffix(name, ".md") || strings.HasSuffix(name, ".mdc")) {
			out = append(out, filepath.Join(dir, name))
		}
	}
	sort.Strings(out)
	return out
}

func codexConfigHome() string {
	if dir := strings.TrimSpace(os.Getenv("CODEX_HOME")); dir != "" {
		return dir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".codex")
}

var claudeProjectDirUnsafe = regexp.MustCompile(`[^A-Za-z0-9]`)

// claudeMemoryDir is where Claude Code keeps its memory for a folder: ~/.claude/projects/<folder, non-alphanumerics as ->/memory.
func claudeMemoryDir(folder string) string {
	return filepath.Join(claudeConfigHome(), "projects", claudeProjectDirUnsafe.ReplaceAllString(folder, "-"), "memory")
}

type accountSkill struct {
	name, description string
	files             map[string][]byte
}

const accountSkillMaxFiles = 40

// accountClaudeSkills reads ~/.claude/skills: each folder with a SKILL.md, with up to accountSkillMaxFiles regular
// files of at most folderSetupFileLimit each (hidden files and symlinks are left out).
func accountClaudeSkills() []accountSkill {
	root := filepath.Join(claudeConfigHome(), "skills")
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	out := []accountSkill{}
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		doc, ok := readSetupFile(filepath.Join(dir, skills.SkillFileName))
		if !ok {
			continue
		}
		fields, body := splitFrontmatter(doc)
		files := map[string][]byte{}
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || len(files) >= accountSkillMaxFiles {
				return fs.SkipAll
			}
			if strings.HasPrefix(d.Name(), ".") && path != dir {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			text, ok := readSetupFile(path)
			if !ok {
				return nil
			}
			rel, err := filepath.Rel(dir, path)
			if err == nil {
				files[filepath.ToSlash(rel)] = []byte(text)
			}
			return nil
		})
		out = append(out, accountSkill{name: firstNonEmptyTrimmed(fields["name"], entry.Name()), description: firstNonEmptyTrimmed(fields["description"], firstLine(body)), files: files})
	}
	return out
}

// scanFolderSetup lists what this folder (and this person's Codex prompts and Claude memory for it) can bring in.
func (api *StreamingAPI) scanFolderSetup(folder string) (folderSetupScan, map[string]folderSetupPayload) {
	return api.scanFolderItems(folder, true)
}

// A new project has a dedicated package step after folder binding. Never
// offer a second copy of personal skills as project files before binding.
func (api *StreamingAPI) scanFolderItems(folder string, includeAccountSkills bool) (folderSetupScan, map[string]folderSetupPayload) {
	scan := folderSetupScan{Items: []folderSetupItem{}}
	payloads := map[string]folderSetupPayload{}
	add := func(item folderSetupItem, payload folderSetupPayload) {
		scan.Items = append(scan.Items, item)
		payloads[item.ID] = payload
	}
	for _, name := range []string{"CLAUDE.md", "AGENTS.md", "GEMINI.md"} {
		if _, err := os.Stat(filepath.Join(folder, name)); err == nil {
			scan.Native = append(scan.Native, name)
		}
	}
	// Cursor rules: no coding app here reads them, so they become the project's instructions.
	for _, file := range markdownFiles(filepath.Join(folder, ".cursor", "rules")) {
		if text, ok := readSetupFile(file); ok {
			fields, body := splitFrontmatter(text)
			name := strings.TrimSuffix(strings.TrimSuffix(filepath.Base(file), ".mdc"), ".md")
			add(folderSetupItem{ID: "rules:" + name, Kind: "rules", Name: name, Detail: firstNonEmptyTrimmed(fields["description"], firstLine(body)), Source: "Cursor", Checked: true}, folderSetupPayload{text: body})
		}
	}
	if text, ok := readSetupFile(filepath.Join(folder, ".cursorrules")); ok && strings.TrimSpace(text) != "" {
		add(folderSetupItem{ID: "rules:.cursorrules", Kind: "rules", Name: ".cursorrules", Detail: firstLine(text), Source: "Cursor", Checked: true}, folderSetupPayload{text: strings.TrimSpace(text)})
	}
	// Subagents: the folder's own, then the person's account-level ones in ~/.claude/agents (#6273); a folder agent
	// wins over an account agent of the same name.
	agentNames := map[string]bool{}
	// Account-level items are off by default: they come from the person's whole account, not this folder.
	for _, scope := range []struct {
		dir, idPrefix, source, note string
		checked                     bool
	}{
		{filepath.Join(folder, ".claude", "agents"), "agent:", "Claude Code", "", true},
		{filepath.Join(claudeConfigHome(), "agents"), "agent:account:", "Claude Code, your account", "From your account, not this folder.", false},
	} {
		for _, file := range markdownFiles(scope.dir) {
			if text, ok := readSetupFile(file); ok {
				fields, body := splitFrontmatter(text)
				name := firstNonEmptyTrimmed(fields["name"], strings.TrimSuffix(filepath.Base(file), ".md"))
				if agentNames[strings.ToLower(name)] {
					continue
				}
				agentNames[strings.ToLower(name)] = true
				add(folderSetupItem{ID: scope.idPrefix + filepath.Base(file), Kind: "agent", Name: name, Detail: fields["description"], Source: scope.source, Checked: scope.checked, Note: scope.note}, folderSetupPayload{text: body, description: fields["description"]})
			}
		}
	}
	// Account-level Claude Code skills (~/.claude/skills/<name>/SKILL.md and the files next to it) become project
	// skills, so every agent in the project can use them, not only Claude Code on this machine (#6273).
	if includeAccountSkills {
		for _, skill := range accountClaudeSkills() {
			add(folderSetupItem{ID: "skill:" + skill.name, Kind: "skill", Name: skill.name, Detail: skill.description, Source: "Claude Code, your account", Checked: false,
				Note: "Claude Code on this machine already loads it. Bring it in so every agent in this project can use it."}, folderSetupPayload{files: skill.files})
		}
	}
	for _, file := range markdownFiles(filepath.Join(folder, ".claude", "commands")) {
		if text, ok := readSetupFile(file); ok {
			fields, body := splitFrontmatter(text)
			name := strings.TrimSuffix(filepath.Base(file), ".md")
			add(folderSetupItem{ID: "command:" + name, Kind: "command", Name: "/" + name, Detail: firstNonEmptyTrimmed(fields["description"], firstLine(body)), Source: "Claude Code", Checked: true}, folderSetupPayload{text: body, description: firstNonEmptyTrimmed(fields["description"], firstLine(body))})
		}
	}
	for _, file := range markdownFiles(filepath.Join(codexConfigHome(), "prompts")) {
		if text, ok := readSetupFile(file); ok {
			fields, body := splitFrontmatter(text)
			name := strings.TrimSuffix(filepath.Base(file), ".md")
			add(folderSetupItem{ID: "prompt:" + name, Kind: "prompt", Name: name, Detail: firstNonEmptyTrimmed(fields["description"], firstLine(body)), Source: "Codex prompts", Checked: true}, folderSetupPayload{text: body, description: firstNonEmptyTrimmed(fields["description"], firstLine(body))})
		}
	}
	for _, c := range api.localMCPCandidates(folder) {
		if !c.Importable {
			continue
		}
		note := ""
		if len(c.Keys) > 0 {
			note = "Needs " + strings.Join(c.Keys, ", ") + " after import."
		}
		add(folderSetupItem{ID: "mcp:" + c.ID, Kind: "mcp", Name: c.Name, Detail: c.Program, Source: strings.Join(c.Sources, ", "), Checked: c.Scope == "project", Note: note}, folderSetupPayload{mcp: c})
	}
	if text, ok := readSetupFile(filepath.Join(folder, ".env")); ok {
		parsed := dotenv.Parse(text)
		if len(parsed.Order) > 0 {
			names := parsed.Order
			detail := strings.Join(names[:min(len(names), 4)], ", ")
			if len(names) > 4 {
				detail += ", …"
			}
			add(folderSetupItem{ID: "env", Kind: "env", Name: fmt.Sprintf(".env, %d keys", len(names)), Detail: detail, Source: ".env", Checked: false, Note: "Off by default. Values are never shown or copied into chat."}, folderSetupPayload{values: parsed.Values})
		}
	}
	// Scheduled jobs for this folder become project schedules with the same timetable: Claude desktop's scheduled
	// tasks (#6211), and on Linux crontab lines and systemd user timers that run a coding agent here (#6273).
	claudeTasks, claudeSeen := scanClaudeDesktopSchedules(folder)
	schedules := append(claudeTasks, linuxAgentSchedules(folder)...)
	if len(schedules) == 0 {
		scan.SchedulesNote = schedulesNote(claudeSeen)
	}
	for _, task := range schedules {
		add(folderSetupItem{ID: "schedule:" + task.ID, Kind: "schedule", Name: task.Name, Detail: scheduleDetail(task.Cron), Source: task.From, Checked: task.Enabled, Note: task.Note}, folderSetupPayload{schedule: task})
	}
	if files := markdownFiles(claudeMemoryDir(folder)); len(files) > 0 {
		var b strings.Builder
		for _, file := range files {
			if text, ok := readSetupFile(file); ok {
				b.WriteString("### " + strings.TrimSuffix(filepath.Base(file), ".md") + "\n\n" + strings.TrimSpace(text) + "\n\n")
			}
		}
		if b.Len() > 0 {
			add(folderSetupItem{ID: "memory", Kind: "memory", Name: fmt.Sprintf("Claude Code memory for this folder (%d notes)", len(files)), Source: "Claude Code", Checked: true}, folderSetupPayload{text: strings.TrimSpace(b.String())})
		}
	}
	if text, ok := readSetupFile(filepath.Join(folder, "package.json")); ok {
		var pkg struct {
			Scripts map[string]string `json:"scripts"`
		}
		if json.Unmarshal([]byte(text), &pkg) == nil {
			scripts := []string{}
			for _, name := range []string{"dev", "start", "build", "test", "lint"} {
				if _, ok := pkg.Scripts[name]; ok {
					scripts = append(scripts, name)
				}
			}
			runner := "npm run"
			if _, err := os.Stat(filepath.Join(folder, "pnpm-lock.yaml")); err == nil {
				runner = "pnpm"
			} else if _, err := os.Stat(filepath.Join(folder, "yarn.lock")); err == nil {
				runner = "yarn"
			}
			if len(scripts) > 0 {
				add(folderSetupItem{ID: "scripts", Kind: "scripts", Name: strings.Join(scripts, ", "), Detail: "Saved commands that run them", Source: "package.json", Checked: true}, folderSetupPayload{scripts: scripts, runner: runner})
			}
		}
	}
	counts := map[string]int{}
	for _, item := range scan.Items {
		counts[item.Kind]++
	}
	parts := []string{}
	label := func(kind, one, many string) {
		if n := counts[kind]; n == 1 {
			parts = append(parts, "1 "+one)
		} else if n > 1 {
			parts = append(parts, fmt.Sprintf("%d %s", n, many))
		}
	}
	if counts["rules"] > 0 {
		parts = append(parts, "rules")
	}
	label("agent", "agent", "agents")
	counts["command"] += counts["prompt"]
	counts["command"] += counts["skill"]
	label("command", "command or skill", "commands and skills")
	label("mcp", "MCP server", "MCP servers")
	if counts["env"] > 0 {
		parts = append(parts, ".env")
	}
	label("schedule", "schedule", "schedules")
	if counts["memory"] > 0 {
		parts = append(parts, "memory")
	}
	if counts["scripts"] > 0 {
		parts = append(parts, "scripts")
	}
	scan.Summary = strings.Join(parts, ", ")
	return scan, payloads
}

// handleFolderSetup: GET scans (folder= before the project exists, or project_id); POST imports chosen ids into a project.
func (api *StreamingAPI) handleFolderSetup(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	claims := GetUserFromContext(r.Context())
	if claims == nil || !localDesktopImportAllowed() || !IsLocalMode() || IsMultiUserMode() {
		log.Printf("[FOLDER_SETUP] event=refused reason=local_desktop_required signed_in=%t local=%t multi_user=%t os=%s", claims != nil, IsLocalMode(), IsMultiUserMode(), cliHostOS)
		externalError(w, 404, "not_found", "Bringing in a folder's setup works in the AgentWorks app on your Mac.")
		return
	}
	if r.Method == http.MethodGet {
		// A project on an SSH machine asks this Mac for its Claude desktop tasks, mapped to the project's folder there
		// (#7280). Only the person in the app: the answer carries the tasks' instructions.
		if machineFolder := strings.TrimSpace(r.URL.Query().Get("machine_folder")); machineFolder != "" {
			if claims.AccessToken != nil {
				log.Printf("[FOLDER_SETUP] event=refused reason=agent_token action=mac_schedules")
				externalError(w, 403, "forbidden", "Bringing in your Mac's Claude schedules is done in the AgentWorks app: Bring in this folder.")
				return
			}
			writeAgentProfileJSON(w, 200, map[string]any{"schedules": macSchedulesForMachine(machineFolder, strings.TrimSpace(r.URL.Query().Get("mac_folder")), r.URL.Query().Get("machine"))})
			return
		}
		folder := strings.TrimSpace(r.URL.Query().Get("folder"))
		from := strings.TrimSpace(r.URL.Query().Get("from"))
		if id := r.URL.Query().Get("project_id"); id != "" {
			_, files, ok := api.folderSetupProjectAccess(w, r, id, false)
			if !ok {
				return
			}
			folder = files
			if from != "" {
				if !otherFolderAllowed(w, claims, "FOLDER_SETUP", id, from, folderSetupOtherRefusal) {
					return
				}
				folder = from
			}
		} else if claims.AccessToken != nil || !filepath.IsAbs(folder) {
			externalError(w, 400, "bad_request", "Choose a folder on this machine, or a project you own.")
			return
		}
		if info, err := os.Stat(folder); err != nil || !info.IsDir() {
			externalError(w, 404, "not_found", "This folder is not on this machine any more.")
			return
		}
		scan, _ := api.scanFolderItems(folder, r.URL.Query().Get("project_id") != "")
		scan.Folder = folder
		scan.ClaudeAINote = api.claudeAISessionsNote(r.Context(), claims.UserID)
		if from != "" {
			scan = withoutFolderScripts(scan)
		}
		logOnChange("folder_setup_scan|"+folder, "[FOLDER_SETUP] event=scanned folder=%q items=%d native=%d summary=%q", filepath.Base(folder), len(scan.Items), len(scan.Native), scan.Summary)
		writeAgentProfileJSON(w, 200, scan)
		return
	}
	var in struct {
		ProjectID string   `json:"project_id"`
		IDs       []string `json:"ids"`
		// From: another folder on this Mac to bring setup in from, instead of the project's own (#6205).
		From string `json:"from"`
		// Schedules: Claude desktop tasks the person's Mac read and mapped to this machine's project folder (#7280).
		Schedules []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Cron    string `json:"cron"`
			Enabled bool   `json:"enabled"`
			Prompt  string `json:"prompt"`
		} `json:"schedules"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil || in.ProjectID == "" || len(in.IDs)+len(in.Schedules) == 0 || len(in.IDs) > 200 || len(in.Schedules) > 100 {
		externalError(w, 400, "bad_request", "Send project_id and the ids to bring in.")
		return
	}
	crew, files, ok := api.folderSetupProjectAccess(w, r, in.ProjectID, true)
	if !ok {
		return
	}
	folder, other := files, false
	if from := strings.TrimSpace(in.From); from != "" && filepath.Clean(from) != filepath.Clean(files) {
		if !otherFolderAllowed(w, claims, "FOLDER_SETUP", in.ProjectID, from, folderSetupOtherRefusal) {
			return
		}
		folder, other = from, true
		log.Printf("[FOLDER_SETUP] event=import_from_other project=%s folder=%q ids=%d", in.ProjectID, filepath.Base(from), len(in.IDs))
	}
	results := []folderSetupResult{}
	if len(in.IDs) > 0 {
		results = api.importFolderSetup(r, claims, in.ProjectID, crew, folder, other, in.IDs)
	}
	for _, task := range in.Schedules {
		if strings.TrimSpace(task.ID) == "" || strings.TrimSpace(task.Cron) == "" || strings.TrimSpace(task.Prompt) == "" {
			results = append(results, folderSetupResult{ID: "schedule:mac:" + task.ID, Kind: "schedule", Name: task.Name, Status: "failed", Message: "Missing its timetable or instructions."})
			log.Printf("[FOLDER_SETUP] event=schedule project=%s schedule=%q from=%q ok=false reason=%q", in.ProjectID, task.Name, "Claude desktop on your Mac", "incomplete")
			continue
		}
		schedule := folderSchedule{ID: task.ID, ScheduleID: "claude-" + setupSlug(task.ID), From: "Claude desktop on your Mac", Name: firstNonEmptyTrimmed(task.Name, task.ID), Cron: strings.TrimSpace(task.Cron), Enabled: task.Enabled, Prompt: strings.TrimSpace(task.Prompt)}
		err := api.importProjectSchedule(r.Context(), claims, in.ProjectID, schedule)
		out := folderSetupResult{ID: "schedule:mac:" + task.ID, Kind: "schedule", Name: schedule.Name, Status: "added"}
		if err != nil {
			out.Status, out.Message = "failed", err.Error()
		}
		results = append(results, out)
	}
	writeAgentProfileJSON(w, 200, map[string]any{"results": results})
}

// folderSetupProjectAccess: the same owner and token checks as local project recognition, for any project on this
// Mac. A project made in a new AgentWorks folder has no existing local folder, but its own folder still holds its
// files, and setup from another folder must work for it too (#6216).
func (api *StreamingAPI) folderSetupProjectAccess(w http.ResponseWriter, r *http.Request, id string, write bool) (crewProjectBinding, string, bool) {
	claims := GetUserFromContext(r.Context())
	if token := claims.AccessToken; token != nil {
		scope := "crews:read"
		if write {
			scope = "crews:write"
		}
		if !token.Allows(scope) || !token.AllowsCrew(id) || token.FileGuard != nil {
			log.Printf("[FOLDER_SETUP] event=refused project=%s reason=token_scope", id)
			externalError(w, 403, "insufficient_scope", "Use a connection with full access to this own project.")
			return crewProjectBinding{}, "", false
		}
	}
	crew, _, _, ok := api.externalCrewResolve(r.Context(), claims, id)
	if !ok || crew.OwnerID != claims.UserID {
		log.Printf("[FOLDER_SETUP] event=refused project=%s reason=not_own_project", id)
		externalError(w, 404, "not_found", "Choose a project you own on this computer.")
		return crewProjectBinding{}, "", false
	}
	if write {
		if status, msg := externalCrewAuthorGate(claims); status != 0 {
			log.Printf("[FOLDER_SETUP] event=refused project=%s reason=author_gate", id)
			externalError(w, status, "forbidden", msg)
			return crewProjectBinding{}, "", false
		}
	}
	if roots, bound, err := localCrewRoots(crew.Binding.WorkspacePath); err == nil && bound {
		return crew, roots.Files, true
	}
	files := filepath.Join(fsutil.WorkspaceDocsRoot(), filepath.FromSlash(crewFilesPath(crew.Binding.WorkspacePath)))
	if info, err := os.Stat(files); err != nil || !info.IsDir() {
		log.Printf("[FOLDER_SETUP] event=refused project=%s reason=no_project_folder", id)
		externalError(w, 404, "not_found", "This project's folder is not on this Mac.")
		return crewProjectBinding{}, "", false
	}
	return crew, files, true
}

// otherFolderAllowed: bringing setup or chats in from a folder other than the project's is the person's own pick in
// the Mac app (#6205, #6258). An agent's token can't name one: it could pull another folder's keys or private chats
// into a project whose sandbox doesn't reach that folder. area names the log tag; refusal says where to do it instead.
func otherFolderAllowed(w http.ResponseWriter, claims *UserClaims, area, projectID, from, refusal string) bool {
	reason := ""
	if claims == nil || claims.AccessToken != nil {
		reason = "agent_token"
	} else if !filepath.IsAbs(from) {
		reason = "not_absolute"
	} else if info, err := os.Stat(from); err != nil || !info.IsDir() {
		reason = "not_a_folder"
	}
	if reason == "" {
		return true
	}
	log.Printf("[%s] event=refused project=%s reason=%s", area, projectID, reason)
	if reason == "agent_token" {
		externalError(w, 403, "forbidden", refusal)
	} else {
		externalError(w, 404, "not_found", "This folder is not on this machine any more.")
	}
	return false
}

const folderSetupOtherRefusal = "Bringing in setup from another folder is done in the AgentWorks app: Bring in this folder's setup, then Use another folder."

// withoutFolderScripts drops package.json scripts: they run in their own folder, not in this project.
func withoutFolderScripts(scan folderSetupScan) folderSetupScan {
	items := make([]folderSetupItem, 0, len(scan.Items))
	for _, item := range scan.Items {
		if item.Kind != "scripts" {
			items = append(items, item)
		}
	}
	scan.Items = items
	return scan
}

func (api *StreamingAPI) importFolderSetup(r *http.Request, claims *UserClaims, projectID string, crew crewProjectBinding, folder string, other bool, ids []string) []folderSetupResult {
	ctx := r.Context()
	workspace := crew.Binding.WorkspacePath
	scan, payloads := api.scanFolderSetup(folder)
	if other {
		scan = withoutFolderScripts(scan)
	}
	byID := map[string]folderSetupItem{}
	for _, item := range scan.Items {
		byID[item.ID] = item
	}
	results := []folderSetupResult{}
	result := func(item folderSetupItem, err error) {
		out := folderSetupResult{ID: item.ID, Kind: item.Kind, Name: item.Name, Status: "added"}
		if err != nil {
			out.Status, out.Message = "failed", err.Error()
		}
		results = append(results, out)
	}
	stamp := time.Now().Format("2006-01-02")
	var rules strings.Builder
	rulesItems := []folderSetupItem{}
	var chats []codeChat
	for _, id := range ids {
		item, found := byID[id]
		if !found {
			results = append(results, folderSetupResult{ID: id, Status: "failed", Message: "Not in this folder any more. Scan again."})
			continue
		}
		payload := payloads[id]
		switch item.Kind {
		case "rules":
			rules.WriteString("### " + item.Name + "\n\n" + payload.text + "\n\n")
			rulesItems = append(rulesItems, item)
		case "agent":
			result(item, api.importSetupAgent(r, claims, projectID, crew, &chats, item.Name, payload))
		case "command", "prompt":
			name := setupSlug(strings.TrimPrefix(item.Name, "/"))
			if name == "" {
				result(item, fmt.Errorf("this name cannot be a skill name"))
				continue
			}
			doc := "---\nname: " + name + "\ndescription: " + strings.ReplaceAll(firstNonEmptyTrimmed(payload.description, "Imported from "+item.Source), "\n", " ") + "\n---\n\n" + payload.text + "\n"
			result(item, skills.InstallSkillFilesIn(getWorkspaceAPIURL(), workspace, name, map[string][]byte{skills.SkillFileName: []byte(doc)}))
		case "skill":
			name := setupSlug(item.Name)
			if name == "" {
				result(item, fmt.Errorf("this name cannot be a skill name"))
				continue
			}
			result(item, skills.InstallSkillFilesIn(getWorkspaceAPIURL(), workspace, name, payload.files))
		case "mcp":
			done := api.importLocalMCP(ctx, claims.UserID, workspace, payload.mcp)
			out := folderSetupResult{ID: item.ID, Kind: item.Kind, Name: item.Name, Status: done.Status, Message: done.Message}
			if done.Status == "needs_sign_in" {
				out.Status = "needs_key"
			}
			results = append(results, out)
		case "env":
			rows, status, message := api.importProjectSecrets(r, "crew", projectID, payload.values, false, false)
			var err error
			if status != 0 && status != http.StatusOK {
				err = fmt.Errorf("%s", message)
			}
			out := folderSetupResult{ID: item.ID, Kind: item.Kind, Name: item.Name, Status: "added"}
			if err != nil {
				out.Status, out.Message = "failed", err.Error()
			} else {
				out.Message = fmt.Sprintf("%d keys saved by name", len(rows))
			}
			results = append(results, out)
		case "schedule":
			result(item, api.importProjectSchedule(ctx, claims, projectID, payload.schedule))
		case "memory":
			result(item, appendWorkspaceSection(ctx, workspace+"/MEMORY.md", "## "+stamp+" — Brought in from Claude Code memory\n\n"+payload.text))
		case "scripts":
			var firstErr error
			for _, script := range payload.scripts {
				name := "run-" + setupSlug(script)
				run := payload.runner + " " + script
				content := "---\nname: " + name + "\ndescription: Run `" + run + "` in the project folder\n---\n\nRun `" + run + "` in the project folder and report the result.\n"
				if _, err := commands.CreateCommandAt(getWorkspaceAPIURL(), path.Join(workspace, commands.CustomCommandsSubPath), name, content); err != nil && firstErr == nil && !strings.Contains(err.Error(), "exists") {
					firstErr = err
				}
			}
			result(item, firstErr)
		}
	}
	if len(rulesItems) > 0 {
		err := appendWorkspaceSection(ctx, workspace+"/PROJECT_INSTRUCTIONS.md", "## Rules brought in from Cursor ("+stamp+")\n\n"+strings.TrimSpace(rules.String()))
		for _, item := range rulesItems {
			result(item, err)
		}
	}
	counts := map[string][2]int{}
	for _, row := range results {
		c := counts[row.Kind]
		if row.Status == "failed" {
			c[1]++
		} else {
			c[0]++
		}
		counts[row.Kind] = c
	}
	for kind, c := range counts {
		log.Printf("[FOLDER_SETUP] event=imported project=%s kind=%s added=%d failed=%d", projectID, kind, c[0], c[1])
	}
	for _, row := range results {
		if row.Status == "failed" {
			log.Printf("[FOLDER_SETUP] event=import_failed project=%s kind=%s item=%q reason=%q", projectID, row.Kind, row.Name, row.Message)
		}
	}
	return results
}

// importSetupAgent opens one project agent (or reuses one with that name) and saves its purpose and instructions.
func (api *StreamingAPI) importSetupAgent(r *http.Request, claims *UserClaims, projectID string, crew crewProjectBinding, chats *[]codeChat, rawName string, payload folderSetupPayload) error {
	ctx := r.Context()
	name, err := normalizeChatHistoryTitle(rawName)
	if err != nil || name == "" {
		return fmt.Errorf("this agent needs a short name")
	}
	if *chats == nil {
		if *chats, err = api.externalCodeRunChats(ctx, claims.UserID, projectID, crew.Binding, crewProfileID); err != nil {
			return err
		}
	}
	chat := findCodeChat(*chats, name)
	if chat == nil {
		for i := range *chats {
			if strings.EqualFold((*chats)[i].Name, name) {
				chat = &(*chats)[i]
			}
		}
	}
	if chat == nil {
		id, status, message := api.externalCodeRunOpenTab(r, claims, crew.Binding, projectID, *chats, name, crewProfileID)
		if id == "" {
			return fmt.Errorf("%s (%d)", message, status)
		}
		if *chats, err = api.externalCodeRunChats(ctx, claims.UserID, projectID, crew.Binding, crewProfileID); err != nil {
			return err
		}
		if chat = findCodeChat(*chats, id); chat == nil {
			return fmt.Errorf("the agent was opened but could not be found")
		}
		crewServerRegisterNewAgent(ctx, projectID, claims.UserID, chat.Key, chat.Name)
	}
	store := defaultProductConversationRegistryStore()
	actor := "folder setup import"
	if purpose := strings.TrimSpace(payload.description); purpose != "" {
		if _, err := store.setAgentIdentity(ctx, claims.UserID, crewProfileID, chat.Key, nil, &purpose, actor); err != nil {
			return err
		}
	}
	if text := strings.TrimSpace(payload.text); text != "" {
		if _, err := store.setAgentInstructions(ctx, claims.UserID, crewProfileID, chat.Key, text, actor); err != nil {
			return err
		}
	}
	log.Printf("[FOLDER_SETUP] event=agent project=%s tab=%s name=%q", projectID, chat.Key, chat.Name)
	return nil
}

// appendWorkspaceSection adds a section at the end of a project file, keeping what is there.
func appendWorkspaceSection(ctx context.Context, file, section string) error {
	current, _, err := readFileFromWorkspace(ctx, file)
	if err != nil {
		return err
	}
	if current = strings.TrimRight(current, "\n"); current != "" {
		current += "\n\n"
	}
	return writeRawFileToWorkspace(ctx, file, current+strings.TrimSpace(section)+"\n")
}

// folderSetupAction is the chat tool's setup_scan / setup_import, through the same handler and checks as the screen.
func folderSetupAction(api *StreamingAPI, w http.ResponseWriter, r *http.Request, args map[string]any) {
	project := externalArg(args, "crew_id")
	if externalArg(args, "action") == "setup_scan" {
		request := r.Clone(r.Context())
		request.Method = http.MethodGet
		u := *r.URL
		u.RawQuery = "project_id=" + url.QueryEscape(project)
		request.URL = &u
		api.handleFolderSetup(w, request)
		return
	}
	ids := []string{}
	if list, ok := args["setup_ids"].([]any); ok {
		for _, id := range list {
			if text, ok := id.(string); ok {
				ids = append(ids, text)
			}
		}
	}
	body, _ := json.Marshal(map[string]any{"project_id": project, "ids": ids})
	request := r.Clone(r.Context())
	request.Method = http.MethodPost
	request.Body = io.NopCloser(bytes.NewReader(body))
	request.ContentLength = int64(len(body))
	api.handleFolderSetup(w, request)
}

// importProjectSchedule makes a found schedule the project's own: the same timetable in this machine's local time, a
// new conversation each run like Claude's tasks, and a stable ID so bringing it in twice says so.
func (api *StreamingAPI) importProjectSchedule(ctx context.Context, claims *UserClaims, projectID string, task folderSchedule) error {
	_, err := api.projectActions.CreateProjectSchedule(ctx, claims.UserID, crewProfileID, projectID, productschedule.Schedule{
		ID: task.ScheduleID, Name: task.Name, Description: "Brought in from " + task.From, Enabled: task.Enabled,
		CronExpression: task.Cron, Messages: []string{task.Prompt}, Isolated: true, New: true,
	})
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "duplicate") {
		err = fmt.Errorf("already brought in")
	}
	reason := ""
	if err != nil {
		reason = err.Error()
	}
	log.Printf("[FOLDER_SETUP] event=schedule project=%s schedule=%q from=%q cron=%q enabled=%t ok=%t reason=%q", projectID, task.Name, task.From, task.Cron, task.Enabled, err == nil, reason)
	return err
}
