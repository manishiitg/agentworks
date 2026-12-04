package instructions

import (
	_ "embed"
	"strings"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

//go:embed project_memory.md
var projectMemoryBody string

const ProjectMemorySkillName = "project-memory"

// ProjectMemoryPrompt retains the rules needed before skill selection. The
// managed skill teaches formatting and update procedures; it is never a store.
func ProjectMemoryPrompt(readOnly bool) string {
	core := `## Persistent project memory

Project root ` + "`MEMORY.md`" + ` (` + "`project/MEMORY.md`" + ` in linked CLIs) is the sole personal durable memory store (private, never synced to a Team); read it before repeating research or claiming facts unknown. In a Team project, shared team decisions live in ` + "`team/DECISIONS.md`" + ` and shared facts, how-tos, and gotchas live in ` + "`team/KNOWLEDGE.md`" + ` (read when relevant; never store secrets, private ` + "`Only me`" + ` chats, or personal-only notes there). Skills hold procedures, not facts. Never store secrets, guesses, transient logs, or unapproved PII; do not edit projected provider instructions, use provider-native memory, or create/change skills without an explicit request.
`
	if readOnly {
		return core + "Run mode is read-only; read `project-memory` and route requested updates to the owner.\n"
	}
	return core + "Save stable verified facts proactively; read `project-memory` before editing, follow its format, and report material changes.\n"
}

// ProjectMemorySkill returns a fresh mode-specific skill for each session. Run
// never receives the writer procedure, even when the account is the owner.
func ProjectMemorySkill(readOnly bool) *llmtypes.Skill {
	description := "Procedures for reading, updating, or pruning MEMORY.md (this skill holds procedures, not project facts)."
	content := projectMemoryBody
	if readOnly {
		description = "Read permitted MEMORY.md entries in Run mode; route updates to the owner."
		content = `# Read project memory

Resolve the active project's MEMORY.md from the workspace map; in a linked CLI runtime use project/MEMORY.md. Read only within current folder grants. Use relevant verified entries as context, check their source/date when freshness matters, and mention MEMORY.md when it materially shapes the answer. Missing memory is not proof a fact is false. Do not create or update memory, instructions or skills. Explain requested corrections or forgetting to the owner through the permitted suggestion mechanism; do not claim a change happened.
`
	}
	return &llmtypes.Skill{Name: ProjectMemorySkillName, Description: description, Content: strings.TrimSpace(content), Source: llmtypes.SkillSource{Origin: "builtin"}}
}
