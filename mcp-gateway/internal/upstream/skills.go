package upstream

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
)

const (
	// SkillsExtensionID is the MCP SEP-2640 extension identifier.
	SkillsExtensionID = "io.modelcontextprotocol/skills"
	// SkillsIndexURI is the fallback catalog resource URI.
	SkillsIndexURI = "skill://index.json"
	// MethodSkillsList enumerates server skills.
	MethodSkillsList = "skills/list"
	// MethodSkillsGet retrieves one skill manifest by URI.
	MethodSkillsGet = "skills/get"

	maxGatewaySkillsPerConnector = 128
	maxGatewaySkillPages         = 20
	maxGatewaySkillDescBytes     = 512
	maxGatewaySkillFileBytes     = 512 * 1024
	maxGatewaySkillResources     = 128
	gatewaySkillTimeout          = 10 * time.Second
)

var gatewaySkillRPCSeq atomic.Int64

// SkillResourceManifest describes one file in an upstream MCP skill bundle.
type SkillResourceManifest struct {
	URI    string `json:"uri"`
	Digest string `json:"digest,omitempty"`
	Size   int64  `json:"size,omitempty"`
}

func (m *SkillResourceManifest) UnmarshalJSON(data []byte) error {
	var raw struct {
		URI    string `json:"uri"`
		Digest string `json:"digest"`
		SHA256 string `json:"sha256"`
		Size   int64  `json:"size"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	m.URI = strings.TrimSpace(raw.URI)
	m.Digest = strings.TrimSpace(raw.Digest)
	if m.Digest == "" {
		m.Digest = strings.TrimSpace(raw.SHA256)
	}
	m.Size = raw.Size
	return nil
}

// SkillEntry is the lightweight catalog metadata discovered from an upstream MCP server.
// Remote tool-approval frontmatter is intentionally omitted.
type SkillEntry struct {
	URI         string                  `json:"uri"`
	Name        string                  `json:"name"`
	Description string                  `json:"description,omitempty"`
	Resources   []SkillResourceManifest `json:"resources,omitempty"`
	Dynamic     bool                    `json:"dynamic,omitempty"`
}

func (e *SkillEntry) UnmarshalJSON(data []byte) error {
	var raw struct {
		URI         string `json:"uri"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Digest      string `json:"digest"`
		SHA256      string `json:"sha256"`
		Size        int64  `json:"size"`
		Frontmatter struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"frontmatter"`
		Resources json.RawMessage `json:"resources"`
		Dynamic   bool            `json:"dynamic"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	e.URI = strings.TrimSpace(raw.URI)
	e.Name = strings.TrimSpace(raw.Frontmatter.Name)
	if e.Name == "" {
		e.Name = strings.TrimSpace(raw.Name)
	}
	e.Description = strings.TrimSpace(raw.Frontmatter.Description)
	if e.Description == "" {
		e.Description = strings.TrimSpace(raw.Description)
	}
	e.Dynamic = raw.Dynamic

	trimmed := strings.TrimSpace(string(raw.Resources))
	if trimmed == `"dynamic"` {
		e.Dynamic = true
		e.Resources = nil
	} else if len(trimmed) > 0 && trimmed != "null" {
		var resources []SkillResourceManifest
		if err := json.Unmarshal(raw.Resources, &resources); err != nil {
			return err
		}
		e.Resources = resources
	}
	topDigest := strings.TrimSpace(raw.Digest)
	if topDigest == "" {
		topDigest = strings.TrimSpace(raw.SHA256)
	}
	if topDigest != "" && e.URI != "" {
		found := false
		for i := range e.Resources {
			if e.Resources[i].URI == e.URI {
				if e.Resources[i].Digest == "" {
					e.Resources[i].Digest = topDigest
				}
				if e.Resources[i].Size == 0 && raw.Size > 0 {
					e.Resources[i].Size = raw.Size
				}
				found = true
				break
			}
		}
		if !found {
			e.Resources = append(e.Resources, SkillResourceManifest{
				URI:    e.URI,
				Digest: topDigest,
				Size:   raw.Size,
			})
		}
	}
	return nil
}

// HasSkillsExtension reports whether caps advertises io.modelcontextprotocol/skills.
func HasSkillsExtension(caps mcp.ServerCapabilities) bool {
	if caps.Extensions != nil {
		if _, ok := caps.Extensions[SkillsExtensionID]; ok {
			return true
		}
	}
	if caps.Experimental != nil {
		if _, ok := caps.Experimental[SkillsExtensionID]; ok {
			return true
		}
	}
	return false
}

// ValidateSkillURI enforces skill:// URIs without traversal, backslashes, query/fragment, or NULs.
func ValidateSkillURI(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("skill URI is empty")
	}
	if strings.ContainsRune(trimmed, '\x00') || strings.ContainsRune(trimmed, '\\') {
		return "", fmt.Errorf("skill URI contains disallowed characters: %q", raw)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid skill URI %q: %w", raw, err)
	}
	if !strings.EqualFold(u.Scheme, "skill") {
		return "", fmt.Errorf("skill URI must use skill:// scheme: %q", raw)
	}
	if u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return "", fmt.Errorf("skill URI has invalid host or disallowed query/fragment: %q", raw)
	}
	if u.Host == "." || u.Host == ".." || strings.Contains(u.Host, "..") || strings.ContainsAny(u.Host, "/\\:") {
		return "", fmt.Errorf("skill URI host must be a safe segment: %q", raw)
	}
	if u.Path != "" {
		for _, seg := range strings.Split(strings.TrimPrefix(u.Path, "/"), "/") {
			if seg == "." || seg == ".." {
				return "", fmt.Errorf("skill URI path contains traversal: %q", raw)
			}
		}
		cleanPath := path.Clean(u.Path)
		if strings.HasPrefix(cleanPath, "/..") || cleanPath == "/.." {
			return "", fmt.Errorf("skill URI path escapes root: %q", raw)
		}
	}
	return "skill://" + u.Host + u.Path, nil
}

func validateSkillName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" || len(name) > 128 || name == "." || name == ".." || strings.Contains(name, "..") ||
		strings.ContainsAny(name, "/\\:\x00\r\n\t ") {
		return "", fmt.Errorf("invalid skill name %q", raw)
	}
	return name, nil
}

func normalizeDigest(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	lower := strings.ToLower(trimmed)
	hexPart := lower
	if strings.HasPrefix(lower, "sha256:") {
		hexPart = strings.TrimPrefix(lower, "sha256:")
	} else if strings.Contains(lower, ":") {
		return "", fmt.Errorf("unsupported digest algorithm in %q", raw)
	}
	if len(hexPart) != 64 {
		return "", fmt.Errorf("invalid sha256 digest length in %q", raw)
	}
	if _, err := hex.DecodeString(hexPart); err != nil {
		return "", fmt.Errorf("invalid sha256 digest hex in %q", raw)
	}
	return "sha256:" + hexPart, nil
}

// VerifySkillDigest verifies raw bytes against an optional SHA-256 digest and byte size.
func VerifySkillDigest(raw []byte, expectedDigest string, expectedSize int64) (bool, string, error) {
	if expectedSize > 0 && int64(len(raw)) != expectedSize {
		return false, "size_mismatch", fmt.Errorf("skill resource size mismatch: expected %d bytes, got %d", expectedSize, len(raw))
	}
	trimmed := strings.TrimSpace(expectedDigest)
	if trimmed == "" {
		return false, "", nil
	}
	norm, err := normalizeDigest(trimmed)
	if err != nil {
		return false, "invalid_digest", err
	}
	sum := sha256.Sum256(raw)
	actual := "sha256:" + hex.EncodeToString(sum[:])
	if subtle.ConstantTimeCompare([]byte(actual), []byte(norm)) != 1 {
		return false, "digest_mismatch", fmt.Errorf("skill resource digest mismatch: expected %s, got %s", norm, actual)
	}
	return true, "", nil
}

func skillRootURI(entryURI string) string {
	trimmed := strings.TrimRight(entryURI, "/")
	if strings.HasSuffix(trimmed, "/SKILL.md") {
		return strings.TrimSuffix(trimmed, "/SKILL.md")
	}
	return trimmed
}

func normalizeSkillEntries(label string, raw []SkillEntry) []SkillEntry {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]SkillEntry, 0, min(len(raw), maxGatewaySkillsPerConnector))
	for _, entry := range raw {
		if len(out) >= maxGatewaySkillsPerConnector {
			break
		}
		uri, err := ValidateSkillURI(entry.URI)
		if err != nil {
			log.Printf("[MCP] event=gateway_skills_discovery_refused upstream=%q skill=%q reason=invalid_uri", label, entry.Name)
			continue
		}
		name := strings.TrimSpace(entry.Name)
		if name == "" {
			if u, parseErr := url.Parse(uri); parseErr == nil {
				trimmedPath := strings.TrimSuffix(strings.Trim(u.Path, "/"), "/SKILL.md")
				if trimmedPath == "" {
					name = u.Host
				} else if idx := strings.LastIndex(trimmedPath, "/"); idx >= 0 {
					name = trimmedPath[idx+1:]
				} else {
					name = trimmedPath
				}
			}
		}
		validName, err := validateSkillName(name)
		if err != nil || seen[validName] {
			continue
		}
		seen[validName] = true

		desc := strings.Join(strings.Fields(strings.TrimSpace(entry.Description)), " ")
		if len(desc) > maxGatewaySkillDescBytes {
			desc = desc[:maxGatewaySkillDescBytes]
		}
		root := skillRootURI(uri)
		var resources []SkillResourceManifest
		if !entry.Dynamic && len(entry.Resources) > 0 {
			resources = make([]SkillResourceManifest, 0, min(len(entry.Resources), maxGatewaySkillResources))
			for _, res := range entry.Resources {
				if len(resources) >= maxGatewaySkillResources {
					break
				}
				resURI, rErr := ValidateSkillURI(res.URI)
				if rErr != nil {
					continue
				}
				if resURI != uri && resURI != root && !strings.HasPrefix(resURI, root+"/") {
					continue
				}
				normDigest, dErr := normalizeDigest(res.Digest)
				if dErr != nil {
					continue
				}
				resources = append(resources, SkillResourceManifest{
					URI:    resURI,
					Digest: normDigest,
					Size:   res.Size,
				})
			}
		}
		out = append(out, SkillEntry{
			URI:         uri,
			Name:        validName,
			Description: desc,
			Resources:   resources,
			Dynamic:     entry.Dynamic,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// DiscoverSkills discovers lightweight SEP-2640 skills from this upstream MCP server.
func (u *Client) DiscoverSkills(ctx context.Context) ([]SkillEntry, error) {
	if u == nil || u.c == nil {
		return nil, errors.New("upstream client not connected")
	}
	caps := u.c.GetServerCapabilities()
	hasExt := HasSkillsExtension(caps)
	hasRes := caps.Resources != nil
	if !hasExt && !hasRes {
		return nil, nil
	}
	discoverCtx, cancel := context.WithTimeout(ctx, gatewaySkillTimeout)
	defer cancel()

	if hasExt {
		entries, err := u.listSkillsRPC(discoverCtx)
		if err == nil {
			normalized := normalizeSkillEntries(u.url, entries)
			log.Printf("[MCP] event=gateway_skills_discovered upstream=%q count=%d source=skills_list", u.url, len(normalized))
			return normalized, nil
		}
		if hasRes {
			idxEntries, idxErr := u.readSkillsIndex(discoverCtx)
			if idxErr == nil {
				normalized := normalizeSkillEntries(u.url, idxEntries)
				log.Printf("[MCP] event=gateway_skills_discovered upstream=%q count=%d source=skill_index", u.url, len(normalized))
				return normalized, nil
			}
		}
		return nil, nil
	}

	resList, err := u.c.ListResources(discoverCtx, mcp.ListResourcesRequest{})
	if err != nil || resList == nil {
		return nil, nil
	}
	hasIndex := false
	for _, r := range resList.Resources {
		if strings.TrimSpace(r.URI) == SkillsIndexURI {
			hasIndex = true
			break
		}
	}
	if !hasIndex {
		return nil, nil
	}
	entries, err := u.readSkillsIndex(discoverCtx)
	if err != nil {
		return nil, u.diagnostics.safeError(err)
	}
	normalized := normalizeSkillEntries(u.url, entries)
	log.Printf("[MCP] event=gateway_skills_discovered upstream=%q count=%d source=skill_index", u.url, len(normalized))
	return normalized, nil
}

// GetSkill invokes skills/get on the upstream MCP server when supported.
func (u *Client) GetSkill(ctx context.Context, uri string) (*SkillEntry, error) {
	if u == nil || u.c == nil {
		return nil, errors.New("upstream client not connected")
	}
	validated, err := ValidateSkillURI(uri)
	if err != nil {
		return nil, err
	}
	if !HasSkillsExtension(u.c.GetServerCapabilities()) {
		return nil, nil
	}
	callCtx, cancel := context.WithTimeout(ctx, gatewaySkillTimeout)
	defer cancel()
	raw, err := u.sendRPC(callCtx, MethodSkillsGet, map[string]any{"uri": validated})
	if err != nil {
		return nil, u.diagnostics.safeError(err)
	}
	var env struct {
		Skill *SkillEntry `json:"skill"`
	}
	if err := json.Unmarshal(raw, &env); err == nil && env.Skill != nil && env.Skill.URI != "" {
		entries := normalizeSkillEntries(u.url, []SkillEntry{*env.Skill})
		if len(entries) == 1 {
			return &entries[0], nil
		}
	}
	var direct SkillEntry
	if err := json.Unmarshal(raw, &direct); err != nil {
		return nil, err
	}
	if direct.URI == "" {
		direct.URI = validated
	}
	entries := normalizeSkillEntries(u.url, []SkillEntry{direct})
	if len(entries) == 0 {
		return nil, fmt.Errorf("upstream skills/get returned invalid entry for %q", validated)
	}
	return &entries[0], nil
}

// ReadSkillResource fetches one skill:// resource via resources/read, enforcing size bounds.
func (u *Client) ReadSkillResource(ctx context.Context, uri string) (*mcp.ReadResourceResult, []byte, error) {
	if u == nil || u.c == nil {
		return nil, nil, errors.New("upstream client not connected")
	}
	validated, err := ValidateSkillURI(uri)
	if err != nil {
		return nil, nil, err
	}
	callCtx, cancel := context.WithTimeout(ctx, gatewaySkillTimeout)
	defer cancel()
	req := mcp.ReadResourceRequest{}
	req.Params.URI = validated
	res, err := u.c.ReadResource(callCtx, req)
	if err != nil {
		return nil, nil, u.diagnostics.safeError(err)
	}
	raw, err := extractResourceBytes(validated, res)
	if err != nil {
		return nil, nil, err
	}
	return res, raw, nil
}

func (u *Client) listSkillsRPC(ctx context.Context) ([]SkillEntry, error) {
	var all []SkillEntry
	var cursor string
	for page := 0; page < maxGatewaySkillPages; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := u.sendRPC(ctx, MethodSkillsList, params)
		if err != nil {
			return nil, err
		}
		var pageResult struct {
			Skills     []SkillEntry `json:"skills"`
			NextCursor string       `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &pageResult); err != nil {
			return nil, err
		}
		all = append(all, pageResult.Skills...)
		if len(all) >= maxGatewaySkillsPerConnector || pageResult.NextCursor == "" || pageResult.NextCursor == cursor {
			return all, nil
		}
		cursor = pageResult.NextCursor
	}
	return all, nil
}

func (u *Client) readSkillsIndex(ctx context.Context) ([]SkillEntry, error) {
	req := mcp.ReadResourceRequest{}
	req.Params.URI = SkillsIndexURI
	res, err := u.c.ReadResource(ctx, req)
	if err != nil {
		return nil, err
	}
	raw, err := extractResourceBytes(SkillsIndexURI, res)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Skills []SkillEntry `json:"skills"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return doc.Skills, nil
}

func (u *Client) sendRPC(ctx context.Context, method string, params any) (json.RawMessage, error) {
	tr := u.c.GetTransport()
	if tr == nil {
		return nil, errors.New("upstream transport unavailable")
	}
	seq := gatewaySkillRPCSeq.Add(1)
	resp, err := tr.SendRequest(ctx, transport.JSONRPCRequest{
		JSONRPC: mcp.JSONRPC_VERSION,
		ID:      mcp.NewRequestId("gw-skills-" + strconv.FormatInt(seq, 10)),
		Method:  method,
		Params:  params,
	})
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, fmt.Errorf("empty upstream response for %s", method)
	}
	if resp.Error != nil {
		return nil, resp.Error.AsError()
	}
	return resp.Result, nil
}

func extractResourceBytes(uri string, res *mcp.ReadResourceResult) ([]byte, error) {
	if res == nil || len(res.Contents) == 0 {
		return nil, fmt.Errorf("upstream skill resource %q returned empty contents", uri)
	}
	for _, item := range res.Contents {
		switch typed := item.(type) {
		case mcp.TextResourceContents:
			raw := []byte(typed.Text)
			if len(raw) > maxGatewaySkillFileBytes {
				return nil, fmt.Errorf("upstream skill resource %q exceeds size limit", uri)
			}
			return raw, nil
		case *mcp.TextResourceContents:
			if typed == nil {
				continue
			}
			raw := []byte(typed.Text)
			if len(raw) > maxGatewaySkillFileBytes {
				return nil, fmt.Errorf("upstream skill resource %q exceeds size limit", uri)
			}
			return raw, nil
		case mcp.BlobResourceContents:
			raw, err := base64.StdEncoding.DecodeString(typed.Blob)
			if err != nil {
				return nil, err
			}
			if len(raw) > maxGatewaySkillFileBytes {
				return nil, fmt.Errorf("upstream skill resource %q exceeds size limit", uri)
			}
			_ = utf8.Valid(raw)
			return raw, nil
		case *mcp.BlobResourceContents:
			if typed == nil {
				continue
			}
			raw, err := base64.StdEncoding.DecodeString(typed.Blob)
			if err != nil {
				return nil, err
			}
			if len(raw) > maxGatewaySkillFileBytes {
				return nil, fmt.Errorf("upstream skill resource %q exceeds size limit", uri)
			}
			return raw, nil
		}
	}
	return nil, fmt.Errorf("upstream skill resource %q had unsupported content", uri)
}
