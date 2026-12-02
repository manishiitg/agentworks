package step_based_workflow

import (
	"path"
	"strings"
)

func BuildStepKBGuidanceWithTarget(kbAccess, kbContribution, notesTargetPath string) string {
	if !kbAccessAllowsWrite(kbAccess) {
		return ""
	}

	notesTarget := strings.TrimRight(strings.TrimSpace(notesTargetPath), "/")
	if notesTarget == "" {
		notesTarget = "knowledgebase/notes"
	}
	notesIndex := path.Join(notesTarget, KBNotesIndexFileName)

	var b strings.Builder
	b.WriteString("\n### Knowledgebase contribution\n**Target:** `" + notesTarget + "/` plus registry `" + notesIndex + "`. Use these exact paths; do not rely on your shell working directory.\n")
	b.WriteString("Open the workflow-knowledgebase skill for topic and registry procedures. You are the direct writer. Use diff_patch_workspace_file for every KB content write, including new topic files; do not edit context/ or erase earlier notes. Do not use shell redirection, heredocs, tee, Python or built-in file editors for KB writes.\n")
	if contribution := strings.TrimSpace(kbContribution); contribution != "" {
		b.WriteString("For this step, contribute: " + contribution + "\n")
	}

	return b.String()
}
