package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"

	workflow "github.com/manishiitg/coding-agent-loop/agent_go/pkg/orchestrator/agents/workflow/step_based_workflow"
)

// The owner's Crew agent edits child definitions through the existing workspace
// writers. Its shell keeps the normal Crew sandbox; no extra folder grants.
func (api *StreamingAPI) registerCrewExecutableFileTools(registrar definitionToolRegistrar, userID, crewRoot string, callerAgentKey ...string) error {
	defaultLinkedAgent := ""
	if len(callerAgentKey) > 0 {
		defaultLinkedAgent = strings.TrimSpace(callerAgentKey[0])
	}
	return registrar.RegisterCustomTool("crew_workflow_files", "Create and edit this project's saved Python workflows. Read the python-workflows skill first. create takes name and a short description of what the workflow is for; add copy_from (a workflow ID) to copy another workflow, including one in another project. list returns workflow ID, workspace_path and agents. read takes workspace_path and file. write accepts script.json, Python source and one top-level requirements.txt through the managed writer; requirements do not support include or installer options. edit with operation manage_schedules or manage_webhooks manages schedules and webhooks; describe returns those schemas. rename takes workspace_path and name and changes only the display name. delete takes workspace_path and confirm=true and removes the workflow with all its runs; it cannot be undone, so ask the person first. Functions use functions with project=workspace_path. Run with functions action=run_trigger and inputs.", map[string]interface{}{
		"type": "object", "required": []string{"action"}, "properties": map[string]interface{}{
			"action":         map[string]interface{}{"type": "string", "enum": []string{"list", "create", "read", "write", "describe", "edit", "rename", "delete"}},
			"workspace_path": map[string]interface{}{"type": "string"},
			"operation":      map[string]interface{}{"type": "string", "enum": crewPlanOperations},
			"arguments":      map[string]interface{}{"type": "object", "description": "Arguments matching the operation schema returned by describe."},
			"file":           map[string]interface{}{"type": "string"},
			"step_id":        map[string]interface{}{"type": "string", "description": "read planning/plan.json only: return this step."},
			"step_ids":       map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "read planning/plan.json only: return these steps."},
			"offset":         map[string]interface{}{"type": "integer", "description": "read planning/plan.json only: continue a large reply from next_offset."},
			"content":        map[string]interface{}{"type": "string"},
			"entry_mappings": scriptEntryInputEditsSchema(),
			"name":           map[string]interface{}{"type": "string"},
			"description":    map[string]interface{}{"type": "string", "description": "create only: one or two plain sentences saying what this workflow is for. Required."},
			"icon":           map[string]interface{}{"type": "string", "description": "create only: one fitting emoji (like 📊) shown beside the workflow's name in the left menu and on its page. Required."},
			"kind":           map[string]interface{}{"type": "string", "enum": []string{"script"}, "description": "create only: always script."},
			"copy_from":      map[string]interface{}{"type": "string", "description": "create only: copy another workflow's code (script.json, Python files, requirements.txt) into the new one. The workflow ID from workspace action=references_list or this list; you must be able to open it. name defaults to the source's name. Runs, schedules, webhooks and functions are not copied."},
			"confirm":        map[string]interface{}{"type": "boolean", "description": "delete only: must be true. Deleting removes the workflow's code, runs, saved settings and history and cannot be undone, so ask the person and wait for their yes first."},
		},
	}, func(ctx context.Context, args map[string]interface{}) (string, error) {
		ctx = internalBotRequestContext(ctx, userID)
		claims := GetUserFromContext(ctx)
		root := canonicalCrewWorkspaceRoot(crewRoot)
		if claims == nil || claims.UserID != userID || root == "" || !crewScriptBuilder(root, userID) {
			return "", fmt.Errorf("only this project's owners can edit its workflows; open your project chat or dashboard instead")
		}
		if isExternalCrewDirectCall(ctx) && !api.externalCrewReferenceAllowed(ctx, claims, root, true) {
			return "", fmt.Errorf("this project is outside the connection's access")
		}
		action, _ := args["action"].(string)
		if action == "create" || action == "write" || action == "edit" || action == "rename" || action == "delete" {
			if !workflowPermissionInfoForClaims(claims).CanWriteWorkflows {
				return "", fmt.Errorf("your account cannot edit workflows; ask an admin to restore edit access")
			}
		}
		if action == "describe" {
			operation, _ := args["operation"].(string)
			return crewDescribeOperations(operation)
		}
		if action == "list" || action == "create" {
			identity, ok := projectIdentityOf(root)
			if !ok {
				return "", fmt.Errorf("Project is unavailable")
			}
			record, found := defaultProjectOwners().Lookup(identity.Product, identity.Folder)
			if !found {
				return "", fmt.Errorf("Project is unavailable")
			}
			method := http.MethodGet
			body := ""
			var copySource *crewExecutableBinding
			name, _ := args["name"].(string)
			description, _ := args["description"].(string)
			icon, _ := args["icon"].(string)
			if action == "create" {
				method = http.MethodPost
				if from, _ := args["copy_from"].(string); strings.TrimSpace(from) != "" {
					source, label, err := crewWorkflowCopySource(ctx, claims, from)
					if err != nil {
						return "", err
					}
					copySource = source
					if strings.TrimSpace(name) == "" {
						name = label
					}
				}
				if copySource == nil {
					if err := workflowHeadComplete(description, icon); err != nil {
						return "", err
					}
				}
				kind, _ := args["kind"].(string)
				payload := map[string]string{"name": name, "kind": kind, "description": description, "icon": icon}
				if linked, err := validCrewLinkedAgent(record.ProjectID, defaultLinkedAgent); err == nil && linked != "" {
					payload["linked_agent"] = linked
				}
				encoded, _ := json.Marshal(payload)
				body = string(encoded)
			}
			request, _ := http.NewRequestWithContext(ctx, method, "/api/crew-executables?crew_id="+url.QueryEscape(record.ProjectID), strings.NewReader(body))
			response := &internalResponseCapture{header: http.Header{}}
			api.handleCrewExecutables(response, request)
			if response.status >= 400 {
				return "", fmt.Errorf("%s", strings.TrimSpace(response.body.String()))
			}
			if action == "list" {
				var result map[string]interface{}
				if err := json.Unmarshal(response.body.Bytes(), &result); err != nil {
					return "", err
				}
				if entries, ok := result["executables"].([]interface{}); ok {
					for _, value := range entries {
						if entry, ok := value.(map[string]interface{}); ok {
							if workspace, ok := entry["workspace_path"].(string); ok {
								entry["code_environment"] = workflow.CodeRuntimeEnvironment(workspace)
							}
						}
					}
				}
				encoded, err := json.Marshal(result)
				return string(encoded), err
			}
			if copySource != nil {
				var created crewExecutableBinding
				if err := json.Unmarshal(response.body.Bytes(), &created); err != nil || created.ID == "" {
					return "", fmt.Errorf("the new workflow was not returned; list this project's workflows and try again")
				}
				copied, err := copyCrewWorkflowSource(ctx, copySource, &created, strings.TrimSpace(name), strings.TrimSpace(description), strings.TrimSpace(icon))
				if err != nil {
					return "", fmt.Errorf("created workflow %q (%s) but the copy stopped: %v. Fix it with write, or delete it and try again", strings.TrimSpace(name), created.Root, err)
				}
				var secrets []string
				if definition, err := readCrewScript(ctx, created.Root); err == nil {
					secrets = definition.Secrets
				}
				return crewWorkflowCopyReply(response.body.Bytes(), copied, secrets)
			}
			return response.body.String(), nil
		}
		target, _ := args["workspace_path"].(string)
		binding, err := findCrewExecutable(target)
		if err != nil || binding == nil || binding.Kind != "script" || crewExecutableWorkspace(target) != binding.Root || canonicalCrewWorkspaceRoot(binding.CrewRoot) != root {
			return "", fmt.Errorf("choose a workflow from this project's own list")
		}
		manifest, found, err := ReadWorkflowManifest(ctx, binding.Root)
		if err != nil || !found || workflowAccessForManifest(claims, manifest) != WorkflowAccessOwner {
			return "", fmt.Errorf("this workflow is unavailable")
		}
		if action == "edit" || action == "write" || action == "rename" || action == "delete" {
			if err := refuseCrewOwnerTurnOnMacTwin(ctx, root, userID); err != nil {
				return "", err
			}
		}
		if action == "rename" || action == "delete" {
			return api.crewWorkflowRenameOrDelete(ctx, root, action, binding, args)
		}
		if action == "edit" {
			operation, _ := args["operation"].(string)
			if operation == "manage_schedules" || operation == "manage_webhooks" {
				arguments, ok := args["arguments"].(map[string]interface{})
				if !ok {
					return "", fmt.Errorf("provide arguments matching the operation schema")
				}
				request, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/api/crew-workflow-configuration", nil)
				response := &internalResponseCapture{header: http.Header{}}
				child := DiscoveredWorkflow{WorkspacePath: binding.Root, Manifest: manifest}
				if operation == "manage_schedules" {
					api.externalScheduleCall(response, request, arguments, externalScheduleTarget{workflow: &child})
				} else {
					api.externalWorkflowTriggerCall(response, request, arguments, child, WorkflowAccessOwner)
				}
				if response.status >= 400 {
					return "", fmt.Errorf("%s", strings.TrimSpace(response.body.String()))
				}
				return response.body.String(), nil
			}
			return "", fmt.Errorf("edit script.json or Python source with write for a saved script")
		}
		file, _ := args["file"].(string)
		clean, valid := cleanWorkspaceReadPath(file, false)
		allowed := (binding.Kind == "script" && crewScriptEditableFile(clean)) || strings.HasPrefix(clean, "planning/") || strings.HasPrefix(clean, "code/") || clean == "variables/variables.json"
		if !valid || !allowed {
			return "", fmt.Errorf("choose a definition file under planning, code or variables; runtime and account files are not part of this editor")
		}
		if binding.Kind == "script" && (strings.HasPrefix(clean, "planning/") || strings.HasPrefix(clean, "variables/")) {
			return "", fmt.Errorf("edit script.json or main.py; a saved script has one definition")
		}
		switch action {
		case "read":
			sourceRoot := binding.Root
			if binding.Kind == "script" {
				sourceRoot = path.Join(binding.Root, "code")
			}
			content, found, err := readFileFromWorkspace(ctx, sourceRoot+"/"+clean)
			if err != nil {
				return "", err
			}
			return crewReadReply(clean, content, found, args)
		case "write":
			content, ok := args["content"].(string)
			if !ok {
				return "", fmt.Errorf("provide the file content")
			}
			if clean == "script.json" {
				var head struct{ Description, Icon string }
				if json.Unmarshal([]byte(content), &head) == nil {
					if err := workflowHeadComplete(head.Description, head.Icon); err != nil {
						return "", err
					}
				}
			}
			entries, decodeErr := decodeScriptEntryInputEdits(args["entry_mappings"])
			if decodeErr != nil {
				return "", decodeErr
			}
			err = writeCrewScriptFile(ctx, binding, clean, content, entries)
			if err != nil {
				return "", err
			}
			if notes := crewScriptSaveNotes(ctx, binding, clean); notes != nil {
				raw, _ := json.Marshal(notes)
				return "Saved. The project's Steps view will refresh.\n" + string(raw), nil
			}
			return "Saved. The project's Steps view will refresh.", nil
		default:
			return "", fmt.Errorf("choose list, create, read, describe, edit or write")
		}
	}, "work_workflow_reference_tools")
}

// The edit operations that remain: a workflow's schedules and webhooks.
var crewPlanOperations = []string{"manage_schedules", "manage_webhooks"}

func crewPlanDefinitions() []workflow.WorkflowToolDefinition {
	var definitions []workflow.WorkflowToolDefinition
	// Reuse the public action schemas and handlers; only the target is fixed to this Crew's child.
	add := func(name, description string, _, _ bool, properties map[string]any, required ...string) {
		delete(properties, "project")
		description = strings.ReplaceAll(description, "Pass project.", "The target is this project's selected workflow or script.")
		required = slices.DeleteFunc(required, func(key string) bool { return key == "project" })
		if name == "manage_triggers" {
			name = "manage_webhooks"
		}
		schema, _ := json.Marshal(map[string]any{"type": "object", "properties": properties, "required": required})
		definitions = append(definitions, workflow.WorkflowToolDefinition{Name: name, Description: description, InputSchema: schema})
	}
	externalScheduleDefinitions(add)
	externalTriggerDefinitions(add)
	return definitions
}

// crewWorkflowRenameOrDelete runs the same rename and delete the Crew page uses, so the owner, account and
// "owner is online on a Mac" checks are the same. Delete needs confirm=true because it cannot be undone.
func (api *StreamingAPI) crewWorkflowRenameOrDelete(ctx context.Context, crewRoot, action string, binding *crewExecutableBinding, args map[string]interface{}) (string, error) {
	identity, ok := projectIdentityOf(crewRoot)
	if !ok {
		return "", fmt.Errorf("Project is unavailable")
	}
	record, found := defaultProjectOwners().Lookup(identity.Product, identity.Folder)
	if !found {
		return "", fmt.Errorf("Project is unavailable")
	}
	crewQuery := "crew_id=" + url.QueryEscape(record.ProjectID)
	var request *http.Request
	if action == "rename" {
		name, _ := args["name"].(string)
		body, _ := json.Marshal(map[string]string{"id": binding.ID, "name": name})
		request, _ = http.NewRequestWithContext(ctx, http.MethodPatch, "/api/crew-executables?"+crewQuery, strings.NewReader(string(body)))
	} else {
		if confirmed, _ := args["confirm"].(bool); !confirmed {
			return "", fmt.Errorf("deleting removes this workflow, its runs and its saved settings and cannot be undone; ask the person, then call delete again with confirm=true")
		}
		request, _ = http.NewRequestWithContext(ctx, http.MethodDelete, "/api/crew-executables?"+crewQuery+"&id="+url.QueryEscape(binding.ID), nil)
	}
	response := &internalResponseCapture{header: http.Header{}}
	api.handleCrewExecutables(response, request)
	if response.status >= 400 {
		return "", fmt.Errorf("%s", strings.TrimSpace(response.body.String()))
	}
	return response.body.String(), nil
}

// workflowHeadComplete refuses an agent's workflow save without what names it in the left menu and on its page (#8041),
// like a page's head (#8967): a one-line description and one emoji icon. People's own saves on the website are not checked.
func workflowHeadComplete(description, icon string) error {
	var missing []string
	if strings.TrimSpace(description) == "" {
		missing = append(missing, "description (one sentence on what the workflow is for)")
	}
	if strings.TrimSpace(icon) == "" {
		missing = append(missing, "icon (one emoji)")
	}
	if len(missing) == 0 {
		return nil
	}
	log.Printf("[CREW_EXECUTABLE] event=save_refused reason=head_incomplete missing=%d", len(missing))
	return fmt.Errorf("Nothing was saved. Every workflow needs a description and an icon (in script.json for write). Add: %s.", strings.Join(missing, "; "))
}
