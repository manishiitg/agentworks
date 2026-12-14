package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"strings"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/coding-agent-loop/workspace/pluginbundle"
)

// Only the internal workspace client sends this header. Never take an owner
// from a package, workspace path or public request body.
func (w skillWorkspace) personalStore(actor string) (skillWorkspace, bool) {
	if actor == "" || w.crew == nil || w.parent != nil || w.crew.Owner != actor {
		return skillWorkspace{}, false
	}
	state, err := crewroot.StateRoot()
	if err != nil {
		return skillWorkspace{}, false
	}
	w.config = filepath.Join(state, "personal-plugins", fmt.Sprintf("%x", sha256.Sum256([]byte(actor))))
	if refuseSymlinkComponents(state, w.config) != nil {
		return skillWorkspace{}, false
	}
	return w, true
}

func visibilityKey(project string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(project))) }

type effectivePackage struct {
	pluginRecord
	store skillWorkspace
}

func projectAliases(project pluginIndex) map[string]bool {
	taken := map[string]bool{}
	for _, p := range project {
		for _, s := range p.Current.Skills {
			taken[strings.ToLower(s.Alias)] = true
		}
	}
	return taken
}

// A project pin masks the entire personal release, including skills omitted
// from the project selection. An unreadable project index never falls through.
func (w skillWorkspace) effectivePackages(actor string) ([]effectivePackage, error) {
	project, _, err := w.pluginIndex()
	if err != nil {
		return nil, err
	}
	policy, err := w.pluginPolicy()
	if err != nil {
		return nil, err
	}
	blocked := policy.blocked(project, false)
	var out []effectivePackage
	for id, p := range project {
		if blocked[id] || p.Archived {
			continue
		}
		out = append(out, effectivePackage{p, w})
	}
	personal, ok := w.personalStore(actor)
	if !ok {
		return out, nil
	}
	idx, _, err := personal.pluginIndex()
	if err != nil {
		return out, nil
	}
	taken := projectAliases(project)
	for id, p := range idx {
		if _, pinned := project[id]; pinned || p.Archived || policy.Required[id] != "" || p.HiddenIn[visibilityKey(w.crew.ID)] {
			continue
		}
		skills := p.Current.Skills
		p.Current.Skills = nil
		for _, s := range skills {
			if !taken[strings.ToLower(s.Alias)] {
				p.Current.Skills = append(p.Current.Skills, s)
			}
		}
		out = append(out, effectivePackage{p, personal})
	}
	return out, nil
}

// Scope travels in the action as well: an older workspace must reject
// personal mutations instead of treating them as project writes.
func (w skillWorkspace) managePackages(actor string, r pluginbundle.Request, b pluginbundle.Bundle) (pluginResult, error) {
	policy, err := w.pluginPolicy()
	if err != nil {
		return pluginResult{}, err
	}
	personal, ok := w.personalStore(actor)
	// Resolve under the same lock as the write, after the source has supplied
	// its stable ID. Reuse this index for the project listing or mutation.
	var index pluginIndex
	var pending map[string]bool
	projectID := ""
	if w.crew != nil {
		projectID = w.crew.ID
	}
	requested := r.Scope
	logScope := func(reason string) {
		log.Printf("[PLUGINS] event=scope project=%q actor=%q plugin=%q action=%q requested=%q resolved=%q reason=%s", projectID, actor, b.ID, r.Action, requested, r.Scope, reason)
	}
	if r.Scope == "default" {
		if !ok || (r.Action != "inspect" && r.Action != "install") {
			logScope("personal_unavailable")
			return pluginResult{}, errors.New("personal scope unavailable; choose this project explicitly")
		}
		index, pending, err = w.pluginIndex()
		if err != nil {
			logScope("project_index_unavailable")
			return pluginResult{}, err
		}
		r.Scope = "personal"
		if _, pinned := index[b.ID]; pinned {
			r.Scope = "project"
			logScope("existing_pin")
		} else {
			logScope("new_install")
		}
	}
	private := r.Scope == "personal"
	if !private && (r.Action == "hide" || r.Action == "show") {
		logScope("personal_required")
		return pluginResult{}, errors.New("only personal plugins can be hidden")
	}
	if private && !ok || !private && r.Scope != "" && r.Scope != "project" {
		logScope("scope_unavailable")
		return pluginResult{}, errors.New("plugin scope unavailable")
	}
	if !ok {
		// Other project builders never get the owner's publication metadata.
		w.hideCatalog = true
		result, err := w.changePlugin(r, b, policy)
		result.ResolvedScope = r.Scope
		return result, err
	}
	changeProject := func(req pluginbundle.Request) (pluginResult, error) {
		if index != nil {
			return w.changeIndexedPlugin(index, pending, req, b, policy)
		}
		return w.changePlugin(req, b, policy)
	}
	list := pluginbundle.Request{Action: "list", IncludeInventory: r.IncludeInventory}
	projectReq, personalReq := r, list
	personalReq.Scope = "personal"
	if private {
		projectReq, personalReq = list, r
	}
	// Read the non-target first so a failed listing cannot hide a successful write.
	var project, own pluginResult
	if private {
		project, err = changeProject(projectReq)
		if err == nil {
			own, err = personal.changePlugin(personalReq, b, policy)
		}
		project.Preview = own.Preview
	} else {
		own, err = personal.changePlugin(personalReq, b, policy)
		if err != nil {
			if r.Action != "list" {
				logScope("personal_listing_unavailable")
			}
			project, err = changeProject(projectReq)
			project.ResolvedScope = r.Scope
			return project, err
		}
		project, err = changeProject(projectReq)
	}
	if err != nil {
		return pluginResult{}, err
	}
	project.ResolvedScope = r.Scope
	project.CleanupIncomplete = project.CleanupIncomplete || own.CleanupIncomplete
	project.PersonalAvailable = true
	project.Personal = own.Installed
	if len(own.Inventory) > 0 {
		if project.Inventory == nil {
			project.Inventory = map[string]pluginInventory{}
		}
		pins := pluginIndex{}
		for _, p := range project.Installed {
			pins[p.Current.ID] = p
		}
		hidden := map[string]bool{}
		for _, p := range own.Installed {
			hidden[p.Current.ID] = p.Hidden
		}
		taken := projectAliases(pins)
		for id, v := range own.Inventory {
			v.Scope = "personal"
			_, pinned := pins[id]
			for alias := range v.Guides {
				if v.Guides[alias] == "policy_blocked" {
					continue
				}
				if hidden[id] {
					v.Guides[alias] = "hidden"
				} else if pinned || taken[strings.ToLower(alias)] {
					v.Guides[alias] = "project_override"
				}
			}
			project.Inventory["personal:"+id] = v
		}
	}
	return project, nil
}
