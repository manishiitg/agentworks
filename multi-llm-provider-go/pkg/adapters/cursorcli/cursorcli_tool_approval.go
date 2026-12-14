package cursorcli

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/internal/nativeinput"
)

// cursorToolApprovalRequest is SDK 1.6's ToolApprovalRequest: shell, write, delete, read (outside the workspace)
// or mcp. New kinds may come in minor releases; those are refused.
type cursorToolApprovalRequest struct {
	Kind             string          `json:"kind"`
	Command          string          `json:"command"`
	WorkingDirectory string          `json:"workingDirectory"`
	Path             string          `json:"path"`
	IsNewFile        bool            `json:"isNewFile"`
	Diff             string          `json:"diff"`
	ServerName       string          `json:"serverName"`
	ToolName         string          `json:"toolName"`
	Args             json.RawMessage `json:"args"`
	Reason           string          `json:"reason"`
}

const cursorApprovalDetailMax = 4000

func cursorApprovalClip(text string) string {
	text = strings.TrimSpace(text)
	if len(text) > cursorApprovalDetailMax {
		return text[:cursorApprovalDetailMax] + "\n…"
	}
	return text
}

// cursorToolApprovalDescription is the card text for one request; ok is false for a kind it does not know.
func cursorToolApprovalDescription(r cursorToolApprovalRequest) (string, bool) {
	var b strings.Builder
	switch r.Kind {
	case "shell":
		if strings.TrimSpace(r.Command) == "" {
			return "", false
		}
		fmt.Fprintf(&b, "Allow Cursor to run this command?\n\n%s", cursorApprovalClip(r.Command))
		if r.WorkingDirectory != "" {
			fmt.Fprintf(&b, "\n\nIn: %s", r.WorkingDirectory)
		}
	case "write":
		if r.Path == "" {
			return "", false
		}
		verb := "change"
		if r.IsNewFile {
			verb = "create"
		}
		fmt.Fprintf(&b, "Allow Cursor to %s %s?", verb, r.Path)
		if diff := cursorApprovalClip(r.Diff); diff != "" {
			fmt.Fprintf(&b, "\n\n%s", diff)
		}
	case "delete":
		if r.Path == "" {
			return "", false
		}
		fmt.Fprintf(&b, "Allow Cursor to delete %s?", r.Path)
	case "read":
		if r.Path == "" {
			return "", false
		}
		fmt.Fprintf(&b, "Allow Cursor to read %s? It is outside the project.", r.Path)
	case "mcp":
		if r.ToolName == "" {
			return "", false
		}
		fmt.Fprintf(&b, "Allow Cursor to run %s from %s?", r.ToolName, r.ServerName)
		if args := cursorApprovalClip(string(r.Args)); args != "" && args != "null" && args != "{}" {
			fmt.Fprintf(&b, "\n\n%s", args)
		}
	default:
		return "", false
	}
	if reason := strings.TrimSpace(r.Reason); reason != "" {
		fmt.Fprintf(&b, "\n\nWhy it asks: %s", cursorApprovalClip(reason))
	}
	return b.String(), true
}

// cursorToolApproval asks the attending person about one operation Auto-review would refuse. Anything but an
// explicit Allow (Deny, no answer, a cancelled turn, an unknown kind) rejects it, and the reason reaches the model.
func cursorToolApproval(ctx context.Context, owner string, raw json.RawMessage) (bool, string) {
	var request cursorToolApprovalRequest
	if json.Unmarshal(raw, &request) != nil {
		log.Printf("[NATIVE_APPROVAL] provider=cursor-cli session=%s kind=unknown action=decline reason=unreadable", owner)
		return false, "Not done: the approval request could not be read."
	}
	description, ok := cursorToolApprovalDescription(request)
	if !ok {
		log.Printf("[NATIVE_APPROVAL] provider=cursor-cli session=%s kind=%s action=decline reason=unknown_kind", owner, request.Kind)
		return false, "Not done: this kind of action can't be approved here."
	}
	allowed, err := nativeinput.ApproveCommand(ctx, description)
	if err != nil {
		log.Printf("[NATIVE_APPROVAL] provider=cursor-cli session=%s kind=%s action=decline reason=not_answered", owner, request.Kind)
		if text, ok := llmtypes.HostRedirectText(err); ok {
			return false, text
		}
		return false, "Not done: no answer. Ask again in chat when you are ready."
	}
	if !allowed {
		log.Printf("[NATIVE_APPROVAL] provider=cursor-cli session=%s kind=%s action=decline reason=denied", owner, request.Kind)
		return false, "Not done: the person chose Deny."
	}
	log.Printf("[NATIVE_APPROVAL] provider=cursor-cli session=%s kind=%s action=accept", owner, request.Kind)
	return true, ""
}
