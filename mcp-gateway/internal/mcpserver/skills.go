package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/manishiitg/coding-agent-loop/mcp-gateway/internal/auth"
	"github.com/manishiitg/coding-agent-loop/mcp-gateway/internal/policy"
	"github.com/manishiitg/coding-agent-loop/mcp-gateway/internal/store"
	"github.com/manishiitg/coding-agent-loop/mcp-gateway/internal/upstream"
)

const maxSkillsHTTPRequestBytes = 256 * 1024

// ConnectorSkills returns a shallow copy of the lightweight SEP-2640 skills
// discovered for connectorID.
func (g *Gateway) ConnectorSkills(connectorID string) []upstream.SkillEntry {
	g.mu.RLock()
	entries := g.connectorSkills[connectorID]
	g.mu.RUnlock()
	if len(entries) == 0 {
		return nil
	}
	out := make([]upstream.SkillEntry, len(entries))
	copy(out, entries)
	return out
}

func (g *Gateway) setConnectorSkills(connectorID string, entries []upstream.SkillEntry) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.connectorSkills == nil {
		g.connectorSkills = make(map[string][]upstream.SkillEntry)
	}
	if len(entries) == 0 {
		delete(g.connectorSkills, connectorID)
		return
	}
	cp := make([]upstream.SkillEntry, len(entries))
	copy(cp, entries)
	g.connectorSkills[connectorID] = cp
}

func (g *Gateway) deleteConnectorSkills(connectorID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.connectorSkills, connectorID)
}

func gatewayRequestIdentity(ctx context.Context) (auth.Identity, bool) {
	if id, ok := auth.FromContext(ctx); ok {
		return id, true
	}
	if id, ok := ctx.Value(identityKey{}).(auth.Identity); ok {
		return id, true
	}
	return auth.Identity{}, false
}

func (g *Gateway) connectorAuthorizedForSkills(eval *policy.Evaluator, id auth.Identity, c store.Connector, scopedConnector string, isBuilder bool) bool {
	if c.WorkspaceID != id.WorkspaceID || c.Status != store.StatusActive {
		return false
	}
	if scopedConnector != "" && c.ID != scopedConnector {
		return false
	}
	if isBuilder && c.VaultID != "" && !g.store.VaultOwnedBy(id.UserID, c.VaultID) {
		return false
	}
	tools := g.store.ListTools(id.WorkspaceID)
	connectorHasTools := false
	for _, t := range tools {
		if t.ConnectorID != c.ID {
			continue
		}
		connectorHasTools = true
		if isBuilder {
			if _, err := eval.AuthorizeSetup(id, t.PublicName); err == nil {
				return true
			}
		} else if eval.Visible(id, t.PublicName) {
			return true
		}
	}
	if connectorHasTools {
		return false
	}
	// Pure skill-only connector (0 tools): still enforce vault membership/ownership.
	if c.VaultID == "" {
		return isBuilder
	}
	if id.AllowedCrewVault != "" && id.AllowedCrewVault == c.VaultID {
		return true
	}
	if g.store.VaultOwnedBy(id.UserID, c.VaultID) {
		return true
	}
	for _, gid := range g.store.GroupsOf(id.UserID) {
		if gid == c.VaultID {
			return true
		}
	}
	return false
}

type gatewaySkillBinding struct {
	Connector   store.Connector
	Upstream    upstream.SkillEntry
	Exposed     upstream.SkillEntry
	Namespaced  bool
	Prefix      string
}

func namespaceSkillURI(prefix, rawURI string) string {
	u, err := url.Parse(rawURI)
	if err != nil || u.Host == "" {
		return rawURI
	}
	return "skill://" + prefix + "/" + u.Host + u.Path
}

func unnamespaceSkillURI(prefix, rawURI string) (string, bool) {
	u, err := url.Parse(rawURI)
	if err != nil || !strings.EqualFold(u.Scheme, "skill") || u.Host != prefix {
		return "", false
	}
	trimmed := strings.TrimPrefix(u.Path, "/")
	if trimmed == "" {
		return "", false
	}
	host, rest, hasRest := strings.Cut(trimmed, "/")
	if host == "" {
		return "", false
	}
	if hasRest {
		return "skill://" + host + "/" + rest, true
	}
	return "skill://" + host, true
}

func exposeSkillEntry(c store.Connector, entry upstream.SkillEntry, namespace bool) gatewaySkillBinding {
	prefix := NamespacePrefix(c.Provider, c.InstanceSlug)
	if !namespace || prefix == "" {
		return gatewaySkillBinding{
			Connector:  c,
			Upstream:   entry,
			Exposed:    entry,
			Namespaced: false,
			Prefix:     prefix,
		}
	}
	exposed := upstream.SkillEntry{
		URI:         namespaceSkillURI(prefix, entry.URI),
		Name:        prefix + "__" + entry.Name,
		Description: entry.Description,
		Dynamic:     entry.Dynamic,
	}
	if len(entry.Resources) > 0 {
		exposed.Resources = make([]upstream.SkillResourceManifest, len(entry.Resources))
		for i, res := range entry.Resources {
			exposed.Resources[i] = upstream.SkillResourceManifest{
				URI:    namespaceSkillURI(prefix, res.URI),
				Digest: res.Digest,
				Size:   res.Size,
			}
		}
	}
	return gatewaySkillBinding{
		Connector:  c,
		Upstream:   entry,
		Exposed:    exposed,
		Namespaced: true,
		Prefix:     prefix,
	}
}

func (g *Gateway) authorizedSkillBindings(ctx context.Context) ([]gatewaySkillBinding, error) {
	id, ok := gatewayRequestIdentity(ctx)
	if !ok {
		return nil, fmt.Errorf("unauthorized")
	}
	eval, err := policy.NewEvaluator(g.store)
	if err != nil {
		return nil, err
	}
	scopedConnector, _ := ctx.Value(connectorKey{}).(string)
	isBuilder := ctx.Value(builderKey{}) == true
	namespace := scopedConnector == ""

	connectors := g.store.ListConnectors(id.WorkspaceID)
	sort.Slice(connectors, func(i, j int) bool { return connectors[i].ID < connectors[j].ID })

	var out []gatewaySkillBinding
	for _, c := range connectors {
		if !g.connectorAuthorizedForSkills(eval, id, c, scopedConnector, isBuilder) {
			continue
		}
		skills := g.ConnectorSkills(c.ID)
		for _, entry := range skills {
			out = append(out, exposeSkillEntry(c, entry, namespace))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Exposed.Name < out[j].Exposed.Name
	})
	return out, nil
}

func sep2640SkillWireObject(entry upstream.SkillEntry) map[string]any {
	obj := map[string]any{
		"uri": entry.URI,
		"frontmatter": map[string]any{
			"name":        entry.Name,
			"description": entry.Description,
		},
	}
	if entry.Dynamic {
		obj["resources"] = "dynamic"
	} else if len(entry.Resources) > 0 {
		obj["resources"] = entry.Resources
	} else {
		obj["resources"] = []upstream.SkillResourceManifest{}
	}
	return obj
}

type skillsJSONRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

// wrapSkillsHTTP intercepts SEP-2640 JSON-RPC requests (skills/list, skills/get,
// and resources/read for skill:// URIs) while forwarding all standard MCP
// methods untouched to the underlying Streamable HTTP server.
func (g *Gateway) wrapSkillsHTTP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			next.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, maxSkillsHTTPRequestBytes+1))
		if err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		if len(body) > maxSkillsHTTPRequestBytes {
			// Pass oversized non-skills bodies through untouched (tools/call payloads can be larger).
			r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body), r.Body))
			next.ServeHTTP(w, r)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))

		var rpc skillsJSONRPCRequest
		if json.Unmarshal(body, &rpc) != nil {
			next.ServeHTTP(w, r)
			return
		}
		switch rpc.Method {
		case upstream.MethodSkillsList:
			g.handleSkillsListHTTP(w, r, rpc)
			return
		case upstream.MethodSkillsGet:
			g.handleSkillsGetHTTP(w, r, rpc)
			return
		case string(mcp.MethodResourcesRead):
			var params struct {
				URI string `json:"uri"`
			}
			if json.Unmarshal(rpc.Params, &params) == nil && strings.HasPrefix(strings.ToLower(strings.TrimSpace(params.URI)), "skill://") {
				g.handleSkillResourceReadHTTP(w, r, rpc, strings.TrimSpace(params.URI))
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSONRPCResult(w http.ResponseWriter, id json.RawMessage, result any) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": mcp.JSONRPC_VERSION,
		"id":      id,
		"result":  result,
	})
}

func writeJSONRPCError(w http.ResponseWriter, id json.RawMessage, code int, message string) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": mcp.JSONRPC_VERSION,
		"id":      id,
		"error": map[string]any{
			"code":    code,
			"message": message,
		},
	})
}

func (g *Gateway) handleSkillsListHTTP(w http.ResponseWriter, r *http.Request, rpc skillsJSONRPCRequest) {
	bindings, err := g.authorizedSkillBindings(r.Context())
	if err != nil {
		log.Printf("[MCP] event=gateway_skill_refused method=skills/list reason=unauthorized")
		writeJSONRPCError(w, rpc.ID, mcp.INVALID_REQUEST, "unauthorized")
		return
	}
	skills := make([]map[string]any, 0, len(bindings))
	for _, b := range bindings {
		skills = append(skills, sep2640SkillWireObject(b.Exposed))
	}
	writeJSONRPCResult(w, rpc.ID, map[string]any{"skills": skills})
}

func (g *Gateway) handleSkillsGetHTTP(w http.ResponseWriter, r *http.Request, rpc skillsJSONRPCRequest) {
	var params struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(rpc.Params, &params); err != nil || strings.TrimSpace(params.URI) == "" {
		writeJSONRPCError(w, rpc.ID, mcp.INVALID_PARAMS, "uri is required")
		return
	}
	uri, err := upstream.ValidateSkillURI(params.URI)
	if err != nil {
		log.Printf("[MCP] event=gateway_skill_refused method=skills/get uri=%q reason=invalid_uri", params.URI)
		writeJSONRPCError(w, rpc.ID, mcp.INVALID_PARAMS, err.Error())
		return
	}
	bindings, err := g.authorizedSkillBindings(r.Context())
	if err != nil {
		log.Printf("[MCP] event=gateway_skill_refused method=skills/get uri=%q reason=unauthorized", uri)
		writeJSONRPCError(w, rpc.ID, mcp.INVALID_REQUEST, "unauthorized")
		return
	}
	for _, b := range bindings {
		if b.Exposed.URI != uri {
			continue
		}
		id, _ := gatewayRequestIdentity(r.Context())
		callCtx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		if up, connErr := g.ensureConnected(callCtx, id.WorkspaceID, b.Connector.ID); connErr == nil && up != nil {
			if refreshed, getErr := up.GetSkill(callCtx, b.Upstream.URI); getErr == nil && refreshed != nil {
				rebound := exposeSkillEntry(b.Connector, *refreshed, b.Namespaced)
				writeJSONRPCResult(w, rpc.ID, sep2640SkillWireObject(rebound.Exposed))
				return
			}
		}
		writeJSONRPCResult(w, rpc.ID, sep2640SkillWireObject(b.Exposed))
		return
	}
	log.Printf("[MCP] event=gateway_skill_refused method=skills/get uri=%q reason=not_found", uri)
	writeJSONRPCError(w, rpc.ID, mcp.RESOURCE_NOT_FOUND, fmt.Sprintf("skill %q not found", uri))
}

func (g *Gateway) handleSkillResourceReadHTTP(w http.ResponseWriter, r *http.Request, rpc skillsJSONRPCRequest, rawURI string) {
	uri, err := upstream.ValidateSkillURI(rawURI)
	if err != nil {
		log.Printf("[MCP] event=gateway_skill_refused method=resources/read uri=%q reason=invalid_uri", rawURI)
		writeJSONRPCError(w, rpc.ID, mcp.INVALID_PARAMS, err.Error())
		return
	}
	bindings, err := g.authorizedSkillBindings(r.Context())
	if err != nil {
		log.Printf("[MCP] event=gateway_skill_refused method=resources/read uri=%q reason=unauthorized", uri)
		writeJSONRPCError(w, rpc.ID, mcp.INVALID_REQUEST, "unauthorized")
		return
	}
	if uri == upstream.SkillsIndexURI {
		skills := make([]map[string]any, 0, len(bindings))
		for _, b := range bindings {
			skills = append(skills, sep2640SkillWireObject(b.Exposed))
		}
		encoded, _ := json.Marshal(map[string]any{"skills": skills})
		writeJSONRPCResult(w, rpc.ID, mcp.ReadResourceResult{
			Contents: []mcp.ResourceContents{
				mcp.TextResourceContents{
					URI:      upstream.SkillsIndexURI,
					MIMEType: "application/json",
					Text:     string(encoded),
				},
			},
		})
		return
	}

	var matched *gatewaySkillBinding
	var upstreamURI string
	var expectedDigest string
	var expectedSize int64

	for i := range bindings {
		b := &bindings[i]
		root := strings.TrimSuffix(strings.TrimRight(b.Exposed.URI, "/"), "/SKILL.md")
		if uri != b.Exposed.URI && !strings.HasPrefix(uri, root+"/") {
			continue
		}
		if b.Namespaced {
			u, ok := unnamespaceSkillURI(b.Prefix, uri)
			if !ok {
				continue
			}
			upstreamURI = u
		} else {
			upstreamURI = uri
		}
		for _, res := range b.Exposed.Resources {
			if res.URI == uri {
				expectedDigest = res.Digest
				expectedSize = res.Size
				break
			}
		}
		matched = b
		break
	}
	if matched == nil {
		log.Printf("[MCP] event=gateway_skill_refused method=resources/read uri=%q reason=not_found_or_unauthorized", uri)
		writeJSONRPCError(w, rpc.ID, mcp.RESOURCE_NOT_FOUND, fmt.Sprintf("skill resource %q not found", uri))
		return
	}

	id, _ := gatewayRequestIdentity(r.Context())
	callCtx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	up, err := g.ensureConnected(callCtx, id.WorkspaceID, matched.Connector.ID)
	if err != nil || up == nil {
		log.Printf("[MCP] event=gateway_skill_refused connector=%q uri=%q reason=upstream_unavailable", matched.Connector.ID, uri)
		writeJSONRPCError(w, rpc.ID, mcp.INTERNAL_ERROR, "upstream connection unavailable")
		return
	}
	res, raw, err := up.ReadSkillResource(callCtx, upstreamURI)
	if err != nil {
		if upstream.IsSessionDead(err) {
			g.evictUpstreamIfSame(matched.Connector.ID, up)
		}
		log.Printf("[MCP] event=gateway_skill_refused connector=%q uri=%q reason=upstream_read_failed", matched.Connector.ID, uri)
		writeJSONRPCError(w, rpc.ID, mcp.INTERNAL_ERROR, fmt.Sprintf("upstream skill read failed: %s", safeUpstreamErrorDetail(err)))
		return
	}
	verified, reason, vErr := upstream.VerifySkillDigest(raw, expectedDigest, expectedSize)
	if vErr != nil {
		log.Printf("[MCP] event=gateway_skill_refused connector=%q uri=%q reason=%s", matched.Connector.ID, uri, reason)
		writeJSONRPCError(w, rpc.ID, mcp.INVALID_PARAMS, vErr.Error())
		return
	}
	// Rewrite returned content URI to the exposed URI when namespaced.
	if matched.Namespaced && res != nil {
		rewritten := make([]mcp.ResourceContents, 0, len(res.Contents))
		for _, item := range res.Contents {
			switch typed := item.(type) {
			case mcp.TextResourceContents:
				typed.URI = uri
				rewritten = append(rewritten, typed)
			case *mcp.TextResourceContents:
				if typed != nil {
					cp := *typed
					cp.URI = uri
					rewritten = append(rewritten, cp)
				}
			case mcp.BlobResourceContents:
				typed.URI = uri
				rewritten = append(rewritten, typed)
			case *mcp.BlobResourceContents:
				if typed != nil {
					cp := *typed
					cp.URI = uri
					rewritten = append(rewritten, cp)
				}
			default:
				rewritten = append(rewritten, item)
			}
		}
		res = &mcp.ReadResourceResult{Contents: rewritten}
	}
	log.Printf("[MCP] event=gateway_skill_loaded connector=%q uri=%q verified_sha256=%t bytes=%d", matched.Connector.ID, uri, verified, len(raw))
	writeJSONRPCResult(w, rpc.ID, res)
}
