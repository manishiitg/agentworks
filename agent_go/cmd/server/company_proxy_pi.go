package server

// Pi company gateway proxying (#7255): lets a server whose Pi company account
// uses a deployment gateway template (PI_CLI_AGENT_TEMPLATE_DIR) share that
// company account with connected desktop apps and linked SSH machines.
//
// Security boundaries:
// - Real gateway URLs and API keys never leave the server.
// - GET /api/model-proxy/pi-cli/catalog returns a sanitized models.json (no
//   upstream baseUrl, no secret headers, apiKey referenced only as $<ENV>) plus
//   optional thinking settings.json, filtered to the caller's allowed models.
// - POST /api/model-proxy/pi-cli/v1/{path} enforces admission, allowed models,
//   and per-person/per-model token limits, then forwards only to a validated
//   upstream baseUrl declared in the server's own template with the server's key.
import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/manishiitg/mcpagent/llm"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/picli"
)

// piCompanyCatalogPayload is served by GET /api/model-proxy/pi-cli/catalog to
// desktop apps and linked SSH machines so their local Pi CLI knows the company
// gateway's provider/model definitions without learning upstream URLs or keys.
type piCompanyCatalogPayload struct {
	ModelsJSON   json.RawMessage `json:"models_json"`
	SettingsJSON json.RawMessage `json:"settings_json,omitempty"`
	Models       []string        `json:"models"`
	Providers    []string        `json:"providers"`
}

const piProxyPlaceholderBaseURL = "http://127.0.0.1/agentworks-pi-proxy"

type parsedPiTemplateProvider struct {
	Name       string
	BaseURL    string
	API        string
	AuthHeader *bool
	Headers    map[string]string
	Models     []parsedPiTemplateModel
	Raw        map[string]any
}

type parsedPiTemplateModel struct {
	ID      string
	BaseURL string
	Headers map[string]string
	Raw     map[string]any
}

// piTemplateProviderKey resolves the server's configured API key for a Pi
// template provider (stored provider key first, else process environment).
func piTemplateProviderKey(ctx context.Context, provider string) string {
	provider = strings.TrimSpace(provider)
	if provider == "" {
		return ""
	}
	if stored, _ := LoadProviderKeys(ctx); stored != nil {
		for k, v := range stored.PiProviderKeys {
			if strings.EqualFold(strings.TrimSpace(k), provider) && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
	}
	if envName := picli.PiProviderKeyEnv(provider); envName != "" {
		if key := strings.TrimSpace(os.Getenv(envName)); key != "" {
			return key
		}
	}
	return ""
}

func parsePiTemplateProviders(raw []byte) ([]parsedPiTemplateProvider, error) {
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	provMap, _ := root["providers"].(map[string]any)
	if len(provMap) == 0 {
		return nil, fmt.Errorf("no providers in models.json")
	}
	names := make([]string, 0, len(provMap))
	for name := range provMap {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]parsedPiTemplateProvider, 0, len(names))
	for _, name := range names {
		pRaw, _ := provMap[name].(map[string]any)
		if pRaw == nil {
			continue
		}
		p := parsedPiTemplateProvider{
			Name:    name,
			BaseURL: strings.TrimRight(strings.TrimSpace(piTemplateStringField(pRaw, "baseUrl")), "/"),
			API:     strings.TrimSpace(piTemplateStringField(pRaw, "api")),
			Headers: piTemplateStringMapField(pRaw, "headers"),
			Raw:     pRaw,
		}
		if v, ok := pRaw["authHeader"].(bool); ok {
			b := v
			p.AuthHeader = &b
		}
		if list, ok := pRaw["models"].([]any); ok {
			for _, item := range list {
				mRaw, _ := item.(map[string]any)
				if mRaw == nil {
					continue
				}
				id := strings.TrimSpace(piTemplateStringField(mRaw, "id"))
				if id == "" {
					continue
				}
				p.Models = append(p.Models, parsedPiTemplateModel{
					ID:      id,
					BaseURL: strings.TrimRight(strings.TrimSpace(piTemplateStringField(mRaw, "baseUrl")), "/"),
					Headers: piTemplateStringMapField(mRaw, "headers"),
					Raw:     mRaw,
				})
			}
		}
		out = append(out, p)
	}
	return out, nil
}

func piTemplateStringField(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func piTemplateStringMapField(m map[string]any, key string) map[string]string {
	raw, _ := m[key].(map[string]any)
	if len(raw) == 0 {
		return nil
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}
	return out
}

func validPiGatewayBaseURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && (parsed.Scheme == "https" || parsed.Scheme == "http") && parsed.Host != "" && parsed.User == nil
}

// piCompanyGatewayReady reports whether this server has a deployment Pi gateway
// template with at least one configured provider key and upstream baseUrl.
func piCompanyGatewayReady(ctx context.Context) (bool, string) {
	tmpl, err := picli.LoadPiAgentTemplate()
	if err != nil {
		return false, "pi_template_invalid"
	}
	if tmpl == nil {
		return false, "pi_template_missing"
	}
	providers, err := parsePiTemplateProviders(tmpl.ModelsJSON)
	if err != nil || len(providers) == 0 {
		return false, "pi_template_invalid"
	}
	hasKey := false
	hasBase := false
	for _, p := range providers {
		if piTemplateProviderKey(ctx, p.Name) == "" {
			continue
		}
		hasKey = true
		for _, m := range p.Models {
			base := firstNonEmptyTrimmed(m.BaseURL, p.BaseURL)
			if validPiGatewayBaseURL(base) {
				hasBase = true
				break
			}
		}
		if hasBase {
			break
		}
	}
	if !hasKey {
		return false, "pi_key_missing"
	}
	if !hasBase {
		return false, "pi_baseurl_missing"
	}
	return true, ""
}

func isCredentialHeaderName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return strings.Contains(lower, "key") || strings.Contains(lower, "auth") || strings.Contains(lower, "token") || strings.Contains(lower, "secret")
}

func sanitizeClientHeaders(raw any) map[string]string {
	src, _ := raw.(map[string]any)
	if len(src) == 0 {
		return nil
	}
	out := map[string]string{}
	for k, v := range src {
		s, ok := v.(string)
		if !ok || isCredentialHeaderName(k) || strings.Contains(s, "$") {
			continue
		}
		out[k] = s
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func cloneShallowMap(src map[string]any) map[string]any {
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

// piCompanyAllowedCatalog builds the sanitized Pi template catalog and model list
// for caller, filtered by configured keys and the caller's allowed_models policy.
func piCompanyAllowedCatalog(ctx context.Context, caller string) (*piCompanyCatalogPayload, []string, string) {
	tmpl, err := picli.LoadPiAgentTemplate()
	if err != nil {
		return nil, nil, "pi_template_invalid"
	}
	if tmpl == nil {
		return nil, nil, "pi_template_missing"
	}
	providers, err := parsePiTemplateProviders(tmpl.ModelsJSON)
	if err != nil || len(providers) == 0 {
		return nil, nil, "pi_template_invalid"
	}
	allowed, _, err := accountAllowedModels(withModelLimitPerson(ctx, caller), "pi-cli", "global:pi-cli")
	if err != nil {
		return nil, nil, "policy_unreadable"
	}
	sanitizedProviders := map[string]any{}
	offeredModels := []string{}
	offeredProviders := []string{}
	hasKey := false
	for _, p := range providers {
		if piTemplateProviderKey(ctx, p.Name) == "" {
			continue
		}
		hasKey = true
		keptModels := []any{}
		for _, m := range p.Models {
			base := firstNonEmptyTrimmed(m.BaseURL, p.BaseURL)
			if !validPiGatewayBaseURL(base) {
				continue
			}
			fullID := p.Name + "/" + m.ID
			if len(allowed) > 0 && !modelAllowed(allowed, fullID) && !modelAllowed(allowed, m.ID) {
				continue
			}
			mCopy := cloneShallowMap(m.Raw)
			delete(mCopy, "baseUrl")
			if hdrs := sanitizeClientHeaders(mCopy["headers"]); len(hdrs) > 0 {
				mCopy["headers"] = hdrs
			} else {
				delete(mCopy, "headers")
			}
			keptModels = append(keptModels, mCopy)
			offeredModels = append(offeredModels, fullID)
		}
		if len(keptModels) == 0 {
			continue
		}
		pCopy := cloneShallowMap(p.Raw)
		pCopy["baseUrl"] = piProxyPlaceholderBaseURL
		pCopy["apiKey"] = "$" + picli.PiProviderKeyEnv(p.Name)
		pCopy["authHeader"] = true
		if hdrs := sanitizeClientHeaders(pCopy["headers"]); len(hdrs) > 0 {
			pCopy["headers"] = hdrs
		} else {
			delete(pCopy, "headers")
		}
		pCopy["models"] = keptModels
		sanitizedProviders[p.Name] = pCopy
		offeredProviders = append(offeredProviders, p.Name)
	}
	if !hasKey {
		return nil, nil, "pi_key_missing"
	}
	if len(offeredModels) == 0 {
		return nil, nil, "no_allowed_models"
	}
	modelsDoc, err := json.Marshal(map[string]any{"providers": sanitizedProviders})
	if err != nil {
		return nil, nil, "catalog_encode_failed"
	}
	payload := &piCompanyCatalogPayload{
		ModelsJSON: modelsDoc,
		Models:     offeredModels,
		Providers:  offeredProviders,
	}
	if len(tmpl.SettingsJSON) > 0 {
		payload.SettingsJSON = json.RawMessage(append([]byte(nil), tmpl.SettingsJSON...))
	}
	return payload, offeredModels, ""
}

func expandPiTemplateHeaderValue(value, keyEnv, key string) string {
	if keyEnv == "" {
		return value
	}
	trimmed := strings.TrimSpace(value)
	if trimmed == "$"+keyEnv || trimmed == "${"+keyEnv+"}" {
		return key
	}
	out := strings.ReplaceAll(value, "${"+keyEnv+"}", key)
	out = strings.ReplaceAll(out, "$"+keyEnv, key)
	return out
}

// resolvePiCompanyUpstream resolves a requested Pi model (either "<provider>/<id>"
// or bare "<id>") against the server's deployment template and returns the
// canonical "<provider>/<id>", the bare upstream model ID, the upstream baseURL,
// and the request signer.
func resolvePiCompanyUpstream(ctx context.Context, requestedModel string) (canonicalModel, upstreamModel, baseURL string, sign func(*http.Request), reason string) {
	requestedModel = strings.TrimSpace(requestedModel)
	if requestedModel == "" {
		return "", "", "", nil, "missing_model"
	}
	tmpl, err := picli.LoadPiAgentTemplate()
	if err != nil {
		return "", "", "", nil, "pi_template_invalid"
	}
	if tmpl == nil {
		return "", "", "", nil, "pi_template_missing"
	}
	providers, err := parsePiTemplateProviders(tmpl.ModelsJSON)
	if err != nil || len(providers) == 0 {
		return "", "", "", nil, "pi_template_invalid"
	}
	var matchedProvider *parsedPiTemplateProvider
	var matchedModel *parsedPiTemplateModel
	// Exact "<provider>/<id>" match first.
	for pi := range providers {
		p := &providers[pi]
		for mi := range p.Models {
			m := &p.Models[mi]
			if strings.EqualFold(p.Name+"/"+m.ID, requestedModel) {
				matchedProvider, matchedModel = p, m
				break
			}
		}
		if matchedModel != nil {
			break
		}
	}
	// Bare "<id>" match (what Pi sends in OpenAI-compatible request JSON bodies).
	if matchedModel == nil {
		for pi := range providers {
			p := &providers[pi]
			for mi := range p.Models {
				m := &p.Models[mi]
				if strings.EqualFold(m.ID, requestedModel) {
					matchedProvider, matchedModel = p, m
					break
				}
			}
			if matchedModel != nil {
				break
			}
		}
	}
	if matchedProvider == nil || matchedModel == nil {
		return "", "", "", nil, "model_not_in_template"
	}
	key := piTemplateProviderKey(ctx, matchedProvider.Name)
	if key == "" {
		return "", "", "", nil, "pi_key_missing"
	}
	base := firstNonEmptyTrimmed(matchedModel.BaseURL, matchedProvider.BaseURL)
	if !validPiGatewayBaseURL(base) {
		return "", "", "", nil, "pi_baseurl_missing"
	}
	keyEnv := picli.PiProviderKeyEnv(matchedProvider.Name)
	authHeader := matchedProvider.AuthHeader == nil || *matchedProvider.AuthHeader
	provHeaders := matchedProvider.Headers
	modelHeaders := matchedModel.Headers
	signer := func(req *http.Request) {
		req.Header.Del("Authorization")
		req.Header.Del("X-Api-Key")
		req.Header.Del("Api-Key")
		if authHeader {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		for k, v := range provHeaders {
			req.Header.Set(k, expandPiTemplateHeaderValue(v, keyEnv, key))
		}
		for k, v := range modelHeaders {
			req.Header.Set(k, expandPiTemplateHeaderValue(v, keyEnv, key))
		}
	}
	return matchedProvider.Name + "/" + matchedModel.ID, matchedModel.ID, strings.TrimRight(base, "/"), signer, ""
}

func companyPiTemplateDir(accountID string) (string, error) {
	home, err := providerConnectionHome(accountID)
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".pi", "company-template"), nil
}

// fetchPiCompanyCatalog fetches the sanitized Pi company gateway catalog from a
// connected server for the signed-in owner.
func fetchPiCompanyCatalog(ctx context.Context, owner string, c desktopConnection) (*piCompanyCatalogPayload, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Server+"/api/model-proxy/pi-cli/catalog", nil)
	if err != nil {
		return nil, err
	}
	resp, err := desktopServerDo(desktopHTTPClient(), owner, c, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("catalog status %d", resp.StatusCode)
	}
	var payload piCompanyCatalogPayload
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&payload); err != nil {
		return nil, err
	}
	if len(payload.ModelsJSON) == 0 || len(payload.Models) == 0 {
		return nil, fmt.Errorf("empty pi company catalog")
	}
	return &payload, nil
}

// rewriteCompanyPiModelsJSON updates every provider's baseUrl in a sanitized Pi
// models.json to point at this machine's local loopback company proxy, returning
// the rewritten JSON and the provider names declared inside it.
func rewriteCompanyPiModelsJSON(raw []byte, proxyBaseURL string) ([]byte, []string, error) {
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, nil, err
	}
	provMap, _ := root["providers"].(map[string]any)
	if len(provMap) == 0 {
		return nil, nil, fmt.Errorf("no providers in pi company template")
	}
	names := make([]string, 0, len(provMap))
	for name := range provMap {
		names = append(names, name)
	}
	sort.Strings(names)
	base := strings.TrimRight(strings.TrimSpace(proxyBaseURL), "/")
	for _, name := range names {
		pRaw, _ := provMap[name].(map[string]any)
		if pRaw == nil {
			continue
		}
		pRaw["baseUrl"] = base
		pRaw["apiKey"] = "$" + picli.PiProviderKeyEnv(name)
		pRaw["authHeader"] = true
		delete(pRaw, "headers")
		if list, ok := pRaw["models"].([]any); ok {
			for _, item := range list {
				if mRaw, ok := item.(map[string]any); ok {
					delete(mRaw, "baseUrl")
					delete(mRaw, "headers")
				}
			}
		}
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	return append(out, '\n'), names, nil
}

// writeCompanyPiTemplate writes a synced company Pi gateway catalog into the
// account's private template folder, rewritten to target the local loopback proxy.
func writeCompanyPiTemplate(record storedProviderConnection, catalog *piCompanyCatalogPayload) error {
	if catalog == nil || len(catalog.ModelsJSON) == 0 {
		return fmt.Errorf("empty pi company catalog")
	}
	dir, err := companyPiTemplateDir(record.ID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	rewritten, _, err := rewriteCompanyPiModelsJSON(catalog.ModelsJSON, companyAccountBaseURL(record))
	if err != nil {
		return err
	}
	modelsPath := filepath.Join(dir, "models.json")
	if err := os.WriteFile(modelsPath, rewritten, 0o600); err != nil {
		return err
	}
	settingsPath := filepath.Join(dir, "settings.json")
	if len(catalog.SettingsJSON) > 0 {
		if err := os.WriteFile(settingsPath, catalog.SettingsJSON, 0o600); err != nil {
			return err
		}
	} else {
		_ = os.Remove(settingsPath)
	}
	if _, err := picli.LoadPiAgentTemplateFromDir(dir); err != nil {
		return fmt.Errorf("synced pi company template invalid: %w", err)
	}
	return nil
}

// prepareCompanyPiRuntime refreshes the synced Pi company template's baseUrl to
// match the current local loopback proxy port, registers the account placeholder
// key for every provider in that template, and points PI_CLI_AGENT_TEMPLATE_DIR
// for this turn at the account's template folder.
func prepareCompanyPiRuntime(record storedProviderConnection, keys *llm.ProviderAPIKeys) error {
	dir, err := companyPiTemplateDir(record.ID)
	if err != nil {
		return err
	}
	modelsPath := filepath.Join(dir, "models.json")
	raw, err := os.ReadFile(modelsPath)
	if err != nil {
		return fmt.Errorf("Pi company account is not synced yet; reconnect to the company server and try again")
	}
	rewritten, providers, err := rewriteCompanyPiModelsJSON(raw, companyAccountBaseURL(record))
	if err != nil {
		return fmt.Errorf("invalid Pi company template: %w", err)
	}
	if err := os.WriteFile(modelsPath, rewritten, 0o600); err != nil {
		return fmt.Errorf("cannot prepare Pi company template")
	}
	if keys.PiProviderKeys == nil {
		keys.PiProviderKeys = map[string]string{}
	}
	for _, prov := range providers {
		keys.PiProviderKeys[prov] = record.Credential
	}
	if record.UnderlyingProvider != "" {
		keys.PiProviderKeys[record.UnderlyingProvider] = record.Credential
	}
	keys.RuntimeEnvironment[picli.EnvPiAgentTemplateDir] = dir
	return nil
}
