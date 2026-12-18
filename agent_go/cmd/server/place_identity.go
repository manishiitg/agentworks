package server

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

// Online Agents v1 §9 (#9057): who sent a message in a place (Slack today) is matched to an AgentWorks person by email
// first, then by a connected account ID (the person connected that Slack account), then by a manual match someone
// saved. Matching only picks which per-person line applies; it never grants access.

type placeIdentityStore struct {
	Connected map[string]map[string]string `json:"connected,omitempty"` // place -> external ID -> person
	Manual    map[string]map[string]string `json:"manual,omitempty"`
}

var (
	placeIdentityMu      sync.Mutex
	placeExternalIDShape = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)
)

func placeIdentityPath() (string, error) {
	base, err := workflowCLIStateRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "place-identity.json"), nil
}

func readPlaceIdentity() placeIdentityStore {
	var s placeIdentityStore
	if path, err := placeIdentityPath(); err == nil {
		if raw, err := os.ReadFile(path); err == nil {
			_ = json.Unmarshal(raw, &s)
		}
	}
	return s
}

func updatePlaceIdentity(change func(*placeIdentityStore)) error {
	placeIdentityMu.Lock()
	defer placeIdentityMu.Unlock()
	path, err := placeIdentityPath()
	if err != nil {
		return err
	}
	s := readPlaceIdentity()
	change(&s)
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func setPlaceEntry(m *map[string]map[string]string, place, externalID, person string) {
	if *m == nil {
		*m = map[string]map[string]string{}
	}
	if (*m)[place] == nil {
		(*m)[place] = map[string]string{}
	}
	if person == "" {
		delete((*m)[place], externalID)
		return
	}
	(*m)[place][externalID] = person
}

// recordConnectedPlaceID remembers that person connected the place account externalID ("" forgets it).
func recordConnectedPlaceID(place, externalID, person string) {
	if !featureflags.On("online_agents_v1") || !placeExternalIDShape.MatchString(externalID) {
		return
	}
	_ = updatePlaceIdentity(func(s *placeIdentityStore) { setPlaceEntry(&s.Connected, place, externalID, person) })
}

// resolvePlaceSender is the AgentWorks person behind a place sender and how they were matched (email, connected_id,
// manual), or "" when nobody matches. Only active accounts match.
func resolvePlaceSender(ctx context.Context, place, externalID, email string) (string, string) {
	if !featureflags.On("online_agents_v1") {
		if id, ok := slackDMUserForEmail(email); ok {
			return id, "email" // before v1: email only
		}
		return "", ""
	}
	who, method := "", ""
	if id, ok := slackDMUserForEmail(email); ok {
		who, method = id, "email"
	} else if s := readPlaceIdentity(); externalID != "" {
		if id := s.Connected[place][externalID]; id != "" && activeMCPPerson(id) {
			who, method = id, "connected_id"
		} else if id := s.Manual[place][externalID]; id != "" && activeMCPPerson(id) {
			who, method = id, "manual"
		}
	}
	event := "matched"
	if who == "" {
		event = "unmatched"
	}
	logOnChange("place_identity:"+place+":"+externalID, "[PLACE_IDENTITY] event=%s place=%s external=%s method=%s user=%s", event, place, externalID, firstNonEmptyTrimmed(method, "none"), who)
	return who, method
}

// savePlaceMapping saves a manual match. The person saving and the person matched must both have active accounts.
func savePlaceMapping(ctx context.Context, actor, place, externalID, person string) error {
	place, externalID, person = strings.TrimSpace(place), strings.TrimSpace(externalID), strings.TrimSpace(person)
	if place != "slack" || !placeExternalIDShape.MatchString(externalID) {
		return errors.New("choose a Slack person to match")
	}
	if !activeMCPPerson(actor) {
		return errors.New("sign in with an active account to match people")
	}
	if !activeMCPPerson(person) {
		return errors.New("choose someone with an active AgentWorks account")
	}
	if err := updatePlaceIdentity(func(s *placeIdentityStore) { setPlaceEntry(&s.Manual, place, externalID, person) }); err != nil {
		return err
	}
	logOnlineAgent("place_matched", "place", place, "external", externalID, "user", person, "actor", actor, "method", "manual")
	return nil
}

// recordSlackConnectedPerson remembers that the person signed in owns Slack connection connID's account (v1 §9). Only
// the owner of the vault holding the connection counts: someone else refreshing it is not that Slack person.
func recordSlackConnectedPerson(ctx context.Context, connID, slackUserID string) {
	person := GetUserIDFromContext(ctx)
	if !featureflags.On("online_agents_v1") || person == "" || slackUserID == "" {
		return
	}
	c, err := vaultSavedConnection(ctx, connID)
	if err != nil || c.VaultID == "" || !vaultOwnerOf(ctx, person, c.VaultID) {
		logOnlineAgent("place_connected", "place", "slack", "external", slackUserID, "outcome", "skipped", "reason", "not_connection_owner")
		return
	}
	recordConnectedPlaceID("slack", slackUserID, person)
}
