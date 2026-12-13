package crewroot

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
)

const runtimeRootInitialization = "this automation was saved before it had its own storage and cannot run; create it again from its project's chat"

// ExecutableBinding is private routing state, never read from project files.
// Workflow/<id> is the execution identity; its authored files live with its Crew.
type ExecutableBinding struct {
	ID          string `json:"id"`
	CrewID      string `json:"crew_id"`
	CrewRoot    string `json:"crew_root"`
	Root        string `json:"workspace_path"`
	Kind        string `json:"kind"`
	RuntimeRoot string `json:"runtime_root"`
	// LinkedAgent is the conversation_key of the project agent that owns/maintains this workflow (#7684).
	LinkedAgent string `json:"linked_agent,omitempty"`
}

type ExecutableLayout struct {
	Binding                    ExecutableBinding
	Crew                       Roots
	Definitions, Code, Runtime string
	// Settings holds this automation's records (schedules, publish, config).
	Settings string
}

func (q *Resolver) executable(virtual string) (ExecutableLayout, bool, error) {
	parts := strings.Split(filepath.ToSlash(virtual), "/")
	if len(parts) < 2 || parts[0] != "Workflow" || parts[1] == "" || strings.HasPrefix(parts[1], ".") {
		return ExecutableLayout{}, false, nil
	}
	root := strings.Join(parts[:2], "/")
	q.mu.Lock()
	cached, ok := q.execCache[root]
	q.mu.Unlock()
	if ok {
		return cached.layout, cached.found, cached.err
	}
	layout, found, err := q.loadExecutable(root)
	q.mu.Lock()
	if q.execCache == nil {
		q.execCache = make(map[string]cachedExecutable)
	}
	q.execCache[root] = cachedExecutable{layout: layout, found: found, err: err}
	q.mu.Unlock()
	return layout, found, err
}

// LookupExecutable resolves a Workflow/<id> executable layout using this
// request-scoped Resolver.
func (q *Resolver) LookupExecutable(virtual string) (ExecutableLayout, bool, error) {
	return q.executable(virtual)
}

func (q *Resolver) loadExecutable(root string) (ExecutableLayout, bool, error) {
	state, err := StateRoot()
	if err != nil {
		return ExecutableLayout{}, true, err
	}
	raw, err := os.ReadFile(filepath.Join(state, "ownership", "crew-executables", fmt.Sprintf("%x.json", sha256.Sum256([]byte(root)))))
	if os.IsNotExist(err) {
		return ExecutableLayout{}, false, nil
	}
	if err != nil {
		return ExecutableLayout{}, true, err
	}
	var b ExecutableBinding
	if err := json.Unmarshal(raw, &b); err != nil {
		return ExecutableLayout{}, true, err
	}
	if b.Root != root || b.ID == "" || b.ID == "." || b.ID == ".." || strings.ContainsAny(b.ID, "/\\") || (b.Kind != "workflow" && b.Kind != "script" && b.Kind != "relay") {
		return ExecutableLayout{}, true, fmt.Errorf("invalid Crew executable binding")
	}
	// Saved bindings of the retired Relay product stay ignored, never errors.
	if b.Kind == "relay" {
		return ExecutableLayout{}, false, nil
	}
	r, found, err := q.Lookup(b.CrewRoot)
	if err != nil {
		return ExecutableLayout{}, true, err
	}
	if !found || r.ID != b.CrewID || r.Virtual != b.CrewRoot {
		return ExecutableLayout{}, true, fmt.Errorf("executable's owning project is unavailable")
	}
	if b.RuntimeRoot == "" {
		return ExecutableLayout{}, true, fmt.Errorf("%s", runtimeRootInitialization)
	}
	if !validRuntimeRoot(b.RuntimeRoot, b.ID) {
		return ExecutableLayout{}, true, fmt.Errorf("invalid automation runtime root")
	}
	// A workflow's runs and data sit next to its definition (PLAT-746-924).
	runtime := filepath.Join(r.Automation, filepath.FromSlash(b.RuntimeRoot))
	settings := filepath.Join(r.SettingsDir(), filepath.FromSlash(b.RuntimeRoot))
	return ExecutableLayout{b, r, filepath.Join(r.Automation, "workflows", b.ID), filepath.Join(r.Automation, "code", b.ID), runtime, settings}, true, nil
}

// LookupExecutable is shared by file routes, native execution and discovery.
func LookupExecutable(docs, virtual string) (ExecutableLayout, bool, error) {
	q, err := NewResolver(docs)
	if err != nil {
		return ExecutableLayout{}, false, err
	}
	return q.executable(virtual)
}

func (l ExecutableLayout) source(rel string) (root, suffix string, mapped bool) {
	switch {
	case executableSettingsPath(l.Binding.Kind, rel):
		return l.Settings, rel, l.Binding.Kind == "workflow" || l.Binding.Kind == "script"
	case l.Binding.Kind == "script" && l.Crew.DatabaseRoot == "" && (rel == "db" || strings.HasPrefix(rel, "db/")):
		return l.Crew.Automation, rel, true
	case l.Crew.DatabaseRoot != "" && (rel == "db" || strings.HasPrefix(rel, "db/")):
		return l.Crew.Automation, filepath.Join(l.Crew.DatabaseRoot, strings.TrimPrefix(strings.TrimPrefix(rel, "db"), "/")), true
	case rel == "planning/changelog" || strings.HasPrefix(rel, "planning/changelog/") || rel == "planning/revisions" || strings.HasPrefix(rel, "planning/revisions/"):
		return l.Runtime, rel, l.Binding.Kind == "workflow" || l.Binding.Kind == "script"
	case rel == "code" || strings.HasPrefix(rel, "code/"):
		return l.Code, strings.TrimPrefix(strings.TrimPrefix(rel, "code"), "/"), true
	case rel == "workflow.json" || rel == "workflow.json.kb-lock" || rel == "planning" || strings.HasPrefix(rel, "planning/") || rel == "variables" || strings.HasPrefix(rel, "variables/"):
		if l.Binding.Kind == "workflow" {
			return l.Definitions, rel, true
		}
	}
	return l.Runtime, rel, l.Binding.Kind == "workflow" || l.Binding.Kind == "script"
}

func (q *Resolver) resolveExecutable(virtual string) (string, bool, error) {
	l, found, err := q.executable(virtual)
	if err != nil || !found {
		return "", found, err
	}
	rel := strings.TrimPrefix(strings.TrimPrefix(virtual, l.Binding.Root), "/")
	root, suffix, mapped := l.source(rel)
	if !mapped {
		return "", false, nil
	}
	// Resolve against the existing project root so first writes can create the
	// automation directories; a planted symlink cannot escape the project.
	target := filepath.Join(root, filepath.FromSlash(suffix))
	storage := l.Crew.Files
	projectRel, err := filepath.Rel(storage, target)
	if err != nil {
		return "", true, err
	}
	target, err = q.resolveContained(storage, projectRel)
	return target, true, err
}

func executableGrantsWithResolver(q *Resolver, docs string, grants []string) []string {
	out := append([]string(nil), grants...)
	for _, grant := range grants {
		logical := strings.TrimSuffix(grant, "/")
		if filepath.IsAbs(logical) && Within(docs, logical) {
			rel, _ := filepath.Rel(docs, logical)
			logical = filepath.ToSlash(rel)
		}
		var (
			l     ExecutableLayout
			found bool
			err   error
		)
		if q != nil {
			l, found, err = q.LookupExecutable(logical)
		} else {
			l, found, err = LookupExecutable(docs, logical)
		}
		if found && err == nil && logical == l.Binding.Root {
			out = append(out, l.Definitions, l.Code)
		}
	}
	return out
}

// ExecutableLayouts enumerates only private bindings, never project manifests.
func ExecutableLayouts(docs string) ([]ExecutableLayout, error) {
	state, err := StateRoot()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(state, "ownership", "crew-executables"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	q, err := NewResolver(docs)
	if err != nil {
		return nil, err
	}
	var out []ExecutableLayout
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(state, "ownership", "crew-executables", entry.Name()))
		if err != nil {
			return nil, err
		}
		var b ExecutableBinding
		if err = json.Unmarshal(data, &b); err != nil {
			return nil, err
		}
		if entry.Name() != fmt.Sprintf("%x.json", sha256.Sum256([]byte(b.Root))) {
			return nil, fmt.Errorf("invalid executable registry filename")
		}
		if b.RuntimeRoot == "" && b.Kind != "relay" {
			log.Printf("[CREW_EXECUTABLE] unavailable id=%s reason=%s", b.ID, runtimeRootInitialization)
			continue
		}
		l, found, err := q.executable(b.Root)
		if err != nil {
			return nil, err
		}
		if found {
			out = append(out, l)
		}
	}
	return out, nil
}

// Private registry references may retain historical folder names across a kind change.
func validRuntimeRoot(value, id string) bool {
	parts := strings.Split(value, "/")
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, "/\\") && len(parts) == 2 && parts[1] == id && (parts[0] == "workflows" || parts[0] == "scripts" || parts[0] == "automations")
}
