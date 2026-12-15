package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/pluginbundle"
	unifiedevents "github.com/manishiitg/mcpagent/events"
)

func (d pinDestination) matches(ctx context.Context, root, source string) bool {
	if d.remote == nil {
		return !IsLocalMode()
	}
	same := func(c desktopConnection) bool {
		return c.ID == d.remote.ID && c.Server == d.remote.Server && c.User.ID == d.remote.User.ID
	}
	home, ok := homeVaultServer(ctx, d.person)
	if !ok || !same(home) {
		return false
	}
	if strings.HasPrefix(source, catalogBundlePrefix) {
		c, ok, _ := companySkillsRemoteServerFor(d.person, root)
		return ok && same(c)
	}
	return true
}

func personalPinRelease(result map[string]any, id, base string) (pluginbundle.Release, error) {
	var rows []struct {
		Current  pluginbundle.Release
		Hidden   bool
		Archived bool
		Blocked  bool `json:"policy_blocked"`
	}
	raw, err := json.Marshal(result["personal"])
	if result["personal_available"] != true || err != nil || json.Unmarshal(raw, &rows) != nil {
		return pluginbundle.Release{}, errors.New("personal inventory unavailable")
	}
	for _, row := range rows {
		if row.Current.ID == id {
			if row.Hidden || row.Archived || row.Blocked || base == "" || row.Current.Digest != base {
				return pluginbundle.Release{}, errors.New("personal plugin hidden or changed; review installed plugins")
			}
			return row.Current, nil
		}
	}
	if base != "" {
		return pluginbundle.Release{}, errPinChanged
	}
	return pluginbundle.Release{}, nil
}

func (p portablePluginPin) inspect(ctx context.Context, api *StreamingAPI, root string) (pluginbundle.Release, error) {
	return p.inspectScope(ctx, api, root, "personal")
}

func (p portablePluginPin) inspectScope(ctx context.Context, api *StreamingAPI, root, scope string) (pluginbundle.Release, error) {
	result, err := api.requestPluginSource(ctx, root, pluginbundle.Request{Action: "inspect", Scope: scope, ID: p.ID, Source: p.Source, Choice: p.Choice})
	if err != nil {
		return pluginbundle.Release{}, err
	}
	raw, err := json.Marshal(result["preview"])
	var r pluginbundle.Release
	if err != nil || json.Unmarshal(raw, &r) != nil || !pinIDPattern.MatchString(r.Digest) {
		return r, errors.New("personal plugin preview unavailable")
	}
	got, err := pinForRelease(r, p.Selected)
	if err != nil || got.Fingerprint != p.Fingerprint || p.Version != "" && got.Version != p.Version {
		return r, errors.New("source differs from saved release; inspect it separately before updating")
	}
	return r, nil
}

func pinApproved(auto bool, a []unifiedevents.CodingAgentQuestionAnswer, action, label string) bool {
	return !auto && len(a) == 1 && a[0].ID == action && a[0].OtherText == "" && len(a[0].SelectedLabels) == 1 && a[0].SelectedLabels[0] == label
}

func (api *StreamingAPI) confirmPluginPin(ctx context.Context, turn pluginReadTurn, action, label, prompt string) bool {
	if codingAgentAsksWithoutWaiting(turn.provider) {
		return false
	}
	question := map[string]any{"native_request_kind": "command_approval", "questions": []any{map[string]any{"id": action, "header": "Personal plugin", "question": prompt, "options": []any{map[string]any{"label": "Cancel"}, map[string]any{"label": label}}}}}
	ask, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	approved := make(chan bool, 1)
	_, err := api.waitForCodingAgentClarification(withClarificationSettled(ask, func(auto bool, a []unifiedevents.CodingAgentQuestionAnswer) {
		approved <- pinApproved(auto, a, action, label)
	}), turn.session, turn.provider, question)
	if err != nil || ask.Err() != nil {
		return false
	}
	select {
	case ok := <-approved:
		return ok
	default:
		return false
	}
}

func (api *StreamingAPI) syncPlugin(ctx context.Context, root string, args map[string]any) (answer string, err error) {
	person := catalogPrincipal(ctx, root)
	action := stringToolArg(args, "plugin_action")
	defer func() {
		if err != nil {
			log.Printf("[PLUGIN_SYNC] event=refused user=%s action=%s reason=confirmation_or_validation_failed", person, action)
		}
	}()
	turn, _ := ctx.Value(pluginReadTurnKey{}).(pluginReadTurn)
	valid := func() bool {
		return ctx.Err() == nil && person != "" && turn.session != "" && turn.session == chatSessionIDFromContext(ctx) && turn.run != "" && turn.run == api.currentConversationTurnExecutionID(turn.session) && isOwnerOriginatedTurn(turn.session, person) && catalogPrincipal(ctx, root) == person
	}
	if !valid() || stringToolArg(args, "plugin_scope") != "personal" {
		return "", errors.New("use personal scope in your own active project chat")
	}
	dest := pinDestination{person: person}
	homeName := "this server"
	if IsLocalMode() {
		home, ok := homeVaultServer(ctx, person)
		if !ok {
			return "", errors.New("connect your All my computers account first")
		}
		dest.remote = &home
		homeName = fmt.Sprintf("%q (%q)", home.Name, home.User.Username)
	}
	list, err := dest.exchange(ctx, nil)
	if err != nil {
		return "", err
	}
	if !valid() || !dest.matches(ctx, root, "") {
		return "", errPinChanged
	}
	if action == "sync_list" {
		raw, err := json.Marshal(list)
		return string(raw), err
	}
	id, base, rev := stringToolArg(args, "plugin_id"), stringToolArg(args, "plugin_base"), stringToolArg(args, "plugin_revision")
	i := slices.IndexFunc(list.Pins, func(p portablePluginPin) bool { return p.ID == id })
	if !pinIDPattern.MatchString(id) || i < 0 && (action != "sync_save" || rev != "") || i >= 0 && list.Pins[i].Revision != rev {
		return "", errPinChanged
	}
	var p portablePluginPin
	if i >= 0 {
		p = list.Pins[i]
	}
	change := pluginPinChange{ID: id, Base: rev}
	local := func() (pluginbundle.Release, error) {
		result, e := projectPluginRequest(ctx, root, pluginbundle.Request{Action: "list", Scope: "personal"})
		if e != nil {
			return pluginbundle.Release{}, e
		}
		return personalPinRelease(result, id, base)
	}
	var prompt, label string
	var preview pluginbundle.Release
	switch action {
	case "sync_forget":
		change.Remove = true
		label = "Forget saved pin"
		prompt = "Forget this saved selection? Installed copies stay on each computer."
	case "sync_save", "sync_restore":
		current, e := local()
		if e != nil {
			return "", e
		}
		if action == "sync_save" {
			if current.ID == "" {
				return "", errors.New("choose an installed personal release")
			}
			p, err = pinForRelease(current, nil)
			if err != nil {
				return "", err
			}
			change.Save = &p
			label = "Save selection"
			prompt = "Save the source, version, guide names and fingerprint for my other computers? No files, credentials or grants are transferred. Nothing installs automatically."
			if i >= 0 {
				prompt += " This replaces the previous saved selection."
			}
		}
		if !dest.matches(ctx, root, p.Source) {
			return "", errors.New("use the same account for the organization catalog and personal sync")
		}
		if action == "sync_restore" || strings.HasPrefix(p.Source, catalogBundlePrefix) {
			preview, err = p.inspect(ctx, api, root)
			if err != nil {
				return "", err
			}
		}
		if action == "sync_restore" {
			if prior, e := pinForRelease(current, nil); e == nil && prior.Fingerprint == p.Fingerprint {
				return "Already installed personally. Project overrides and visibility are unchanged.", nil
			}
			var aliases []string
			scripts := 0
			for _, s := range preview.Skills {
				if slices.Contains(p.Selected, s.Name) {
					aliases = append(aliases, s.Alias)
					scripts += len(s.Scripts)
				}
			}
			label = "Install personally"
			prompt = fmt.Sprintf("Install on this computer for all your projects as %q? Project overrides still win. Includes %d scripts; %d unavailable components. No execution or permissions granted.", aliases, scripts, len(preview.Unavailable))
			if base != "" {
				prompt += " Replaces the current personal selection."
			}
		}
	default:
		return "", errors.New("unknown sync action")
	}
	if p.Version != "" {
		prompt += fmt.Sprintf(" Version: %s.", p.Version)
	}
	prompt += fmt.Sprintf(" Account: %s. Source: %s %s. Guides: %s. Fingerprint: %.12s.", homeName, p.Source, p.Choice, strings.Join(p.Selected, ", "), p.Fingerprint)
	if !valid() || !api.confirmPluginPin(ctx, turn, action, label, prompt) || !valid() || !dest.matches(ctx, root, p.Source) {
		return "", errors.New("personal plugin change not confirmed or account changed")
	}
	if action == "sync_restore" {
		latest, e := dest.exchange(ctx, nil)
		if e != nil {
			return "", e
		}
		if !slices.ContainsFunc(latest.Pins, func(q portablePluginPin) bool {
			return q.ID == id && q.Revision == rev && q.Fingerprint == p.Fingerprint
		}) || !valid() || !dest.matches(ctx, root, p.Source) {
			return "", errPinChanged
		}
		_, err = api.requestPluginSource(ctx, root, pluginbundle.Request{Action: "install", Scope: "personal", ID: id, Source: p.Source, Choice: p.Choice, Selected: p.Selected, Digest: preview.Digest, Base: base})
		if err != nil {
			return "", err
		}
		log.Printf("[PLUGIN_SYNC] event=restored user=%s package=%s count=%d", person, id, len(p.Selected))
		return "Installed the saved personal selection on this computer. No permissions transferred.", nil
	}
	if change.Save != nil {
		if _, err = local(); err != nil {
			return "", err
		}
		if strings.HasPrefix(p.Source, catalogBundlePrefix) {
			if _, err = p.inspect(ctx, api, root); err != nil {
				return "", err
			}
		}
	}
	if !valid() || !dest.matches(ctx, root, p.Source) {
		return "", errPinChanged
	}
	list, err = dest.exchange(ctx, &change)
	if err != nil {
		return "", err
	}
	if !valid() || !dest.matches(ctx, root, "") {
		return "", errPinChanged
	}
	raw, err := json.Marshal(list)
	return string(raw), err
}
