package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/pluginbundle"
)

// This is installation intent, not a backup. Never serialize a workspace
// record, activation, release metadata, local alias or permission grant here.
type portablePluginPin struct {
	ID          string   `json:"id"`
	Source      string   `json:"source"`
	Version     string   `json:"version,omitempty"`
	Choice      string   `json:"choice,omitempty"`
	Selected    []string `json:"selected"`
	Fingerprint string   `json:"fingerprint"`
	Revision    string   `json:"revision,omitempty"`
}
type pluginPinChange struct {
	Account string             `json:"account,omitempty"` // Precondition only; never selects the owner.
	ID      string             `json:"id"`
	Base    string             `json:"base,omitempty"`
	Remove  bool               `json:"remove,omitempty"`
	Save    *portablePluginPin `json:"save,omitempty"`
}
type pluginPinList struct {
	Pins []portablePluginPin `json:"pins"`
}

const pluginPinRoute = "/api/my-plugin-pins"

var pinVersionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,127}$`)
var pinIDPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
var pinSourcePattern = regexp.MustCompile(`^([a-z0-9][a-z0-9-]{0,38}/[a-z0-9_.-]{1,100}(/tree/[a-zA-Z0-9_.-]+(/[a-zA-Z0-9_.-]+)*)?|company-plugin:[a-z0-9][a-z0-9-]{0,63})$`)
var pinSlug = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,99}$`)
var pinFormat = regexp.MustCompile(`^([.]claude-plugin/plugin[.]json|[.]codex-plugin/plugin[.]json|plugin[.]json|gemini-extension[.]json)$`)

func (p portablePluginPin) valid() bool {
	if p.Version != "" && !pinVersionPattern.MatchString(p.Version) {
		return false
	}
	if !pinIDPattern.MatchString(p.ID) || !pinIDPattern.MatchString(p.Fingerprint) || len(p.Source) > 512 || !pinSourcePattern.MatchString(p.Source) || strings.Contains(p.Source, "..") || len(p.Selected) == 0 || len(p.Selected) > 128 {
		return false
	}
	if p.Choice != "" {
		entry, format, split := strings.Cut(p.Choice, "#")
		if strings.HasPrefix(p.Source, catalogBundlePrefix) || split && (!pinFormat.MatchString(format) || entry != "" && !pinSlug.MatchString(entry)) || !split && !pinSlug.MatchString(entry) && !pinFormat.MatchString(entry) {
			return false
		}
	}
	for i, name := range p.Selected {
		if !pinSlug.MatchString(name) || i > 0 && name <= p.Selected[i-1] {
			return false
		}
	}
	return true
}

// Recompute from the selected guide bytes' hashes and component digest, not
// the preview digest: hosts can choose different non-conflicting aliases.
func pinForRelease(r pluginbundle.Release, selected []string) (portablePluginPin, error) {
	p := portablePluginPin{ID: r.ID, Source: r.Source, Choice: r.Choice, Version: r.Version}
	if len(r.GuidePins) > 0 {
		return p, errors.New("project dependency pins are not portable")
	}
	filtered := make([]pluginbundle.Skill, 0, len(r.Skills))
	for _, sk := range r.Skills {
		if selected != nil && !slices.Contains(selected, sk.Name) {
			continue
		}
		if !pinIDPattern.MatchString(sk.Hash) || !pinIDPattern.MatchString(sk.GuideHash) {
			return p, errors.New("missing installed guide hashes")
		}
		sk.Alias = ""
		filtered = append(filtered, sk)
		p.Selected = append(p.Selected, sk.Name)
	}
	if selected != nil && len(filtered) != len(selected) {
		return p, errors.New("selected guides changed; review the source")
	}
	r.Skills = filtered
	r.Digest = ""
	data, err := json.Marshal(r)
	if err != nil {
		return p, err
	}
	p.Fingerprint = fmt.Sprintf("%x", sha256.Sum256(data))
	if !p.valid() {
		return p, errors.New("only personal GitHub and organization releases with portable guide selections can sync; local paths, native installs and ZIPs stay here")
	}
	return p, nil
}

var pluginPinsMu [32]sync.Mutex
var errPinChanged = errors.New("saved plugin changed on another device; list your pins again")

func personalPinStore(person string, change *pluginPinChange) (pluginPinList, error) {
	list := pluginPinList{Pins: []portablePluginPin{}}
	if person == "" {
		return list, errors.New("sign in to access personal pins")
	}
	root, err := workflowCLIStateRoot()
	if err != nil {
		return list, err
	}
	key := sha256.Sum256([]byte(person))
	file := filepath.Join(root, "personal-plugin-pins", fmt.Sprintf("%x.json", key))
	mu := &pluginPinsMu[key[0]%32]
	mu.Lock()
	defer mu.Unlock()
	raw, err := os.ReadFile(file)
	if err == nil {
		if json.Unmarshal(raw, &list) != nil || !validPinList(list) {
			return pluginPinList{}, errors.New("cannot verify personal plugin pins")
		}
	} else if !os.IsNotExist(err) {
		return list, err
	}
	if change == nil {
		return list, nil
	}
	if (change.Save == nil) != change.Remove || !pinIDPattern.MatchString(change.ID) {
		return list, errors.New("choose a valid plugin")
	}
	i := slices.IndexFunc(list.Pins, func(p portablePluginPin) bool { return p.ID == change.ID })
	if i < 0 && (change.Base != "" || change.Save == nil) || i >= 0 && change.Base != list.Pins[i].Revision {
		return list, errPinChanged
	}
	if change.Save == nil {
		list.Pins = slices.Delete(list.Pins, i, i+1)
	} else {
		p := *change.Save
		if p.ID != change.ID || !p.valid() || p.Revision != "" {
			return list, errors.New("invalid plugin pin")
		}
		p.Revision = rand.Text()
		if i < 0 {
			if len(list.Pins) >= 256 {
				return list, errors.New("personal plugin pin limit reached")
			}
			list.Pins = append(list.Pins, p)
		} else {
			list.Pins[i] = p
		}
	}
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return pluginPinList{}, err
	}
	if err := fsutil.WriteJSONAtomic(file, list, 0600); err != nil {
		return pluginPinList{}, err
	}
	log.Printf("[PLUGIN_SYNC] event=change user=%s package=%s removed=%t count=%d", person, change.ID, change.Save == nil, len(list.Pins))
	return list, nil
}
func validPinList(list pluginPinList) bool {
	if list.Pins == nil || len(list.Pins) > 256 {
		return false
	}
	seen := map[string]bool{}
	for _, p := range list.Pins {
		if seen[p.ID] || !p.valid() || !pinSlug.MatchString(p.Revision) {
			return false
		}
		seen[p.ID] = true
	}
	return true
}

func (api *StreamingAPI) handleMyPluginPins(w http.ResponseWriter, r *http.Request) {
	person, ok := mySkillsChange(w, r)
	if !ok {
		return
	}
	u := GetUserFromContext(r.Context())
	if u == nil || u.ExecutionPrincipal != nil || u.Provider == "bot_owner" || u.Provider == "bot_route" || u.Provider == slackDMProvider {
		log.Printf("[PLUGIN_SYNC] event=refused user=%s reason=delegated_caller", person)
		externalError(w, 403, "FORBIDDEN", "Use your own account.")
		return
	}
	var change *pluginPinChange
	if r.Method == http.MethodPut {
		var in pluginPinChange
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
		d.DisallowUnknownFields()
		if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF {
			externalError(w, 400, "INVALID_ARGUMENT", "Invalid plugin pin.")
			return
		}
		if in.Account != "" && in.Account != person {
			log.Printf("[PLUGIN_SYNC] event=refused user=%s reason=account_changed", person)
			externalError(w, 403, "FORBIDDEN", "Your signed-in account changed.")
			return
		}
		change = &in
	}
	list, err := personalPinStore(person, change)
	if err != nil {
		log.Printf("[PLUGIN_SYNC] event=refused user=%s reason=invalid_or_changed_pin", person)
		if errors.Is(err, errPinChanged) {
			externalError(w, 409, "CHANGED", errPinChanged.Error())
			return
		}
		externalError(w, 400, "UNAVAILABLE", "Could not read or save the personal pin.")
		return
	}
	if change != nil && change.Save != nil {
		markVaultHome(person)
	}
	externalJSON(w, homePluginPins{Account: person, pluginPinList: list})
}

// Only the transport carries the authenticated account. Do not store it in
// a pin or return it to the model.
type homePluginPins struct {
	Account string `json:"account"`
	pluginPinList
}

// Freeze the destination before prompting. Never fail over to a different
// account, server or project when a home server becomes unreachable.
type pinDestination struct {
	person string
	remote *desktopConnection
}

func (d pinDestination) exchange(ctx context.Context, change *pluginPinChange) (pluginPinList, error) {
	if d.remote == nil {
		return personalPinStore(d.person, change)
	}
	home := d.remote
	origin, err := desktopServerURL(home.Server)
	if err != nil || origin.Scheme != "https" || origin.String() != strings.TrimRight(home.Server, "/") || home.Kind == desktopConnectionKindSSH || home.ID == "" || home.User.ID == "" || home.Token == "" {
		log.Printf("[PLUGIN_SYNC] event=refused user=%s reason=unverified_home", d.person)
		return pluginPinList{}, errors.New("connect a signed-in HTTPS home server to sync personal pins")
	}
	method := http.MethodGet
	var payload any
	if change != nil {
		method = http.MethodPut
		bound := *change
		bound.Account = home.User.ID
		payload = bound
	}
	status, body, err := remoteCompanySkillsDo(ctx, d.person, *d.remote, method, pluginPinRoute, payload, remoteCompanySkillsPkgTimeout)
	if status == 409 {
		return pluginPinList{}, errPinChanged
	}
	var reply homePluginPins
	if err != nil || status != 200 || json.Unmarshal(body, &reply) != nil || reply.Account != home.User.ID || !validPinList(reply.pluginPinList) {
		log.Printf("[PLUGIN_SYNC] event=refused user=%s status=%d account_match=%t reason=unverified_reply", d.person, status, reply.Account == home.User.ID)
		return pluginPinList{}, errors.New("could not verify plugin pins on your home server; check the connection and server version")
	}
	return reply.pluginPinList, nil
}
