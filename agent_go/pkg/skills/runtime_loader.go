package skills

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productpolicy"
	"log"
	"path"
	"strings"
	"sync"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

var (
	errSkillProductUnavailable = errors.New("product is unavailable")
	errPluginReaderOnlyAssets  = errors.New("plugin has non-document assets; use read_skill")
)

// AttachLogEvent reports one skill's attach outcome for a workspace so callers
// (cmd/server) can log state transitions and recovery through logOnChange.
type AttachLogEvent struct {
	WorkspacePath string
	Skill         string
	Loaded        bool
	Reason        string
	Err           error
}

var (
	attachEventReporterMu sync.RWMutex
	attachEventReporter   func(AttachLogEvent)
)

// SetAttachEventReporter installs (or clears when nil) the process-wide
// reporter for LoadAttachableIn outcomes and returns the previous reporter.
func SetAttachEventReporter(fn func(AttachLogEvent)) func(AttachLogEvent) {
	attachEventReporterMu.Lock()
	prev := attachEventReporter
	attachEventReporter = fn
	attachEventReporterMu.Unlock()
	return prev
}

func attachEventSource(workspacePath string) string {
	if s := strings.TrimSpace(workspacePath); s != "" {
		return s
	}
	return "workspace"
}

func classifyAttachError(err error) string {
	switch {
	case errors.Is(err, ErrSkillNotInstalled):
		return "not_installed"
	case errors.Is(err, errSkillProductUnavailable):
		return "product_unavailable"
	case errors.Is(err, errPluginReaderOnlyAssets):
		return "reader_only_assets"
	default:
		return "load_failed"
	}
}

func reportAttachEvent(ev AttachLogEvent) {
	attachEventReporterMu.RLock()
	fn := attachEventReporter
	attachEventReporterMu.RUnlock()
	if fn != nil {
		fn(ev)
		return
	}
	if ev.Loaded {
		return
	}
	source := attachEventSource(ev.WorkspacePath)
	if ev.Reason == "not_installed" {
		log.Printf("[SKILLS] event=load_skipped source=%s skill=%s reason=not_installed", source, ev.Skill)
		return
	}
	errText := ""
	if ev.Err != nil {
		errText = ev.Err.Error()
	}
	log.Printf("[SKILLS] event=load_skipped source=%s skill=%s reason=%s err=%q", source, ev.Skill, ev.Reason, errText)
}

// LoadAttachable resolves a list of selected skill folder names to
// `*llmtypes.Skill` values suitable for `mcpagent.AgentDefinition.Skills`.
//
// For each folder name the loader:
//  1. Reads workspace/skills/<name>/SKILL.md, parsing the YAML
//     frontmatter and body.
//  2. Walks the skill folder and pulls any supporting files
//     (scripts/, references/, assets/ etc.) so adapters that project
//     skills to disk get the full bundle, not just SKILL.md.
//
// Skills that fail to load (missing folder, parse error, network
// failure) are logged and skipped; the loader returns the skills it
// could resolve rather than failing the whole attach. This matches the
// behavior of the old buildSkillPrompt path which silently fell back to
// a one-line stub for unreadable skills.
func LoadAttachable(workspaceAPIURL string, selectedSkills []string) []*llmtypes.Skill {
	return LoadAttachableIn(workspaceAPIURL, "", selectedSkills)
}

// WithAgentBrowserCapability makes the product-owned browser skill part of an
// agent's identity whenever that agent is actually given the managed browser
// tool. Browser capability and its operating contract are one unit: callers
// must not require every workflow or step to select the built-in skill again.
//
// A fresh slice is returned so request and persisted workflow configuration
// remain unchanged. The built-in skill is appended only when absent.
func WithAgentBrowserCapability(selectedSkills []string, hasAgentBrowser bool) []string {
	if !hasAgentBrowser {
		return selectedSkills
	}
	for _, name := range selectedSkills {
		if strings.EqualFold(strings.TrimSpace(name), "agent-browser") {
			return selectedSkills
		}
	}
	out := append([]string(nil), selectedSkills...)
	return append(out, "agent-browser")
}

// LoadAttachableIn resolves each skill against the given workspace first, then
// the user-level skills folder.
func LoadAttachableIn(workspaceAPIURL, workspacePath string, selectedSkills []string) []*llmtypes.Skill {
	if len(selectedSkills) == 0 {
		return nil
	}
	out := make([]*llmtypes.Skill, 0, len(selectedSkills))
	// Deduplicate on the resolved name, which is what the agent definition is
	// keyed by: two selections can land on one name without repeating a folder
	// (a folder whose SKILL.md frontmatter renames it to another folder's
	// name), and a caller may simply pass the same name twice. Attaching both
	// fails the whole turn at finalization, so drop the repeat here instead.
	// Trimming matches the validator, which compares trimmed names.
	// Batch workspace discovery when attaching multiple non-builtin skills so a
	// workspace with N selected (or missing) skills makes one list request
	// instead of N sequential requests.
	nonBuiltin := 0
	for _, folderName := range selectedSkills {
		if !(productpolicy.Selection{}).AllowsSkill(folderName) {
			continue
		}
		if builtinAttachableSkillIn(workspacePath, folderName) != nil {
			continue
		}
		if _, err := ValidateSkillName(folderName); err != nil {
			continue
		}
		nonBuiltin++
	}
	var prefetched map[string]*Skill
	var prefetchErr error
	if nonBuiltin > 1 {
		var inv *WorkspaceInventory
		inv, prefetchErr = DiscoverSkillsIn(workspaceAPIURL, workspacePath)
		if prefetchErr == nil && inv != nil {
			prefetched = make(map[string]*Skill, len(inv.Skills))
			for i := range inv.Skills {
				sk := inv.Skills[i]
				prefetched[sk.FolderName] = &sk
			}
		}
	}

	seen := make(map[string]struct{}, len(selectedSkills))
	for _, folderName := range selectedSkills {
		skill, err := loadOneAttachableWithInventory(workspaceAPIURL, workspacePath, folderName, prefetched, prefetchErr)
		if err != nil {
			reportAttachEvent(AttachLogEvent{
				WorkspacePath: workspacePath,
				Skill:         folderName,
				Loaded:        false,
				Reason:        classifyAttachError(err),
				Err:           err,
			})
			continue
		}
		reportAttachEvent(AttachLogEvent{
			WorkspacePath: workspacePath,
			Skill:         folderName,
			Loaded:        true,
		})
		name := strings.TrimSpace(skill.Name)
		if _, duplicate := seen[name]; duplicate {
			log.Printf("[SKILLS] Skipping %s: skill %q is already attached", folderName, name)
			continue
		}
		seen[name] = struct{}{}
		out = append(out, skill)
	}
	return out
}

func loadOneAttachable(workspaceAPIURL, workspacePath, folderName string) (*llmtypes.Skill, error) {
	return loadOneAttachableWithInventory(workspaceAPIURL, workspacePath, folderName, nil, nil)
}

func loadOneAttachableWithInventory(workspaceAPIURL, workspacePath, folderName string, prefetched map[string]*Skill, prefetchErr error) (*llmtypes.Skill, error) {
	if !(productpolicy.Selection{}).AllowsSkill(folderName) {
		return nil, fmt.Errorf("skill %s %w", folderName, errSkillProductUnavailable)
	}
	if skill := builtinAttachableSkillIn(workspacePath, folderName); skill != nil {
		return skill, nil
	}

	var parsed *Skill
	var err error
	if prefetched != nil || prefetchErr != nil {
		var name string
		name, err = ValidateSkillName(folderName)
		if err == nil {
			if prefetchErr != nil {
				err = prefetchErr
			} else if found := prefetched[name]; found != nil {
				parsed = found
			} else {
				err = fmt.Errorf("skill %q is %w", name, ErrSkillNotInstalled)
			}
		}
	} else {
		parsed, err = GetSkillIn(workspaceAPIURL, workspacePath, folderName)
	}
	if err != nil {
		return nil, fmt.Errorf("read SKILL.md: %w", err)
	}
	skill := &llmtypes.Skill{
		Name:                   folderName,
		Description:            parsed.Frontmatter.Description,
		Content:                lazySkillBody(parsed.FilePath, folderName, parsed.Content),
		DisableModelInvocation: parsed.Frontmatter.DisableModelInvocation,
		Source: llmtypes.SkillSource{
			Origin:    "imported",
			SourceURL: parsed.SourceURL,
		},
	}
	if parsed.Frontmatter.Name != "" && parsed.Frontmatter.Name != folderName {
		// Preserve the author-declared name only when it differs from
		// the folder; otherwise the writer would emit the folder name
		// anyway. Mismatches usually indicate a stale frontmatter.
		skill.Name = parsed.Frontmatter.Name
	}

	// Walk the skill folder for supporting files. Failures here are
	// non-fatal — SKILL.md alone is still a valid attach.
	if parsed.SourceType == "plugin" {
		var result struct {
			Files []llmtypes.SkillFile `json:"files"`
		}
		if err := workspaceSkillCall(context.Background(), workspaceAPIURL, "files", map[string]any{"workspace_path": workspacePath, "name": folderName, "plugin_path": parsed.FilePath}, &result); err != nil {
			return nil, fmt.Errorf("loading plugin release: %w", err)
		}
		for _, file := range result.Files {
			if !projectionDocument(file.RelPath) || !projectionText(file.Content) {
				log.Printf("[PLUGINS] event=projection_skipped workspace=%q reason=reader_only_assets", workspacePath)
				return nil, errPluginReaderOnlyAssets
			}
		}
		skill.SupportingFiles = result.Files
		skill.Metadata = map[string]string{"agentworks-release": PluginProjectionID(parsed.FilePath)}

	} else {
		skill.SupportingFiles = loadSkillSupportingFilesIn(workspaceAPIURL, workspacePath, folderName)
	}
	log.Printf("[SKILL_SOURCE] workspace=%q name=%q source=workspace file=%q sha256=%x", workspacePath, folderName, parsed.FilePath, sha256.Sum256([]byte(parsed.Content)))
	return skill, nil
}

// Imported skill bodies above lazySkillBodyLineThreshold lines are injected
// as an excerpt plus a pointer instead of in full. Reference-heavy imported
// skills run 300-800 lines (~1.5-3k tokens each), paid on every run of every
// step that selects them whether or not the depth is needed. For large selected skills, the prompt carries the quick-start head,
// and the agent reads the authoritative on-disk SKILL.md (read access comes
// from BuildSkillFolderGuardPaths) only when it needs more. Small skills are
// injected whole — an excerpt of a skill that fits anyway just loses detail.
const (
	lazySkillBodyLineThreshold = 150
	lazySkillExcerptLines      = 60
)

// lazySkillBody returns the prompt-injected body for an imported skill:
// the full body when small, or the first lazySkillExcerptLines lines plus a
// read-the-rest pointer when large. filePath is the workspace-relative
// SKILL.md path (e.g. "skills/ffmpeg/SKILL.md").
func lazySkillBody(filePath, folderName, body string) string {
	lines := strings.Split(body, "\n")
	if len(lines) <= lazySkillBodyLineThreshold {
		return body
	}
	if strings.TrimSpace(filePath) == "" {
		filePath = path.Join("skills", folderName, "SKILL.md")
	}
	excerpt := strings.TrimRight(strings.Join(lines[:lazySkillExcerptLines], "\n"), "\n")
	// A skill read from a parent Crew (the Team Crew's skills, PLAT-746-1026)
	// carries that Crew's workspace path ("Crew/..."). The agent cannot open
	// that folder directly; read_skill goes through the same read-only parent.
	if strings.HasPrefix(filePath, "Crew/") || strings.HasPrefix(filePath, "plugins/") {
		return excerpt + fmt.Sprintf(
			"\n\n---\n**This is an excerpt (%d of %d lines).** Before relying on any detail not shown above, read the full skill with read_skill (name %q); its supporting files are read the same way, by their path inside the skill (for example references/<file>).\n",
			lazySkillExcerptLines, len(lines), folderName)
	}
	return excerpt + fmt.Sprintf(
		"\n\n---\n**This is an excerpt (%d of %d lines).** Before relying on any detail not shown above, read the full skill at `%s` (workspace-relative). Supporting files (references/, scripts/, assets/) live next to it under `%s/`.\n",
		lazySkillExcerptLines, len(lines), filePath, path.Dir(filePath))
}

// loadSkillSupportingFilesIn reads supporting files from the resolved workspace
// skill folder. The service validates paths and preserves binary assets.
func loadSkillSupportingFilesIn(workspaceAPIURL, workspacePath, folderName string) []llmtypes.SkillFile {
	return loadSkillSupportingFilesFor(context.Background(), workspaceAPIURL, workspacePath, folderName)
}

func loadSkillSupportingFilesFor(ctx context.Context, workspaceAPIURL, workspacePath, folderName string) []llmtypes.SkillFile {
	var result struct {
		Files []llmtypes.SkillFile `json:"files"`
	}
	if err := workspaceSkillOperation(ctx, workspaceAPIURL, "files", workspacePath, folderName, &result); err != nil {
		log.Printf("[SKILLS] Could not load skill %q files from %s: %v", folderName, workspacePath, err)
		return nil
	}
	return result.Files
}

// Bind the projection to its immutable release and alias, including all assets.
func PluginProjectionID(filePath string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(filePath)))
}
func PluginBodyMatches(sk Skill, body string) bool {
	return strings.TrimSpace(lazySkillBody(sk.FilePath, sk.FolderName, sk.Content)) == strings.TrimSpace(body)
}
