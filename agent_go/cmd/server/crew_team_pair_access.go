package server

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

type crewPairAccess = apicontract.TeamPairAccess

var errPairAccess = errors.New("choose View only or Can type for people in this pairing")

func crewPairAccessEnabled() bool { return featureflags.On("pair_access") }

// The audience alone grants visibility. An exception never admits a person.
// A missing policy is the existing Can type invitation. Always enforce a saved
// policy, including on a server that isn't offering the editor.
func (a crewTeamRegisteredAgent) canPairType(viewer string) bool {
	return a.canPairTypeAt(viewer, crewPairNow())
}

func (a crewTeamRegisteredAgent) canPairTypeAt(viewer string, now time.Time) bool {
	viewer = strings.TrimSpace(viewer)
	if !a.canReadAt(viewer, now) || a.Kind == "terminal" {
		return false
	}
	if a.PairAccess == nil {
		return true
	}
	if mode, ok := a.PairAccess.People[viewer]; ok {
		return mode == "type"
	}
	return a.PairAccess.Default == "type"
}

// Called under the same lock as the audience update. An old client editing the
// audience must not silently upgrade anyone, or retain a removed person's grant.
func pairAccessForSave(t crewTeam, a crewTeamRegisteredAgent, audience string, chosen []string, input *crewPairAccess) (*crewPairAccess, error) {
	if audience == crewTeamAudienceOnlyMe {
		return nil, nil
	}
	explicit := input != nil
	if !explicit {
		input = a.PairAccess
	}
	if input == nil {
		return nil, nil
	}
	if input.Default != "view" && input.Default != "type" || len(input.People) > crewTeamAudienceMaxPeople {
		return nil, errPairAccess
	}
	out := &crewPairAccess{Default: input.Default}
	for id, level := range input.People {
		if level != "view" && level != "type" {
			return nil, errPairAccess
		}
		if id == "" || strings.TrimSpace(id) != id || id == a.OwnerID || id == crewTeamRowRunsAs(a.OwnerID) ||
			(audience == crewTeamAudienceChosen && !slices.Contains(chosen, id)) || !crewPairViewerInScope(t, id) {
			if explicit {
				return nil, errCrewTeamAudiencePerson
			}
			continue
		}
		if level != out.Default {
			if out.People == nil {
				out.People = map[string]string{}
			}
			out.People[id] = level
		}
	}
	if out.Default == "type" && len(out.People) == 0 {
		return nil, nil
	}
	return out, nil
}

func pairAccessToolSchema() map[string]any {
	level := map[string]any{"type": "string", "enum": []string{"view", "type"}}
	return map[string]any{"type": "object", "description": "With pair: default view (follow and ask through own agent) or type (also type directly). people maps user IDs to exceptions. Send the full setting; never grants access outside pair.", "required": []string{"default"}, "additionalProperties": false, "properties": map[string]any{"default": level, "people": map[string]any{"type": "object", "additionalProperties": level}}}
}

func pairAccessToolArg(raw any) (*crewPairAccess, error) {
	if raw == nil {
		return nil, nil
	}
	data, err := json.Marshal(raw)
	var access crewPairAccess
	if err != nil || json.Unmarshal(data, &access) != nil {
		return nil, errPairAccess
	}
	return &access, nil
}
