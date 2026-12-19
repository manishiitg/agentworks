package workproduct

import (
	"embed"
	"fmt"
	"sync"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
)

//go:embed product.yaml prompts/*.md skills/*/SKILL.md skills/*/references/*.md commands/*.md
var productConfigFiles embed.FS

// RunPromptTemplate is deliberately separate from the authoring feature
// extensions in the Builder prompt. Readers never receive setup instructions.
func RunPromptTemplate() string {
	text, err := agentprofiles.LoadChatPrompt(productConfigFiles, mustWorkManifest().Chat["run"].Prompt)
	if err != nil {
		panic(fmt.Errorf("read project Run prompt: %w", err))
	}
	return text
}

// ProductManifest is the shared product.yaml shape (pkg/agentprofiles).
type ProductManifest = agentprofiles.ProductManifest

var (
	productManifestOnce sync.Once
	productManifest     ProductManifest
	productManifestErr  error
)

// WorkManifest loads and validates product.yaml once.
func WorkManifest() (ProductManifest, error) {
	productManifestOnce.Do(func() {
		manifest, err := agentprofiles.LoadProductManifest(productConfigFiles, "product.yaml")
		if err != nil {
			productManifestErr = fmt.Errorf("Project %w", err)
			return
		}
		if manifest.Profile.ID != "work" || manifest.Profile.Scope != agentprofiles.ProfileScopeProject || manifest.UI.Surface != "work" {
			productManifestErr = fmt.Errorf("invalid project product manifest")
			return
		}
		productManifest = manifest
	})
	return productManifest, productManifestErr
}

// BuilderExternalTools is Crew's explicit platform MCP admission list.
func BuilderExternalTools() ([]string, error) {
	manifest, err := WorkManifest()
	if err != nil {
		return nil, err
	}
	return append([]string(nil), manifest.Chat["builder"].ExternalTools...), nil
}

func renderProductPrompt() string {
	manifest := mustWorkManifest()
	prompt, err := manifest.RenderPrompt(productConfigFiles, manifest.Profile, nil)
	if err != nil {
		panic(fmt.Errorf("render project prompt: %w", err))
	}
	return prompt
}

func mustWorkManifest() ProductManifest {
	manifest, err := WorkManifest()
	if err != nil {
		panic(err)
	}
	return manifest
}

// LearnCommandPrompt returns the built-in /learn slash command prompt template.
func LearnCommandPrompt() string {
	manifest, err := WorkManifest()
	if err != nil {
		return ""
	}
	for _, cmd := range manifest.Profile.Commands {
		if cmd.Name == "learn" {
			return cmd.Prompt
		}
	}
	return ""
}

const ProfileID = "work"
const ProjectsRoot = "Crew"
