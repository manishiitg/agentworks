package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
	"github.com/manishiitg/mcpagent/mcpclient"
	"github.com/mark3labs/mcp-go/mcp"
)

type externalMCPSkillRecord struct {
	ProjectID     string
	ProjectRoot   string
	FolderName    string
	SharedGuideID string
	URI           string
	Name          string
	Description   string
	Resources     []mcpclient.SkillResourceManifest
}

const externalMCPSharedSkillHost = "shared"

func externalMCPSharedSegment(guideID string) string {
	return strings.ReplaceAll(strings.TrimSpace(guideID), ":", "--")
}

// externalAuthorizedSharedSkills surfaces live Org/Team Shared guidance (#8200, #8785)
// over SEP-2640 using skill://shared/<segment>/<file> URIs, re-checking grants on every call.
func externalAuthorizedSharedSkills(ctx context.Context, claims *UserClaims) []externalMCPSkillRecord {
	if claims == nil || strings.TrimSpace(claims.UserID) == "" || IsLocalMode() {
		return nil
	}
	if claims.AccessToken != nil && claims.AccessToken.FileGuard != nil {
		return nil
	}
	store, actor, items, err := sharedSummaries(ctx)
	if err != nil || len(items) == 0 {
		return nil
	}
	var out []externalMCPSkillRecord
	seen := map[string]bool{}
	for _, item := range items {
		release, rErr := loadSharedRelease(ctx, store, actor, item)
		if rErr != nil {
			continue
		}
		for _, g := range release.guides {
			seg := externalMCPSharedSegment(g.ID)
			if _, nErr := mcpclient.ValidateRemoteSkillName(seg); nErr != nil {
				continue
			}
			entryURI := fmt.Sprintf("skill://%s/%s/%s", externalMCPSharedSkillHost, seg, skills.SkillFileName)
			if _, uErr := mcpclient.ValidateSkillURI(entryURI); uErr != nil || seen[entryURI] {
				continue
			}
			seen[entryURI] = true
			docs := release.files[g.ID]
			paths := make([]string, 0, len(docs))
			for rel := range docs {
				paths = append(paths, rel)
			}
			sort.Strings(paths)
			resources := make([]mcpclient.SkillResourceManifest, 0, len(paths))
			for _, rel := range paths {
				data := docs[rel]
				subURI := fmt.Sprintf("skill://%s/%s/%s", externalMCPSharedSkillHost, seg, rel)
				if _, suErr := mcpclient.ValidateSkillURI(subURI); suErr != nil {
					continue
				}
				sum := sha256.Sum256(data)
				resources = append(resources, mcpclient.SkillResourceManifest{
					URI:    subURI,
					Digest: "sha256:" + hex.EncodeToString(sum[:]),
					Size:   int64(len(data)),
				})
			}
			out = append(out, externalMCPSkillRecord{
				ProjectID:     externalMCPSharedSkillHost,
				FolderName:    seg,
				SharedGuideID: g.ID,
				URI:           entryURI,
				Name:          seg,
				Description:   strings.TrimSpace(g.Description),
				Resources:     resources,
			})
		}
	}
	if len(out) > 0 {
		logOnChangeEvery("ext_mcp_shared_sep2640|"+claims.UserID, 0, "[EXTERNAL_MCP_SKILLS] event=shared_listed person=%s guides=%d via=sep2640", claims.UserID, len(out))
	}
	return out
}

// externalMCPSkillsHTTP intercepts SEP-2640 (io.modelcontextprotocol/skills)
// JSON-RPC requests on /api/external/v1/mcp (skills/list, skills/get, and
// resources/read for skill:// URIs) so external MCP clients can discover and
// lazily load authorized project skills with SHA-256 digests.
func (api *StreamingAPI) externalMCPSkillsHTTP(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, agentworksclient.MaxBodyBytes))
	if err != nil {
		externalError(w, http.StatusBadRequest, "invalid_request", "Invalid MCP request.")
		return true
	}
	r.Body = io.NopCloser(bytes.NewReader(body))

	var rpc struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	if json.Unmarshal(body, &rpc) != nil {
		return false
	}

	switch rpc.Method {
	case mcpclient.MethodSkillsList:
		api.handleExternalMCPSkillsList(w, r, rpc.ID)
		return true
	case mcpclient.MethodSkillsGet:
		api.handleExternalMCPSkillsGet(w, r, rpc.ID, rpc.Params)
		return true
	case string(mcp.MethodResourcesRead):
		var params struct {
			URI string `json:"uri"`
		}
		if json.Unmarshal(rpc.Params, &params) == nil && strings.HasPrefix(strings.ToLower(strings.TrimSpace(params.URI)), "skill://") {
			api.handleExternalMCPSkillRead(w, r, rpc.ID, strings.TrimSpace(params.URI))
			return true
		}
	}
	return false
}

func externalMCPJSONRPCResult(w http.ResponseWriter, id json.RawMessage, result any) {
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

func externalMCPJSONRPCError(w http.ResponseWriter, id json.RawMessage, code int, message string) {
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

func externalSkillWireObject(rec externalMCPSkillRecord) map[string]any {
	resources := rec.Resources
	if resources == nil {
		resources = []mcpclient.SkillResourceManifest{}
	}
	return map[string]any{
		"uri": rec.URI,
		"frontmatter": map[string]any{
			"name":        rec.Name,
			"description": rec.Description,
		},
		"resources": resources,
	}
}

func externalAuthorizedProjectSkills(ctx context.Context, claims *UserClaims) ([]externalMCPSkillRecord, error) {
	if claims == nil {
		return nil, fmt.Errorf("unauthorized")
	}
	if claims.AccessToken != nil {
		if claims.AccessToken.FileGuard != nil || !claims.AccessToken.Allows("crews:read") {
			return nil, nil
		}
	}
	crews, err := listAccessibleCrewProjects(ctx, claims.UserID, "")
	if err != nil {
		return nil, err
	}
	wsURL := getWorkspaceAPIURL()
	var out []externalMCPSkillRecord
	for _, crew := range crews {
		rawID, _ := crew["id"].(string)
		projectID := workspaceTokenProjectID(rawID)
		if projectID == "" || strings.ContainsAny(projectID, "/\\:\x00 ") {
			continue
		}
		if claims.AccessToken != nil && !claims.AccessToken.AllowsCrew(projectID) {
			continue
		}
		rawPath, _ := crew["workspace_path"].(string)
		ref, ok := resolveCrewPath(ctx, claims.UserID, rawPath)
		if !ok || ref.Rest != "" || crewAccessFor(claims, ref) == crewAccessNone {
			continue
		}
		inv, discErr := skills.DiscoverSkillsIn(wsURL, ref.Root)
		if discErr != nil || inv == nil {
			continue
		}
		syncInstalledCompanySkills(ctx, companySkillActor(ctx), wsURL, ref.Root, inv)
		reader := skills.NewInstalledSkillReader(wsURL, ref.Root)
		for _, sk := range inv.Skills {
			folder, vErr := skills.ValidateSkillName(sk.FolderName)
			if vErr != nil {
				continue
			}
			skillName := strings.TrimSpace(sk.Frontmatter.Name)
			if skillName == "" {
				skillName = folder
			}
			if _, nErr := mcpclient.ValidateRemoteSkillName(skillName); nErr != nil {
				skillName = folder
				if _, fErr := mcpclient.ValidateRemoteSkillName(skillName); fErr != nil {
					continue
				}
			}
			entryURI := fmt.Sprintf("skill://%s/%s/SKILL.md", projectID, folder)
			if _, uErr := mcpclient.ValidateSkillURI(entryURI); uErr != nil {
				continue
			}
			var resources []mcpclient.SkillResourceManifest
			if mainFile, readErr := reader(folder, skills.SkillFileName); readErr == nil {
				mainRaw := []byte(mainFile.Content)
				sum := sha256.Sum256(mainRaw)
				resources = append(resources, mcpclient.SkillResourceManifest{
					URI:    entryURI,
					Digest: "sha256:" + hex.EncodeToString(sum[:]),
					Size:   int64(len(mainRaw)),
				})
				for _, rel := range mainFile.AvailableFiles {
					if rel == "" || rel == skills.SkillFileName {
						continue
					}
					subFile, subErr := reader(folder, rel)
					if subErr != nil {
						continue
					}
					subURI := fmt.Sprintf("skill://%s/%s/%s", projectID, folder, rel)
					if _, suErr := mcpclient.ValidateSkillURI(subURI); suErr != nil {
						continue
					}
					subRaw := []byte(subFile.Content)
					subSum := sha256.Sum256(subRaw)
					resources = append(resources, mcpclient.SkillResourceManifest{
						URI:    subURI,
						Digest: "sha256:" + hex.EncodeToString(subSum[:]),
						Size:   int64(len(subRaw)),
					})
				}
			}
			out = append(out, externalMCPSkillRecord{
				ProjectID:   projectID,
				ProjectRoot: ref.Root,
				FolderName:  folder,
				URI:         entryURI,
				Name:        skillName,
				Description: strings.TrimSpace(sk.Frontmatter.Description),
				Resources:   resources,
			})
		}
	}
	out = append(out, externalAuthorizedSharedSkills(ctx, claims)...)
	sort.Slice(out, func(i, j int) bool {
		return out[i].URI < out[j].URI
	})
	return out, nil
}

func (api *StreamingAPI) handleExternalMCPSkillsList(w http.ResponseWriter, r *http.Request, id json.RawMessage) {
	claims := GetUserFromContext(r.Context())
	records, err := externalAuthorizedProjectSkills(r.Context(), claims)
	if err != nil {
		log.Printf("[MCP] event=external_skill_refused method=skills/list reason=list_failed")
		externalMCPJSONRPCError(w, id, mcp.INTERNAL_ERROR, "failed to list project skills")
		return
	}
	items := make([]map[string]any, 0, len(records))
	for _, rec := range records {
		items = append(items, externalSkillWireObject(rec))
	}
	log.Printf("[MCP] event=external_skills_list user=%q count=%d", claims.UserID, len(items))
	externalMCPJSONRPCResult(w, id, map[string]any{"skills": items})
}

func (api *StreamingAPI) handleExternalMCPSkillsGet(w http.ResponseWriter, r *http.Request, id json.RawMessage, rawParams json.RawMessage) {
	claims := GetUserFromContext(r.Context())
	var params struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(rawParams, &params); err != nil || strings.TrimSpace(params.URI) == "" {
		externalMCPJSONRPCError(w, id, mcp.INVALID_PARAMS, "uri is required")
		return
	}
	uri, err := mcpclient.ValidateSkillURI(params.URI)
	if err != nil {
		log.Printf("[MCP] event=external_skill_refused method=skills/get uri=%q reason=invalid_uri", params.URI)
		externalMCPJSONRPCError(w, id, mcp.INVALID_PARAMS, err.Error())
		return
	}
	records, err := externalAuthorizedProjectSkills(r.Context(), claims)
	if err != nil {
		externalMCPJSONRPCError(w, id, mcp.INTERNAL_ERROR, "failed to read project skills")
		return
	}
	for _, rec := range records {
		if rec.URI == uri {
			externalMCPJSONRPCResult(w, id, externalSkillWireObject(rec))
			return
		}
	}
	log.Printf("[MCP] event=external_skill_refused method=skills/get user=%q uri=%q reason=not_found", claims.UserID, uri)
	externalMCPJSONRPCError(w, id, mcp.RESOURCE_NOT_FOUND, fmt.Sprintf("skill %q not found", uri))
}

func (api *StreamingAPI) handleExternalMCPSkillRead(w http.ResponseWriter, r *http.Request, id json.RawMessage, rawURI string) {
	claims := GetUserFromContext(r.Context())
	uri, err := mcpclient.ValidateSkillURI(rawURI)
	if err != nil {
		log.Printf("[MCP] event=external_skill_refused method=resources/read uri=%q reason=invalid_uri", rawURI)
		externalMCPJSONRPCError(w, id, mcp.INVALID_PARAMS, err.Error())
		return
	}
	records, err := externalAuthorizedProjectSkills(r.Context(), claims)
	if err != nil {
		externalMCPJSONRPCError(w, id, mcp.INTERNAL_ERROR, "failed to read project skills")
		return
	}
	if uri == mcpclient.SkillsIndexURI {
		items := make([]map[string]any, 0, len(records))
		for _, rec := range records {
			items = append(items, externalSkillWireObject(rec))
		}
		encoded, _ := json.Marshal(map[string]any{"skills": items})
		externalMCPJSONRPCResult(w, id, mcp.ReadResourceResult{
			Contents: []mcp.ResourceContents{
				mcp.TextResourceContents{
					URI:      mcpclient.SkillsIndexURI,
					MIMEType: "application/json",
					Text:     string(encoded),
				},
			},
		})
		return
	}

	u, err := url.Parse(uri)
	if err != nil {
		externalMCPJSONRPCError(w, id, mcp.INVALID_PARAMS, "invalid skill URI")
		return
	}
	projectID := u.Host
	trimmedPath := strings.TrimPrefix(u.Path, "/")
	folderName, relPath, ok := strings.Cut(trimmedPath, "/")
	if !ok || folderName == "" || relPath == "" {
		log.Printf("[MCP] event=external_skill_refused method=resources/read uri=%q reason=invalid_skill_path", uri)
		externalMCPJSONRPCError(w, id, mcp.INVALID_PARAMS, "skill URI must be skill://<project>/<skill>/<file>")
		return
	}
	for _, rec := range records {
		if rec.ProjectID != projectID || rec.FolderName != folderName {
			continue
		}
		if rec.SharedGuideID != "" {
			reply, sErr := serveSharedGuidance(r.Context(), rec.SharedGuideID, relPath)
			if sErr != nil {
				log.Printf("[MCP] event=external_skill_refused method=resources/read user=%q uri=%q reason=shared_unavailable", claims.UserID, uri)
				externalMCPJSONRPCError(w, id, mcp.RESOURCE_NOT_FOUND, errSharedUnavailable.Error())
				return
			}
			log.Printf("[MCP] event=external_skill_loaded user=%q project=%q skill=%q path=%q bytes=%d", claims.UserID, projectID, folderName, relPath, len(reply.Content))
			externalMCPJSONRPCResult(w, id, mcp.ReadResourceResult{
				Contents: []mcp.ResourceContents{
					mcp.TextResourceContents{
						URI:      uri,
						MIMEType: "text/markdown",
						Text:     reply.Content,
					},
				},
			})
			return
		}
		reader := skills.NewInstalledSkillReader(getWorkspaceAPIURL(), rec.ProjectRoot)
		file, readErr := reader(folderName, relPath)
		if readErr != nil {
			log.Printf("[MCP] event=external_skill_refused method=resources/read user=%q uri=%q reason=file_not_found", claims.UserID, uri)
			externalMCPJSONRPCError(w, id, mcp.RESOURCE_NOT_FOUND, readErr.Error())
			return
		}
		log.Printf("[MCP] event=external_skill_loaded user=%q project=%q skill=%q path=%q bytes=%d", claims.UserID, projectID, folderName, relPath, len(file.Content))
		externalMCPJSONRPCResult(w, id, mcp.ReadResourceResult{
			Contents: []mcp.ResourceContents{
				mcp.TextResourceContents{
					URI:      uri,
					MIMEType: "text/markdown",
					Text:     file.Content,
				},
			},
		})
		return
	}
	log.Printf("[MCP] event=external_skill_refused method=resources/read user=%q uri=%q reason=not_found_or_unauthorized", claims.UserID, uri)
	externalMCPJSONRPCError(w, id, mcp.RESOURCE_NOT_FOUND, fmt.Sprintf("skill resource %q not found", uri))
}
