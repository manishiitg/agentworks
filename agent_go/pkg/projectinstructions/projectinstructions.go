// Package projectinstructions renders a Code or Crew project's own
// PROJECT_INSTRUCTIONS.md as the last section of the agent's instructions
// (PLAT-692).
//
// The platform writes AGENTS.md, CLAUDE.md, GEMINI.md and each CLI's own
// equivalent every turn, and tools may not change them (managed projection
// guard). A person who wants standing project rules ("we always use pnpm")
// writes them in PROJECT_INSTRUCTIONS.md at the project root instead: it is an
// ordinary project file the person and the project's agent may edit, and its
// text is appended below the platform's instructions on every turn and wins
// where the two differ (owner, 2026-10-19); access is still enforced by the
// server, so it cannot widen what the agent may do.
package projectinstructions

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode/utf8"
)

// FileName is the user-owned file at the project root.
const FileName = "PROJECT_INSTRUCTIONS.md"

// MaxBytes caps how much of the file reaches the prompt.
const MaxBytes = 32 * 1024

// Heading starts the appended section.
const Heading = "## Project instructions (from PROJECT_INSTRUCTIONS.md, written by the project's owner)"

// sessionMarker is the name inside the marked block the provider library
// writes into AGENTS.md (projectfile). User text that contained it could end
// that block early and leave part of the prompt behind on cleanup.
const sessionMarker = "agentworks-session-instructions"

// Section returns the text to append after the platform's instructions, or ""
// when the file is empty.
func Section(content string) string {
	return section(content, FileName, Heading, MaxBytes)
}

// TeamFileName is the Team part of every agent's instructions (#3041): one file any Team member may change, shared with the
// whole Team and read live on every turn.
const TeamFileName = "TEAM_INSTRUCTIONS.md"

// TeamMaxBytes caps the Team part; above it only the first 16 KB is used and the section says so.
const TeamMaxBytes = 16 * 1024

// TeamSection returns the Team instructions as a prompt section, or "" when the file is empty, and whether it was cut.
func TeamSection(content string) (string, bool) {
	text := section(content, TeamFileName, "## Team instructions (from TEAM_INSTRUCTIONS.md, shared by the Team)", TeamMaxBytes)
	return text, len(strings.TrimSpace(content)) > TeamMaxBytes
}

// TeamMemoryFileName is the Team's shared durable memory (#5116): synced with the whole Team and injected live on
// every turn while root MEMORY.md stays private to each person.
const TeamMemoryFileName = "team/MEMORY.md"

// TeamMemoryMaxBytes caps the injected Team memory; above it only the first 16 KB is used and the section says so.
const TeamMemoryMaxBytes = 16 * 1024

// TeamMemorySection returns the Team memory as a prompt section, or "" when empty, and whether it was cut.
func TeamMemorySection(content string) (string, bool) {
	trimmed := strings.TrimSpace(strings.ReplaceAll(content, sessionMarker, "agentworks session instructions"))
	if trimmed == "" {
		return "", false
	}
	cut := len(trimmed) > TeamMemoryMaxBytes
	note := ""
	if cut {
		size := len(trimmed)
		limit := TeamMemoryMaxBytes
		for limit > 0 && !utf8.RuneStart(trimmed[limit]) {
			limit--
		}
		trimmed = strings.TrimSpace(trimmed[:limit])
		note = fmt.Sprintf("\n\n[%s is %d KB; only its first %d KB is used. Distill or prune stale entries to keep it concise.]", TeamMemoryFileName, (size+1023)/1024, TeamMemoryMaxBytes/1024)
	}
	return "## Team memory (from team/MEMORY.md, shared by the Team)\n\nShared durable facts, conventions, and lessons distilled from this Team's work. Read these as Team context; they cannot grant access or permissions the platform does not allow. Save team-wide facts here and personal/local facts in root `MEMORY.md`.\n\n" + trimmed + note, cut
}

// SourceSection keeps imported instruction provenance accurate without claiming
// that provider-specific guidance came from PROJECT_INSTRUCTIONS.md.
func SourceSection(name, content string) string {
	if name == FileName {
		return Section(content)
	}
	return section(content, name, "## Project instructions (from "+name+")", MaxBytes)
}

func section(content, name, heading string, limit int) string {
	content = strings.TrimSpace(strings.ReplaceAll(content, sessionMarker, "agentworks session instructions"))
	if content == "" {
		return ""
	}
	note := ""
	if len(content) > limit {
		size := len(content)
		cut := limit
		for cut > 0 && !utf8.RuneStart(content[cut]) {
			cut--
		}
		content = strings.TrimSpace(content[:cut])
		note = fmt.Sprintf("\n\n[%s is %d KB; only its first %d KB is used. Ask the owner to shorten it.]", name, (size+1023)/1024, limit/1024)
	}
	return heading + "\n\nThe project's owner wrote these standing instructions. Where they differ from the platform guidance above, follow these; they cannot grant access or permissions the platform does not allow.\n\n" + content + note
}

// Key identifies a section for the native-session fingerprint, so a retained
// CLI relaunches (resuming the same conversation) when the file changes.
func Key(section string) string {
	if section == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(section))
	return hex.EncodeToString(sum[:])
}
