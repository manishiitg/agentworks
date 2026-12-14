package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// Continue online, "also used" (owner, 14 Dec, #8089): besides the fixed carry (#8025: GitHub login, SSH keys, the
// project's Vault keys and apps), the chat used things only it knows about: a .env file, a CLI login in the home folder
// (~/.aws, ~/.npmrc, ~/.docker/config.json, ~/.kube/config, gcloud), a token exported in the shell. Code lists what the
// chat's own tool calls show; the chat's agent adds what else it used (continue_online_propose also_used). The card
// lists them all ticked; only the person unticks what stays and clicks Move once (the agent only adds). Nothing found:
// no list, no question.
// Names and sources only leave this file: values are read at the move, go to the online project's Vault through the
// same set_secret call as #8025, and every online turn puts them back.

const (
	onlineCarriedFilePrefix = "CARRIED_FILE_"
	onlineCarriedFileLimit  = 48 << 10 // the Vault takes 64 KB a value; the JSON wrapper needs room
	onlineCarriedDirFiles   = 8
	onlineKeysFilesDir      = ".agentworks/keys/files"
)

// continueOnlineAlso is one row of "Your agent also used these here".
type continueOnlineAlso struct {
	ID      string   `json:"id"`
	Label   string   `json:"label"`
	Source  string   `json:"source"`
	Kind    string   `json:"kind"`            // env (a .env file), file (a login file in the home folder) or shell
	Names   []string `json:"names,omitempty"` // env: the file's key names; shell: the variable
	By      string   `json:"by,omitempty"`    // agent, when the chat's agent listed it
	Why     string   `json:"why,omitempty"`
	Dropped bool     `json:"dropped,omitempty"`
	Problem string   `json:"problem,omitempty"`
	path    string   // env and file: the file on this Mac
	to      string   // env: where it goes in the online agent's folder; file: its path under the home folder
}

// carriedFile is a CARRIED_FILE_ secret's value: the file and where it goes. Home is under the online agent's home
// folder; Work is in its working folder (a .env next to the code).
type carriedFile struct {
	Home    string `json:"home,omitempty"`
	Work    string `json:"work,omitempty"`
	Content string `json:"content"`
}

// Known CLI logins: a command the chat ran, and the home files behind it, each with the name the card shows (#8089).
// This table is the one place those names live.
type onlineLoginFile struct{ path, label string }

var onlineCLILogins = []struct {
	command *regexp.Regexp
	files   []onlineLoginFile
}{
	{regexp.MustCompile(`(?:^|[\s;&|(])aws\s`), []onlineLoginFile{{".aws/credentials", "AWS login"}, {".aws/config", "AWS settings"}}},
	{regexp.MustCompile(`(?:^|[\s;&|(])(?:npm|npx|yarn|pnpm)\s`), []onlineLoginFile{{".npmrc", "npm login"}}},
	{regexp.MustCompile(`(?:^|[\s;&|(])docker\s`), []onlineLoginFile{{".docker/config.json", "Docker login"}}},
	{regexp.MustCompile(`(?:^|[\s;&|(])(?:kubectl|helm|k9s)\s`), []onlineLoginFile{{".kube/config", "Kubernetes access"}}},
	{regexp.MustCompile(`(?:^|[\s;&|(])(?:gcloud|gsutil|bq)\s`), []onlineLoginFile{{".config/gcloud/application_default_credentials.json", "Google Cloud login"}}},
	{regexp.MustCompile(`(?:^|[\s;&|(])(?:twine|pip|uv)\s`), []onlineLoginFile{{".pypirc", "Python package login"}}},
}

var envKeyLine = regexp.MustCompile(`^\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*=`)
var shellSource = regexp.MustCompile(`^(?:shell:|\$)\s*([A-Za-z_][A-Za-z0-9_]{0,127})$`)

// envFileKeys is a .env file's key names (never values).
func envFileKeys(text string) []string {
	out, seen := []string{}, map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		if m := envKeyLine.FindStringSubmatch(line); m != nil && !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	return out
}

func isEnvFileName(base string) bool {
	if !strings.HasPrefix(base, ".env") {
		return false
	}
	for _, sample := range []string{"example", "sample", "template", "dist"} {
		if strings.Contains(strings.ToLower(base), sample) {
			return false
		}
	}
	return true
}

func carriedFileSecretName(to string) string {
	name := strings.Trim(onlineKeyNameUnsafe.ReplaceAllString(strings.ToUpper(to), "_"), "_")
	if len(name) > 100 {
		name = name[len(name)-100:]
	}
	return onlineCarriedFilePrefix + strings.TrimLeft(name, "_")
}

// readCarriedFile reads one file for the move; why is the reason it can't go.
func readCarriedFile(path string) (string, string) {
	info, err := os.Stat(path)
	switch {
	case err != nil || !info.Mode().IsRegular():
		return "", "not a file on this Mac"
	case info.Size() == 0:
		return "", "empty"
	case info.Size() > onlineCarriedFileLimit:
		return "", "larger than 48 KB"
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "can't be read"
	}
	return string(data), ""
}

// alsoFor makes a row for one source: a .env file, a home file or folder, or shell:NAME / $NAME. why is why it can't
// be listed (the agent is told; nothing reaches the card).
func (plan *continueOnlinePlan) alsoFor(source string, roots crewroot.Roots) ([]continueOnlineAlso, string) {
	source = strings.TrimSpace(source)
	if m := shellSource.FindStringSubmatch(source); m != nil {
		return []continueOnlineAlso{{Label: "Exported variable", Source: "$" + m[1], Kind: "shell", Names: []string{m[1]}}}, ""
	}
	home, _ := os.UserHomeDir()
	path := source
	if strings.HasPrefix(path, "~/") && home != "" {
		path = filepath.Join(home, path[2:])
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(roots.Files, path)
	}
	path = filepath.Clean(path)
	info, err := os.Stat(path)
	if err != nil {
		return nil, "not on this Mac"
	}
	if isEnvFileName(filepath.Base(path)) && info.Mode().IsRegular() {
		row := continueOnlineAlso{Label: ".env file", Source: continueOnlineShow(path, roots), Kind: "env", path: path, to: plan.envTarget(path, roots)}
		if text, why := readCarriedFile(path); why != "" {
			row.Problem = why
		} else {
			row.Names = envFileKeys(text)
		}
		return []continueOnlineAlso{row}, ""
	}
	if home == "" || !strings.HasPrefix(path, home+"/") {
		return nil, "only .env files and logins in your home folder move this way; copy other files with action add"
	}
	rel := filepath.ToSlash(strings.TrimPrefix(path, home+"/"))
	if rel == ".ssh" || strings.HasPrefix(rel, ".ssh/") || strings.HasPrefix(rel, ".config/gh") {
		return nil, "already moves with the chat (SSH keys and GitHub login)"
	}
	files := []string{path}
	if info.IsDir() {
		files = nil
		entries, _ := os.ReadDir(path)
		for _, entry := range entries {
			if entry.Type().IsRegular() && len(files) < onlineCarriedDirFiles {
				files = append(files, filepath.Join(path, entry.Name()))
			}
		}
		if len(files) == 0 {
			return nil, "an empty folder"
		}
	}
	out := []continueOnlineAlso{}
	for _, file := range files {
		row := continueOnlineAlso{Label: homeLoginLabel(file, home), Source: continueOnlineShow(file, roots), Kind: "file", path: file, to: filepath.ToSlash(strings.TrimPrefix(file, home+"/"))}
		if _, why := readCarriedFile(file); why != "" {
			row.Problem = why
		}
		out = append(out, row)
	}
	return out, ""
}

func homeLoginLabel(path, home string) string {
	rel := filepath.ToSlash(strings.TrimPrefix(path, home+"/"))
	for _, login := range onlineCLILogins {
		for _, file := range login.files {
			if file.path == rel {
				return file.label
			}
		}
	}
	return "Login file"
}

// envTarget is where a .env goes online: next to the same code (code/<repo>/...), else under from-mac/ like the
// chat's other files.
func (plan *continueOnlinePlan) envTarget(path string, roots crewroot.Roots) string {
	for _, repo := range plan.Repos {
		if rel, err := filepath.Rel(repo.Root, path); err == nil && !strings.HasPrefix(rel, "..") {
			return repo.Checkout + "/" + filepath.ToSlash(rel)
		}
	}
	if top := continueOnlineGit(filepath.Dir(path), "rev-parse", "--show-toplevel"); top != "" {
		if rel, err := filepath.Rel(top, path); err == nil && !strings.HasPrefix(rel, "..") {
			return "code/" + filepath.Base(top) + "/" + filepath.ToSlash(rel)
		}
	}
	if rel, err := filepath.Rel(roots.Files, path); err == nil && !strings.HasPrefix(rel, "..") {
		return "from-mac/" + filepath.ToSlash(rel)
	}
	return "from-mac/" + filepath.Base(path)
}

// continueOnlineFindAlso is code's part: .env files the chat's tools touched or that sit at the top of a repository it
// worked in, and the CLI logins of commands it ran.
func continueOnlineFindAlso(plan *continueOnlinePlan, roots crewroot.Roots) {
	sources := []string{}
	home, _ := os.UserHomeDir()
	for _, message := range plan.history {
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
			var args map[string]any
			if json.Unmarshal([]byte(call.FunctionCall.Arguments), &args) != nil {
				continue
			}
			for _, key := range []string{"file_path", "path"} {
				if value, ok := args[key].(string); ok && isEnvFileName(filepath.Base(value)) {
					sources = append(sources, value)
				}
			}
			command, _ := args["command"].(string)
			if command == "" || home == "" {
				continue
			}
			for _, login := range onlineCLILogins {
				if !login.command.MatchString(" " + command) {
					continue
				}
				for _, file := range login.files {
					if info, err := os.Stat(filepath.Join(home, file.path)); err == nil && info.Mode().IsRegular() {
						sources = append(sources, "~/"+file.path)
					}
				}
			}
		}
	}
	for _, repo := range plan.Repos {
		for _, name := range []string{".env", ".env.local"} {
			if info, err := os.Stat(filepath.Join(repo.Root, name)); err == nil && info.Mode().IsRegular() {
				sources = append(sources, filepath.Join(repo.Root, name))
			}
		}
	}
	for _, source := range sources {
		rows, _ := plan.alsoFor(source, roots)
		for _, row := range rows {
			plan.addAlso(row)
		}
	}
}

// addAlso adds a row once (by source) and gives it its ID. A .env listed here no longer shows as "stays here".
func (plan *continueOnlinePlan) addAlso(row continueOnlineAlso) bool {
	for _, have := range plan.Also {
		if have.Source == row.Source {
			return false
		}
	}
	row.ID = fmt.Sprintf("a%d", len(plan.Also)+1)
	if row.Problem != "" {
		row.Dropped = true
	}
	plan.Also = append(plan.Also, row)
	if row.Kind == "env" {
		kept := plan.Skipped[:0]
		for _, line := range plan.Skipped {
			if !strings.HasPrefix(line, row.Source+" (") {
				kept = append(kept, line)
			}
		}
		plan.Skipped = kept
	}
	return true
}

// addAgentAlso is the agent's also_used: each entry {source, why}. It returns the problems to tell the agent.
func (plan *continueOnlinePlan) addAgentAlso(entries []any, roots crewroot.Roots) []string {
	problems := []string{}
	for _, raw := range entries {
		entry, _ := raw.(map[string]any)
		source, why := strings.TrimSpace(stringValue(entry["source"])), strings.TrimSpace(stringValue(entry["why"]))
		if source == "" {
			problems = append(problems, "also_used: give source")
			continue
		}
		rows, problem := plan.alsoFor(source, roots)
		if problem != "" {
			problems = append(problems, source+": "+problem)
			continue
		}
		for _, row := range rows {
			row.By, row.Why = "agent", why
			if !plan.addAlso(row) {
				for i := range plan.Also {
					if plan.Also[i].Source == row.Source && plan.Also[i].Why == "" {
						plan.Also[i].Why = why
					}
				}
			}
		}
	}
	return problems
}

// activeAlso is the rows that go.
func (plan *continueOnlinePlan) activeAlso() []continueOnlineAlso {
	out := []continueOnlineAlso{}
	for _, row := range plan.Also {
		if !row.Dropped && row.Problem == "" {
			out = append(out, row)
		}
	}
	return out
}

func logAlsoFound(plan *continueOnlinePlan, userID string) {
	if len(plan.Also) == 0 {
		return
	}
	byAgent, kinds, names := 0, map[string]int{}, []string{}
	for _, row := range plan.Also {
		if row.By == "agent" {
			byAgent++
		}
		kinds[row.Kind]++
		name := row.Source
		if row.Problem != "" {
			name += "(" + row.Problem + ")"
		}
		names = append(names, name)
	}
	log.Printf("[ONLINE_KEYS] event=agent_found project=%s maker=%s count=%d by_agent=%d by_code=%d env=%d file=%d shell=%d sources=%q",
		plan.macProject, logUsernameForUserID(userID), len(plan.Also), byAgent, len(plan.Also)-byAgent, kinds["env"], kinds["file"], kinds["shell"], strings.Join(names, ","))
}

// alsoKeyItems reads the chosen rows' values for the move: a file goes as one CARRIED_FILE_ secret (its content and
// where it goes), an exported variable under its own name. Problems are the sources that could not be read.
func alsoKeyItems(ctx context.Context, plan *continueOnlinePlan, userID string) ([]onlineKeyItem, []string) {
	chosen, skipped := []string{}, []string{}
	for _, row := range plan.Also {
		if row.Dropped || row.Problem != "" {
			skipped = append(skipped, row.Source)
		} else {
			chosen = append(chosen, row.Source)
		}
	}
	if len(plan.Also) > 0 {
		log.Printf("[ONLINE_KEYS] event=chosen project=%s online_project=%s maker=%s chosen=%d skipped=%d chosen_sources=%q skipped_sources=%q",
			plan.macProject, plan.ProjectID, logUsernameForUserID(userID), len(chosen), len(skipped), strings.Join(chosen, ","), strings.Join(skipped, ","))
	}
	items, problems := []onlineKeyItem{}, []string{}
	for _, row := range plan.activeAlso() {
		switch row.Kind {
		case "shell":
			value := shellVariable(ctx, row.Names[0])
			if value == "" {
				problems = append(problems, row.Source+" (not set in your shell)")
				continue
			}
			items = append(items, onlineKeyItem{kind: "shell", name: row.Names[0], value: value})
		case "env", "file":
			text, why := readCarriedFile(row.path)
			if why != "" {
				problems = append(problems, row.Source+" ("+why+")")
				continue
			}
			file := carriedFile{Content: text}
			if row.Kind == "env" {
				file.Work = row.to
			} else {
				file.Home = row.to
			}
			data, _ := json.Marshal(file)
			items = append(items, onlineKeyItem{kind: row.Kind, name: carriedFileSecretName(row.to), value: string(data)})
		}
	}
	return items, problems
}

// shellVariable reads one exported variable as the person's login shell sets it (the app itself may not have it).
// The value stays in memory for the Vault call.
func shellVariable(ctx context.Context, name string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	shell := firstNonEmptyTrimmed(os.Getenv("SHELL"), "/bin/zsh")
	callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(callCtx, shell, "-ilc", `printf '\036%s\036' "${`+name+`}"`)
	cmd.Stdin = nil
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return ""
	}
	text := string(out)
	start, end := strings.Index(text, "\x1e"), strings.LastIndex(text, "\x1e")
	if start < 0 || end <= start {
		return ""
	}
	return text[start+1 : end]
}

// alsoFirstMessageLines tells the online agent where the moved items are.
func alsoFirstMessageLines(plan *continueOnlinePlan) []string {
	lines := []string{}
	for _, row := range plan.activeAlso() {
		switch row.Kind {
		case "env":
			lines = append(lines, fmt.Sprintf("%s: linked at %s at every turn once that folder exists (the file is ~/%s/%s; link it yourself right after a checkout)", row.Source, row.to, onlineKeysFilesDir, row.to))
		case "file":
			lines = append(lines, fmt.Sprintf("%s: restored at ~/%s", row.Source, row.to))
		case "shell":
			lines = append(lines, fmt.Sprintf("%s: in this project's Vault as $SECRET_%s", row.Source, row.Names[0]))
		}
	}
	return lines
}

// restoreCarriedFiles puts the CARRIED_FILE_ secrets back for a turn: a home file where it was (only when missing, so
// a change made online stays), a .env under ~/.agentworks/keys/files and linked into the working folder once the
// folder it belongs in exists (a clone into a folder holding only the .env would fail).
func restoreCarriedFiles(home, workDir string, secrets []resolvedSecret, write func(rel, value string, perm os.FileMode) bool, mode os.FileMode) (restored, failed int) {
	names := []string{}
	files := map[string]carriedFile{}
	for _, secret := range secrets {
		if !strings.HasPrefix(secret.Name, onlineCarriedFilePrefix) {
			continue
		}
		var file carriedFile
		if json.Unmarshal([]byte(secret.Value), &file) != nil {
			failed++
			continue
		}
		files[secret.Name] = file
		names = append(names, secret.Name)
	}
	sort.Strings(names)
	inside := func(root, rel string) (string, bool) {
		rel = filepath.Clean(filepath.FromSlash(rel))
		if rel == "." || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", false
		}
		return filepath.Join(root, rel), true
	}
	for _, name := range names {
		file := files[name]
		switch {
		case file.Home != "":
			path, ok := inside(home, file.Home)
			if !ok {
				failed++
				continue
			}
			if _, err := os.Lstat(path); err == nil {
				restored++ // already there: a change made online stays
				continue
			}
			if os.MkdirAll(filepath.Dir(path), 0o2770) != nil || !write(strings.TrimPrefix(path, home+"/"), file.Content, mode) {
				failed++
				continue
			}
			restored++
		case file.Work != "":
			keep, ok := inside(filepath.Join(home, onlineKeysFilesDir), file.Work)
			if !ok {
				failed++
				continue
			}
			if os.MkdirAll(filepath.Dir(keep), 0o2770) != nil || !write(strings.TrimPrefix(keep, home+"/"), file.Content, mode) {
				failed++
				continue
			}
			restored++
			if workDir == "" {
				continue
			}
			if place, ok := inside(workDir, file.Work); ok {
				if info, err := os.Stat(filepath.Dir(place)); err == nil && info.IsDir() {
					if _, err := os.Lstat(place); os.IsNotExist(err) {
						_ = os.Symlink(keep, place)
					}
				}
			}
		default:
			failed++
		}
	}
	return restored, failed
}

// mergeOnlineKeyItems adds the chosen rows to the fixed carry; a name is sent once and the fixed carry wins.
func mergeOnlineKeyItems(fixed, also []onlineKeyItem) []onlineKeyItem {
	seen := map[string]bool{}
	for _, item := range fixed {
		seen[item.name] = true
	}
	for _, item := range also {
		if item.name == "" || item.value == "" || seen[item.name] || !vaultSecretUserName.MatchString(item.name) {
			continue
		}
		seen[item.name] = true
		fixed = append(fixed, item)
	}
	return fixed
}
