package server

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// normalizeMachineKind maps an OS or wire kind to the v1 machine kind values
// ("mac", "linux", "windows") or "" when unspecified.
func normalizeMachineKind(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "darwin", "mac", "macos":
		return "mac"
	case "linux":
		return "linux"
	case "windows", "win":
		return "windows"
	default:
		return ""
	}
}

func currentMachineKind() string {
	return normalizeMachineKind(runtime.GOOS)
}

func isLinuxMachineKind(kind string) bool {
	return normalizeMachineKind(kind) == "linux"
}

func sanitizeMachineName(name string) string {
	runes := []rune(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.TrimSpace(name)))
	if len(runes) > 80 {
		runes = runes[:80]
	}
	return strings.TrimSpace(string(runes))
}

// desktopRelayAppVersion returns the build/bundle version reported in relay hello
// and connect logs. On personal Linux SSH installs, falls back to ~/.local/share/agentworks/VERSION.
func desktopRelayAppVersion() string {
	if v := strings.TrimSpace(os.Getenv("AGENTWORKS_APP_VERSION")); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("AGENTWORKS_VERSION")); v != "" {
		return v
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if raw, err := os.ReadFile(filepath.Join(home, ".local", "share", "agentworks", "VERSION")); err == nil {
			line := strings.TrimSpace(strings.SplitN(string(raw), "\n", 2)[0])
			if line != "" {
				return line
			}
		}
	}
	return ""
}

// machineDisplayLabel returns the human name for a machine, falling back to
// "this machine" for Linux and "this Mac" for macOS/legacy records.
func machineDisplayLabel(kind, name string) string {
	if clean := sanitizeMachineName(name); clean != "" {
		return clean
	}
	if isLinuxMachineKind(kind) {
		return "this machine"
	}
	return "this Mac"
}

// crewMachineForProject returns the machine kind ("mac"|"linux"|...) and display name
// for a project's relay binding or live relay socket.
func crewMachineForProject(project string) (kind, name string) {
	if IsLocalMode() {
		kind = currentMachineKind()
		if b, err := crewroot.ReadSync(project); err == nil && b != nil {
			if k := normalizeMachineKind(b.MachineKind); k != "" {
				kind = k
			}
			name = sanitizeMachineName(b.MacName)
		}
		if name == "" {
			name = sanitizeMachineName(desktopMacDisplayName())
		}
		return kind, name
	}
	if b, err := crewroot.ReadSync(project); err == nil && b != nil {
		kind = normalizeMachineKind(b.MachineKind)
		name = sanitizeMachineName(b.MacName)
		if owner := ownerOfCrewProjectID(project); owner != "" && b.PairID != "" {
			if sock := crewMacSocketFor(owner, project, b.PairID); sock != nil {
				if sock.kind != "" {
					kind = sock.kind
				}
				if sock.name != "" {
					name = sanitizeMachineName(sock.name)
				}
			}
		}
	}
	return kind, name
}

// crewMachineForPerson returns the machine kind and name for a Team member's
// working copy (either the owner's relay twin or a member's paired machine).
func crewMachineForPerson(t crewTeam, userID string) (kind, name string) {
	if userID == "" {
		return "", ""
	}
	if userID == t.OwnerID {
		return crewMachineForProject(t.ProjectID)
	}
	at := slices.IndexFunc(t.People, func(p crewTeamPerson) bool { return p.UserID == userID })
	if at < 0 {
		return "", ""
	}
	p := t.People[at]
	kind = normalizeMachineKind(p.MachineKind)
	name = sanitizeMachineName(p.MachineName)
	if p.Where == "mac" && p.MacPair != "" {
		if sock := crewMacSocketFor(userID, t.ProjectID, p.MacPair); sock != nil {
			if sock.kind != "" {
				kind = sock.kind
			}
			if sock.name != "" {
				name = sanitizeMachineName(sock.name)
			}
		}
	}
	return kind, name
}

// crewTeamMoveNotice formats the single plain notice line when moving a member's
// Team working copy from one machine to another (decision #6402, 8 Dec 2026).
func crewTeamMoveNotice(teamName, newMachine, prevMachine string) string {
	team := firstNonEmptyTrimmed(teamName, "this Team")
	next := firstNonEmptyTrimmed(sanitizeMachineName(newMachine), "this machine")
	prev := firstNonEmptyTrimmed(sanitizeMachineName(prevMachine), "your other machine")
	return fmt.Sprintf("Your agents in %s will work on %s; %s stops being used for %s. Want both machines? Use Linked projects.", team, next, prev, team)
}
