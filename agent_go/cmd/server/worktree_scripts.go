package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspaceref"
	unifiedevents "github.com/manishiitg/mcpagent/events"
	"github.com/manishiitg/multi-llm-provider-go/pkg/codingtimeout"
)

// Repo setup commands for an agent's own copy (owner, 29 Nov, GitHub #4749; T3 Code's approved worktree scripts).
// A repository lists, in .agentworks/worktree.json on its main branch, the commands that set up a new copy (git
// worktree), named actions (run the app, run the checks) and the commands that remove it. The agent makes its own
// worktree and calls the worktree tool; the app runs the commands only after the person approved their exact text on
// this computer, and asks again when the text changes. Only projects that work in a folder on this computer have the
// tool: the commands run as the person, outside the agent's sandbox, like their own terminal.

const worktreeConfigFile = ".agentworks/worktree.json"

// worktreeWaitInTool is how long a tool call waits for commands before returning "still running": under Cursor's
// 60-second cut-off for a tool call, so every coding app gets the same answer.
const worktreeWaitInTool = 45 * time.Second

const (
	worktreeApprove  = "Approve and continue"
	worktreeSkip     = "Start without setup"
	worktreeCancel   = "Cancel"
	worktreeQuestion = "worktree_setup"
)

type worktreeAction struct {
	Command    string `json:"command"`
	Background bool   `json:"background,omitempty"`
}

func (a *worktreeAction) UnmarshalJSON(raw []byte) error {
	var command string
	if json.Unmarshal(raw, &command) == nil {
		a.Command = command
		return nil
	}
	type plain worktreeAction
	var p plain
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	*a = worktreeAction(p)
	return nil
}

type worktreeConfig struct {
	Setup    []string                  `json:"setup"`
	Actions  map[string]worktreeAction `json:"actions"`
	Teardown []string                  `json:"teardown"`
}

func parseWorktreeConfig(raw []byte) (worktreeConfig, error) {
	var c worktreeConfig
	if err := json.Unmarshal(raw, &c); err != nil {
		return c, fmt.Errorf("%s is not valid JSON: %v", worktreeConfigFile, err)
	}
	clean := func(list []string) []string {
		var out []string
		for _, command := range list {
			if command = strings.TrimSpace(command); command != "" {
				out = append(out, command)
			}
		}
		return out
	}
	c.Setup, c.Teardown = clean(c.Setup), clean(c.Teardown)
	for name, action := range c.Actions {
		action.Command = strings.TrimSpace(action.Command)
		if strings.TrimSpace(name) == "" || action.Command == "" {
			delete(c.Actions, name)
			continue
		}
		c.Actions[name] = action
	}
	if len(c.Setup)+len(c.Actions)+len(c.Teardown) == 0 {
		return c, fmt.Errorf("%s lists no commands", worktreeConfigFile)
	}
	return c, nil
}

// text is exactly what the person approves, and what the approval's hash covers.
func (c worktreeConfig) text() string {
	var b strings.Builder
	section := func(title string, lines []string) {
		if len(lines) == 0 {
			return
		}
		b.WriteString(title + "\n")
		for _, line := range lines {
			b.WriteString("  " + line + "\n")
		}
	}
	section("Setup:", c.Setup)
	names := c.actionNames()
	var actions []string
	for _, name := range names {
		a := c.Actions[name]
		label := name
		if a.Background {
			label += " (keeps running)"
		}
		actions = append(actions, label+": "+a.Command)
	}
	section("Actions:", actions)
	section("Teardown:", c.Teardown)
	return strings.TrimRight(b.String(), "\n")
}

func (c worktreeConfig) actionNames() []string {
	names := make([]string, 0, len(c.Actions))
	for name := range c.Actions {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func worktreeConfigHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// worktreeTextDiff is a plain line diff for the "commands changed" card: removed lines first, then added ones.
func worktreeTextDiff(before, after string) string {
	old, now := map[string]bool{}, map[string]bool{}
	for _, line := range strings.Split(before, "\n") {
		old[line] = true
	}
	for _, line := range strings.Split(after, "\n") {
		now[line] = true
	}
	var out []string
	for _, line := range strings.Split(before, "\n") {
		if !now[line] {
			out = append(out, "- "+strings.TrimSpace(line))
		}
	}
	for _, line := range strings.Split(after, "\n") {
		if !old[line] {
			out = append(out, "+ "+strings.TrimSpace(line))
		}
	}
	return strings.Join(out, "\n")
}

// --- approvals: per person, per computer, per repository, for one exact text ---

type worktreeApproval struct {
	Hash       string `json:"hash"`
	Text       string `json:"text"`
	ApprovedAt string `json:"approved_at"`
}

var worktreeApprovalsMu sync.Mutex

func worktreeApprovalsPath(user string) string {
	return filepath.ToSlash(filepath.Join(workspaceref.PhysicalPath(user, "preferences"), "worktree-approvals.json"))
}

func worktreeApprovalKey(mainCheckout string) string {
	return desktopMachineID() + "|" + filepath.Clean(mainCheckout)
}

func loadWorktreeApprovals(ctx context.Context, user string) map[string]worktreeApproval {
	out := map[string]worktreeApproval{}
	raw, exists, err := readFileFromWorkspace(ctx, worktreeApprovalsPath(user))
	if err != nil || !exists {
		return out
	}
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

func worktreeApprovalFor(ctx context.Context, user, mainCheckout string) (worktreeApproval, bool) {
	a, ok := loadWorktreeApprovals(ctx, user)[worktreeApprovalKey(mainCheckout)]
	return a, ok
}

func saveWorktreeApproval(ctx context.Context, user, mainCheckout, text string) error {
	worktreeApprovalsMu.Lock()
	defer worktreeApprovalsMu.Unlock()
	all := loadWorktreeApprovals(ctx, user)
	if text == "" {
		delete(all, worktreeApprovalKey(mainCheckout)) // revoke
	} else {
		all[worktreeApprovalKey(mainCheckout)] = worktreeApproval{Hash: worktreeConfigHash(text), Text: text, ApprovedAt: time.Now().UTC().Format(time.RFC3339)}
	}
	raw, _ := json.Marshal(all)
	return writeRawFileToWorkspace(ctx, worktreeApprovalsPath(user), string(raw))
}

// --- the copy and its repository ---

type worktreeTarget struct {
	Worktree string // the checkout where commands run (linked worktree, or main checkout for actions)
	Main     string // the main checkout it belongs to
	IsMain   bool   // true when Worktree is the main checkout itself (setup/finish stay refused)
	Ref      string // the branch the commands were read from
	Config   worktreeConfig
	Text     string
	NoFile   bool
}

func worktreeGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s", strings.TrimSpace(errOut.String()+" "+err.Error()))
	}
	return strings.TrimSpace(out.String()), nil
}

// resolveWorktreeTarget checks that path is a git worktree of a repository inside the project folder and reads the
// repository's commands from its main branch, never from the copy's own branch.
func resolveWorktreeTarget(projectFolder, path string) (worktreeTarget, error) {
	return resolveWorktreeOrMainTarget(projectFolder, path, false)
}

// resolveWorktreeOrMainTarget resolves a linked worktree, or (when allowMain is true) the repository's main checkout
// for running approved actions, stopping them, or reading logs. Commands are always read from the main branch.
func resolveWorktreeOrMainTarget(projectFolder, path string, allowMain bool) (worktreeTarget, error) {
	var t worktreeTarget
	path = strings.TrimSpace(path)
	if path == "" || !filepath.IsAbs(path) {
		return t, errors.New("give worktree as the absolute path of your own copy (git worktree)")
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return t, fmt.Errorf("%s does not exist", path)
	}
	top, err := worktreeGit(real, "rev-parse", "--show-toplevel")
	if err != nil {
		return t, fmt.Errorf("%s is not a git checkout", path)
	}
	common, err := worktreeGit(top, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return t, fmt.Errorf("%s is not a git checkout", path)
	}
	main := filepath.Dir(common)
	if realMain, err := filepath.EvalSymlinks(main); err == nil {
		main = realMain
	}
	if realTop, err := filepath.EvalSymlinks(top); err == nil {
		top = realTop
	}
	isMain := filepath.Clean(main) == filepath.Clean(top)
	if isMain && !allowMain {
		return t, errors.New("this is the main checkout, not a copy: make your own with git worktree add first")
	}
	if _, ok := workspaceGitConfined(projectFolder, main); !ok {
		return t, errors.New("this copy's repository is not in this project's folder")
	}
	if !isMain {
		listed, err := worktreeGit(main, "worktree", "list", "--porcelain")
		if err != nil {
			return t, err
		}
		found := false
		for _, line := range strings.Split(listed, "\n") {
			if p, ok := strings.CutPrefix(line, "worktree "); ok {
				if rp, err := filepath.EvalSymlinks(p); err == nil && filepath.Clean(rp) == filepath.Clean(top) {
					found = true
				}
			}
		}
		if !found {
			return t, errors.New("git does not list this folder as a worktree of its repository")
		}
	}
	t.Worktree, t.Main, t.IsMain = top, main, isMain
	if err := t.readConfig(); err != nil {
		return t, err
	}
	return t, nil
}

// readConfig reads the repository's commands from its main branch into t (NoFile when it lists none).
func (t *worktreeTarget) readConfig() error {
	for _, ref := range worktreeMainRefs(t.Main) {
		raw, err := worktreeGit(t.Main, "show", ref+":"+worktreeConfigFile)
		if err != nil {
			continue
		}
		t.Ref = ref
		t.Config, err = parseWorktreeConfig([]byte(raw))
		if err != nil {
			return err
		}
		t.Text = t.Config.text()
		return nil
	}
	t.NoFile = true
	return nil
}

func worktreeMainRefs(main string) []string {
	var refs []string
	if head, err := worktreeGit(main, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil && head != "" {
		refs = append(refs, head)
	}
	return append(refs, "origin/main", "main", "origin/master", "master")
}

// --- running commands ---

type worktreeJob struct {
	ID         string
	Worktree   string
	Main       string
	IsMain     bool
	Name       string // "setup", "teardown" or an action's name
	Background bool
	Port       int
	Log        string
	Started    time.Time

	mu       sync.Mutex
	cmd      *exec.Cmd
	state    string // running, done, failed, stopped
	exitCode int
	done     chan struct{}
	stopped  bool
}

func worktreePortReady(port int) bool {
	if port <= 0 {
		return false
	}
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 40*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func (j *worktreeJob) snapshot() apicontract.WorktreeJob {
	j.mu.Lock()
	state := j.state
	exitCode := j.exitCode
	j.mu.Unlock()
	out := apicontract.WorktreeJob{
		ID:         j.ID,
		Name:       j.Name,
		State:      state,
		Background: j.Background,
		Log:        j.Log,
		Started:    j.Started.UTC().Format(time.RFC3339),
	}
	if j.Port > 0 {
		out.Port = j.Port
		out.URL = "http://localhost:" + strconv.Itoa(j.Port)
		ready := state == "running" && worktreePortReady(j.Port)
		out.Ready = &ready
	}
	if state != "running" {
		code := exitCode
		out.ExitCode = &code
	}
	return out
}

var worktreeJobs = struct {
	sync.Mutex
	m map[string]*worktreeJob // job id -> job
}{m: map[string]*worktreeJob{}}

func worktreeJobsFor(worktree string) []*worktreeJob {
	worktreeJobs.Lock()
	defer worktreeJobs.Unlock()
	var out []*worktreeJob
	for _, j := range worktreeJobs.m {
		if j.Worktree == worktree {
			out = append(out, j)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Started.Before(out[b].Started) })
	return out
}

func worktreeRunningJob(worktree, name string) *worktreeJob {
	for _, j := range worktreeJobsFor(worktree) {
		j.mu.Lock()
		running := j.state == "running"
		j.mu.Unlock()
		if running && j.Name == name {
			return j
		}
	}
	return nil
}

func worktreeFreePort() int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// worktreeCommandEnv is a short environment, not the app's own (which can hold its keys): the login shell rebuilds
// PATH and the rest from the person's profile.
func worktreeCommandEnv(t worktreeTarget, port int) []string {
	var env []string
	for _, key := range []string{"HOME", "USER", "LOGNAME", "SHELL", "LANG", "LC_ALL", "TMPDIR", "PATH", "TERM", "SystemRoot", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "ComSpec"} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	env = append(env, "AGENTWORKS_MAIN="+t.Main, "AGENTWORKS_WORKTREE="+t.Worktree)
	if port > 0 {
		env = append(env, "AGENTWORKS_PORT="+strconv.Itoa(port), "PORT="+strconv.Itoa(port))
	}
	return env
}

func worktreeShellCommand(command string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		return exec.Command("cmd", "/C", command)
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	return exec.Command(shell, "-lc", command)
}

func worktreeLogDir(main string) string {
	return filepath.Join(main, ".git", "agentworks-logs")
}

// startWorktreeJob runs commands one after another in the copy, stopping at the first that fails.
func startWorktreeJob(t worktreeTarget, name string, commands []string, background bool) (*worktreeJob, error) {
	if running := worktreeRunningJob(t.Worktree, name); running != nil {
		return running, nil
	}
	if err := os.MkdirAll(worktreeLogDir(t.Main), 0o700); err != nil {
		return nil, err
	}
	j := &worktreeJob{ID: uuid.NewString()[:8], Worktree: t.Worktree, Main: t.Main, IsMain: t.IsMain, Name: name, Background: background, Started: time.Now(), state: "running", done: make(chan struct{})}
	j.Log = filepath.Join(worktreeLogDir(t.Main), filepath.Base(t.Worktree)+"-"+worktreeSafeName(name)+"-"+j.ID+".log")
	if background {
		j.Port = worktreeFreePort()
	}
	logFile, err := os.OpenFile(j.Log, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	worktreeJobs.Lock()
	worktreeJobs.m[j.ID] = j
	worktreeJobs.Unlock()
	log.Printf("[WORKTREE_SCRIPTS] job=%s name=%q worktree=%q commands=%d background=%t status=started", j.ID, name, t.Worktree, len(commands), background)
	go func() {
		defer close(j.done)
		defer logFile.Close()
		code := 0
		for _, command := range commands {
			j.mu.Lock()
			if j.stopped {
				j.mu.Unlock()
				break
			}
			fmt.Fprintf(logFile, "$ %s\n", command)
			cmd := worktreeShellCommand(command)
			cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = t.Worktree, worktreeCommandEnv(t, j.Port), logFile, logFile
			cmd.SysProcAttr = ownProcessGroup()
			err := cmd.Start()
			if err == nil {
				j.cmd = cmd
			}
			j.mu.Unlock()
			if err == nil {
				err = cmd.Wait()
			}
			if err != nil {
				code = 1
				var exit *exec.ExitError
				if errors.As(err, &exit) {
					code = exit.ExitCode()
				}
				fmt.Fprintf(logFile, "[exit %d]\n", code)
				break
			}
		}
		j.mu.Lock()
		switch {
		case j.stopped:
			j.state = "stopped"
		case code != 0:
			j.state = "failed"
		default:
			j.state = "done"
		}
		j.exitCode = code
		state := j.state
		j.mu.Unlock()
		log.Printf("[WORKTREE_SCRIPTS] job=%s name=%q status=%s exit=%d after_ms=%d", j.ID, name, state, code, time.Since(j.Started).Milliseconds())
	}()
	return j, nil
}

func worktreeSafeName(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteRune('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

func (j *worktreeJob) stop() {
	j.mu.Lock()
	running := j.state == "running"
	j.stopped = true
	cmd := j.cmd
	j.mu.Unlock()
	if !running {
		return
	}
	if cmd != nil && cmd.Process != nil {
		killProcessGroup(cmd.Process.Pid)
	}
	select {
	case <-j.done:
	case <-time.After(5 * time.Second):
	}
}

// wait returns when the job ends or after d; true when it ended.
func (j *worktreeJob) wait(ctx context.Context, d time.Duration) bool {
	select {
	case <-j.done:
		return true
	case <-time.After(d):
	case <-ctx.Done():
	}
	return false
}

func worktreeLogTail(file string, lines int) string {
	raw, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	all := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if len(all) > lines {
		all = all[len(all)-lines:]
	}
	return strings.Join(all, "\n")
}

func worktreeJobResult(j *worktreeJob, ended bool) apicontract.WorktreeJob {
	out := j.snapshot()
	out.Output = worktreeLogTail(j.Log, 40)
	if !ended {
		if j.Background {
			out.Note = "Keeps running in the background. Read its log or call worktree status; stop it with action=stop."
		} else {
			out.Note = "Still running. Call worktree status with the same worktree to see when it ends."
		}
	}
	return out
}

// --- the chat tool ---

type worktreeToolDeps struct {
	user          string
	sessionID     string
	provider      string
	projectFolder string
	attended      bool
	allowMain     bool
	// approval reads and saves the person's approval for a main checkout (workspace store; memory in tests).
	approval func(ctx context.Context, main string) (worktreeApproval, bool)
	save     func(ctx context.Context, main, text string) error
	// ask shows the approval card; it returns when the person answered (or, for Cursor, at once).
	ask func(ctx context.Context, args map[string]any, onSettled func(auto bool, answers []unifiedevents.CodingAgentQuestionAnswer)) (answered bool, err error)
}

func worktreeToolResult(v any) (string, error) {
	raw, err := json.Marshal(v)
	return string(raw), err
}

func (d worktreeToolDeps) approvalArgs(t worktreeTarget, before worktreeApproval, changed bool) map[string]any {
	header := "Repo setup"
	question := fmt.Sprintf("This repository runs these commands when an agent sets up its own copy (read from %s):\n\n```\n%s\n```\n\nThey run as you, on this computer, like your own terminal. Approved on this computer only; the app asks again if they change.", t.Ref, t.Text)
	if changed {
		header = "Setup changed"
		question = fmt.Sprintf("This repository's setup commands changed since you approved them on %s:\n\n```diff\n%s\n```\n\nNow (read from %s):\n\n```\n%s\n```", strings.SplitN(before.ApprovedAt, "T", 2)[0], worktreeTextDiff(before.Text, t.Text), t.Ref, t.Text)
	}
	return map[string]any{"native_request_kind": "command_approval", "questions": []any{map[string]any{
		"id": worktreeQuestion, "header": header, "question": question,
		"options": []any{
			map[string]any{"label": worktreeApprove, "description": "Run them now and whenever an agent uses this repository's actions"},
			map[string]any{"label": worktreeSkip, "description": "Keep the copy, run nothing"},
			map[string]any{"label": worktreeCancel},
		},
	}}}
}

// approved makes sure the person approved the current text, asking when needed. It returns ok=false with a message
// for the agent when nothing should run (yet).
func (d worktreeToolDeps) approved(ctx context.Context, t worktreeTarget) (bool, map[string]any, error) {
	before, had := d.approval(ctx, t.Main)
	if had && before.Hash == worktreeConfigHash(t.Text) {
		return true, nil, nil
	}
	if crewAskInputFromContext(ctx) != nil {
		log.Printf("[APPROVAL] event=refused reason=agent_caller session=%s kind=worktree_setup source=external_ask", d.sessionID)
		return false, map[string]any{"status": "needs_approval", "message": "Only the person in their own chat can approve this repository's commands on this computer; nothing ran."}, nil
	}
	if sharedAsk, _ := ctx.Value(crewMacSharedAskKey{}).(*crewMacSharedAsk); sharedAsk != nil && strings.TrimSpace(sharedAsk.Sender) != "" {
		log.Printf("[APPROVAL] event=refused reason=agent_caller session=%s kind=worktree_setup source=shared_agent", d.sessionID)
		return false, map[string]any{"status": "needs_approval", "message": "Only the owner in their own chat can approve this repository's commands on this computer; nothing ran."}, nil
	}
	if !d.attended || d.ask == nil {
		return false, map[string]any{"status": "needs_approval", "message": "The person has not approved this repository's commands on this computer. Ask them in their own chat; nothing ran."}, nil
	}
	main, text := t.Main, t.Text
	var choice string
	var mu sync.Mutex
	answered, err := d.ask(ctx, d.approvalArgs(t, before, had), func(auto bool, answers []unifiedevents.CodingAgentQuestionAnswer) {
		label := ""
		if len(answers) == 1 && len(answers[0].SelectedLabels) == 1 {
			label = answers[0].SelectedLabels[0]
		}
		mu.Lock()
		if !auto {
			choice = label
		}
		mu.Unlock()
		// Only the person's own click approves; an automatic answer never does.
		if auto || label != worktreeApprove {
			log.Printf("[WORKTREE_SCRIPTS] main=%q approval=declined auto=%t choice=%q", main, auto, label)
			return
		}
		if err := d.save(context.Background(), main, text); err != nil {
			log.Printf("[WORKTREE_SCRIPTS] main=%q approval=save_failed err=%v", main, err)
			return
		}
		log.Printf("[WORKTREE_SCRIPTS] main=%q approval=approved hash=%s", main, worktreeConfigHash(text)[:12])
	})
	if err != nil {
		return false, nil, err
	}
	if !answered {
		return false, map[string]any{"status": "asked", "message": "The approval card is on screen. End your turn now in one short line; when the person approves, their answer arrives as your next message: then call worktree again with the same action. Nothing ran yet."}, nil
	}
	mu.Lock()
	defer mu.Unlock()
	switch choice {
	case worktreeApprove:
		if now, ok := d.approval(ctx, t.Main); ok && now.Hash == worktreeConfigHash(t.Text) {
			return true, nil, nil
		}
		return false, nil, errors.New("the approval could not be saved; nothing ran")
	case worktreeSkip:
		return false, map[string]any{"status": "skipped", "message": "The person chose to start without setup. Keep working in the copy; nothing ran."}, nil
	default:
		return false, map[string]any{"status": "cancelled", "message": "The person cancelled. Nothing ran; ask them what to do."}, nil
	}
}

func (d worktreeToolDeps) run(ctx context.Context, args map[string]any) (string, error) {
	action, _ := args["action"].(string)
	path, _ := args["worktree"].(string)
	allowMain := d.allowMain && (action == "status" || action == "run" || action == "stop" || action == "logs")
	t, err := resolveWorktreeOrMainTarget(d.projectFolder, path, allowMain)
	if err != nil {
		return "", err
	}
	if t.NoFile && action != "finish" && action != "stop" && action != "status" && action != "logs" {
		return worktreeToolResult(map[string]any{"status": "no_file", "message": fmt.Sprintf("This repository has no %s on its main branch, so there is nothing to run. Set up the copy by hand as its AGENTS.md says.", worktreeConfigFile)})
	}
	switch action {
	case "status":
		out := apicontract.WorktreeScripts{Worktree: t.Worktree, MainCheckout: t.Main, IsMain: t.IsMain}
		if t.NoFile {
			out.File = "none"
			out.Repository = filepath.Base(t.Main)
		} else {
			out.ReadFrom, out.Commands = t.Ref, t.Text
			a, had := d.approval(ctx, t.Main)
			switch {
			case had && a.Hash == worktreeConfigHash(t.Text):
				out.Approval = "approved " + a.ApprovedAt
			case had:
				out.Approval = "changed since approved"
			default:
				out.Approval = "not approved"
			}
			out.Actions = t.Config.actionNames()
			out.Hash = worktreeConfigHash(t.Text)
			var list []apicontract.WorktreeActionInfo
			for _, name := range t.Config.actionNames() {
				list = append(list, apicontract.WorktreeActionInfo{Name: name, Background: t.Config.Actions[name].Background})
			}
			out.ActionList = list
			out.HasSetup, out.HasTeardown = !t.IsMain && len(t.Config.Setup) > 0, !t.IsMain && len(t.Config.Teardown) > 0
		}
		var jobs []apicontract.WorktreeJob
		for _, j := range worktreeJobsFor(t.Worktree) {
			jobs = append(jobs, j.snapshot())
		}
		out.Jobs = jobs
		return worktreeToolResult(out)
	case "logs":
		jobID, _ := args["job_id"].(string)
		name, _ := args["name"].(string)
		lines := 200
		if n, ok := args["lines"].(int); ok && n > 0 {
			lines = n
		}
		if lines > 1000 {
			lines = 1000
		}
		jobs := worktreeJobsFor(t.Worktree)
		var picked *worktreeJob
		if jobID != "" {
			for _, j := range jobs {
				if j.ID == jobID {
					picked = j
					break
				}
			}
		}
		if picked == nil && name != "" {
			for i := len(jobs) - 1; i >= 0; i-- {
				if jobs[i].Name == name {
					picked = jobs[i]
					break
				}
			}
		}
		if picked == nil && len(jobs) > 0 {
			picked = jobs[len(jobs)-1]
		}
		if picked == nil {
			return worktreeToolResult(apicontract.WorktreeLogResult{Job: nil, Output: "", Lines: 0})
		}
		snap := picked.snapshot()
		return worktreeToolResult(apicontract.WorktreeLogResult{
			Job:    &snap,
			Output: worktreeLogTail(picked.Log, lines),
			Lines:  lines,
		})
	case "setup":
		if len(t.Config.Setup) == 0 {
			return worktreeToolResult(map[string]any{"status": "nothing_to_do", "message": "This repository lists no setup commands."})
		}
		ok, msg, err := d.approved(ctx, t)
		if err != nil || !ok {
			if err != nil {
				return "", err
			}
			return worktreeToolResult(msg)
		}
		j, err := startWorktreeJob(t, "setup", t.Config.Setup, false)
		if err != nil {
			return "", err
		}
		return worktreeToolResult(worktreeJobResult(j, j.wait(ctx, worktreeWaitInTool)))
	case "run":
		name, _ := args["name"].(string)
		a, found := t.Config.Actions[strings.TrimSpace(name)]
		if !found {
			return "", fmt.Errorf("no action %q; this repository has: %s", name, strings.Join(t.Config.actionNames(), ", "))
		}
		ok, msg, err := d.approved(ctx, t)
		if err != nil || !ok {
			if err != nil {
				return "", err
			}
			return worktreeToolResult(msg)
		}
		j, err := startWorktreeJob(t, strings.TrimSpace(name), []string{a.Command}, a.Background)
		if err != nil {
			return "", err
		}
		wait := worktreeWaitInTool
		if a.Background {
			wait = 3 * time.Second
		}
		return worktreeToolResult(worktreeJobResult(j, j.wait(ctx, wait)))
	case "stop":
		name, _ := args["name"].(string)
		var stopped []string
		for _, j := range worktreeJobsFor(t.Worktree) {
			if name == "" || j.Name == name {
				j.mu.Lock()
				running := j.state == "running"
				j.mu.Unlock()
				if running {
					j.stop()
					stopped = append(stopped, j.Name)
				}
			}
		}
		return worktreeToolResult(map[string]any{"status": "stopped", "stopped": stopped})
	case "finish":
		// Ask for teardown approval before touching anything: a person who
		// cancels keeps their running servers.
		out := map[string]any{}
		if len(t.Config.Teardown) > 0 {
			ok, msg, err := d.approved(ctx, t)
			if err != nil {
				return "", err
			}
			if !ok {
				log.Printf("[WORKTREE_SCRIPTS] event=finish worktree=%q outcome=refused reason=teardown_not_approved", t.Worktree)
				return worktreeToolResult(msg)
			}
		}
		for _, j := range worktreeJobsFor(t.Worktree) {
			j.stop()
		}
		if len(t.Config.Teardown) > 0 {
			j, err := startWorktreeJob(t, "teardown", t.Config.Teardown, false)
			if err != nil {
				return "", err
			}
			if !j.wait(ctx, worktreeWaitInTool) {
				return worktreeToolResult(worktreeJobResult(j, false))
			}
			out["teardown"] = worktreeJobResult(j, true)
		}
		if _, err := worktreeGit(t.Main, "worktree", "remove", t.Worktree); err != nil {
			out["status"] = "kept"
			out["message"] = "git did not remove the copy (it may have uncommitted changes): " + err.Error() + ". Commit or discard them, then call finish again."
			return worktreeToolResult(out)
		}
		worktreeJobs.Lock()
		for id, j := range worktreeJobs.m {
			if j.Worktree == t.Worktree {
				delete(worktreeJobs.m, id)
			}
		}
		worktreeJobs.Unlock()
		log.Printf("[WORKTREE_SCRIPTS] event=finish worktree=%q outcome=removed", t.Worktree)
		out["status"] = "removed"
		return worktreeToolResult(out)
	}
	return "", errors.New("choose setup, run, stop, finish or status")
}

const worktreeToolDescription = "Set up, run and remove your own copy (git worktree) of a repository in this project with the commands the repository lists in " + worktreeConfigFile + " on its main branch. First make the copy yourself (git worktree add), then call setup with its absolute path. The app runs the commands only after the person approves their exact text on this computer, and asks again when they change; you cannot approve them. action=setup runs the setup commands; run starts one named action (name); stop stops running actions (name, or all); finish stops them, runs the teardown commands and removes the copy with git worktree remove; status shows the commands, the approval and what runs. Commands get AGENTWORKS_MAIN (the main checkout), AGENTWORKS_WORKTREE and, for actions that keep running, AGENTWORKS_PORT (a free port, also PORT). A call waits up to 45 seconds and then returns while the commands keep running."

func worktreeToolSchema() map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false, "required": []string{"action", "worktree"}, "properties": map[string]any{
		"action":   map[string]any{"type": "string", "enum": []string{"setup", "run", "stop", "finish", "status"}},
		"worktree": map[string]any{"type": "string", "description": "Absolute path of your own copy (git worktree)."},
		"name":     map[string]any{"type": "string", "description": "For run and stop: the action's name from status."},
	}}
}

// registerWorktreeScriptsTool registers worktree for a project that works in a folder on this computer.
func (api *StreamingAPI) registerWorktreeScriptsTool(reg definitionToolRegistrar, gate *productToolGate, claims *UserClaims, readOnly bool, sessionID, root, provider string, attended bool) error {
	if readOnly || claims == nil || claims.UserID == "" || strings.TrimSpace(root) == "" {
		return nil
	}
	roots, bound, err := localCrewRoots(root)
	if err != nil || !bound || roots.Files == "" {
		return nil
	}
	user := claims.UserID
	d := worktreeToolDeps{user: user, sessionID: sessionID, provider: provider, projectFolder: roots.Files, attended: attended,
		approval: func(ctx context.Context, main string) (worktreeApproval, bool) {
			return worktreeApprovalFor(ctx, user, main)
		},
		save: func(ctx context.Context, main, text string) error { return saveWorktreeApproval(ctx, user, main, text) },
	}
	d.ask = func(ctx context.Context, args map[string]any, onSettled func(bool, []unifiedevents.CodingAgentQuestionAnswer)) (bool, error) {
		if codingAgentAsksWithoutWaiting(provider) {
			_, err := api.askCodingAgentQuestionWithoutWaitingThen(sessionID, provider, args, 0, onSettled)
			return false, err
		}
		_, err := api.waitForCodingAgentClarification(withClarificationSettled(ctx, onSettled), sessionID, provider, args)
		return err == nil, err
	}
	gate.Declare("worktree")
	return reg.RegisterCustomToolWithTimeout("worktree", worktreeToolDescription, worktreeToolSchema(), func(ctx context.Context, args map[string]any) (out string, err error) {
		if current := GetUserFromContext(ctx); current != nil && current.UserID != claims.UserID {
			return "", errors.New("Use your own chat to run this repository's commands.")
		}
		defer func() {
			log.Printf("[WORKTREE_SCRIPTS] event=tool action=%v session=%s provider=%s success=%t%s", args["action"], sessionID, provider, err == nil, worktreeLogReason(err))
		}()
		return d.run(ctx, args)
	}, codingtimeout.LongRunningMCPToolTimeout(), "workspace_advanced")
}

// serveWorktreeScriptsAction serves the Changes pane's buttons on a copy (POST /api/workspace-git, op=worktree_*).
// The click is the person's own: approve_hash, when it names the commands' current text, approves them first.
func serveWorktreeScriptsAction(w http.ResponseWriter, r *http.Request, claims *UserClaims, canonical, realBase, repoDir string, req workspaceGitActionRequest) {
	if _, bound, err := localCrewRoots(canonical); err != nil || !bound || claims == nil || claims.UserID == "" {
		writeWorkspaceGitJSON(w, http.StatusForbidden, map[string]string{"error": "Repo setup commands run only in a project that works in a folder on this computer."})
		return
	}
	user := claims.UserID
	d := worktreeToolDeps{user: user, projectFolder: realBase, allowMain: true,
		approval: func(ctx context.Context, main string) (worktreeApproval, bool) {
			return worktreeApprovalFor(ctx, user, main)
		},
		save: func(ctx context.Context, main, text string) error { return saveWorktreeApproval(ctx, user, main, text) },
	}
	out, status, err := worktreePaneAction(r.Context(), d, realBase, repoDir, req)
	log.Printf("[WORKTREE_SCRIPTS] event=pane op=%s user=%s success=%t%s", req.Op, user, err == nil, worktreeLogReason(err))
	if err != nil {
		writeWorkspaceGitJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(out))
}

// worktreePaneAction approves the shown text when approve_hash names it, then runs the action like the tool does.
func worktreePaneAction(ctx context.Context, d worktreeToolDeps, realBase, repoDir string, req workspaceGitActionRequest) (string, int, error) {
	action := strings.TrimPrefix(req.Op, "worktree_")
	if hash := strings.TrimSpace(req.ApproveHash); hash != "" && action != "status" && action != "logs" {
		t, err := resolveWorktreeOrMainTarget(realBase, repoDir, d.allowMain && action == "run")
		if err != nil {
			return "", http.StatusBadRequest, err
		}
		if t.NoFile || hash != worktreeConfigHash(t.Text) {
			return "", http.StatusConflict, errors.New("The commands changed since you opened them. Review them again.")
		}
		if err := d.save(ctx, t.Main, t.Text); err != nil {
			return "", http.StatusInternalServerError, errors.New("The approval could not be saved.")
		}
		log.Printf("[WORKTREE_SCRIPTS] main=%q approval=approved source=changes_pane hash=%s", t.Main, hash[:min(12, len(hash))])
	}
	out, err := d.run(ctx, map[string]any{"action": action, "worktree": repoDir, "name": req.Name, "job_id": req.JobID, "lines": req.Lines})
	if err != nil {
		return "", http.StatusBadRequest, err
	}
	return out, http.StatusOK, nil
}

// worktreeJobsForProject returns active and recent repo-script jobs confined to realBase (no git subprocesses).
func worktreeJobsForProject(realBase string) []apicontract.ProjectWorktreeJob {
	cleanBase, ok := workspaceGitConfined(realBase, realBase)
	if !ok {
		return []apicontract.ProjectWorktreeJob{}
	}
	worktreeJobs.Lock()
	var matched []*worktreeJob
	for _, j := range worktreeJobs.m {
		if _, inside := workspaceGitConfined(cleanBase, j.Worktree); inside {
			matched = append(matched, j)
		}
	}
	worktreeJobs.Unlock()
	sort.Slice(matched, func(a, b int) bool { return matched[a].Started.After(matched[b].Started) })
	out := make([]apicontract.ProjectWorktreeJob, 0, len(matched))
	for _, j := range matched {
		snap := j.snapshot()
		rel, err := filepath.Rel(cleanBase, j.Worktree)
		if err != nil || rel == "." {
			rel = ""
		} else {
			rel = filepath.ToSlash(rel)
		}
		out = append(out, apicontract.ProjectWorktreeJob{
			WorktreeJob:  snap,
			Repo:         rel,
			WorktreeName: filepath.Base(j.Worktree),
			IsMain:       j.IsMain,
		})
	}
	return out
}

// serveWorktreeJobsAction returns active and recent jobs across all checkouts in a local Crew folder (op=worktree_jobs).
func serveWorktreeJobsAction(w http.ResponseWriter, r *http.Request, claims *UserClaims, canonical, realBase string) {
	if _, bound, err := localCrewRoots(canonical); err != nil || !bound || claims == nil || claims.UserID == "" {
		writeWorkspaceGitJSON(w, http.StatusOK, map[string]any{"jobs": []apicontract.ProjectWorktreeJob{}})
		return
	}
	writeWorkspaceGitJSON(w, http.StatusOK, map[string]any{"jobs": worktreeJobsForProject(realBase)})
}

// worktreeRepoInfo is one repository in Project settings › Repositories.
type worktreeRepoInfo = apicontract.WorktreeRepo

// worktreeRepoInfoFor describes the main checkout main (Root relative to the project folder).
func worktreeRepoInfoFor(ctx context.Context, d worktreeToolDeps, root, main string) worktreeRepoInfo {
	info := worktreeRepoInfo{Root: root, Name: filepath.Base(main), Approval: "none"}
	if listed, err := worktreeGit(main, "worktree", "list", "--porcelain"); err == nil {
		info.Copies = strings.Count(listed, "worktree ") - 1
	}
	t := worktreeTarget{Main: main}
	if err := t.readConfig(); err != nil {
		info.Error = err.Error()
		return info
	}
	if t.NoFile {
		return info
	}
	info.HasFile, info.Commands, info.ReadFrom, info.Hash, info.Approval = true, t.Text, t.Ref, worktreeConfigHash(t.Text), "not_approved"
	if a, ok := d.approval(ctx, main); ok {
		info.ApprovedAt = a.ApprovedAt
		if a.Hash == info.Hash {
			info.Approval = "approved"
		} else {
			info.Approval, info.Approved = "changed", a.Text
		}
	}
	return info
}

// worktreeRepoAction serves Repositories: list the project's repositories, approve the shown commands or revoke.
func worktreeRepoAction(ctx context.Context, d worktreeToolDeps, realBase string, roots []string, req workspaceGitActionRequest) (any, int, error) {
	if req.Op == "worktree_repos" {
		out := make([]worktreeRepoInfo, len(roots))
		if len(roots) > 0 {
			workers := 8
			if len(roots) < workers {
				workers = len(roots)
			}
			sem := make(chan struct{}, workers)
			var wg sync.WaitGroup
			for i, root := range roots {
				wg.Add(1)
				go func(idx int, r string) {
					defer wg.Done()
					sem <- struct{}{}
					defer func() { <-sem }()
					main := filepath.Join(realBase, filepath.FromSlash(r))
					out[idx] = worktreeRepoInfoFor(ctx, d, r, main)
				}(i, root)
			}
			wg.Wait()
		}
		return map[string]any{"repos": out}, http.StatusOK, nil
	}
	main, status, message := workspaceGitResolveRepo(realBase, req.Repo)
	if status != 0 {
		return nil, status, errors.New(message)
	}
	info := worktreeRepoInfoFor(ctx, d, req.Repo, main)
	switch req.Op {
	case "worktree_approve":
		if !info.HasFile || strings.TrimSpace(req.ApproveHash) != info.Hash {
			return nil, http.StatusConflict, errors.New("The commands changed since you opened them. Review them again.")
		}
		t := worktreeTarget{Main: main}
		_ = t.readConfig()
		if err := d.save(ctx, main, t.Text); err != nil {
			return nil, http.StatusInternalServerError, errors.New("The approval could not be saved.")
		}
		log.Printf("[WORKTREE_SCRIPTS] main=%q approval=approved source=settings hash=%s", main, info.Hash[:12])
	case "worktree_revoke":
		if err := d.save(ctx, main, ""); err != nil {
			return nil, http.StatusInternalServerError, errors.New("The approval could not be removed.")
		}
		log.Printf("[WORKTREE_SCRIPTS] main=%q approval=revoked source=settings", main)
	default:
		return nil, http.StatusBadRequest, errors.New("unknown repository action")
	}
	return worktreeRepoInfoFor(ctx, d, req.Repo, main), http.StatusOK, nil
}

// serveWorktreeRepoAction serves Project settings › Repositories (POST /api/workspace-git, op=worktree_repos,
// worktree_approve or worktree_revoke). The workspace need not be a repository itself.
func serveWorktreeRepoAction(w http.ResponseWriter, r *http.Request, claims *UserClaims, canonical, realBase string, req workspaceGitActionRequest) {
	if _, bound, err := localCrewRoots(canonical); err != nil || !bound || claims == nil || claims.UserID == "" {
		writeWorkspaceGitJSON(w, http.StatusForbidden, map[string]string{"error": "Repo setup commands run only in a project that works in a folder on this computer."})
		return
	}
	user := claims.UserID
	d := worktreeToolDeps{user: user, projectFolder: realBase,
		approval: func(ctx context.Context, main string) (worktreeApproval, bool) {
			return worktreeApprovalFor(ctx, user, main)
		},
		save: func(ctx context.Context, main, text string) error { return saveWorktreeApproval(ctx, user, main, text) },
	}
	var roots []string
	if req.Op == "worktree_repos" {
		if _, err := exec.LookPath("git"); err == nil {
			roots = workspaceGitMainRepoRoots(realBase)
		}
	}
	out, status, err := worktreeRepoAction(r.Context(), d, realBase, roots, req)
	log.Printf("[WORKTREE_SCRIPTS] settings op=%s user=%s success=%t", req.Op, user, err == nil)
	if err != nil {
		writeWorkspaceGitJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	writeWorkspaceGitJSON(w, http.StatusOK, out)
}

// worktreeLogReason turns a refusal into a short reason= suffix for the
// decision log (plain error text, never command output or secrets).
func worktreeLogReason(err error) string {
	if err == nil {
		return ""
	}
	reason := err.Error()
	if len(reason) > 160 {
		reason = reason[:160]
	}
	return fmt.Sprintf(" reason=%q", reason)
}
