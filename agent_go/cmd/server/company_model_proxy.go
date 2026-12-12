package server

// Company AI accounts on the Mac (PLAT-856-441, part B): a person uses their server's AI login from the Mac app.
// The login never leaves the server: it is the server's own key, its Cursor account (through the Cursor relay), or
// a login held by the server's model proxy (model_proxy_sidecar.go), lent only while the admin's lend-<program>
// switch is on. The server checks who may use it, the allowed models (moving a request to an allowed one) and the
// limits, and records the usage. On the Mac, the program runs locally (its tools and files stay on the Mac) with a
// placeholder login and sends its model requests to the Mac's own backend, which forwards them over the saved
// connection: Claude Code via ANTHROPIC_BASE_URL, Codex via openai_base_url in the account's own config, Muse via
// its endpoint setting, Cursor via CURSOR_BACKEND_URL.
import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/costledger"
	"github.com/manishiitg/mcpagent/llm"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// companyProxyModels is each program the server can lend through its model proxy, and the model names it may ask for.
var companyProxyModels = map[string]string{"muse-cli": "muse-", "codex-cli": "gpt-", "claude-code": "claude-", "cursor-cli": "", "pi-cli": ""}

// companyProxyPaths are the only proxy routes a program needs.
var companyProxyPaths = map[string]bool{"responses": true, "chat/completions": true, "models": true, "messages": true, "messages/count_tokens": true}

// companyProxyHeaders are the request headers a program's API needs passed through (Anthropic's version and betas).
var companyProxyHeaders = []string{"Accept", "Anthropic-Version", "Anthropic-Beta", "Openai-Beta"}

// copyProxyHeaders copies request headers a program's API needs passed through.
func copyProxyHeaders(to, from *http.Request) {
	for _, name := range companyProxyHeaders {
		if value := from.Header.Get(name); value != "" {
			to.Header.Set(name, value)
		}
	}
}

// rejectProxyWebSocketUpgrade returns 426 Upgrade Required when a CLI (such as Codex) attempts a WebSocket
// upgrade or GET against the POST-only /v1/responses endpoint. Forwarding it over plain HTTP causes the upstream
// model proxy to reply 400 Bad Request, which aborts the turn instead of falling back to HTTP POST (#5741).
func rejectProxyWebSocketUpgrade(w http.ResponseWriter, r *http.Request, path string) bool {
	if path != "responses" {
		return false
	}
	if r.Method == http.MethodGet || strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		w.Header().Set("Upgrade", "HTTP/1.1")
		w.Header().Set("Connection", "close")
		desktopJSONError(w, http.StatusUpgradeRequired, "WebSocket upgrade is not supported; use HTTP POST.")
		return true
	}
	return false
}

// proxyCallerKey is the key a program on the Mac presents: a Bearer token, or Anthropic's x-api-key.
func proxyCallerKey(r *http.Request) string {
	if key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "); key != "" && key != r.Header.Get("Authorization") {
		return key
	}
	return r.Header.Get("X-Api-Key")
}

// companyProxyClient streams replies for as long as a turn runs.
var companyProxyClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// copyProxyResponse passes a reply through as it arrives (streamed model output included). Everything written also
// goes to tap, when given.
func copyProxyResponse(w http.ResponseWriter, resp *http.Response, tap io.Writer) {
	for _, name := range []string{"Content-Type", "Cache-Control"} {
		if value := resp.Header.Get(name); value != "" {
			w.Header().Set(name, value)
		}
	}
	w.WriteHeader(resp.StatusCode)
	if resp.StatusCode >= 400 {
		// A refusal says why in its body; log the start of it (an error message, never a key) so a failing program
		// is not blind.
		head := make([]byte, 300)
		n, _ := io.ReadFull(resp.Body, head)
		log.Printf("[MODEL_PROXY] event=upstream_refused host=%s status=%d reason=upstream_error detail=%q", resp.Request.URL.Host, resp.StatusCode, strings.TrimSpace(string(head[:n])))
		_, _ = w.Write(head[:n])
	}
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 32<<10)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if tap != nil {
				_, _ = tap.Write(buf[:n])
			}
			if _, writeErr := w.Write(buf[:n]); writeErr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

// readProxyRequest reads a model request and checks it asks for one of the program's models.
func readProxyRequest(r *http.Request, provider string) ([]byte, string, error) {
	if r.Method != http.MethodPost {
		return nil, "", nil
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
	if err != nil {
		return nil, "", err
	}
	var request struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(body, &request) != nil || strings.TrimSpace(request.Model) == "" || !strings.HasPrefix(request.Model, companyProxyModels[provider]) {
		return nil, "", fmt.Errorf("this account only runs %s models", providerAccountProductName(provider))
	}
	return body, request.Model, nil
}

// proxyUsage keeps the final usage of a Responses reply as it streams past: the whole body of a plain JSON reply, or
// the "response.completed" (or "response.incomplete" / "response.failed") event of a stream.
type proxyUsage struct {
	stream       bool
	line         []byte
	final        []byte
	partial      bool
	anthropic    anthropicUsage
	sawAnthropic bool
	model        string
}

// anthropicUsage is Anthropic's usage block; output_tokens in a stream is the running total, so the largest wins.
type anthropicUsage struct {
	Input       int `json:"input_tokens"`
	Output      int `json:"output_tokens"`
	CacheRead   int `json:"cache_read_input_tokens"`
	CacheCreate int `json:"cache_creation_input_tokens"`
}

func (a *anthropicUsage) add(next anthropicUsage) {
	a.Input, a.CacheRead, a.CacheCreate = max(a.Input, next.Input), max(a.CacheRead, next.CacheRead), max(a.CacheCreate, next.CacheCreate)
	a.Output = max(a.Output, next.Output)
}

func (u *proxyUsage) Write(p []byte) (int, error) {
	if !u.stream {
		if len(u.final)+len(p) <= 16<<20 {
			u.final = append(u.final, p...)
		} else {
			u.partial = true
		}
		return len(p), nil
	}
	for _, b := range p {
		if b != '\n' {
			if len(u.line) < 16<<20 {
				u.line = append(u.line, b)
			}
			continue
		}
		if data, ok := bytes.CutPrefix(u.line, []byte("data:")); ok {
			switch {
			// A reply that ends incomplete or failed still used tokens and carries its usage the same way.
			case bytes.Contains(data, []byte(`"response.completed"`)), bytes.Contains(data, []byte(`"response.incomplete"`)), bytes.Contains(data, []byte(`"response.failed"`)):
				u.final = append([]byte(nil), bytes.TrimSpace(data)...)
			case bytes.Contains(data, []byte(`"prompt_tokens"`)) && bytes.Contains(data, []byte(`"usage"`)):
				// OpenAI Chat Completions stream: final chunk carries usage.prompt_tokens / completion_tokens.
				u.final = append([]byte(nil), bytes.TrimSpace(data)...)
			case bytes.Contains(data, []byte(`"message_start"`)), bytes.Contains(data, []byte(`"message_delta"`)):
				// Anthropic: input usage arrives with message_start, output usage with the last message_delta.
				var event struct {
					Message struct {
						Model string         `json:"model"`
						Usage anthropicUsage `json:"usage"`
					} `json:"message"`
					Usage anthropicUsage `json:"usage"`
				}
				if json.Unmarshal(bytes.TrimSpace(data), &event) == nil {
					if m := strings.TrimSpace(event.Message.Model); m != "" {
						u.model = m
					}
					u.anthropic.add(event.Message.Usage)
					u.anthropic.add(event.Usage)
					u.sawAnthropic = true
				}
			}
		}
		u.line = u.line[:0]
	}
	return len(p), nil
}

// servedModel returns the actual model reported by the upstream reply, if any.
func (u *proxyUsage) servedModel() string {
	if strings.TrimSpace(u.model) != "" {
		return strings.TrimSpace(u.model)
	}
	if u.partial || len(u.final) == 0 {
		return ""
	}
	var reply struct {
		Model    string `json:"model"`
		Response *struct {
			Model string `json:"model"`
		} `json:"response"`
		Message *struct {
			Model string `json:"model"`
		} `json:"message"`
	}
	if json.Unmarshal(u.final, &reply) != nil {
		return ""
	}
	if reply.Response != nil && strings.TrimSpace(reply.Response.Model) != "" {
		return strings.TrimSpace(reply.Response.Model)
	}
	if reply.Message != nil && strings.TrimSpace(reply.Message.Model) != "" {
		return strings.TrimSpace(reply.Message.Model)
	}
	return strings.TrimSpace(reply.Model)
}

// tokens reads input, output, reasoning and cached-input tokens from the reply's usage.
func (u *proxyUsage) tokens() (input, output, reasoning, cached int, ok bool) {
	if u.sawAnthropic {
		a := u.anthropic
		return a.Input + a.CacheRead + a.CacheCreate, a.Output, 0, a.CacheRead, true
	}
	var plain struct {
		Type  string         `json:"type"`
		Usage anthropicUsage `json:"usage"`
	}
	if !u.stream && json.Unmarshal(u.final, &plain) == nil && plain.Type == "message" {
		a := plain.Usage
		return a.Input + a.CacheRead + a.CacheCreate, a.Output, 0, a.CacheRead, true
	}
	var reply struct {
		Response *struct {
			Usage json.RawMessage `json:"usage"`
		} `json:"response"`
		Usage json.RawMessage `json:"usage"`
	}
	if u.partial || json.Unmarshal(u.final, &reply) != nil {
		return 0, 0, 0, 0, false
	}
	raw := reply.Usage
	if reply.Response != nil {
		raw = reply.Response.Usage
	}
	var usage struct {
		Input   int `json:"input_tokens"`
		Output  int `json:"output_tokens"`
		Details struct {
			Cached int `json:"cached_tokens"`
		} `json:"input_tokens_details"`
		OutputDetails struct {
			Reasoning int `json:"reasoning_tokens"`
		} `json:"output_tokens_details"`
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		PromptDetails    struct {
			Cached int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
		CompletionDetails struct {
			Reasoning int `json:"reasoning_tokens"`
		} `json:"completion_tokens_details"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &usage) != nil {
		return 0, 0, 0, 0, false
	}
	if usage.Input == 0 && usage.Output == 0 && (usage.PromptTokens > 0 || usage.CompletionTokens > 0) {
		return usage.PromptTokens, usage.CompletionTokens, usage.CompletionDetails.Reasoning, usage.PromptDetails.Cached, true
	}
	return usage.Input, usage.Output, usage.OutputDetails.Reasoning, usage.Details.Cached, true
}

// GET/POST /api/model-proxy/{provider}/v1/{path} — on the server: a person's model request on the server's account,
// under the same rules as a chat on that account here: who may use it, its allowed models and the person's token
// limits; the tokens are recorded to the person.
func (api *StreamingAPI) handleCompanyModelProxy(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireSignedIn(w, r)
	if !ok {
		return
	}
	// Only a person's own sign-in (the Mac app's connection), never an access token such as an MCP or project token,
	// which agents on this server hold.
	if u := GetUserFromContext(r.Context()); u == nil || u.AccessToken != nil {
		desktopJSONError(w, 403, "Use the Mac app's connection to this server.")
		return
	}
	provider, path := mux.Vars(r)["provider"], mux.Vars(r)["path"]
	// The person's own login signed in once on this server comes first (personal_server_login.go): their Mac uses the
	// same login as their server agents. The answer says so, and the Mac names the account as theirs.
	own, hasOwn := ownServerLoginAccount(r.Context(), caller, provider)
	hasOwn = hasOwn && providerEnabled(provider)
	if _, offered := companyProxyModels[provider]; !hasOwn && (!offered || !providerEnabled(provider) || companyLendingLabel(r.Context(), provider) == "") {
		reason := "not_lent"
		if !offered {
			reason = "provider_unsupported"
		} else if !providerEnabled(provider) {
			reason = "provider_disabled"
		} else if provider == "pi-cli" && lendingOn(provider) {
			if _, piReason := piCompanyGatewayReady(r.Context()); piReason != "" {
				reason = piReason
			}
		}
		logOnChange("model_proxy|offer_refused|"+caller+"|"+provider+"|"+reason,
			"[MODEL_PROXY] event=offer_refused person=%s provider=%s path=%s reason=%s", caller, provider, path, reason)
		desktopJSONError(w, 404, "This server does not offer its "+providerAccountProductName(provider)+" account for use on your Mac.")
		return
	}
	if !companyProxyPaths[path] {
		desktopJSONError(w, 404, "Not found.")
		return
	}
	if hasOwn {
		w.Header().Set(serverLoginAccountHeader, "own")
		api.forwardToPersonalProxy(w, r, own, path, "mac")
		return
	}
	account := "global:" + provider
	if _, err := api.admitProviderAccount(r.Context(), providerAccountScope{Principal: caller}, provider, account); err != nil {
		status := admissionStatus(err)
		if r.Method == http.MethodGet && path == "models" && status == http.StatusForbidden {
			w.Header().Set("X-AgentWorks-Model-Offer", "not_offered")
		}
		logOnChange("model_proxy|offer_refused|"+caller+"|"+provider+"|not_admitted",
			"[MODEL_PROXY] event=offer_refused person=%s provider=%s path=%s status=%d reason=not_admitted error=%v", caller, provider, path, status, err)
		desktopJSONError(w, status, err.Error())
		return
	}
	if provider == "pi-cli" && path == "models" {
		_, offeredModels, reason := piCompanyAllowedCatalog(r.Context(), caller)
		if reason != "" {
			status := http.StatusNotFound
			if reason == "no_allowed_models" {
				status = http.StatusForbidden
				w.Header().Set("X-AgentWorks-Model-Offer", "not_offered")
			}
			logOnChange("model_proxy|offer_refused|"+caller+"|pi-cli|"+reason,
				"[MODEL_PROXY] event=offer_refused person=%s provider=pi-cli path=models status=%d reason=%s", caller, status, reason)
			desktopJSONError(w, status, "This server does not offer any Pi models for your account.")
			return
		}
		logOnChange("model_proxy|offered|"+caller+"|pi-cli|"+strings.Join(offeredModels, ","),
			"[MODEL_PROXY] event=offered person=%s provider=pi-cli models=%d", caller, len(offeredModels))
		data := make([]map[string]string, 0, len(offeredModels))
		for _, id := range offeredModels {
			data = append(data, map[string]string{"id": id, "object": "model"})
		}
		desktopJSON(w, map[string]any{"object": "list", "data": data})
		return
	}
	// A key or Cursor relay has no proxy model list: the Mac only asks whether the program is offered.
	if path == "models" && (companyLendsDirectly(r.Context(), provider) != "" || provider == "cursor-cli") {
		desktopJSON(w, map[string]any{"object": "list", "data": []map[string]string{{"id": provider, "object": "model"}}})
		return
	}
	if provider == "cursor-cli" {
		desktopJSONError(w, 404, "Not found.")
		return
	}
	if rejectProxyWebSocketUpgrade(w, r, path) {
		return
	}
	body, model, err := readProxyRequest(r, provider)
	if err != nil {
		log.Printf("[MODEL_PROXY] event=request_refused person=%s provider=%s reason=invalid_request error=%v", caller, provider, err)
		desktopJSONError(w, 400, err.Error())
		return
	}
	var (
		base       string
		sign       func(*http.Request)
		configured bool
	)
	if provider == "pi-cli" {
		canonicalModel, upstreamModel, piBase, piSign, piReason := resolvePiCompanyUpstream(r.Context(), model)
		if piReason != "" {
			log.Printf("[MODEL_PROXY] event=request_refused person=%s provider=pi-cli model=%s reason=%s", caller, model, piReason)
			desktopJSONError(w, 400, "Model "+model+" is not available on this server's Pi gateway.")
			return
		}
		model = canonicalModel
		base, sign, configured = piBase, piSign, true
		if err := checkAccountModel(withModelLimitPerson(r.Context(), caller), provider, account, model); err != nil {
			allowed, _, _ := accountAllowedModels(withModelLimitPerson(r.Context(), caller), provider, account)
			substitute := allowedSubstitute(model, allowed)
			subCanon, subUpstream, subBase, subSign, subReason := resolvePiCompanyUpstream(r.Context(), substitute)
			rewritten, rewriteErr := withProxyModel(body, subUpstream)
			if substitute == "" || subReason != "" || rewriteErr != nil {
				log.Printf("[MODEL_PROXY] event=model_refused person=%s provider=pi-cli model=%s reason=model_not_allowed error=%v", caller, model, err)
				desktopJSONError(w, 400, err.Error())
				return
			}
			logOnChange("model_proxy|substituted|"+caller+"|pi-cli|"+model+"|"+subCanon,
				"[MODEL_PROXY] event=model_substituted person=%s provider=pi-cli requested=%s substituted=%s reason=model_not_allowed",
				caller, model, subCanon)
			body, model, upstreamModel, base, sign = rewritten, subCanon, subUpstream, subBase, subSign
		}
		if upstreamModel != "" {
			if rewritten, rewriteErr := withProxyModel(body, upstreamModel); rewriteErr == nil {
				body = rewritten
			}
		}
	} else {
		base, sign, configured = companyUpstream(r.Context(), provider)
		if !configured {
			desktopJSONError(w, 404, "This server does not offer its "+providerAccountProductName(provider)+" account for use on your Mac.")
			return
		}
		if err := checkAccountModel(withModelLimitPerson(r.Context(), caller), provider, account, model); err != nil {
			// A program also asks for models nobody picked (Muse's background model, its model id without the
			// contributor suffix, Claude's small model): like a chat on this server, the request moves to an allowed
			// model instead of failing the whole turn. Only an allowed model ever runs.
			allowed, _, _ := accountAllowedModels(withModelLimitPerson(r.Context(), caller), provider, account)
			substitute := allowedSubstitute(model, allowed)
			rewritten, rewriteErr := withProxyModel(body, substitute)
			if substitute == "" || rewriteErr != nil {
				log.Printf("[MODEL_PROXY] event=model_refused person=%s provider=%s model=%s reason=model_not_allowed error=%v", caller, provider, model, err)
				desktopJSONError(w, 400, err.Error())
				return
			}
			logOnChange("model_proxy|substituted|"+caller+"|"+provider+"|"+model+"|"+substitute,
				"[MODEL_PROXY] event=model_substituted person=%s provider=%s requested=%s substituted=%s reason=model_not_allowed",
				caller, provider, model, substitute)
			body, model = rewritten, substitute
		}
	}
	_ = configured
	// A model whose own token limit the person has used up is refused like on the server (a chat there is moved to
	// another allowed model; here the program picked the model, so it is told to pick another).
	if model != "" {
		allowed, _, _ := accountAllowedModels(withModelLimitPerson(r.Context(), caller), provider, account)
		// capped: another allowed model is left; limitErr: none is. Either way this model is used up.
		if _, capped, limitErr := applyModelTokenLimit(withModelLimitPerson(r.Context(), caller), provider, account, model, allowed); modelLimitRefuses(capped, limitErr) {
			desktopJSONError(w, 429, "You have used your token limit for "+model+" on this account. Pick another model.")
			return
		}
	}
	if isProxyGenerationPath(path) {
		if maxEffort := accountMaxEffort(r.Context(), provider, account); maxEffort != "" && len(body) > 0 {
			if rewritten, requestedEffort, clamped := withProxyMaxEffort(body, provider, maxEffort); clamped {
				logOnChange("model_proxy|effort_clamped|"+caller+"|"+provider+"|"+requestedEffort+"|"+maxEffort,
					"[MODEL_PROXY] event=effort_clamped person=%s provider=%s requested=%q clamped=%s max_effort=%s",
					caller, provider, requestedEffort, maxEffort, maxEffort)
				body = rewritten
			}
		}
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, base+"/"+path, bytes.NewReader(body))
	if err != nil {
		desktopJSONError(w, 500, "Cannot reach the model proxy.")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	copyProxyHeaders(req, r)
	sign(req)
	started := time.Now()
	resp, err := companyProxyClient.Do(req)
	if err != nil {
		log.Printf("[MODEL_PROXY] event=upstream_failed person=%s provider=%s path=%s reason=proxy_unreachable error=%v", caller, provider, path, err)
		desktopJSONError(w, 502, "The server's model proxy is not answering.")
		return
	}
	defer resp.Body.Close()
	usage := &proxyUsage{stream: strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream")}
	copyProxyResponse(w, resp, usage)
	if model == "" {
		return
	}
	input, output, reasoning, cached, counted := usage.tokens()
	served := usage.servedModel()
	if provider == "pi-cli" && served != "" && !strings.Contains(served, "/") {
		if provPrefix, _, ok := strings.Cut(model, "/"); ok && provPrefix != "" {
			served = provPrefix + "/" + served
		}
	}
	effectiveModel := firstNonEmptyTrimmed(served, model)
	if served != "" && !strings.EqualFold(served, model) {
		log.Printf("[MODEL_PROXY] event=model_mismatch person=%s provider=%s requested=%s actual=%s", caller, provider, model, served)
	}
	log.Printf("[MODEL_PROXY] %s used the server's %s account from the Mac: %s %s -> %d (%s) tokens in=%d out=%d cached=%d counted=%v", caller, provider, effectiveModel, path, resp.StatusCode, time.Since(started).Round(time.Millisecond), input, output, cached, counted)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		accountSignIns.record(provider, account, false, "", time.Now().UTC())
	}
	if !counted || api.tokenLimitLedger() == nil {
		return
	}
	entry := costledger.Entry{
		Attribution: costledger.Attribution{AttributionVersion: costledger.AttributionVersion, ActorID: caller, Activity: "mac_app"},
		EventID:     uuid.NewString(), Timestamp: time.Now().UTC(), UserID: caller, Scope: "chat", Component: "mac_company_account",
		Provider: provider, ModelID: model, EffectiveProvider: provider, EffectiveModelID: effectiveModel, AccountID: account, LLMCallCount: 1, BillingBasis: "unpriced",
		PromptTokens: input, CompletionTokens: output, ReasoningTokens: reasoning, CacheReadTokens: cached,
		LLMGenerationDurationMS: time.Since(started).Milliseconds(),
	}
	if err := api.tokenLimitLedger().Append(entry); err != nil {
		log.Printf("[COST_LEDGER] Mac use of the %s account by %s not recorded: %v", provider, caller, err)
	}
}

// companyProxyCatalogs is where each program asks for its model catalog, relative to the root of its address. Muse's
// full-screen program will not start without it (exec does not need it). The catalog carries each model's settings,
// so the server serves the provider's own catalog, which a root job on the server refreshes next to the proxy key.
var companyProxyCatalogs = map[string]string{"muse-cli": "/muse-code/models"}

// GET /api/model-proxy/{provider}/catalog — on the server: the program's model catalog, for people who may use the
// server's account.
func (api *StreamingAPI) handleCompanyModelCatalog(w http.ResponseWriter, r *http.Request) {
	caller, ok := requireSignedIn(w, r)
	if !ok {
		return
	}
	if u := GetUserFromContext(r.Context()); u == nil || u.AccessToken != nil {
		desktopJSONError(w, 403, "Use the Mac app's connection to this server.")
		return
	}
	provider := mux.Vars(r)["provider"]
	if provider == "pi-cli" {
		if !providerEnabled("pi-cli") || companyLendingLabel(r.Context(), "pi-cli") == "" {
			logOnChange("model_proxy|catalog_refused|"+caller+"|pi-cli|not_lent",
				"[MODEL_PROXY] event=catalog_refused person=%s provider=pi-cli reason=not_lent", caller)
			desktopJSONError(w, 404, "Not found.")
			return
		}
		if _, err := api.admitProviderAccount(r.Context(), providerAccountScope{Principal: caller}, "pi-cli", "global:pi-cli"); err != nil {
			logOnChange("model_proxy|catalog_refused|"+caller+"|pi-cli|not_admitted",
				"[MODEL_PROXY] event=catalog_refused person=%s provider=pi-cli reason=not_admitted error=%v", caller, err)
			desktopJSONError(w, admissionStatus(err), err.Error())
			return
		}
		payload, _, reason := piCompanyAllowedCatalog(r.Context(), caller)
		if reason != "" {
			logOnChange("model_proxy|catalog_refused|"+caller+"|pi-cli|"+reason,
				"[MODEL_PROXY] event=catalog_refused person=%s provider=pi-cli reason=%s", caller, reason)
			status := http.StatusNotFound
			if reason == "no_allowed_models" {
				status = http.StatusForbidden
			}
			desktopJSONError(w, status, "The server has no Pi gateway models available for your account.")
			return
		}
		desktopJSON(w, payload)
		return
	}
	if companyProxyCatalogs[provider] == "" || companyLendingLabel(r.Context(), provider) == "" {
		desktopJSONError(w, 404, "Not found.")
		return
	}
	if _, err := api.admitProviderAccount(r.Context(), providerAccountScope{Principal: caller}, provider, "global:"+provider); err != nil {
		desktopJSONError(w, admissionStatus(err), err.Error())
		return
	}
	raw, err := modelProxyCatalog(r.Context(), provider)
	if err != nil && raw == nil {
		log.Printf("[MODEL_PROXY] event=catalog_unavailable provider=%s reason=read_failed error=%v", provider, err)
		desktopJSONError(w, 503, "The server has no model list for this program yet.")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(raw)
}

// GET /muse-code/models (and other programs' catalog paths) — on the Mac: the program asks at the root of its
// address, so the account is found by the key it presents; then the server's catalog is fetched over the connection.
func (api *StreamingAPI) handleDesktopModelCatalog(provider string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if host, _, err := net.SplitHostPort(r.RemoteAddr); err != nil || !net.ParseIP(host).IsLoopback() {
			desktopJSONError(w, 403, "Only programs on this Mac can use this.")
			return
		}
		records, err := loadProviderConnections(r.Context())
		if err != nil {
			desktopJSONError(w, 500, "Cannot read your accounts.")
			return
		}
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		var record *storedProviderConnection
		for i := range records {
			if records[i].ViaConnection != "" && records[i].Provider == provider && token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(records[i].Credential)) == 1 {
				record = &records[i]
			}
		}
		if record == nil {
			desktopJSONError(w, 401, "Unknown account.")
			return
		}
		c, err := desktopConnectionFor(record.OwnerUserID, record.ViaConnection)
		if err != nil {
			desktopJSONError(w, 502, "The server connection is gone. Connect to the server again in the Mac app.")
			return
		}
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, c.Server+"/api/model-proxy/"+provider+"/catalog", nil)
		if err != nil {
			desktopJSONError(w, 500, "Cannot reach the server.")
			return
		}
		resp, err := desktopServerDo(desktopHTTPClient(), record.OwnerUserID, c, req)
		if err != nil {
			desktopJSONError(w, 502, "Cannot reach "+c.Name+".")
			return
		}
		defer resp.Body.Close()
		copyProxyResponse(w, resp, nil)
	}
}

// desktopCompanyCaller checks a program on this Mac presenting a company account's own key, and returns the account
// and the server connection it runs on.
func desktopCompanyCaller(w http.ResponseWriter, r *http.Request) (storedProviderConnection, desktopConnection, bool) {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err != nil || !net.ParseIP(host).IsLoopback() {
		desktopJSONError(w, 403, "Only programs on this Mac can use this.")
		return storedProviderConnection{}, desktopConnection{}, false
	}
	records, err := loadProviderConnections(r.Context())
	if err != nil {
		desktopJSONError(w, 500, "Cannot read your accounts.")
		return storedProviderConnection{}, desktopConnection{}, false
	}
	record, ok := companyAccountOnMac(records, mux.Vars(r)["account"])
	token := proxyCallerKey(r)
	if !ok || token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(record.Credential)) != 1 {
		desktopJSONError(w, 401, "Unknown account.")
		return storedProviderConnection{}, desktopConnection{}, false
	}
	c, err := desktopConnectionFor(record.OwnerUserID, record.ViaConnection)
	if err != nil {
		desktopJSONError(w, 502, "The server connection is gone. Connect to the server again in the Mac app.")
		return storedProviderConnection{}, desktopConnection{}, false
	}
	return record, c, true
}

// companyAccountOnMac finds the Mac's account for a server's company account, by its local id.
func companyAccountOnMac(records []storedProviderConnection, id string) (storedProviderConnection, bool) {
	for _, record := range records {
		if record.ID == id && record.ViaConnection != "" {
			return record, true
		}
	}
	return storedProviderConnection{}, false
}

// localModelProxyHost is the loopback host:port of a personal single-user SSH backend
// (--listen-unix), letting local coding CLIs use company AI accounts without the Mac
// Electron bootstrap pipe (#6715).
var (
	localModelProxyHostMu sync.RWMutex
	localModelProxyHost   string
)

func setLocalModelProxyHost(host string) {
	localModelProxyHostMu.Lock()
	localModelProxyHost = strings.TrimSpace(host)
	localModelProxyHostMu.Unlock()
}

// companyAccountProxyHost returns the local loopback host:port serving /api/desktop-model-proxy
// on this machine (the Mac app's bootstrap host, or a personal single-user SSH backend's loopback port).
func companyAccountProxyHost() string {
	if desktopBootstrapHost != "" {
		return desktopBootstrapHost
	}
	if IsLocalMode() && !IsMultiUserMode() {
		localModelProxyHostMu.RLock()
		h := localModelProxyHost
		localModelProxyHostMu.RUnlock()
		return h
	}
	return ""
}

// companyAccountBaseURL is where the program on this Mac or SSH machine sends its model requests: this machine's own backend.
func companyAccountBaseURL(record storedProviderConnection) string {
	return "http://" + companyAccountProxyHost() + "/api/desktop-model-proxy/" + record.ID + "/v1"
}

// ANY /api/desktop-model-proxy/{account}/v1/{path} — on the Mac: the program's model request, forwarded to the server
// over the saved connection. The program proves itself with the account's own key, which only this Mac knows; it
// never sees the connection's sign-in.
func (api *StreamingAPI) handleDesktopModelProxy(w http.ResponseWriter, r *http.Request) {
	record, c, ok := desktopCompanyCaller(w, r)
	if !ok {
		return
	}
	path := mux.Vars(r)["path"]
	if !companyProxyPaths[path] {
		desktopJSONError(w, 404, "Not found.")
		return
	}
	if rejectProxyWebSocketUpgrade(w, r, path) {
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, c.Server+"/api/model-proxy/"+record.Provider+"/v1/"+path, io.LimitReader(r.Body, 32<<20))
	if err != nil {
		desktopJSONError(w, 500, "Cannot reach the server.")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	copyProxyHeaders(req, r)
	resp, err := desktopServerDo(companyProxyClient, record.OwnerUserID, c, req)
	if err != nil {
		desktopJSONError(w, 502, "Cannot reach "+c.Name+".")
		return
	}
	defer resp.Body.Close()
	copyProxyResponse(w, resp, nil)
}

// companyAccountOffered asks a connected server whether it lends its account for the program to this person: it lists
// the program's models. known is false when the server could not be asked (offline): nothing changes then. An older
// server answers unknown addresses with its web page, which is "not offered".
func companyAccountOffered(ctx context.Context, owner string, c desktopConnection, provider string) (offered, known, own bool) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Server+"/api/model-proxy/"+provider+"/v1/models", nil)
	if err != nil {
		return false, false, false
	}
	resp, err := desktopServerDo(desktopHTTPClient(), owner, c, req)
	if err != nil {
		return false, false, false
	}
	defer resp.Body.Close()
	var answer struct {
		Data []json.RawMessage `json:"data"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&answer)
	switch {
	case resp.StatusCode == http.StatusOK:
		// An older server answers unknown routes with its HTML web page (no model list): it does not offer it.
		// A JSON 200 with an empty model list can happen transiently while the server's model proxy restarts:
		// defer instead of deleting the synced Mac account and suppressing it for 30 minutes (#5741).
		if len(answer.Data) > 0 {
			return true, true, resp.Header.Get(serverLoginAccountHeader) == "own"
		}
		if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "application/json") {
			logOnChange("desktop_account|sync_deferred|"+c.ID+"|"+provider,
				"[DESKTOP_ACCOUNT] event=sync_deferred connection=%s provider=%s status=%d reason=empty_model_list", c.ID, provider, resp.StatusCode)
			return false, false, false
		}
		return false, true, false
	case resp.StatusCode == http.StatusNotFound, resp.StatusCode == http.StatusForbidden:
		// 404: the server does not lend it; 403: it no longer lets this person use it. Either way it goes.
		reason := "not_lent"
		if resp.StatusCode == http.StatusForbidden {
			reason = "forbidden"
		}
		logOnChange("model_proxy|not_offered|"+c.ID+"|"+provider,
			"[MODEL_PROXY] event=not_offered connection=%s provider=%s status=%d reason=%s", c.ID, provider, resp.StatusCode, reason)
		return false, true, false
	}
	logOnChange("desktop_account|sync_deferred|"+c.ID+"|"+provider,
		"[DESKTOP_ACCOUNT] event=sync_deferred connection=%s provider=%s status=%d reason=transient_status", c.ID, provider, resp.StatusCode)
	// A refusal for now (a limit reached, the proxy down, a sign-in expired) leaves the account as it is.
	return false, false, false
}

// companySync remembers when each person's company accounts were last matched with their servers.
var companySync = struct {
	sync.Mutex
	at map[string]time.Time
}{at: map[string]time.Time{}}

var companySyncLocks sync.Map

// companyNotOffered: a server said no (not lent, or not to this person) to this person, connection and program. The Mac
// asks again after companyNotOfferedFor instead of every account list: people the account is not shared with were
// refused with a 403 every two minutes all day. A server connected or removed asks again at once.
var companyNotOffered sync.Map

const companyNotOfferedFor = 30 * time.Minute

// forgetCompanySync makes the next account list ask the servers again (a server was connected or removed).
func forgetCompanySync(owner string) {
	companyNotOffered.Range(func(key, _ any) bool {
		if strings.HasPrefix(key.(string), owner+"\x00") {
			companyNotOffered.Delete(key)
		}
		return true
	})
	companySync.Lock()
	delete(companySync.at, owner)
	companySync.Unlock()
}

type syncedAccountHealthSnapshot struct {
	Health       string
	LastWorkedAt *time.Time
}

var syncedAccountHealth = struct {
	sync.RWMutex
	entries map[string]syncedAccountHealthSnapshot
}{entries: map[string]syncedAccountHealthSnapshot{}}

func syncedAccountHealthKey(connectionID, provider string, own bool) string {
	if own {
		return connectionID + "\x00" + provider + "\x00own"
	}
	return connectionID + "\x00" + provider + "\x00server"
}

func setSyncedAccountHealth(connectionID, provider string, own bool, health string, lastWorkedAt *time.Time) {
	if connectionID == "" || provider == "" {
		return
	}
	snap := syncedAccountHealthSnapshot{Health: health}
	if lastWorkedAt != nil && !lastWorkedAt.IsZero() {
		t := *lastWorkedAt
		snap.LastWorkedAt = &t
	}
	syncedAccountHealth.Lock()
	syncedAccountHealth.entries[syncedAccountHealthKey(connectionID, provider, own)] = snap
	syncedAccountHealth.Unlock()
}

func syncedAccountHealthFor(connectionID, provider string, own bool) (syncedAccountHealthSnapshot, bool) {
	syncedAccountHealth.RLock()
	snap, ok := syncedAccountHealth.entries[syncedAccountHealthKey(connectionID, provider, own)]
	syncedAccountHealth.RUnlock()
	return snap, ok
}

// syncCompanyAccounts, on the Mac, keeps "<server> · <program> (company)" in the person's accounts for every connected
// server that lends that program's account to them, and removes it when the server stops or the connection is gone.
// Connecting to a server is all it takes: the account then shows wherever accounts are picked, Crews included.
func (api *StreamingAPI) syncCompanyAccounts(ctx context.Context, owner string) {
	if companyAccountProxyHost() == "" {
		return
	}
	// One sync at a time per person: a second account list waits for the first rather than returning old accounts.
	lock, _ := companySyncLocks.LoadOrStore(owner, &sync.Mutex{})
	lock.(*sync.Mutex).Lock()
	defer lock.(*sync.Mutex).Unlock()
	companySync.Lock()
	if time.Since(companySync.at[owner]) < 2*time.Minute {
		companySync.Unlock()
		return
	}
	companySync.at[owner] = time.Now()
	companySync.Unlock()
	desktopConnectionsMu.Lock()
	allConnections, err := readDesktopConnections(owner)
	desktopConnectionsMu.Unlock()
	if err != nil {
		return
	}
	connections := make([]desktopConnection, 0, len(allConnections))
	for _, c := range allConnections {
		if c.Kind != desktopConnectionKindSSH {
			connections = append(connections, c)
		}
	}
	// want[connection][program]: true offered, false not offered; absent when the server could not be asked.
	// Every server and program is asked at once, and not tied to the page's request: leaving the page must not cut
	// the check short (it then waited two minutes before asking again).
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	want := map[string]map[string]bool{}
	// owned[connection][program]: the server answers with the person's own login there, not a company account.
	owned := map[string]map[string]bool{}
	names := map[string]string{}
	// models[connection][program]: the models the server's account allows this person (empty = all), so the Mac
	// only offers what the server will run.
	models := map[string]map[string][]string{}
	// colors[connection][program] / ownColors[connection][program]: badge accent colors synced from the server.
	colors := map[string]map[string]string{}
	ownColors := map[string]map[string]string{}
	// piCatalogs[connection]: sanitized Pi gateway models.json + settings.json fetched when a server offers pi-cli.
	piCatalogs := map[string]*piCompanyCatalogPayload{}
	maxEfforts := map[string]map[string]string{}
	companyLabels := map[string]map[string]string{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, c := range connections {
		wg.Add(1)
		go func(c desktopConnection) {
			defer wg.Done()
			views, status, err := remoteAccountViews(ctx, owner, c)
			if err != nil || status != http.StatusOK {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			models[c.ID] = map[string][]string{}
			colors[c.ID] = map[string]string{}
			ownColors[c.ID] = map[string]string{}
			maxEfforts[c.ID] = map[string]string{}
			companyLabels[c.ID] = map[string]string{}
			for _, view := range views {
				// Only propagate explicitly picked colours from the company server; auto-assigned
				// multi-account defaults are decided locally per place so a single-account Mac or
				// SSH machine does not inherit an unnecessary dot.
				pickedColor := view.AccentColor
				if view.AccentColorDefault {
					pickedColor = ""
				}
				if view.Relation == "server" {
					models[c.ID][view.Provider] = view.AllowedModels
					colors[c.ID][view.Provider] = pickedColor
					maxEfforts[c.ID][view.Provider] = view.MaxEffort
					if label := strings.TrimSpace(view.DisplayName); label != "" && label != adminManagedProviderAccountName {
						companyLabels[c.ID][view.Provider] = label
					}
					setSyncedAccountHealth(c.ID, view.Provider, false, view.Health, view.LastWorkedAt)
				} else if view.Relation == "own" && view.AuthMethod == providerAuthServerLogin {
					ownColors[c.ID][view.Provider] = pickedColor
					setSyncedAccountHealth(c.ID, view.Provider, true, view.Health, view.LastWorkedAt)
				}
			}
		}(c)
	}
	for _, c := range connections {
		want[c.ID], owned[c.ID], names[c.ID] = map[string]bool{}, map[string]bool{}, friendlyServerName(c.Name, c.Server)
	}
	for _, c := range connections {
		for provider := range companyProxyModels {
			wg.Add(1)
			go func(c desktopConnection, provider string) {
				defer wg.Done()
				key := owner + "\x00" + c.ID + "\x00" + provider
				if at, ok := companyNotOffered.Load(key); ok && time.Since(at.(time.Time)) < companyNotOfferedFor {
					mu.Lock()
					want[c.ID][provider], owned[c.ID][provider] = false, false
					mu.Unlock()
					return
				}
				if offered, known, own := companyAccountOffered(ctx, owner, c, provider); known {
					if offered {
						companyNotOffered.Delete(key)
					} else {
						companyNotOffered.Store(key, time.Now())
					}
					var piCat *piCompanyCatalogPayload
					if offered && provider == "pi-cli" && !own {
						cat, catErr := fetchPiCompanyCatalog(ctx, owner, c)
						if catErr != nil {
							logOnChange("desktop_account|pi_catalog_failed|"+c.ID,
								"[DESKTOP_ACCOUNT] event=pi_company_catalog_failed connection=%s reason=fetch_failed error=%v", c.ID, catErr)
							// Defer creating/updating a Pi company account without its gateway config.
							return
						}
						piCat = cat
					}
					mu.Lock()
					want[c.ID][provider], owned[c.ID][provider] = offered, own
					if piCat != nil {
						piCatalogs[c.ID] = piCat
						if models[c.ID] == nil {
							models[c.ID] = map[string][]string{}
						}
						models[c.ID]["pi-cli"] = piCat.Models
					}
					mu.Unlock()
				}
			}(c, provider)
		}
	}
	wg.Wait()
	providerConnectionsMu.Lock()
	defer providerConnectionsMu.Unlock()
	records, err := loadProviderConnections(ctx)
	if err != nil {
		return
	}
	next := make([]storedProviderConnection, 0, len(records))
	have := map[string]bool{}
	changed := false
	for _, record := range records {
		if record.ViaConnection != "" && record.OwnerUserID == owner {
			offered, known := want[record.ViaConnection][record.Provider]
			if _, connected := want[record.ViaConnection]; !connected || (known && !offered) {
				log.Printf("[DESKTOP_ACCOUNT] %s: company %s account removed (connection %s gone or no longer lends it)", owner, record.Provider, record.ViaConnection)
				changed = true
				continue
			}
			have[record.ViaConnection+"/"+record.Provider] = true
			ownChanged := false
			if own := owned[record.ViaConnection][record.Provider]; known && record.OwnOnServer != own {
				record.OwnOnServer, ownChanged, changed = own, true, true
			}
			labels, viewsLoaded := companyLabels[record.ViaConnection]
			if names[record.ViaConnection] != "" && (record.OwnOnServer || viewsLoaded || ownChanged) {
				if name := serverAccountOnMacName(names[record.ViaConnection], record.Provider, record.OwnOnServer, labels[record.Provider]); record.DisplayName != name {
					record.DisplayName, changed = name, true
				}
			}
			if allowed, known := models[record.ViaConnection][record.Provider]; known && strings.Join(allowed, ",") != strings.Join(record.AllowedModels, ",") {
				record.AllowedModels, changed = allowed, true
			}
			if record.Provider == "pi-cli" {
				if piCat := piCatalogs[record.ViaConnection]; piCat != nil {
					if len(piCat.Providers) > 0 && record.UnderlyingProvider != piCat.Providers[0] {
						record.UnderlyingProvider, changed = piCat.Providers[0], true
					}
					if err := writeCompanyPiTemplate(record, piCat); err != nil {
						log.Printf("[DESKTOP_ACCOUNT] event=pi_company_template_failed connection=%s account=%s reason=write_error error=%v", record.ViaConnection, record.ID, err)
					} else {
						logOnChange("desktop_account|pi_template_synced|"+record.ViaConnection+"|"+record.ID+"|"+strings.Join(piCat.Models, ","),
							"[DESKTOP_ACCOUNT] event=pi_company_template_synced connection=%s account=%s models=%d", record.ViaConnection, record.ID, len(piCat.Models))
					}
				}
			}
			colorMap := colors[record.ViaConnection]
			if record.OwnOnServer {
				colorMap = ownColors[record.ViaConnection]
			}
			// Preserve any colour the person explicitly picked or cleared locally on this machine;
			// only apply a company-picked colour when no local override has been saved yet.
			if !record.AccentColorOverride {
				if accent, known := colorMap[record.Provider]; known && accent != "" && record.AccentColor == "" {
					record.AccentColor, changed = accent, true
				}
			}
			if !record.OwnOnServer {
				if effort, known := maxEfforts[record.ViaConnection][record.Provider]; known && record.MaxEffort != effort {
					record.MaxEffort, changed = effort, true
				}
			}
		}
		next = append(next, record)
	}
	for id, programs := range want {
		for provider, offered := range programs {
			if !offered || have[id+"/"+provider] {
				continue
			}
			secret := make([]byte, 32)
			if _, err := rand.Read(secret); err != nil {
				return
			}
			accent := colors[id][provider]
			maxEffort := maxEfforts[id][provider]
			if owned[id][provider] {
				accent = ownColors[id][provider]
				maxEffort = ""
			}
			record := storedProviderConnection{ProviderConnection: ProviderConnection{ID: uuid.NewString(), Provider: provider, DisplayName: serverAccountOnMacName(names[id], provider, owned[id][provider], companyLabels[id][provider]),
				OwnerUserID: owner, Scope: "user", AuthMethod: "api_key", UpdatedAt: time.Now().UTC(), ViaConnection: id, OwnOnServer: owned[id][provider], AllowedModels: models[id][provider], AccentColor: accent, MaxEffort: maxEffort}, Credential: hex.EncodeToString(secret)}
			switch provider {
			case "cursor-cli":
				// Cursor signs in from a login file in the account's home; its key mode needs a real key.
				record.AuthMethod, record.Credential = "cli_login", cursorPlaceholderLogin(record.Credential)
			case "claude-code":
				record.Credential = "sk-ant-oat01-agentworks-" + record.Credential
			case "codex-cli":
				record.Credential = "sk-agentworks-" + record.Credential
			case "pi-cli":
				record.Credential = "sk-agentworks-pi-" + record.Credential
				if piCat := piCatalogs[id]; piCat != nil {
					if len(piCat.Providers) > 0 {
						record.UnderlyingProvider = piCat.Providers[0]
					}
					if err := writeCompanyPiTemplate(record, piCat); err != nil {
						log.Printf("[DESKTOP_ACCOUNT] event=pi_company_template_failed connection=%s account=%s reason=write_error error=%v", id, record.ID, err)
						continue
					}
					log.Printf("[DESKTOP_ACCOUNT] event=pi_company_template_synced connection=%s account=%s models=%d", id, record.ID, len(piCat.Models))
				}
			}
			next = append(next, record)
			changed = true
			log.Printf("[DESKTOP_ACCOUNT] %s: company %s account of connection %s added", owner, provider, id)
		}
	}
	if changed {
		if err := saveProviderConnections(ctx, next); err != nil {
			log.Printf("[DESKTOP_ACCOUNT] event=save_failed owner=%s reason=write_error error=%v", owner, err)
		}
	}
}

// serverLoginAccountHeader marks a model-proxy answer that used the person's own login on the server.
const serverLoginAccountHeader = "X-Agentworks-Account"

// serverAccountOnMacName names a server's account on the Mac or SSH machine: the person's own login there,
// or the company's (using the admin's custom label when set).
func serverAccountOnMacName(server, provider string, own bool, customLabel ...string) string {
	if own {
		return server + " · " + providerAccountProductName(provider) + " (yours, Mac + online)"
	}
	if len(customLabel) > 0 {
		if label := strings.TrimSpace(customLabel[0]); label != "" && label != adminManagedProviderAccountName {
			return server + " · " + label
		}
	}
	return server + " · " + providerAccountProductName(provider) + " (company)"
}

// allowedSubstitute is the allowed model a request for another model moves to: one that names the requested model
// (muse-spark-1.3 -> muse-spark-1.3-contributor), else the first allowed. Empty when nothing is allowed.
func allowedSubstitute(model string, allowed []string) string {
	for _, candidate := range allowed {
		if candidate != "*" && strings.HasPrefix(candidate, model) {
			return candidate
		}
	}
	for _, candidate := range allowed {
		if candidate != "*" && strings.TrimSpace(candidate) != "" {
			return candidate
		}
	}
	return ""
}

// withProxyModel returns a JSON request body with its "model" replaced.
func withProxyModel(body []byte, model string) ([]byte, error) {
	var request map[string]json.RawMessage
	if err := json.Unmarshal(body, &request); err != nil {
		return nil, err
	}
	encoded, _ := json.Marshal(model)
	request["model"] = encoded
	return json.Marshal(request)
}

// modelLimitRefuses says whether the company proxy refuses a model after the per-model token limit check: capped
// means another allowed model is left, an error means none is; either way this model is used up.
func modelLimitRefuses(capped bool, err error) bool {
	return capped || err != nil
}

// admissionStatus is the answer for a refused use of the server's account: 429 when the person has reached a token
// limit (it comes back), 403 only when the account is not available to them (the Mac then removes it).
func admissionStatus(err error) int {
	var limit *sharedAccountTokenLimitError
	if errors.As(err, &limit) {
		return http.StatusTooManyRequests
	}
	return http.StatusForbidden
}

// companyServerProxySecret is a per-process placeholder key presented by online agent turns on this server
// when a company account's login lives in companyProxy (e.g. a promoted Codex server login). It is never the
// companyProxy's own client key, so a child CLI process only reaches its own provider's loopback relay.
var companyServerProxySecret struct {
	once  sync.Once
	value string
}

func companyServerProxyPlaceholder() string {
	companyServerProxySecret.once.Do(func() {
		placeholder, err := newServerLoginPlaceholder()
		if err != nil {
			placeholder = "sk-agentworks-" + strings.ReplaceAll(uuid.NewString(), "-", "")
		}
		companyServerProxySecret.value = placeholder
	})
	return companyServerProxySecret.value
}

func companyServerProxyBase(provider string) string {
	base := "http://127.0.0.1:8000"
	if runningServerAPI != nil {
		base = runningServerAPI.GetCodeExecAPIURL()
	}
	return base + "/api/company-server-proxy/" + provider + "/v1"
}

// companyProxyServerRuntimeKeys prepares runtime keys for an online server turn on global:<provider> when
// companyProxy holds the company login for that provider. Any stale fallback env/stored API key for that
// provider is cleared so the CLI routes through this server's loopback relay to companyProxy.
func companyProxyServerRuntimeKeys(provider string, baseKeys *llm.ProviderAPIKeys) (*llm.ProviderAPIKeys, error) {
	keys := baseKeys.Clone()
	if keys == nil {
		keys = &llm.ProviderAPIKeys{}
	}
	if keys.RuntimeEnvironment == nil {
		keys.RuntimeEnvironment = map[string]string{}
	}
	accountHome, err := providerConnectionHome("global-proxy-" + provider)
	if err != nil {
		return nil, err
	}
	envDirs := map[string]string{
		"HOME":              accountHome,
		"XDG_CONFIG_HOME":   filepath.Join(accountHome, ".config"),
		"XDG_DATA_HOME":     filepath.Join(accountHome, ".local", "share"),
		"XDG_STATE_HOME":    filepath.Join(accountHome, ".local", "state"),
		"CODEX_HOME":        filepath.Join(accountHome, ".codex"),
		"CLAUDE_CONFIG_DIR": filepath.Join(accountHome, ".claude"),
	}
	for k, dir := range envDirs {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("cannot prepare company proxy storage")
		}
		keys.RuntimeEnvironment[k] = dir
	}
	placeholder := companyServerProxyPlaceholder()
	proxyBase := companyServerProxyBase(provider)
	switch provider {
	case "codex-cli":
		keys.CodexCLI = nil
		keys.RuntimeEnvironment[llmtypes.CodexBaseURLKey] = proxyBase
		config := fmt.Sprintf("cli_auth_credentials_store = \"file\"\nopenai_base_url = %q\n", proxyBase)
		if err := os.WriteFile(filepath.Join(envDirs["CODEX_HOME"], "config.toml"), []byte(config), 0o600); err != nil {
			return nil, fmt.Errorf("cannot configure Codex for the company account")
		}
		login, _ := json.Marshal(map[string]string{"auth_mode": "apikey", "OPENAI_API_KEY": placeholder})
		if err := os.WriteFile(filepath.Join(envDirs["CODEX_HOME"], "auth.json"), login, 0o600); err != nil {
			return nil, fmt.Errorf("cannot configure Codex for the company account")
		}
	case "claude-code":
		keys.ClaudeCodeOAuthToken = &placeholder
		keys.RuntimeEnvironment[llmtypes.AnthropicBaseURLKey] = strings.TrimSuffix(proxyBase, "/v1")
	case "muse-cli":
		keys.MuseCLI = &placeholder
		keys.RuntimeEnvironment[llmtypes.MuseBaseURLKey] = proxyBase
	}
	logOnChange("model_proxy|server_turn_routed|"+provider, "[MODEL_PROXY] event=server_turn_routed provider=%s account=global:%s via=company_proxy", provider, provider)
	return keys, nil
}

// ANY /api/company-server-proxy/{provider}/v1/{path} — loopback relay for an online agent turn on this server
// running on global:<provider> when companyProxy holds the company login. Usage is recorded by the agent turn
// itself, so this relay does not double-count into costledger.
func (api *StreamingAPI) handleCompanyServerModelProxy(w http.ResponseWriter, r *http.Request) {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err != nil || !net.ParseIP(host).IsLoopback() {
		desktopJSONError(w, 403, "Only local server agents can use this.")
		return
	}
	provider, path := mux.Vars(r)["provider"], mux.Vars(r)["path"]
	if _, ok := modelProxyLogins[provider]; !ok || !companyProxyPaths[path] {
		desktopJSONError(w, 404, "Not found.")
		return
	}
	token := proxyCallerKey(r)
	expected := companyServerProxyPlaceholder()
	if token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(expected)) != 1 {
		desktopJSONError(w, 401, "Unknown account.")
		return
	}
	if modelProxySignedInAs(provider) == "" {
		desktopJSONError(w, 503, "The company "+providerAccountProductName(provider)+" login is signed out.")
		return
	}
	if rejectProxyWebSocketUpgrade(w, r, path) {
		return
	}
	base, key, ok := companyModelProxyUpstream()
	if !ok {
		desktopJSONError(w, 502, "The server's model proxy did not start.")
		return
	}
	var body io.Reader = http.NoBody
	if r.Method == http.MethodPost {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
		if err != nil {
			desktopJSONError(w, 400, "Cannot read the request.")
			return
		}
		if isProxyGenerationPath(path) {
			if maxEffort := accountMaxEffort(r.Context(), provider, "global:"+provider); maxEffort != "" && len(raw) > 0 {
				if rewritten, requestedEffort, clamped := withProxyMaxEffort(raw, provider, maxEffort); clamped {
					logOnChange("model_proxy|server_effort_clamped|"+provider+"|"+requestedEffort+"|"+maxEffort,
						"[MODEL_PROXY] event=effort_clamped source=server provider=%s requested=%q clamped=%s max_effort=%s",
						provider, requestedEffort, maxEffort, maxEffort)
					raw = rewritten
				}
			}
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, base+"/v1/"+path, body)
	if err != nil {
		desktopJSONError(w, 500, "Cannot reach the model proxy.")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	copyProxyHeaders(req, r)
	req.Header.Set("Authorization", "Bearer "+key)
	started := time.Now()
	resp, err := companyProxyClient.Do(req)
	if err != nil {
		log.Printf("[MODEL_PROXY] event=server_turn_failed provider=%s path=%s reason=proxy_unreachable error=%v", provider, path, err)
		desktopJSONError(w, 502, "The server's model proxy is not answering.")
		return
	}
	defer resp.Body.Close()
	usage := &proxyUsage{stream: strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream")}
	copyProxyResponse(w, resp, usage)
	input, output, _, cached, counted := usage.tokens()
	log.Printf("[MODEL_PROXY] event=server_turn provider=%s path=%s status=%d duration=%s tokens_in=%d tokens_out=%d cached=%d counted=%v",
		provider, path, resp.StatusCode, time.Since(started).Round(time.Millisecond), input, output, cached, counted)
}

// isProxyGenerationPath returns true when path is an LLM generation endpoint where
// reasoning/thinking effort parameters apply, skipping utility endpoints like Anthropic's
// /v1/messages/count_tokens (which rejects output_config).
func isProxyGenerationPath(path string) bool {
	p := strings.ToLower(strings.Trim(strings.TrimSpace(path), "/"))
	if p == "" {
		return false
	}
	if strings.HasSuffix(p, "/count_tokens") || p == "count_tokens" {
		return false
	}
	return true
}

func proxyRequestModel(payload map[string]json.RawMessage) string {
	var model string
	if raw, ok := payload["model"]; ok && len(raw) > 0 {
		_ = json.Unmarshal(raw, &model)
	}
	return strings.TrimSpace(model)
}

// withProxyMaxEffort clamps the reasoning effort in a proxied JSON model request so it never
// exceeds maxEffort, translating the cap into a value accepted by the target provider/model.
// Returns the rewritten body, the originally requested effort, and whether it changed.
func withProxyMaxEffort(body []byte, provider, maxEffort string) ([]byte, string, bool) {
	if maxEffort == "" || len(body) == 0 {
		return body, "", false
	}
	var payload map[string]json.RawMessage
	if json.Unmarshal(body, &payload) != nil {
		return body, "", false
	}
	model := proxyRequestModel(payload)
	switch provider {
	case "codex-cli":
		reasoning := map[string]any{}
		if raw, ok := payload["reasoning"]; ok && len(raw) > 0 {
			_ = json.Unmarshal(raw, &reasoning)
		}
		requested, _ := reasoning["effort"].(string)
		clamped, changed := clampProviderReasoningEffort(provider, model, requested, maxEffort, true)
		if !changed {
			return body, requested, false
		}
		reasoning["effort"] = clamped
		encoded, err := json.Marshal(reasoning)
		if err != nil {
			return body, requested, false
		}
		payload["reasoning"] = encoded
		out, err := json.Marshal(payload)
		if err != nil {
			return body, requested, false
		}
		return out, requested, true
	case "claude-code":
		// Enforce maxEffort across both Anthropic's output_config.effort and classic extended
		// thinking budget_tokens. Only inject output_config.effort when omitted on models known
		// to accept it and when the cap is below Anthropic's default "high", so small/background
		// models (e.g. Haiku) never get an unsupported output_config field added.
		cfg := map[string]any{}
		if raw, ok := payload["output_config"]; ok && len(raw) > 0 {
			_ = json.Unmarshal(raw, &cfg)
		}
		requested, _ := cfg["effort"].(string)
		effectiveCap := providerEffortForCap(provider, model, maxEffort)
		allowInject := claudeModelSupportsEffort(model) && reasoningEffortRank[effectiveCap] < reasoningEffortRank["high"]
		clampedEffort, effortChanged := clampProviderReasoningEffort(provider, model, requested, maxEffort, allowInject)
		changed := false
		if effortChanged {
			cfg["effort"] = clampedEffort
			if encoded, err := json.Marshal(cfg); err == nil {
				payload["output_config"] = encoded
				changed = true
			}
		}
		if rawThinking, ok := payload["thinking"]; ok && len(rawThinking) > 0 {
			var thinking map[string]any
			if json.Unmarshal(rawThinking, &thinking) == nil {
				if budgetCap, okCap := claudeMaxThinkingBudget(maxEffort); okCap {
					if cur, okNum := thinking["budget_tokens"].(float64); okNum && int(cur) > budgetCap {
						thinking["budget_tokens"] = budgetCap
						if encoded, err := json.Marshal(thinking); err == nil {
							payload["thinking"] = encoded
							if requested == "" {
								requested = fmt.Sprintf("budget:%d", int(cur))
							}
							changed = true
						}
					}
				}
			}
		}
		if !changed {
			return body, requested, false
		}
		out, err := json.Marshal(payload)
		if err != nil {
			return body, requested, false
		}
		return out, requested, true
	case "pi-cli":
		// Only lower reasoning_effort when the request already specifies it; never add it.
		var requested string
		if raw, ok := payload["reasoning_effort"]; ok && len(raw) > 0 {
			_ = json.Unmarshal(raw, &requested)
		}
		clamped, changed := clampProviderReasoningEffort(provider, model, requested, maxEffort, false)
		if !changed {
			return body, requested, false
		}
		if encoded, err := json.Marshal(clamped); err == nil {
			payload["reasoning_effort"] = encoded
		}
		out, err := json.Marshal(payload)
		if err != nil {
			return body, requested, false
		}
		return out, requested, true
	default:
		return body, "", false
	}
}

func claudeMaxThinkingBudget(maxEffort string) (int, bool) {
	switch strings.ToLower(strings.TrimSpace(maxEffort)) {
	case "minimal":
		return 1024, true
	case "low":
		return 4000, true
	case "medium":
		return 10000, true
	case "high":
		return 32000, true
	case "xhigh":
		return 64000, true
	default:
		return 0, false
	}
}
