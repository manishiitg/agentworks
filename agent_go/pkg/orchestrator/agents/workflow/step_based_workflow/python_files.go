package step_based_workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/coding-agent-loop/workspace/publication"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

const pythonCrewFileLimit = 256 << 10

// Python supplies only a relative filename. The server-owned executable binding
// chooses its Crew, including the live knowledgebase after source is frozen.
// This is the existing file reader; it never lends a raw filesystem grant.
func pythonCrewFileReader(workspace string) func(context.Context, map[string]interface{}) (string, error) {
	return func(ctx context.Context, args map[string]interface{}) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		p, ok := args["path"].(string)
		// Every refusal names its own reason in the server log; the script
		// sees one plain message for several causes.
		refuse := func(reason string, cause error, message string) (string, error) {
			log.Printf("[PYTHON_FILES] event=read_refused workflow=%s path=%q reason=%s err=%v", workspace, p, reason, cause)
			return "", fmt.Errorf("%s", message)
		}
		clean, err := wf.CleanRelative(p)
		if !ok || len(args) != 1 || err != nil || clean != p || p == "." || wf.Private(p) || publication.CredentialPath(p) || strings.HasPrefix(p, "Crew/") || strings.HasPrefix(p, "Workflow/") || strings.HasPrefix(p, "_users/") {
			return refuse("not_project_relative", err, "Choose a relative file in this project, such as knowledgebase/notes/example.md. Private files and other projects are not available here.")
		}
		// Only the exact knowledgebase/ name: a case variant would reach the same folder past the Brain check.
		if first, _, _ := strings.Cut(p, "/"); strings.EqualFold(first, "knowledgebase") && first != "knowledgebase" {
			return refuse("knowledgebase_case", nil, "Choose a relative file in this project, such as knowledgebase/notes/example.md. Private files and other projects are not available here.")
		}
		docs := GetPromptDocsRoot()
		layout, found, err := crewroot.LookupExecutable(docs, workspace)
		if err != nil || !found {
			return refuse("no_project_binding", err, "Run this helper from a saved workflow in its project, then choose a file from that project's Files.")
		}
		if strings.HasPrefix(p, "knowledgebase/") && localKnowledgebaseRetired(layout.Crew.Virtual) {
			return refuse("knowledgebase_retired", nil, "This project's knowledge is in shared Brain. Ask this project to read it through Brain instead of its retired local archive.")
		}
		guard := &wf.FolderGuard{ReadPaths: []string{"."}}
		root, name, _, guard, _, err := wf.BoundCrewFileRequest(docs, layout.Crew.Virtual, p, "", guard)
		if err != nil {
			return refuse("outside_project_files", err, "This file is not available here. Choose a file from this project's Files.")
		}
		scope, _, err := crewroot.ScopeRoot(docs, root, name)
		// Chats and the automation records are not Crew files (wf.Private already refuses the database).
		if err != nil || crewroot.Within(layout.Crew.Private, scope) || crewroot.Within(layout.Crew.SettingsDir(), scope) {
			return refuse("private_scope", err, "This file is private. Choose a document, note, skill or knowledge file from this project's Files instead.")
		}
		opened, relative, err := wf.OpenWorkflowDirectory(docs, root, name)
		if err != nil {
			return refuse("open_failed", err, "This file is not available here. Choose a regular file from this project's Files.")
		}
		defer opened.Close()
		file, err := wf.ReadAt(opened, relative, guard)
		if err != nil || !file.Exists {
			return refuse("not_found", err, "This file is not available here. Choose a regular file from this project's Files.")
		}
		if file.Size > pythonCrewFileLimit || file.Encoding != "utf-8" {
			return refuse("too_large_or_binary", nil, "Choose a text file up to 256 KiB. Split a larger document into smaller files in this project.")
		}
		data, err := json.Marshal(map[string]string{"content": file.Content})
		return string(data), err
	}
}
