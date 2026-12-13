package companyskills

import (
	"encoding/json"
	"path"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/knowledgebase"
	"github.com/manishiitg/coding-agent-loop/workspace/pluginbundle"
)

// Validate before transfer from a paired Mac, again on the publishing server,
// and when reconstructing a package on a recipient. Never log file contents.
func CheckPublicationFiles(files []SkillFileInput) error {
	for _, f := range files {
		data, _, err := decodeSkillFile(f)
		if err != nil {
			return err
		}
		if err = checkPluginFile(f.Path, data); err != nil {
			return err
		}
	}
	return nil
}

func checkPluginFile(p string, data []byte) error {
	switch strings.ToLower(path.Base(p)) {
	case "credentials.json", "secrets.json", "secrets.yaml", "auth.json", "id_rsa", "id_ed25519", "settings.local.json":
		return csErr("INVALID_ARGUMENT", "Remove private settings before sharing.")
	}
	if !isText(data) || knowledgebase.ContainsCredential(data) || knowledgebase.ContainsCredential([]byte(p)) {
		return csErr("INVALID_ARGUMENT", "Remove credentials and non-text files before sharing.")
	}
	return nil
}

// An internal package declares its complete file inventory. Keep original
// command files as resources and expose their prompts as normal slash skills.
// Relative shared paths are available to every entry point, not just the first.
func projectPackage(m guideManifest, files map[string][]byte) (map[string][]byte, error) {
	invalid := func() (map[string][]byte, error) {
		return nil, csErr("INVALID_ARGUMENT", "List every required package file once in plugin.json files. Include each skill or commands/<name>.md and resolve missing or conflicting paths.")
	}
	if len(m.Files) == 0 || len(m.Files) != len(files)-1 {
		return invalid()
	}
	seen := map[string]bool{}
	entries := map[string]bool{}
	shared := map[string][]byte{}
	out := map[string][]byte{pluginManifest: files[pluginManifest]}
	for _, p := range m.Files {
		data, ok := files[p]
		if !ok || seen[strings.ToLower(p)] || p == pluginManifest || len(data) == 0 {
			return invalid()
		}
		seen[strings.ToLower(p)] = true
		top, rest, _ := strings.Cut(p, "/")
		switch top {
		case "commands":
			name, ok := strings.CutSuffix(rest, ".md")
			if !ok || !slugPattern.MatchString(name) || entries[name] {
				return invalid()
			}
			entries[name] = true
			out["skills/"+name+"/SKILL.md"] = append([]byte("---\nname: "+name+"\ndescription: Run the "+name+" command\n---\n"), data...)
			shared[p] = data
		case "skills":
			name, rel, ok := strings.Cut(rest, "/")
			if !ok || !slugPattern.MatchString(name) || files["skills/"+name+"/SKILL.md"] == nil {
				return invalid()
			}
			if rel == SkillFile {
				if entries[name] {
					return invalid()
				}
				entries[name] = true
			}
			out[p] = data
		default:
			// Root support files are data, not runtime registrations.
			if strings.HasSuffix(p, "/SKILL.md") || strings.HasPrefix(p, "hooks/") || strings.HasPrefix(p, "agents/") {
				return invalid()
			}
			shared[p] = data
		}
	}
	if len(entries) == 0 || len(entries)*len(shared) > 1024 {
		return invalid()
	}
	size := 0
	for name := range entries {
		for p, data := range shared {
			key := "skills/" + name + "/" + p
			if _, ok := out[key]; ok {
				return invalid()
			}
			size += len(data)
			if size > pluginbundle.MaxArchive {
				return invalid()
			}
			out[key] = data
		}
	}
	return out, nil
}

func linkDescriptor(m guideManifest, version string) ([]byte, error) {
	l := pluginbundle.CatalogLink{GitHub: m.GitHub, Choice: m.Choice, Version: version}
	if !l.Valid() {
		return nil, csErr("INVALID_ARGUMENT", "Use https://github.com/owner/repo/tree/<40-character commit> and an optional plugin choice.")
	}
	return json.Marshal(l)
}
