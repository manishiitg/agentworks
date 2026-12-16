package server

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
)

// The Team's people dot means "active now", decided here (owner, 5 Nov): green while the person has the website open
// (its live connection, renewed by every heartbeat) or their Mac is connected; grey otherwise. A server copy's sync
// does not count.
const webActiveWithin = 3 * time.Minute

var webSeen = struct {
	sync.Mutex
	at     map[string]time.Time
	open   map[string]int
	via    map[string]map[string]int // user -> where (Mac app, Windows app, website, phone) -> open connections
	last   map[string]string         // user -> where they were last seen
	loaded bool
	saved  time.Time
	saving bool
	dirty  bool
}{at: map[string]time.Time{}, open: map[string]int{}, via: map[string]map[string]int{}, last: map[string]string{}}

// clientWhere names where a person uses AgentWorks, from the live connection's User-Agent (owner, 13 Nov: show
// whether they are on the Mac or Windows app or the website).
func clientWhere(ua string) string {
	lower := strings.ToLower(ua)
	switch {
	case strings.Contains(lower, "electron") || strings.Contains(lower, "agentworks"):
		if strings.Contains(lower, "windows") {
			return "Windows app"
		}
		return "Mac app"
	case strings.Contains(lower, "iphone") || strings.Contains(lower, "android") || strings.Contains(lower, "mobile"):
		return "phone"
	}
	return "website"
}

// Last seen survives a restart (owner, 12 Nov: every deploy showed everyone "Not active"): the times are kept in one
// small app-private file, written at most once a minute. Only user IDs and times, nothing else.
const webSeenSaveEvery = time.Minute

func webSeenPath() (string, error) {
	state, err := workflowCLIStateRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(state, "team-last-seen.json"), nil
}

// loadWebSeenLocked reads the saved times once; the caller holds webSeen's lock.
func loadWebSeenLocked() {
	if webSeen.loaded {
		return
	}
	webSeen.loaded = true
	path, err := webSeenPath()
	if err != nil {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	saved := map[string]time.Time{}
	if json.Unmarshal(raw, &saved) != nil {
		log.Printf("[CREW_TEAM_ACTIVE] event=last_seen_unreadable")
		return
	}
	for user, at := range saved {
		if at.After(webSeen.at[user]) {
			webSeen.at[user] = at
		}
	}
	log.Printf("[CREW_TEAM_ACTIVE] event=last_seen_loaded people=%d", len(saved))
}

// noteWebOpen marks a live connection from where opened (+1) or closed (-1) for user; delta 0 renews it.
func noteWebOpen(user, where string, delta int) {
	if user == "" {
		return
	}
	webSeen.Lock()
	defer webSeen.Unlock()
	loadWebSeenLocked()
	now := time.Now()
	webSeen.at[user] = now
	webSeen.last[user] = where
	if webSeen.open[user] += delta; webSeen.open[user] <= 0 {
		delete(webSeen.open, user)
	}
	if webSeen.via[user] == nil {
		webSeen.via[user] = map[string]int{}
	}
	if webSeen.via[user][where] += delta; webSeen.via[user][where] <= 0 {
		delete(webSeen.via[user], where)
	}
	if now.Sub(webSeen.saved) < webSeenSaveEvery && delta >= 0 {
		return // a close is always saved, so the time a person left is the one kept
	}
	webSeen.saved = now
	if webSeen.saving {
		webSeen.dirty = true
		return
	}
	webSeen.saving = true
	go flushWebSeenLoop()
}

func flushWebSeenLoop() {
	for {
		webSeen.Lock()
		webSeen.dirty = false
		copied := make(map[string]time.Time, len(webSeen.at))
		for id, at := range webSeen.at {
			copied[id] = at.UTC()
		}
		webSeen.Unlock()

		path, err := webSeenPath()
		if err == nil {
			err = fsutil.WriteJSONAtomic(path, copied, 0o600)
		}
		if err != nil {
			log.Printf("[CREW_TEAM_ACTIVE] event=last_seen_save_failed error=%v", err)
		}

		webSeen.Lock()
		if !webSeen.dirty {
			webSeen.saving = false
			webSeen.Unlock()
			return
		}
		webSeen.Unlock()
	}
}

// webActive says whether user is active now, where (open places in a fixed order, else where they were last), and when.
func webActive(user string) (bool, []string, time.Time) {
	webSeen.Lock()
	defer webSeen.Unlock()
	loadWebSeenLocked()
	at := webSeen.at[user]
	places := []string{}
	for _, where := range []string{"Mac app", "Windows app", "website", "phone"} {
		if webSeen.via[user][where] > 0 {
			places = append(places, where)
		}
	}
	if len(places) == 0 && webSeen.last[user] != "" {
		places = append(places, webSeen.last[user])
	}
	return webSeen.open[user] > 0 || (!at.IsZero() && time.Since(at) <= webActiveWithin), places, at
}

// teamActive is the dot and its words for one person, saying where they are: "Active now · Mac app and website",
// "Mac app connected", "Last seen 2 h ago · website".
func teamActive(user string, macOn bool) (bool, string) {
	active, places, at := webActive(user)
	where := strings.Join(places, " and ")
	switch {
	case active && where != "":
		return true, "Active now · " + where
	case active:
		return true, "Active now"
	case macOn:
		return true, "Mac app connected"
	case at.IsZero():
		return false, "Not active"
	case where != "":
		return false, "Last seen " + roughAgo(time.Since(at)) + " · " + where
	}
	return false, "Last seen " + roughAgo(time.Since(at))
}

// crewUserDesktopOnline reports whether user has a live desktop app connection to this server:
// either a fresh Mac/desktop relay socket or an active local-device socket (desktop_this_mac).
// It does not require the user to own chats or have a relayed copy of a specific project (#8602).
func crewUserDesktopOnline(user string) (online bool, app, machineKind, machineName string) {
	user = strings.TrimSpace(user)
	if user == "" {
		return false, "", "", ""
	}
	crewMacSockets.Lock()
	var best *crewMacSocket
	var bestSeen time.Time
	for _, sock := range crewMacSockets.byDevice {
		if sock.owner != user {
			continue
		}
		sock.mu.Lock()
		seen := sock.lastSeen
		sock.mu.Unlock()
		if time.Since(seen) <= crewRelayDropAfter && seen.After(bestSeen) {
			best, bestSeen = sock, seen
		}
	}
	crewMacSockets.Unlock()
	if best != nil {
		return true, firstNonEmptyTrimmed(best.app, "Mac app"), best.kind, best.name
	}
	if api := runningServerAPI; api != nil {
		api.localDevices.Range(func(_, value any) bool {
			device, ok := value.(*localDeviceConnection)
			if !ok || device == nil || device.owner != user {
				return true
			}
			select {
			case <-device.done:
				return true
			default:
				online = true
				app = "Desktop app"
				return false
			}
		})
	}
	return online, app, machineKind, machineName
}

type projectSeenEntry struct {
	at    time.Time
	where string
}

// projectSeen tracks recent authorized project-scoped client activity (such as frequent
// GET /crew-teams/{project}/project-agents reads by a company-Team member on an online project
// where /tab is refused and no own chats or relay socket exist, #8602). Purely in memory.
var projectSeen = struct {
	sync.Mutex
	at map[string]projectSeenEntry
}{at: map[string]projectSeenEntry{}}

func projectSeenKey(project, user string) string {
	return strings.TrimSpace(project) + "\x00" + strings.TrimSpace(user)
}

func noteProjectActivity(project, user, where string) {
	project = strings.TrimSpace(project)
	user = strings.TrimSpace(user)
	if project == "" || user == "" {
		return
	}
	now := time.Now()
	key := projectSeenKey(project, user)
	projectSeen.Lock()
	prev := projectSeen.at[key]
	wasActive := !prev.at.IsZero() && now.Sub(prev.at) <= webActiveWithin
	projectSeen.at[key] = projectSeenEntry{at: now, where: strings.TrimSpace(where)}
	projectSeen.Unlock()
	if !wasActive {
		publishCrewPanelChanged(project)
	}
}

func projectActive(project, user string) (bool, string) {
	project = strings.TrimSpace(project)
	user = strings.TrimSpace(user)
	if project == "" || user == "" {
		return false, ""
	}
	projectSeen.Lock()
	entry := projectSeen.at[projectSeenKey(project, user)]
	projectSeen.Unlock()
	if entry.at.IsZero() || time.Since(entry.at) > webActiveWithin {
		return false, ""
	}
	return true, entry.where
}

// crewProjectPersonOnline reports live presence for a member of project regardless of whether they
// own chats or run a local Mac relay twin (#8602): active presence in a project chat room, a live
// desktop app connection to this server, recent authorized project-agents reads, or an active
// web/app live-feed session.
func crewProjectPersonOnline(project, user string) (online bool, source, line, machineKind, machineName string) {
	user = strings.TrimSpace(user)
	if user == "" {
		return false, "", "", "", ""
	}
	if crewChatPresence.userPresentInProject(project, user) {
		if desktopOn, desktopApp, dKind, dName := crewUserDesktopOnline(user); desktopOn {
			return true, "chat", "Active now in this project · " + desktopApp, dKind, dName
		}
		return true, "chat", "Active now in this project", "", ""
	}
	if desktopOn, desktopApp, dKind, dName := crewUserDesktopOnline(user); desktopOn {
		return true, "mac", desktopApp + " connected", dKind, dName
	}
	if projOn, where := projectActive(project, user); projOn {
		if where != "" {
			return true, "project", "Active now in this project · " + where, "", ""
		}
		return true, "project", "Active now in this project", "", ""
	}
	if webOn, places, _ := webActive(user); webOn {
		where := strings.Join(places, " and ")
		if where != "" {
			return true, "web", "Active now · " + where, "", ""
		}
		return true, "web", "Active now", "", ""
	}
	return false, "", "", "", ""
}

// teamActiveForProject computes the person's Active flag and label using live server/desktop
// signals, recent authorized project activity, and active presence in this project's chats (#8602).
func teamActiveForProject(project, user string, macOn bool) (bool, string) {
	desktopOn, _, _, _ := crewUserDesktopOnline(user)
	active, label := teamActive(user, macOn || desktopOn)
	if !active && crewChatPresence.userPresentInProject(project, user) {
		return true, "Active now · in this project"
	}
	if !active {
		if projOn, where := projectActive(project, user); projOn {
			if where != "" {
				return true, "Active now · " + where
			}
			return true, "Active now · in this project"
		}
	}
	return active, label
}

func roughAgo(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d days ago", int(d.Hours()/24))
}
