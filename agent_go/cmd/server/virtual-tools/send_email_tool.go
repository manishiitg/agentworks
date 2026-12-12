package virtualtools

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/services"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	llmtypes "github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// send_email addresses named people through the Google account the project uses.

const sendEmailDescription = "Send one email to the recipients you name, by Gmail only. `to` is required (at least one address); `subject` is required; give a plain `body` or an email-safe `html` body (INLINE styles only; Gmail strips <style>, <head> and class CSS). Attach existing server files with `attachments` (absolute paths). It sends from the Google account this project uses, to exactly the recipients you name."

func createSendEmailTool() llmtypes.Tool {
	list := func(description string) map[string]interface{} {
		return map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": description}
	}
	to := list("Recipient email addresses. Required, at least one.")
	to["minItems"] = 1
	return llmtypes.Tool{
		Type: "function",
		Function: &llmtypes.FunctionDefinition{
			Name:        "send_email",
			Description: sendEmailDescription,
			Parameters: llmtypes.NewParameters(map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"to":          to,
					"cc":          list("Optional CC addresses."),
					"subject":     map[string]interface{}{"type": "string", "description": "Required plain-text subject, no line breaks, no MIME encoding."},
					"body":        map[string]interface{}{"type": "string", "description": "Plain-text body. Required unless html or html_file is given."},
					"html":        map[string]interface{}{"type": "string", "description": "Optional email-safe HTML body (inline styles only). When given, body is the plain-text alternative."},
					"html_file":   map[string]interface{}{"type": "string", "description": "Optional absolute path to an email-safe .html file on the server host, used as the HTML body."},
					"attachments": list("Optional absolute paths of existing files on the server host to attach."),
				},
				"required": []string{"to", "subject"},
			}),
		},
	}
}

func handleSendEmail(ctx context.Context, args map[string]interface{}) (string, error) {
	to := emailListFromArg(args["to"])
	if len(to) == 0 {
		return "", fmt.Errorf("to is required: name at least one recipient address. Workflow summaries use the saved notification settings automatically")
	}
	subject, _ := args["subject"].(string)
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return "", fmt.Errorf("subject is required")
	}
	if strings.ContainsAny(subject, "\r\n") {
		return "", fmt.Errorf("subject must be one line of plain text")
	}
	html, _ := args["html"].(string)
	if file, _ := args["html_file"].(string); strings.TrimSpace(file) != "" {
		data, err := os.ReadFile(strings.TrimSpace(file))
		if err != nil {
			return "", fmt.Errorf("html_file %q could not be read: %w", strings.TrimSpace(file), err)
		}
		html = string(data)
	}
	body, _ := args["body"].(string)
	if strings.TrimSpace(body) == "" && strings.TrimSpace(html) == "" {
		return "", fmt.Errorf("body or html is required")
	}

	nm := services.GetNotificationManager()
	if nm == nil {
		return "", fmt.Errorf("notification manager not available")
	}

	base, bindingSource := notificationDestinationWithSource(ctx)
	item := "unbound"
	selected := false
	if base != nil && base.Gmail != nil {
		selected = len(base.Gmail.ConnectionIDs) > 0
		if strings.HasPrefix(base.Gmail.Workspace, "Workflow/") {
			item = base.Gmail.Workspace
		} else if base.Gmail.Workspace != "" {
			item = "other-item"
		}
	}
	// Routing evidence only: never include addresses, account values or person IDs.
	log.Printf("[GMAIL_SEND_BINDING] item=%q selected_connection=%t destination_source=%s", item, selected, bindingSource)
	var attachments []string
	if raw, ok := args["attachments"].([]interface{}); ok {
		for _, item := range raw {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				attachments = append(attachments, strings.TrimSpace(s))
			}
		}
	}
	content := &services.GmailContent{Subject: subject, CC: emailListFromArg(args["cc"]), HTMLBody: html, Attachments: attachments}
	dest := &services.NotificationDestination{
		Gmail:   &services.GmailDest{Email: strings.Join(to, ", ")},
		Content: &services.NotificationContent{Gmail: content},
	}
	// Keep the workflow's sender; never its recipients or other channels.
	if base != nil {
		dest.UserID, dest.WorkflowName, dest.WorkspacePath = base.UserID, base.WorkflowName, base.WorkspacePath
		if base.Gmail != nil {
			dest.Gmail.Workspace = base.Gmail.Workspace
			dest.Gmail.ConnectionIDs = append([]string(nil), base.Gmail.ConnectionIDs...)
			dest.Gmail.ChatConnectionID = base.Gmail.ChatConnectionID
		}
	}
	if chatConn := common.GoogleConnectionFromContext(ctx); chatConn != "" && dest.Gmail.ChatConnectionID == "" {
		dest.Gmail.ChatConnectionID = chatConn
	}
	if dest.Gmail.Workspace != "" {
		google := services.GetGmailService()
		if google == nil || len(dest.Gmail.ConnectionIDs) > 1 {
			return "", fmt.Errorf("Choose one available mail account for this workflow in Google apps.")
		}
		id := ""
		if len(dest.Gmail.ConnectionIDs) == 1 {
			id = dest.Gmail.ConnectionIDs[0]
		}
		connection, err := google.ConnectionForScope(id, services.GmailUseScope{
			Workspace:        dest.Gmail.Workspace,
			UserID:           dest.UserID,
			ChatConnectionID: dest.Gmail.ChatConnectionID,
		})
		if err != nil || !connection.Enabled {
			return "", fmt.Errorf("Choose an available mail account for this workflow in Google apps; if several accounts are added, choose one sender.")
		}
		dest.Gmail.ConnectionIDs = []string{connection.ID}
	}
	addWorkflowIdentityToGmailContent(content, workflowNameFromNotificationDestination(dest))

	// Gmail only: every other registered connector is excluded for this send.
	var excluded []string
	for _, name := range nm.ListConnectors() {
		if name != "gmail" {
			excluded = append(excluded, name)
		}
	}
	message := strings.TrimSpace(body)
	if message == "" {
		message = subject
	}
	results := nm.SendUserNotificationSync(ctx, message, "", dest, excluded...)
	results = explainMissingGmail(results, true, excluded, services.GetGmailService())

	out := map[string]interface{}{"status": "failed", "to": to}
	if len(content.CC) > 0 {
		out["cc"] = content.CC
	}
	for _, r := range results {
		if r.Channel != "gmail" {
			continue
		}
		if r.OK && r.MsgID != "" {
			out["status"], out["message_id"] = "delivered", r.MsgID
			delete(out, "error")
			break
		}
		if r.Err != "" {
			out["error"] = r.Err
		}
	}
	encoded, _ := json.Marshal(out)
	return string(encoded), nil
}
