package codexcli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/llmerrors"
)

// codexErrorInfoServerOverloaded is the structured code Codex records on a failed turn
// (task_complete.error.codex_error_info) when the selected model is at capacity.
const codexErrorInfoServerOverloaded = "server_overloaded"

// CodexTurnError is a turn Codex itself failed (its API refused or could not serve the
// request). It is read from Codex's structured records only: the rollout's task_complete
// error object (message and codex_error_info), the app-server's turn error and the
// `turn.failed` event on `exec --json` stdout. Terminal text is never matched.
type CodexTurnError struct {
	Message string // the provider's message, unwrapped
	Info    string // codex_error_info code when Codex gives one ("" otherwise)
	Status  int    // the upstream HTTP status when Codex gives one
	Details string // Codex's fuller reason (additionalDetails or a retried request's error)
	Model   string // the model the turn ran on, when known
	Version string // the Codex CLI version, when known
	// ModelListed: whether the account's Codex model list offers Model
	// (checked after a rejected request): "yes", "no" or "" when unchecked.
	ModelListed string
	// Account: how Codex is signed in ("ChatGPT plus", "API key"), when checked.
	Account string
}

func (e *CodexTurnError) Error() string {
	if e.Capacity() {
		return "codex-cli model at capacity: " + e.Message + " (try again shortly or pick a different model)"
	}
	if e.ModelListed == "no" {
		cli := "this Codex CLI"
		if e.Version != "" {
			cli = "Codex CLI " + e.Version
		}
		return fmt.Sprintf("codex-cli model not available: %s is not offered to this Codex account%s on %s (Codex said: %s). Pick another model; if the model is new, update Codex CLI", e.Model, e.accountNote(), cli, e.reason())
	}
	if e.Info == "modelNotFound" {
		return "codex-cli model not available: " + e.reason() + " (pick another model)"
	}
	if e.Info == "unauthorized" || e.Status == 401 {
		return "codex-cli not signed in: " + e.reason() + " (sign in to Codex again)"
	}
	if e.ModelListed == "yes" {
		return fmt.Sprintf("codex-cli request rejected: %s (the model %s is available to this Codex account%s, so it is not a model or plan problem; Codex refused something else in the request)", e.reason(), e.Model, e.accountNote())
	}
	return "codex-cli turn failed: " + e.reason()
}

func (e *CodexTurnError) accountNote() string {
	if e.Account == "" {
		return ""
	}
	return " (" + e.Account + ")"
}

// reason is Codex's message plus the HTTP status and fuller details when they add something.
func (e *CodexTurnError) reason() string {
	reason := strings.TrimSpace(e.Message)
	if e.Status != 0 && !strings.Contains(reason, fmt.Sprint(e.Status)) {
		reason = fmt.Sprintf("%s (HTTP %d)", reason, e.Status)
	}
	if details := strings.TrimSpace(e.Details); details != "" && !strings.Contains(reason, details) {
		if len(details) > 500 {
			details = details[:500] + "…"
		}
		reason += ": " + details
	}
	return reason
}

// Capacity reports whether Codex classified the failure as the model being at capacity.
func (e *CodexTurnError) Capacity() bool {
	return strings.TrimSpace(e.Info) == codexErrorInfoServerOverloaded
}

// wrapCodexTurnError wraps a CodexTurnError with a structured llmerrors.Error when Codex gave
// a known error class (modelNotFound, unlisted model, unauthorized, server_overloaded) so
// downstream classification never falls back to kind=unknown. Unwrap preserves errors.As(*CodexTurnError).
func wrapCodexTurnError(err error) error {
	var turnErr *CodexTurnError
	if !errors.As(err, &turnErr) || turnErr == nil {
		return err
	}
	var already *llmerrors.Error
	if errors.As(err, &already) {
		return err
	}
	var kind llmerrors.Kind
	switch {
	case turnErr.Capacity():
		kind = llmerrors.KindRateLimit
	case turnErr.ModelListed == "no" || turnErr.Info == "modelNotFound":
		kind = llmerrors.KindModelNotFound
	case turnErr.Info == "unauthorized" || turnErr.Status == 401:
		kind = llmerrors.KindAuth
	default:
		return err
	}
	return &llmerrors.Error{
		Kind:     kind,
		Provider: "codex-cli",
		Model:    turnErr.Model,
		Status:   turnErr.Status,
		Err:      turnErr,
	}
}

// codexRejectedRequest: a failure that may mean the account can't use the model
// (Codex reports a refused request as badRequest, modelNotFound or a 400/403/404).
func codexRejectedRequest(e *CodexTurnError) bool {
	switch e.Info {
	case "badRequest", "modelNotFound":
		return true
	}
	return e.Status == 400 || e.Status == 403 || e.Status == 404
}

// classifyCodexTurnError asks the app-server whether this account is offered the
// turn's model, so a bare "Bad Request" says whether the model or the request is
// the problem (#5679), and logs the decision.
func (c *CodexCLIAdapter) classifyCodexTurnError(ctx context.Context, r *codexRPC, owner, thread, turn string, e *CodexTurnError) {
	if codexRejectedRequest(e) && e.Model != "" && r != nil {
		listCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		listed, err := codexAccountOffersModel(listCtx, r, e.Model)
		e.Account = codexAccountKind(listCtx, r)
		cancel()
		switch {
		case err != nil:
			if c.logger != nil {
				c.logger.Infof("[CODEX_TURN] owner=%s thread=%s turn=%s event=model_list_failed model=%s err=%q", owner, thread, turn, e.Model, err.Error())
			}
		case listed:
			e.ModelListed = "yes"
		default:
			e.ModelListed = "no"
		}
	}
	if c.logger != nil {
		c.logger.Infof("[CODEX_TURN] owner=%s thread=%s turn=%s event=turn_failed model=%s cli_version=%s info=%s http_status=%d model_listed=%s account=%q has_details=%t reason=%q", owner, thread, turn, e.Model, e.Version, e.Info, e.Status, e.ModelListed, e.Account, e.Details != "", e.Message)
	}
}

// codexAccountOffersModel pages model/list (hidden models included) for model.
func codexAccountOffersModel(ctx context.Context, r *codexRPC, model string) (bool, error) {
	cursor := ""
	for page := 0; page < 10; page++ {
		params := map[string]any{"includeHidden": true}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var result struct {
			Data []struct {
				ID    string `json:"id"`
				Model string `json:"model"`
			} `json:"data"`
			NextCursor *string `json:"nextCursor"`
		}
		if err := r.call(ctx, "model/list", params, &result); err != nil {
			return false, err
		}
		for _, entry := range result.Data {
			if strings.EqualFold(entry.ID, model) || strings.EqualFold(entry.Model, model) {
				return true, nil
			}
		}
		if result.NextCursor == nil || *result.NextCursor == "" {
			return false, nil
		}
		cursor = *result.NextCursor
	}
	return false, nil
}

// codexAccountKind: how Codex is signed in, without the email ("ChatGPT plus", "API key").
func codexAccountKind(ctx context.Context, r *codexRPC) string {
	var result struct {
		Account *struct {
			Type string `json:"type"`
			Plan string `json:"planType"`
		} `json:"account"`
	}
	if r.call(ctx, "account/read", map[string]any{}, &result) != nil || result.Account == nil {
		return ""
	}
	switch result.Account.Type {
	case "chatgpt":
		return strings.TrimSpace("ChatGPT " + result.Account.Plan)
	case "apiKey":
		return "API key"
	}
	return result.Account.Type
}
