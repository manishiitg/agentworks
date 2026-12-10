package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// A person's agents of an online project may also run on their Mac or one of their SSH machines (owner, 10 Dec, #6952).
// Each such place is a project of their own there, in the folder they chose; this Mac remembers which online project
// it belongs to, so the app lists its chats in that project. Nothing here gives anyone else access to them.

const (
	onlinePlaceMac = "mac"
	onlinePlaceSSH = "ssh"
	onlinePlaceMax = 200
)

// onlinePlace is one place of one online project. Its JSON never says project_id: the app routes a request by that name
// to the project's own server, and this one stays on the Mac.
type onlinePlace struct {
	Connection    string `json:"connection"`     // the company server
	OnlineProject string `json:"online_project"` // the project there
	Kind          string `json:"kind"`
	Machine       string `json:"machine,omitempty"` // SSH: its connection
	PlaceProject  string `json:"place_project"`     // the project on this Mac or the machine
	Name          string `json:"name,omitempty"`
	Folder        string `json:"folder,omitempty"`
	// Whole: it was made for the online project, so all its chats belong there and the left menu doesn't list it. A
	// project the person already had keeps its own row; only the Chats started from the online project are listed there.
	Whole bool     `json:"whole,omitempty"`
	Chats []string `json:"chats,omitempty"` // conversation keys
}

func (p onlinePlace) same(o onlinePlace) bool {
	return p.Connection == o.Connection && p.OnlineProject == o.OnlineProject && p.Kind == o.Kind && p.Machine == o.Machine && p.PlaceProject == o.PlaceProject
}

var onlinePlacesMu sync.Mutex

func onlinePlacesPath(owner string) (string, error) {
	state, err := crewroot.StateRoot()
	sum := sha256.Sum256([]byte(owner))
	return filepath.Join(state, "online-places", hex.EncodeToString(sum[:8])+".json"), err
}

func readOnlinePlaces(owner string) ([]onlinePlace, error) {
	path, err := onlinePlacesPath(owner)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	var places []onlinePlace
	if err == nil {
		err = json.Unmarshal(raw, &places)
	}
	return places, err
}

// shownOnlinePlaces are the saved places that still exist here: a deleted project or a removed machine is left out.
func shownOnlinePlaces(owner string, connections []desktopConnection) []onlinePlace {
	places, err := readOnlinePlaces(owner)
	if err != nil {
		logOnChange("online_places|"+owner, "[CREW_PLACE] event=online_places_failed reason=%q", err.Error())
		return nil
	}
	known := func(id string) bool {
		return slices.ContainsFunc(connections, func(c desktopConnection) bool { return c.ID == id })
	}
	return slices.DeleteFunc(places, func(p onlinePlace) bool {
		return !known(p.Connection) || p.Kind == onlinePlaceMac && ownerOfCrewProjectID(p.PlaceProject) != owner || p.Kind == onlinePlaceSSH && !known(p.Machine)
	})
}

// withOnlinePlace adds a place last (the folder offered next time), or the chat it names to the one already saved.
func withOnlinePlace(places []onlinePlace, next onlinePlace) []onlinePlace {
	if at := slices.IndexFunc(places, next.same); at >= 0 {
		old := places[at]
		next.Whole = old.Whole
		next.Chats = append(slices.DeleteFunc(slices.Clone(old.Chats), func(key string) bool { return slices.Contains(next.Chats, key) }), next.Chats...)
		places = slices.Delete(slices.Clone(places), at, at+1)
	}
	if next.Whole {
		next.Chats = nil
	}
	return append(places, next)
}

// onlinePlaceRefusal is why a place can't be saved ("" when it can).
func onlinePlaceRefusal(owner string, p onlinePlace, connections []desktopConnection) string {
	kindOf := func(id string) (string, bool) {
		at := slices.IndexFunc(connections, func(c desktopConnection) bool { return c.ID == id })
		if at < 0 {
			return "", false
		}
		return connections[at].Kind, true
	}
	if kind, ok := kindOf(p.Connection); !ok || kind == desktopConnectionKindSSH {
		return "server_not_connected"
	}
	if !crewTeamClientID(p.OnlineProject) || !crewTeamClientID(p.PlaceProject) || len(p.Name) > 200 || len(p.Folder) > 4096 || len(p.Chats) > 1 || len(p.Chats) == 1 && len(p.Chats[0]) > 256 {
		return "invalid_place"
	}
	switch p.Kind {
	case onlinePlaceMac:
		if p.Machine != "" || ownerOfCrewProjectID(p.PlaceProject) != owner {
			return "not_your_project"
		}
	case onlinePlaceSSH:
		if kind, ok := kindOf(p.Machine); !ok || kind != desktopConnectionKindSSH {
			return "machine_not_connected"
		}
	default:
		return "invalid_place"
	}
	return ""
}

// handleOnlinePlaces, for an online project on one of this Mac's servers: GET says which of the person's SSH machines
// its agents may run on, POST saves a place (or one more chat of one already saved) and answers with every place.
func (api *StreamingAPI) handleOnlinePlaces(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	owner, connection := GetUserFromContext(r.Context()).UserID, mux.Vars(r)["connection"]
	desktopConnectionsMu.Lock()
	connections, err := readDesktopConnections(owner)
	desktopConnectionsMu.Unlock()
	if err != nil {
		externalError(w, 500, "connections_unavailable", "Cannot read saved connections.")
		return
	}
	if r.Method == http.MethodGet {
		at := slices.IndexFunc(connections, func(c desktopConnection) bool { return c.ID == connection })
		if at < 0 || connections[at].Kind == desktopConnectionKindSSH {
			externalError(w, 404, "server_not_connected", "This Mac isn't signed in to that server.")
			return
		}
		desktopJSON(w, map[string]any{"machines": crewSSHMachinesOf(r.Context(), owner, r.URL.Query().Get("online_project"), connections[at].Server, connections)})
		return
	}
	var place onlinePlace
	if json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&place) != nil {
		externalError(w, 400, "invalid_request", "Choose where the agent runs.")
		return
	}
	place.Connection = connection
	if reason := onlinePlaceRefusal(owner, place, connections); reason != "" {
		log.Printf("[CREW_PLACE] event=online_place_refused connection=%s online_project=%s kind=%s place_project=%s reason=%s", connection, place.OnlineProject, place.Kind, place.PlaceProject, reason)
		externalError(w, 409, reason, "This project can't use that place. Choose another folder or machine.")
		return
	}
	onlinePlacesMu.Lock()
	defer onlinePlacesMu.Unlock()
	places, err := readOnlinePlaces(owner)
	if err == nil {
		places = withOnlinePlace(places, place)
		if len(places) > onlinePlaceMax {
			places = places[len(places)-onlinePlaceMax:]
		}
		var path string
		if path, err = onlinePlacesPath(owner); err == nil {
			err = fsutil.WriteJSONAtomic(path, places, 0o600)
		}
	}
	if err != nil {
		log.Printf("[CREW_PLACE] event=online_place_failed connection=%s online_project=%s reason=%q", connection, place.OnlineProject, err)
		externalError(w, 500, "place_not_saved", "This Mac could not save where the agent runs. Try again.")
		return
	}
	log.Printf("[CREW_PLACE] event=online_place_saved connection=%s online_project=%s kind=%s machine=%s place_project=%s whole=%t chats=%d", connection, place.OnlineProject, place.Kind, place.Machine, place.PlaceProject, place.Whole, len(place.Chats))
	desktopJSON(w, map[string]any{"online_places": shownOnlinePlaces(owner, connections)})
}
