package server

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"os"
	"strings"
	"time"
)

// App links are authoring metadata, not files the page or its readers can fetch.
// Only stable source IDs belong here. Bindings to online tabs are target-specific.
type appLinks struct {
	Tables    []string `json:"tables"`
	Assets    []string `json:"assets"`
	Workflows []string `json:"workflows"`
	Timers    []string `json:"timers"`
	Agents    []string `json:"linked_agents"`
	Functions []string `json:"linked_functions"`
	Required  []string `json:"required_functions"`
}

func readAppLinks(project, id string) (appLinks, string, error) {
	var links appLinks
	r, e := openAppReceipt("links:" + project + ":" + id)
	if e != nil {
		return links, "", e
	}
	b, e := os.ReadFile(r.file)
	if os.IsNotExist(e) {
		return links, r.file, nil
	}
	if e != nil || json.Unmarshal(b, &links) != nil {
		return links, "", fmt.Errorf("Could not read app links")
	}
	return links, r.file, nil
}

func appChoiceIDs(items []appChoice) []string {
	var ids []string
	for _, v := range items {
		ids = append(ids, v.ID)
	}
	return ids
}
func (a appLinks) check(o appPublishResult) error {
	for _, name := range a.Required {
		if !crewFunctionNamePattern.MatchString(name) {
			return fmt.Errorf("Use the function name, for example load_orders")
		}
	}
	for _, pair := range []struct {
		kind           string
		ids, available []string
	}{
		{"table", a.Tables, o.Tables}, {"asset", a.Assets, o.Assets}, {"workflow", a.Workflows, appChoiceIDs(o.Workflows)}, {"schedule", a.Timers, appChoiceIDs(o.Timers)}, {"agent", a.Agents, appChoiceIDs(o.LocalAgents)}, {"function", a.Functions, o.Functions},
	} {
		seen := map[string]bool{}
		for _, id := range pair.ids {
			if seen[id] || !appSelected(pair.available, id) {
				return fmt.Errorf("Review app links: a selected %s is unavailable or repeated", pair.kind)
			}
			seen[id] = true
		}
	}
	return nil
}

func appFunctionTarget(t dashboardTarget, owner string) triggerTarget {
	return triggerTarget{Kind: triggerCallerCrew, CrewID: t.ID, CrewProfile: crewProfileID, CrewOwner: owner, Path: t.Root}
}

func appAgents(ctx context.Context, user string, t dashboardTarget) ([]appChoice, error) {
	tabs, e := crewShareAgents(ctx, user, t.Root, true)
	if e != nil {
		return nil, e
	}
	var choices []appChoice
	for _, a := range tabs {
		if tab, ok := strings.CutPrefix(a.ChatID, t.ID+codeChatSideMarker); ok && tab != "" {
			choices = append(choices, appChoice{tab, a.Name})
		}
	}
	return choices, nil
}

func appFunctionSpecs(ctx context.Context, t dashboardTarget, owner string, chosen []string) ([]string, []crewFunctionSpec, error) {
	functions, e := readCrewFunctionSource(ctx, appFunctionTarget(t, owner), nil)
	if e != nil {
		return nil, nil, e
	}
	var names []string
	var specs []crewFunctionSpec
	for _, fn := range functions {
		if fn.TriggerID != "" {
			continue
		}
		names = append(names, fn.Name)
		if appSelected(chosen, fn.Name) {
			specs = append(specs, crewFunctionSpec{Name: fn.Name, Description: fn.Description, Instructions: fn.Instructions, InputSchema: fn.InputSchema, ResultSchema: fn.ResultSchema, Execution: fn.Execution, Agent: fn.Agent, RequireApproval: fn.RequireApproval})
		}
	}
	return names, specs, nil
}

// Only update definitions previously installed by this app; never adopt a
// project function just because the name happens to match.
func installAppFunctions(ctx context.Context, t dashboardTarget, c *UserClaims, specs []crewFunctionSpec, receipt *appReceipt) error {
	if len(specs) == 0 {
		return nil
	}
	if e := requireServerInteractive("function_define"); e != nil {
		return e
	}
	if len(specs) > crewSpecMaxFunctions {
		return fmt.Errorf("Too many functions in one release")
	}
	target := appFunctionTarget(t, c.UserID)
	functions, e := readCrewFunctions(ctx, target)
	if e != nil {
		return e
	}
	for _, spec := range specs {
		spec = spec.normalized()
		if e := spec.validate(); e != nil {
			return e
		}
		key := "function:" + spec.Name
		if fn, exists := findCrewFunction(functions, spec.Name); exists && (fn.publication != nil || receipt.IDs[key] != fn.UpdatedAt.UTC().Format(time.RFC3339Nano)) {
			return fmt.Errorf("An online function named %s already exists or changed. Resolve it before publishing", spec.Name)
		}
		spec.Instructions = appRemapText(spec.Instructions, receipt.IDs)
		functions, _ = upsertCrewFunction(functions, spec, externalCrewAuthorStamp(c), time.Now().UTC())
		saved, _ := findCrewFunction(functions, spec.Name)
		receipt.IDs[key] = saved.UpdatedAt.UTC().Format(time.RFC3339Nano)
	}
	if e := writeCrewFunctions(ctx, target, functions); e != nil {
		return e
	}
	return receipt.save()
}
func appRemapText(s string, ids map[string]string) string {
	for k, v := range ids {
		if k != "" && v != "" && !strings.HasPrefix(k, "function:") {
			s = strings.ReplaceAll(s, k, v)
		}
	}
	return s
}

func saveLinkedApp(file string, links appLinks) error {
	return fsutil.WriteJSONAtomic(file, links, 0600)
}

// Replace only complete quoted agent identifiers in app source, in one pass.
func remapAgentIDs(text string, routes map[string]string) string {
	var pairs []string
	for local, remote := range routes {
		for _, q := range []string{"'", "\""} {
			pairs = append(pairs, q+local+q, q+remote+q)
		}
	}
	if len(pairs) == 0 {
		return text
	}
	return strings.NewReplacer(pairs...).Replace(text)
}
