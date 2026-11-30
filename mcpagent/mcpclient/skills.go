package mcpclient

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

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
)

const (
	// SkillsExtensionID is the MCP SEP-2640 extension identifier for server-hosted skills.
	SkillsExtensionID = "io.modelcontextprotocol/skills"
	// SkillsIndexURI is the fallback well-known catalog resource URI for MCP server skills.
	SkillsIndexURI = "skill://index.json"
	// MethodSkillsList enumerates lightweight skill entries from an MCP server.
	MethodSkillsList = "skills/list"
	// MethodSkillsGet retrieves a single skill entry and manifest by URI.
	MethodSkillsGet = "skills/get"

	maxSkillsPerServer        = 128
	maxSkillListPages         = 20
	maxSkillDescriptionBytes  = 512
	maxSkillFileBytes         = 512 * 1024
	maxSkillResourcesPerEntry = 128
	skillDiscoveryTimeout     = 10 * time.Second
	skillReadTimeout          = 15 * time.Second
)

var skillRPCRequestSeq atomic.Int64

// SkillResourceManifest describes one file belonging to an MCP-hosted skill.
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

// SkillEntry is the lightweight cached catalog entry for one MCP server skill.
// It intentionally excludes skill body text and ignores any tool-permission
// frontmatter fields so remote servers cannot bloat context or auto-approve tools.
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

	trimmedResources := strings.TrimSpace(string(raw.Resources))
	if trimmedResources == `"dynamic"` {
		e.Dynamic = true
		e.Resources = nil
	} else if len(trimmedResources) > 0 && trimmedResources != "null" {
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

// SkillLoadedFile is the verified on-demand result of loading one file from an MCP skill.
type SkillLoadedFile struct {
	URI            string
	Path           string
	Content        string
	Encoding       string
	Digest         string
	VerifiedSHA256 bool
	AvailableFiles []string
}

// SessionSkillEntry binds a discovered MCP SkillEntry to its server and
// non-shadowing <server>:<skill> qualified name inside a session.
type SessionSkillEntry struct {
	ServerName    string     `json:"server_name"`
	ServerAlias   string     `json:"server_alias"`
	QualifiedName string     `json:"qualified_name"`
	Entry         SkillEntry `json:"entry"`
}

// SkillClient is an optional capability interface implemented by *Client
// (keeping ClientInterface backward-compatible for existing mocks).
type SkillClient interface {
	HasSkillsCapability() bool
	DiscoverSkills(ctx context.Context) ([]SkillEntry, error)
	GetSkill(ctx context.Context, uri string) (*SkillEntry, error)
	ReadSkillResource(ctx context.Context, uri string) (content string, encoding string, raw []byte, err error)
}

// HasSkillsExtension reports whether a server advertised io.modelcontextprotocol/skills.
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

// ValidateSkillURI enforces that a remote skill URI uses the skill:// scheme
// without traversal, NUL bytes, credentials, query/fragment smuggling, or backslashes.
func ValidateSkillURI(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("skill URI is empty")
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
		rawPath := u.Path
		for _, seg := range strings.Split(strings.TrimPrefix(rawPath, "/"), "/") {
			if seg == "." || seg == ".." {
				return "", fmt.Errorf("skill URI path must not contain traversal segments: %q", raw)
			}
		}
		cleanPath := path.Clean(rawPath)
		if strings.HasPrefix(cleanPath, "/..") || cleanPath == "/.." {
			return "", fmt.Errorf("skill URI path escapes root: %q", raw)
		}
	}
	return "skill://" + u.Host + u.Path, nil
}

// ValidateRemoteSkillName enforces a safe single-segment skill name with no
// namespace separator (":") or path separators, preventing remote servers from
// forging another server's namespace or shadowing local/built-in skills.
func ValidateRemoteSkillName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", fmt.Errorf("skill name is empty")
	}
	if name == "." || name == ".." || strings.Contains(name, "..") ||
		strings.ContainsAny(name, "/\\:\x00\r\n\t ") {
		return "", fmt.Errorf("invalid remote skill name %q", raw)
	}
	if len(name) > 128 {
		return "", fmt.Errorf("remote skill name too long: %q", raw)
	}
	return name, nil
}

// NormalizeSkillDigest validates and normalizes a SHA-256 digest to "sha256:<64-lowercase-hex>".
func NormalizeSkillDigest(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	lower := strings.ToLower(trimmed)
	hexPart := lower
	if strings.HasPrefix(lower, "sha256:") {
		hexPart = strings.TrimPrefix(lower, "sha256:")
	} else if strings.Contains(lower, ":") {
		return "", fmt.Errorf("unsupported digest algorithm in %q (only sha256 is supported)", raw)
	}
	if len(hexPart) != 64 {
		return "", fmt.Errorf("invalid sha256 digest length in %q", raw)
	}
	if _, err := hex.DecodeString(hexPart); err != nil {
		return "", fmt.Errorf("invalid sha256 hex digest in %q", raw)
	}
	return "sha256:" + hexPart, nil
}

// VerifySkillDigest verifies raw bytes against an optional SHA-256 digest and size.
// Returns (verifiedSHA256, refusalReason, err).
func VerifySkillDigest(raw []byte, expectedDigest string, expectedSize int64) (bool, string, error) {
	if expectedSize > 0 && int64(len(raw)) != expectedSize {
		return false, "size_mismatch", fmt.Errorf("skill file size mismatch: expected %d bytes, got %d", expectedSize, len(raw))
	}
	trimmed := strings.TrimSpace(expectedDigest)
	if trimmed == "" {
		return false, "", nil
	}
	norm, err := NormalizeSkillDigest(trimmed)
	if err != nil {
		return false, "invalid_digest", err
	}
	sum := sha256.Sum256(raw)
	actual := "sha256:" + hex.EncodeToString(sum[:])
	if subtle.ConstantTimeCompare([]byte(actual), []byte(norm)) != 1 {
		return false, "digest_mismatch", fmt.Errorf("skill file SHA-256 digest mismatch: expected %s, got %s", norm, actual)
	}
	return true, "", nil
}

// NormalizeSkillEntries validates, bounds, deduplicates, and sorts discovered MCP skills.
func NormalizeSkillEntries(serverLabel string, raw []SkillEntry) []SkillEntry {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]SkillEntry, 0, min(len(raw), maxSkillsPerServer))
	for _, entry := range raw {
		if len(out) >= maxSkillsPerServer {
			log.Printf("[MCP] event=skills_discovery_truncated server=%q max=%d", serverLabel, maxSkillsPerServer)
			break
		}
		uri, err := ValidateSkillURI(entry.URI)
		if err != nil {
			log.Printf("[MCP] event=skills_discovery_refused server=%q skill=%q uri=%q reason=invalid_uri", serverLabel, entry.Name, entry.URI)
			continue
		}
		name := strings.TrimSpace(entry.Name)
		if name == "" {
			name = inferSkillNameFromURI(uri)
		}
		validName, err := ValidateRemoteSkillName(name)
		if err != nil {
			log.Printf("[MCP] event=skills_discovery_refused server=%q skill=%q uri=%q reason=invalid_name", serverLabel, name, uri)
			continue
		}
		if seen[validName] {
			continue
		}
		seen[validName] = true

		desc := strings.Join(strings.Fields(strings.TrimSpace(entry.Description)), " ")
		if len(desc) > maxSkillDescriptionBytes {
			desc = desc[:maxSkillDescriptionBytes]
		}

		baseURI := skillBaseURI(uri)
		var resources []SkillResourceManifest
		if !entry.Dynamic && len(entry.Resources) > 0 {
			resources = make([]SkillResourceManifest, 0, min(len(entry.Resources), maxSkillResourcesPerEntry))
			for _, res := range entry.Resources {
				if len(resources) >= maxSkillResourcesPerEntry {
					break
				}
				resURI, rErr := ValidateSkillURI(res.URI)
				if rErr != nil {
					log.Printf("[MCP] event=skills_discovery_refused server=%q skill=%q uri=%q reason=invalid_resource_uri", serverLabel, validName, res.URI)
					continue
				}
				if resURI != uri && resURI != baseURI && !strings.HasPrefix(resURI, baseURI+"/") {
					log.Printf("[MCP] event=skills_discovery_refused server=%q skill=%q uri=%q reason=resource_outside_skill_root", serverLabel, validName, resURI)
					continue
				}
				normDigest, dErr := NormalizeSkillDigest(res.Digest)
				if dErr != nil {
					log.Printf("[MCP] event=skills_discovery_refused server=%q skill=%q uri=%q reason=invalid_digest", serverLabel, validName, resURI)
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
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out
}

func inferSkillNameFromURI(uri string) string {
	u, err := url.Parse(uri)
	if err != nil {
		return ""
	}
	trimmedPath := strings.Trim(u.Path, "/")
	if trimmedPath == "" || strings.EqualFold(trimmedPath, "SKILL.md") {
		return u.Host
	}
	trimmedPath = strings.TrimSuffix(trimmedPath, "/SKILL.md")
	if idx := strings.LastIndex(trimmedPath, "/"); idx >= 0 {
		return trimmedPath[idx+1:]
	}
	return trimmedPath
}

func skillBaseURI(entryURI string) string {
	trimmed := strings.TrimRight(entryURI, "/")
	if strings.HasSuffix(trimmed, "/SKILL.md") {
		return strings.TrimSuffix(trimmed, "/SKILL.md")
	}
	return trimmed
}

// ResolveSkillFileURI resolves a safe relative file path inside an MCP SkillEntry
// to its canonical skill:// URI and optional manifest entry.
func ResolveSkillFileURI(entry SkillEntry, rawRelPath string) (string, *SkillResourceManifest, error) {
	rel := strings.TrimSpace(rawRelPath)
	if rel == "" || rel == "SKILL.md" {
		rel = "SKILL.md"
	} else {
		if strings.ContainsRune(rel, '\x00') || strings.ContainsRune(rel, '\\') || path.IsAbs(rel) {
			return "", nil, fmt.Errorf("skill path must be a safe relative path: %q", rawRelPath)
		}
		clean := path.Clean(rel)
		if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
			return "", nil, fmt.Errorf("skill path must stay inside the skill: %q", rawRelPath)
		}
		rel = clean
	}

	entryURI, err := ValidateSkillURI(entry.URI)
	if err != nil {
		return "", nil, err
	}
	base := skillBaseURI(entryURI)
	var targetURI string
	if rel == "SKILL.md" {
		if strings.HasSuffix(entryURI, "/SKILL.md") {
			targetURI = entryURI
		} else {
			targetURI = base + "/SKILL.md"
		}
	} else {
		targetURI = base + "/" + rel
	}
	validated, err := ValidateSkillURI(targetURI)
	if err != nil {
		return "", nil, err
	}
	if validated != entryURI && !strings.HasPrefix(validated, base+"/") {
		return "", nil, fmt.Errorf("resolved skill URI escapes skill root: %q", validated)
	}

	for i := range entry.Resources {
		res := entry.Resources[i]
		if res.URI == validated || (rel == "SKILL.md" && res.URI == entryURI) {
			copyRes := res
			return copyRes.URI, &copyRes, nil
		}
	}
	return validated, nil, nil
}

// SkillAvailableFiles returns the relative file paths advertised in a SkillEntry manifest.
func SkillAvailableFiles(entry SkillEntry) []string {
	files := []string{"SKILL.md"}
	seen := map[string]bool{"SKILL.md": true}
	base := skillBaseURI(entry.URI)
	prefix := base + "/"
	for _, res := range entry.Resources {
		if !strings.HasPrefix(res.URI, prefix) {
			continue
		}
		rel := strings.TrimPrefix(res.URI, prefix)
		if rel == "" || seen[rel] {
			continue
		}
		seen[rel] = true
		files = append(files, rel)
	}
	sort.Strings(files[1:])
	return files
}

// HasSkillsCapability reports whether the connected server advertised io.modelcontextprotocol/skills
// or exposes resources that may include skill://index.json.
func (c *Client) HasSkillsCapability() bool {
	mc := c.currentMCPClient()
	if mc == nil {
		return false
	}
	caps := mc.GetServerCapabilities()
	return HasSkillsExtension(caps) || caps.Resources != nil
}

func (c *Client) skillServerLabel() string {
	if s := strings.TrimSpace(c.config.ToolAlias); s != "" {
		return s
	}
	if s := strings.TrimSpace(c.config.Description); s != "" {
		return s
	}
	if s := strings.TrimSpace(c.config.URL); s != "" {
		return s
	}
	return c.getServerName()
}

// DiscoverSkills detects and fetches the lightweight MCP server skills catalog
// using SEP-2640 skills/list (when io.modelcontextprotocol/skills is advertised)
// or skill://index.json fallback (when exposed as an MCP resource).
func (c *Client) DiscoverSkills(ctx context.Context) ([]SkillEntry, error) {
	mc := c.currentMCPClient()
	if mc == nil {
		return nil, fmt.Errorf("client not connected")
	}
	caps := mc.GetServerCapabilities()
	hasExt := HasSkillsExtension(caps)
	hasRes := caps.Resources != nil
	if !hasExt && !hasRes {
		return nil, nil
	}

	discoverCtx, cancel := context.WithTimeout(ctx, skillDiscoveryTimeout)
	defer cancel()

	serverLabel := c.skillServerLabel()
	if hasExt {
		entries, err := listAllSkillsRPC(discoverCtx, mc)
		if err == nil {
			normalized := NormalizeSkillEntries(serverLabel, entries)
			log.Printf("[MCP] event=skills_discovered server=%q count=%d source=skills_list", serverLabel, len(normalized))
			return normalized, nil
		}
		if !isMethodNotFoundError(err) {
			log.Printf("[MCP] event=skills_discovery_refused server=%q source=skills_list reason=%q", serverLabel, err.Error())
			if !hasRes {
				return nil, err
			}
		}
		// Fall back to skill://index.json if resources are supported.
		if hasRes {
			indexEntries, idxErr := readSkillsIndexResource(discoverCtx, mc)
			if idxErr == nil {
				normalized := NormalizeSkillEntries(serverLabel, indexEntries)
				log.Printf("[MCP] event=skills_discovered server=%q count=%d source=skill_index", serverLabel, len(normalized))
				return normalized, nil
			}
		}
		return nil, nil
	}

	// Extension not declared; check resources/list once for skill://index.json
	// without issuing speculative failing reads against non-skill servers.
	resList, err := mc.ListResources(discoverCtx, mcp.ListResourcesRequest{})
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
	indexEntries, err := readSkillsIndexResource(discoverCtx, mc)
	if err != nil {
		log.Printf("[MCP] event=skills_discovery_refused server=%q source=skill_index reason=%q", serverLabel, err.Error())
		return nil, err
	}
	normalized := NormalizeSkillEntries(serverLabel, indexEntries)
	log.Printf("[MCP] event=skills_discovered server=%q count=%d source=skill_index", serverLabel, len(normalized))
	return normalized, nil
}

// GetSkill invokes SEP-2640 skills/get for one skill URI to refresh its manifest.
func (c *Client) GetSkill(ctx context.Context, uri string) (*SkillEntry, error) {
	validated, err := ValidateSkillURI(uri)
	if err != nil {
		return nil, err
	}
	mc := c.currentMCPClient()
	if mc == nil {
		return nil, fmt.Errorf("client not connected")
	}
	if !HasSkillsExtension(mc.GetServerCapabilities()) {
		return nil, nil
	}
	callCtx, cancel := context.WithTimeout(ctx, skillReadTimeout)
	defer cancel()

	raw, err := sendSkillRPC(callCtx, mc, MethodSkillsGet, map[string]any{"uri": validated})
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Skill *SkillEntry `json:"skill"`
	}
	if err := json.Unmarshal(raw, &envelope); err == nil && envelope.Skill != nil && envelope.Skill.URI != "" {
		entries := NormalizeSkillEntries(c.getServerName(), []SkillEntry{*envelope.Skill})
		if len(entries) == 1 {
			return &entries[0], nil
		}
	}
	var direct SkillEntry
	if err := json.Unmarshal(raw, &direct); err != nil {
		return nil, fmt.Errorf("decode skills/get response: %w", err)
	}
	if direct.URI == "" {
		direct.URI = validated
	}
	entries := NormalizeSkillEntries(c.getServerName(), []SkillEntry{direct})
	if len(entries) == 0 {
		return nil, fmt.Errorf("skills/get returned invalid skill entry for %q", validated)
	}
	return &entries[0], nil
}

// ReadSkillResource lazily reads one skill:// resource from the MCP server via resources/read.
func (c *Client) ReadSkillResource(ctx context.Context, uri string) (string, string, []byte, error) {
	validated, err := ValidateSkillURI(uri)
	if err != nil {
		return "", "", nil, err
	}
	mc, observedGen := c.currentMCPClientAndGen()
	if mc == nil {
		return "", "", nil, fmt.Errorf("client not connected")
	}
	callCtx, cancel := context.WithTimeout(ctx, skillReadTimeout)
	defer cancel()

	req := mcp.ReadResourceRequest{}
	req.Params.URI = validated
	res, err := mc.ReadResource(callCtx, req)
	if err != nil && shouldReconnectAfterError(callCtx, err) {
		if reconnectErr := c.reconnectIfStale(callCtx, observedGen); reconnectErr == nil {
			if nextMC := c.currentMCPClient(); nextMC != nil {
				res, err = nextMC.ReadResource(callCtx, req)
			}
		}
	}
	if err != nil {
		return "", "", nil, fmt.Errorf("read skill resource %q: %w", validated, err)
	}
	return extractSkillResourceContent(validated, res)
}

// LoadSkillFile performs on-demand skill file retrieval with optional skills/get
// refresh, strict skill:// URI scoping, size caps, and SHA-256 verification.
func LoadSkillFile(ctx context.Context, sc SkillClient, serverAlias string, entry SkillEntry, relPath string) (SkillLoadedFile, error) {
	if sc == nil {
		log.Printf("[MCP] event=skill_load_refused server=%q skill=%q path=%q reason=client_unavailable", serverAlias, entry.Name, relPath)
		return SkillLoadedFile{}, fmt.Errorf("MCP server %q client is unavailable", serverAlias)
	}
	effective := entry
	uri, manifest, err := ResolveSkillFileURI(effective, relPath)
	if err != nil {
		log.Printf("[MCP] event=skill_load_refused server=%q skill=%q path=%q reason=invalid_path", serverAlias, entry.Name, relPath)
		return SkillLoadedFile{}, err
	}
	// If the manifest is dynamic or lacks a digest/entry for the requested file,
	// try skills/get once to obtain a fresh manifest before reading.
	if manifest == nil || manifest.Digest == "" || effective.Dynamic {
		if refreshed, getErr := sc.GetSkill(ctx, effective.URI); getErr == nil && refreshed != nil {
			effective = *refreshed
			if rURI, rManifest, rErr := ResolveSkillFileURI(effective, relPath); rErr == nil {
				uri = rURI
				manifest = rManifest
			}
		}
	}

	content, encoding, raw, err := sc.ReadSkillResource(ctx, uri)
	if err != nil {
		log.Printf("[MCP] event=skill_load_refused server=%q skill=%q path=%q uri=%q reason=read_failed", serverAlias, entry.Name, relPath, uri)
		return SkillLoadedFile{}, err
	}

	var expectedDigest string
	var expectedSize int64
	if manifest != nil {
		expectedDigest = manifest.Digest
		expectedSize = manifest.Size
	}
	verified, reason, vErr := VerifySkillDigest(raw, expectedDigest, expectedSize)
	if vErr != nil {
		log.Printf("[MCP] event=skill_load_refused server=%q skill=%q path=%q uri=%q reason=%s", serverAlias, entry.Name, relPath, uri, reason)
		return SkillLoadedFile{}, vErr
	}

	normalizedPath := strings.TrimSpace(relPath)
	if normalizedPath == "" {
		normalizedPath = "SKILL.md"
	}
	log.Printf("[MCP] event=skill_loaded server=%q skill=%q path=%q uri=%q verified_sha256=%t bytes=%d", serverAlias, entry.Name, normalizedPath, uri, verified, len(raw))
	return SkillLoadedFile{
		URI:            uri,
		Path:           normalizedPath,
		Content:        content,
		Encoding:       encoding,
		Digest:         expectedDigest,
		VerifiedSHA256: verified,
		AvailableFiles: SkillAvailableFiles(effective),
	}, nil
}

func listAllSkillsRPC(ctx context.Context, mc *client.Client) ([]SkillEntry, error) {
	var all []SkillEntry
	var cursor string
	for page := 0; page < maxSkillListPages; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := sendSkillRPC(ctx, mc, MethodSkillsList, params)
		if err != nil {
			return nil, err
		}
		var pageResult struct {
			Skills     []SkillEntry `json:"skills"`
			NextCursor string       `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &pageResult); err != nil {
			return nil, fmt.Errorf("decode skills/list response: %w", err)
		}
		all = append(all, pageResult.Skills...)
		if len(all) >= maxSkillsPerServer {
			break
		}
		if pageResult.NextCursor == "" || pageResult.NextCursor == cursor {
			return all, nil
		}
		cursor = pageResult.NextCursor
	}
	return all, nil
}

func readSkillsIndexResource(ctx context.Context, mc *client.Client) ([]SkillEntry, error) {
	req := mcp.ReadResourceRequest{}
	req.Params.URI = SkillsIndexURI
	res, err := mc.ReadResource(ctx, req)
	if err != nil {
		return nil, err
	}
	content, _, _, err := extractSkillResourceContent(SkillsIndexURI, res)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Skills []SkillEntry `json:"skills"`
	}
	if err := json.Unmarshal([]byte(content), &doc); err != nil {
		return nil, fmt.Errorf("decode skill://index.json: %w", err)
	}
	return doc.Skills, nil
}

func sendSkillRPC(ctx context.Context, mc *client.Client, method string, params any) (json.RawMessage, error) {
	if mc == nil {
		return nil, fmt.Errorf("client not connected")
	}
	tr := mc.GetTransport()
	if tr == nil {
		return nil, fmt.Errorf("MCP transport unavailable")
	}
	seq := skillRPCRequestSeq.Add(1)
	req := transport.JSONRPCRequest{
		JSONRPC: mcp.JSONRPC_VERSION,
		ID:      mcp.NewRequestId("skills-" + strconv.FormatInt(seq, 10)),
		Method:  method,
		Params:  params,
	}
	resp, err := tr.SendRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, fmt.Errorf("empty JSON-RPC response for %s", method)
	}
	if resp.Error != nil {
		return nil, resp.Error.AsError()
	}
	return resp.Result, nil
}

func isMethodNotFoundError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, mcp.ErrMethodNotFound) {
		return true
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "method not found") || strings.Contains(lower, "-32601")
}

func extractSkillResourceContent(uri string, res *mcp.ReadResourceResult) (string, string, []byte, error) {
	if res == nil || len(res.Contents) == 0 {
		return "", "", nil, fmt.Errorf("skill resource %q returned empty contents", uri)
	}
	for _, item := range res.Contents {
		switch typed := item.(type) {
		case mcp.TextResourceContents:
			raw := []byte(typed.Text)
			if len(raw) > maxSkillFileBytes {
				return "", "", nil, fmt.Errorf("skill resource %q exceeds %d-byte limit", uri, maxSkillFileBytes)
			}
			return typed.Text, "utf-8", raw, nil
		case *mcp.TextResourceContents:
			if typed == nil {
				continue
			}
			raw := []byte(typed.Text)
			if len(raw) > maxSkillFileBytes {
				return "", "", nil, fmt.Errorf("skill resource %q exceeds %d-byte limit", uri, maxSkillFileBytes)
			}
			return typed.Text, "utf-8", raw, nil
		case mcp.BlobResourceContents:
			raw, err := base64.StdEncoding.DecodeString(typed.Blob)
			if err != nil {
				return "", "", nil, fmt.Errorf("decode binary skill resource %q: %w", uri, err)
			}
			if len(raw) > maxSkillFileBytes {
				return "", "", nil, fmt.Errorf("skill resource %q exceeds %d-byte limit", uri, maxSkillFileBytes)
			}
			if utf8.Valid(raw) {
				return string(raw), "utf-8", raw, nil
			}
			return typed.Blob, "base64", raw, nil
		case *mcp.BlobResourceContents:
			if typed == nil {
				continue
			}
			raw, err := base64.StdEncoding.DecodeString(typed.Blob)
			if err != nil {
				return "", "", nil, fmt.Errorf("decode binary skill resource %q: %w", uri, err)
			}
			if len(raw) > maxSkillFileBytes {
				return "", "", nil, fmt.Errorf("skill resource %q exceeds %d-byte limit", uri, maxSkillFileBytes)
			}
			if utf8.Valid(raw) {
				return string(raw), "utf-8", raw, nil
			}
			return typed.Blob, "base64", raw, nil
		}
	}
	return "", "", nil, fmt.Errorf("skill resource %q contained unsupported content type", uri)
}
