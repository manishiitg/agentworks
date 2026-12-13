package skills

import (
	"context"
	"crypto/sha256"
	"fmt"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productpolicy"
	"log"
	"path"
	"strings"
	"unicode/utf8"
)

// InstalledSkillFile mirrors mcpagent's read_skill fallback payload without
// importing it, so this package stays free of agent-runtime dependencies.
type InstalledSkillFile struct {
	CatalogSource, CatalogVersion, CatalogGuide string `json:"-"`
	// Internal provenance only. This marker is untrusted until compared with
	// the publisher's current package; never pass it to a model.
	CatalogMarker  string `json:"-"`
	Content        string
	Description    string
	AvailableFiles []string
}

// NewInstalledSkillReader returns a resolver for skills that are installed in a
// workspace but not attached to the agent.
//
// Progressive disclosure attaches a router skill and leaves the specialists on
// disk; reaching one previously meant the agent had to know a filesystem path
// and shell out, which loses read_skill's per-call limits and behaves
// differently on each provider. This grants no new access — the session's
// folder guard already exposes skills/ — it only lets the agent ask by name.
func NewInstalledSkillReader(workspaceAPIURL, workspacePath string) func(string, string) (InstalledSkillFile, error) {
	return NewInstalledSkillReaderFor(context.Background(), workspaceAPIURL, workspacePath)
}

func NewInstalledSkillReaderFor(ctx context.Context, workspaceAPIURL, workspacePath string) func(string, string) (InstalledSkillFile, error) {
	return func(skillName, relPath string) (InstalledSkillFile, error) {
		// The name is joined into a workspace path just like relPath below, so it
		// gets the same host-boundary check. read_skill supplies it directly, so
		// it is model-controlled input.
		name, err := ValidateSkillName(skillName)
		if err != nil {
			return InstalledSkillFile{}, err
		}
		if !(productpolicy.Selection{}).AllowsSkill(name) {
			return InstalledSkillFile{}, fmt.Errorf("skill %s product is unavailable", name)
		}
		// The caller normalises the path, but this is a host boundary: re-check
		// rather than trust that the only caller always will.
		clean := strings.TrimSpace(relPath)
		if clean == "" {
			clean = SkillFileName
		}
		if path.IsAbs(clean) || strings.Contains(clean, "..") || strings.ContainsRune(clean, '\x00') {
			return InstalledSkillFile{}, fmt.Errorf("skill path must be a safe relative path: %q", relPath)
		}
		// Product-owned procedures are available directly, just as in the
		// attachable-skill loader. Resolving them must not depend on a workspace
		// catalog request or permit a workspace alias to shadow their identity.
		if skill := builtinAttachableSkillIn(workspacePath, name); skill != nil {
			names := []string{SkillFileName}
			for _, file := range skill.SupportingFiles {
				names = append(names, file.RelPath)
			}
			if clean == SkillFileName {
				return InstalledSkillFile{Content: skill.Content, Description: skill.Description, AvailableFiles: names}, nil
			}
			for _, file := range skill.SupportingFiles {
				if file.RelPath == clean {
					if !utf8.Valid(file.Content) {
						return InstalledSkillFile{}, fmt.Errorf("cannot read binary skill file as text")
					}
					return InstalledSkillFile{Content: string(file.Content), Description: skill.Description, AvailableFiles: names}, nil
				}
			}
			return InstalledSkillFile{}, fmt.Errorf("file %q is not part of installed skill %q", clean, name)
		}

		if clean == SkillFileName {
			skill, err := getSkillFor(ctx, workspaceAPIURL, workspacePath, name)
			if err != nil {
				return InstalledSkillFile{}, err
			}
			log.Printf("[SKILL_SOURCE] workspace=%q name=%q source=workspace operation=read_skill file=%q sha256=%x", workspacePath, name, skill.FilePath, sha256.Sum256([]byte(skill.Content)))
			marker := ""
			if !skill.BrainEdited && skill.ValidationError == "" && skill.SourceType != "plugin" && !skill.Managed {
				marker = skill.BrainSource
			}
			return InstalledSkillFile{
				CatalogMarker: marker,
				CatalogSource: skill.CatalogSource, CatalogVersion: skill.CatalogVersion, CatalogGuide: skill.CatalogGuide,
				Content:        skill.Content,
				Description:    skill.Frontmatter.Description,
				AvailableFiles: installedSkillFileNames(ctx, workspaceAPIURL, workspacePath, name),
			}, nil
		}
		for _, file := range loadSkillSupportingFilesFor(ctx, workspaceAPIURL, workspacePath, name) {
			if file.RelPath == clean {
				if !utf8.Valid(file.Content) {
					return InstalledSkillFile{}, fmt.Errorf("cannot read binary skill file as text")
				}
				return InstalledSkillFile{Content: string(file.Content), AvailableFiles: installedSkillFileNames(ctx, workspaceAPIURL, workspacePath, name)}, nil
			}
		}

		return InstalledSkillFile{}, fmt.Errorf("file %q is not part of installed skill %q", clean, name)
	}
}

// installedSkillFileNames lists what else the agent could read. Best-effort:
// an empty list is a weaker result, not a failed read.
func installedSkillFileNames(ctx context.Context, workspaceAPIURL, workspacePath, name string) []string {
	names := []string{SkillFileName}
	for _, file := range loadSkillSupportingFilesFor(ctx, workspaceAPIURL, workspacePath, name) {
		names = append(names, file.RelPath)
	}
	return names
}
