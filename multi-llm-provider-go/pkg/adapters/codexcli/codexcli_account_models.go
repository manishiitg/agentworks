package codexcli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/internal/procshutdown"
)

// AccountModel is one model returned by Codex app-server `model/list` for a
// signed-in account (#6808).
type AccountModel struct {
	ID                     string
	DisplayName            string
	Description            string
	Hidden                 bool
	IsDefault              bool
	Upgrade                string
	DefaultReasoningEffort string
	ReasoningEffortLevels  []string
	AccountType            string
}

// ListAccountModels initializes an isolated Codex app-server solely to read the
// models offered to the account in environment via `model/list`. It never
// creates a thread, sends a prompt, or reads ambient credentials outside
// environment.
func ListAccountModels(ctx context.Context, environment []string) ([]AccountModel, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	dir, err := os.MkdirTemp("", "codex-account-models-*")
	if err != nil {
		return nil, "", err
	}
	defer os.RemoveAll(dir)

	cmd := exec.CommandContext(ctx, "codex", "-c", "check_for_update_on_startup=false", "app-server", "--listen", "stdio://")
	cmd.Dir = dir
	cmd.Env = append([]string{}, environment...)
	procshutdown.SetGroup(cmd)
	procshutdown.KillGroupOnCancel(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, "", err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, "", err
	}
	if err = cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, "", fmt.Errorf("codex app-server start: %w", err)
	}

	r := &codexRPC{
		cmd:     cmd,
		stdin:   stdin,
		pending: make(map[string]chan codexRPCMessage),
		events:  make(chan codexRPCMessage, 128),
		done:    make(chan struct{}),
		exited:  make(chan struct{}),
		stop:    cancel,
	}
	go r.read(stdout)
	go func() { err := cmd.Wait(); r.finish(err); close(r.exited) }()
	defer r.close()

	if err = r.call(ctx, "initialize", map[string]any{
		"clientInfo":   map[string]string{"name": "agentworks_models", "version": "1"},
		"capabilities": map[string]any{"experimentalApi": true},
	}, nil); err != nil {
		return nil, "", fmt.Errorf("codex app-server initialize: %w", err)
	}
	if err = r.write(map[string]any{"method": "initialized"}); err != nil {
		return nil, "", fmt.Errorf("codex app-server initialized: %w", err)
	}

	return listCodexAccountModelsRPC(ctx, r)
}

func listCodexAccountModelsRPC(ctx context.Context, r *codexRPC) ([]AccountModel, string, error) {
	accountType := ""
	var accountResp struct {
		Account *struct {
			Type string `json:"type"`
		} `json:"account"`
	}
	if r.call(ctx, "account/read", map[string]any{"refreshToken": false}, &accountResp) == nil && accountResp.Account != nil {
		accountType = strings.TrimSpace(accountResp.Account.Type)
	}

	var (
		models  []AccountModel
		rawRows []json.RawMessage
		seen    = map[string]bool{}
		cursor  = ""
	)
	for page := 0; page < 10; page++ {
		params := map[string]any{"includeHidden": false}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var pageRaw json.RawMessage
		if err := r.call(ctx, "model/list", params, &pageRaw); err != nil {
			return nil, "", fmt.Errorf("codex app-server model/list: %w", err)
		}
		rawRows = append(rawRows, pageRaw)

		var resp struct {
			Data []struct {
				ID                        string `json:"id"`
				Model                     string `json:"model"`
				DisplayName               string `json:"displayName"`
				Description               string `json:"description"`
				Hidden                    bool   `json:"hidden"`
				IsDefault                 bool   `json:"isDefault"`
				Upgrade                   string `json:"upgrade"`
				DefaultReasoningEffort    string `json:"defaultReasoningEffort"`
				SupportedReasoningEfforts []struct {
					ReasoningEffort string `json:"reasoningEffort"`
				} `json:"supportedReasoningEfforts"`
			} `json:"data"`
			NextCursor *string `json:"nextCursor"`
		}
		if err := json.Unmarshal(pageRaw, &resp); err != nil {
			return nil, "", fmt.Errorf("decode codex model/list: %w", err)
		}
		for _, entry := range resp.Data {
			id := strings.TrimSpace(entry.ID)
			if id == "" {
				id = strings.TrimSpace(entry.Model)
			}
			if id == "" || entry.Hidden {
				continue
			}
			// Owner decision (2026-10-04): OpenAI refuses gpt-5.3-codex-spark
			// for Codex signed in with a ChatGPT account.
			if strings.EqualFold(id, "gpt-5.3-codex-spark") && strings.EqualFold(accountType, "chatgpt") {
				continue
			}
			key := strings.ToLower(id)
			if seen[key] {
				continue
			}
			seen[key] = true
			levels := make([]string, 0, len(entry.SupportedReasoningEfforts))
			for _, opt := range entry.SupportedReasoningEfforts {
				if effort := strings.TrimSpace(opt.ReasoningEffort); effort != "" {
					levels = append(levels, effort)
				}
			}
			models = append(models, AccountModel{
				ID:                     id,
				DisplayName:            strings.TrimSpace(entry.DisplayName),
				Description:            strings.TrimSpace(entry.Description),
				Hidden:                 entry.Hidden,
				IsDefault:              entry.IsDefault,
				Upgrade:                strings.TrimSpace(entry.Upgrade),
				DefaultReasoningEffort: strings.TrimSpace(entry.DefaultReasoningEffort),
				ReasoningEffortLevels:  levels,
				AccountType:            accountType,
			})
		}
		if resp.NextCursor == nil || strings.TrimSpace(*resp.NextCursor) == "" {
			break
		}
		cursor = strings.TrimSpace(*resp.NextCursor)
	}

	rawJSON, _ := json.Marshal(rawRows)
	return models, string(rawJSON), nil
}
