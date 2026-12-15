package server

import (
	"context"
	"crypto/sha256"
	"fmt"
	"runtime"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
)

// Inspection describes the current host's installed binaries. A transport's
// presence is not proof of sign-in, or of a prepared copy in any chat.
type pluginAdapter struct {
	Provider  string `json:"provider"`
	Version   string `json:"version,omitempty"`
	Transport string `json:"transport"`
	Host      string `json:"host"`
	Native    bool   `json:"native_if_prepared"`
	Reason    string `json:"reason"`
}

func pluginHost() string {
	if IsLocalMode() && !IsMultiUserMode() {
		return "local-" + runtime.GOOS
	}
	return "server-" + runtime.GOOS
}
func pluginAdapterFor(provider, transport string, v codingCLIVersion) pluginAdapter {
	a := pluginAdapter{Provider: provider, Transport: transport, Host: pluginHost(), Version: v.installed}
	switch {
	case v.status == "unsupported":
		a.Reason = "update_required"
	case v.status != "supported" || v.installed == "":
		a.Reason = "version_unverified"
	case !nativeSkillInputSupported(provider, transport):
		a.Reason = "reader_only"
	default:
		a.Native = true
		a.Reason = "requires_matching_release"
	}
	return a
}
func pluginAdapters(ctx context.Context) []pluginAdapter {
	providers := getSupportedProviders()
	versions := probeCodingCLIVersions(ctx, providers)
	var out []pluginAdapter
	for _, provider := range providers {
		if contract := providerCodingAgentManifestInfo(provider, ""); contract != nil {
			out = append(out, pluginAdapterFor(provider, contract.Transport, versions[provider]))
		}
	}
	return out
}

type preparedPlugin struct {
	release, body, file string
}

// Keep only native candidates that came from a verified transport. Join
// against the current project inventory before exposing a picker entry.
func (out *nativeSkillCatalog) pluginChoice(sk skills.Skill, provider string) nativeSkillChoice {
	release := skills.PluginProjectionID(sk.FilePath)
	choice := nativeSkillChoice{pluginPath: sk.FilePath, ArgumentHint: sk.Frontmatter.ArgumentHint, Name: sk.FolderName, Description: sk.Frontmatter.Description, Source: "Plugin · " + sk.Source, Provider: provider}
	// Workspace documents have a canonical plugins/<id>/<digest>/<alias>/SKILL.md path.
	if rest, ok := strings.CutPrefix(sk.FilePath, "plugins/"); ok {
		id, _, _ := strings.Cut(rest, "/")
		choice.Shortcut = firstNonEmptyTrimmed(sk.CatalogGuide, sk.FolderName)
		choice.Group = &skillCommandGroup{ID: "plugin:" + id, Name: firstNonEmptyTrimmed(sk.Source, id)}
	}
	if source, ok := strings.CutPrefix(sk.CatalogSource, catalogBundlePrefix); ok && sk.CatalogGuide != "" {
		choice.sharedID = source + ":" + sk.CatalogGuide
	}
	mode := "reader"
	prepared, ok := out.projected[sk.FolderName]
	if ok && out.adapter.Native && out.adapter.Provider == provider && prepared.release == release && skills.PluginBodyMatches(sk, prepared.body) {
		choice.NativePath = prepared.file
		mode = "native"
	}
	binding := strings.Join([]string{release, provider, pluginHost(), out.adapter.Version, out.adapter.Transport, mode, choice.NativePath}, "\x00")
	choice.ID = fmt.Sprintf("plugin:%x", sha256.Sum256([]byte(binding)))
	return choice
}
