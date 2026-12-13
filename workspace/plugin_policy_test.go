package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/coding-agent-loop/workspace/pluginbundle"
)

func TestPluginManagedPolicy(t *testing.T) {
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	w := skillWorkspace{config: t.TempDir(), dir: t.TempDir(), crew: &crewroot.Roots{ID: "managed", Owner: "owner"}}
	personal, ok := w.personalStore("owner")
	if !ok {
		t.Fatal("personal store")
	}
	id, want, other := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	policy := managedPluginPolicy{Project: "managed", Owner: "owner", Required: map[string]string{id: want}}
	set := func(p managedPluginPolicy) {
		raw, _ := json.Marshal([]managedPluginPolicy{p})
		t.Setenv("AGENTWORKS_MANAGED_PLUGIN_PINS", string(raw))
	}
	set(policy)
	record := func(key, digest string) pluginRecord {
		return pluginRecord{Current: pluginbundle.Release{ID: key, Digest: digest, Name: key, Skills: []pluginbundle.Skill{{Alias: "example", Name: "example"}}}}
	}
	save := func(store skillWorkspace, idx pluginIndex) {
		data, _ := json.Marshal(idx)
		if e := store.writePluginFile("index.json", data); e != nil {
			t.Fatal(e)
		}
	}
	save(personal, pluginIndex{id: record(id, want)})
	check := func(expected string, n int) {
		t.Helper()
		got, e := w.effectivePackages("owner")
		if e != nil || len(got) != n {
			t.Fatalf("effective=%d want=%d error=%v", len(got), n, e)
		}
		list, e := w.managePackages("owner", pluginbundle.Request{Action: "list", IncludeInventory: true}, pluginbundle.Bundle{})
		if e != nil || list.PolicyStatus != expected {
			t.Fatalf("policy status: %q %v", list.PolicyStatus, e)
		}
		if expected != "" && (!list.Personal[0].PolicyBlocked || list.Inventory["personal:"+id].Guides["example"] != "policy_blocked") {
			t.Fatal("personal fallback")
		}
	}
	check("project_pins_needed", 0)
	w.crew.ID = "other"
	check("", 1)
	w.crew.ID = "managed"
	w.crew.Local = true
	check("", 1)
	w.crew.Local = false
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	check("", 1)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	save(w, pluginIndex{id: record(id, other)})
	check("project_pins_needed", 0)
	parent := record(other, other)
	parent.Current.GuidePins = map[string]string{id: other}
	save(w, pluginIndex{id: record(id, other), other: parent})
	check("project_pins_needed", 0)
	save(w, pluginIndex{id: record(id, want)})
	check("pins_matched", 1)
	_, err := w.managePackages("owner", pluginbundle.Request{Action: "remove", ID: id, Base: want}, pluginbundle.Bundle{})
	if err == nil || !strings.Contains(err.Error(), "managed project") {
		t.Fatal("required project release removed", err)
	}
	check("pins_matched", 1)
	// Personal choices are still mutable and never change the required project release.
	if _, err := w.managePackages("owner", pluginbundle.Request{Action: "hide", Scope: "personal", ID: id, Base: want}, pluginbundle.Bundle{}); err != nil {
		t.Fatal(err)
	}
	check("pins_matched", 1)
	policy.Owner = "different"
	set(policy)
	if _, err := w.effectivePackages("owner"); err == nil {
		t.Fatal("reassigned project silently reused policy")
	}
	for _, raw := range []string{"null", "{}", "[] {}", "[{}]", "not-json"} {
		t.Setenv("AGENTWORKS_MANAGED_PLUGIN_PINS", raw)
		if _, err := w.effectivePackages("owner"); err == nil {
			t.Fatal("invalid policy accepted")
		}
	}
	t.Setenv("AGENTWORKS_MANAGED_PLUGIN_PINS", "")
	if _, err := w.managePackages("owner", pluginbundle.Request{Action: "remove", ID: id, Base: want}, pluginbundle.Bundle{}); err != nil {
		t.Fatal(err)
	}
	check("", 0)
}
