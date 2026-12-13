package main

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"strings"
)

// Only server operators can opt a registered project into management. Policy
// never comes from a manifest, a checkout, a team recommendation or a caller.
// Pin the installed digest (including guide selection and alias), not a tag.
type managedPluginPolicy struct {
	Project  string            `json:"project_id"`
	Owner    string            `json:"owner_id"`
	Required map[string]string `json:"required"`
}

func (w skillWorkspace) pluginPolicy() (managedPluginPolicy, error) {
	var none managedPluginPolicy
	if w.crew == nil || w.crew.Local || w.parent != nil || !strings.EqualFold(strings.TrimSpace(os.Getenv("AGENTWORKS_DEPLOYMENT_MODE")), "server") {
		return none, nil
	}
	raw := strings.TrimSpace(os.Getenv("AGENTWORKS_MANAGED_PLUGIN_PINS"))
	if raw == "" {
		return none, nil
	}
	deny := func() (managedPluginPolicy, error) {
		log.Printf("[PLUGINS] event=policy_refused project=%q reason=invalid_policy", w.crew.ID)
		return none, errors.New("managed plugin policy unavailable; contact the server administrator")
	}
	var policies []managedPluginPolicy
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&policies) != nil || policies == nil || decoder.Decode(new(any)) != io.EOF {
		return deny()
	}
	var match managedPluginPolicy
	for _, p := range policies {
		if p.Project == "" || p.Owner == "" {
			return deny()
		}
		if p.Project != w.crew.ID {
			continue
		}
		if p.Owner != w.crew.Owner || match.Project != "" || len(p.Required) == 0 || len(p.Required) > 256 {
			return deny()
		}
		for id, digest := range p.Required {
			if !pluginKey.MatchString(id) || !pluginKey.MatchString(digest) {
				return deny()
			}
		}
		match = p
	}
	return match, nil
}

// A missing pin must not be filled by a personal installation. A consumer
// of a blocked dependency is also blocked. Other plugins remain usable.
func (p managedPluginPolicy) blocked(idx pluginIndex, personal bool) map[string]bool {
	if len(p.Required) == 0 {
		return nil
	}
	blocked := map[string]bool{}
	for id, digest := range p.Required {
		if personal || idx[id].Current.ID != id || idx[id].Current.Digest != digest {
			blocked[id] = true
		}
	}
	if personal || len(blocked) == 0 {
		return blocked
	}
	parents := map[string][]string{}
	for id, r := range idx {
		for dep := range r.Current.GuidePins {
			parents[dep] = append(parents[dep], id)
		}
	}
	var queue []string
	for id := range blocked {
		queue = append(queue, id)
	}
	for i := 0; i < len(queue); i++ {
		for _, id := range parents[queue[i]] {
			if !blocked[id] {
				blocked[id] = true
				queue = append(queue, id)
			}
		}
	}
	return blocked
}
