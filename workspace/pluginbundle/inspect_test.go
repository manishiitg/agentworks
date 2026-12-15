package pluginbundle

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"testing"
)

func guide(name string) []byte {
	return []byte("---\nname: " + name + "\ndescription: example\n---\nBody")
}
func TestPluginGuidePinManifest(t *testing.T) {
	id := fmt.Sprintf("%064x", 1)
	for _, val := range []string{id, "latest", "../unsafe"} {
		raw := fmt.Sprintf(`{"name":"parent","agentworks":{"guidePins":{"%s":"%s"}}}`, id, val)
		b, err := parse(tree{"plugin.json": []byte(raw), "skills/demo/SKILL.md": guide("demo")}, "", "zip")
		if val == id {
			if err != nil || b.GuidePins[id] != val {
				t.Fatal("missing pin", err)
			}
		} else if err == nil {
			t.Fatal("accepted unpinned dependency")
		}
	}
}

func TestDeclaredSkillsOnly(t *testing.T) {
	files := tree{".claude-plugin/marketplace.json": []byte(`{"plugins":[{"name":"tools","source":"./"}]}`)}
	var roots []string
	for i := 0; i < 40; i++ {
		name := fmt.Sprintf("skill-%02d", i)
		dir := "skills/group/" + name
		files[dir+"/SKILL.md"] = guide(name)
		if i < 27 {
			roots = append(roots, "./"+dir)
		}
	}
	files["skills/group/skill-00/scripts/check.sh"] = []byte("exit 1")
	files["skills/group/skill-00/assets/data.bin"] = []byte{0, 255}
	files[manifests[0]], _ = json.Marshal(manifest{Name: "tools", Version: "1.0", Skills: roots})
	b, err := parse(files, "", "example/tools")
	if err != nil || len(b.Skills) != 27 || b.Files["skill-39"] != nil || len(b.Skills[0].Scripts) != 2 || b.Files["skill-00"]["assets/data.bin"][1] != 255 {
		t.Fatalf("inspection %d %v", len(b.Skills), err)
	}
	again, err := parse(files, b.Choice, "example/tools")
	if err != nil || again.Digest != b.Digest {
		t.Fatal("unstable digest")
	}
}
func TestPluginFormatsAndDependencies(t *testing.T) {
	files := tree{"skills/demo/SKILL.md": guide("demo")}
	for _, format := range manifests {
		files[format] = []byte(`{"name":"plugin","skills":"./skills/"}`)
		if b, err := parse(files, "", "zip"); err != nil || len(b.Skills) != 1 {
			t.Fatalf("%s: %v", format, err)
		}
		delete(files, format)
	}
	for _, raw := range []string{`{"name":"plugin","skills":["./missing"]}`, `{"name":"plugin","skills":["../escape"]}`, `{"name":"plugin","dependencies":["base"]}`, `{"name":"plugin","extensions":{"com.openai":{"hooks":"hooks.json"}}}`} {
		files[manifests[0]] = []byte(raw)
		if _, err := parse(files, "", "zip"); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	delete(files, manifests[0])
	files[".claude-plugin/marketplace.json"] = []byte(`{"plugins":[{"name":"one","source":"."},{"name":"two","source":"./sub"}]}`)
	b, err := parse(files, "", "zip")
	if err != nil || len(b.Choices) != 2 {
		t.Fatal("missing marketplace choices")
	}
	if b, err = parse(files, "one", "zip"); err != nil || len(b.Skills) != 1 {
		t.Fatal(err)
	}
}
func TestPluginArchiveBounds(t *testing.T) {
	for _, name := range []string{"../file", "a/../../file", "/file", "x\\file", "linked", "repeat"} {
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		h := zip.FileHeader{Name: name}
		if name == "linked" {
			h.SetMode(os.ModeSymlink | 0777)
		}
		if _, err := z.CreateHeader(&h); err != nil {
			t.Fatal(err)
		}
		if name == "repeat" {
			_, _ = z.Create(name)
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := archiveFiles(buf.Bytes()); err == nil {
			t.Fatalf("accepted %s", name)
		}
	}
}

func TestPluginOptionalComponents(t *testing.T) {
	files := tree{"gemini-extension.json": []byte(`{"name":"tools","skills":"./skills","agentworks":{"optionalComponents":["hooks","mcpServers"]},"mcpServers":{"example":{}}}`), "skills/demo/SKILL.md": guide("demo"), "hooks/hooks.json": []byte("{}")}
	b, err := parse(files, "", "zip")
	if err != nil || fmt.Sprint(b.Unavailable) != "[hooks mcpServers]" || len(b.Files) != 1 || len(b.Files["demo"]) != 1 {
		t.Fatalf("disabled %v, files %v: %v", b.Unavailable, len(b.Files), err)
	}
	files["hooks/hooks.json"] = []byte(`{"changed":true}`)
	changed, err := parse(files, "", "zip")
	if err != nil || b.ComponentDigest == "" || changed.ComponentDigest == b.ComponentDigest || changed.Digest == b.Digest {
		t.Fatal("component change not bound to preview")
	}
	files["skills/demo/extra/SKILL.md"] = guide("nested")
	if _, err := parse(files, "", "zip"); err == nil {
		t.Fatal("nested skill exposed")
	}
	delete(files, "skills/demo/extra/SKILL.md")
	files["gemini-extension.json"] = []byte(`{"name":"tools","skills":"./skills","hooks":"hooks/hooks.json"}`)
	if _, err := parse(files, "", "zip"); err == nil {
		t.Fatal("ignored required hook")
	}
	delete(files, "gemini-extension.json")
	if _, err := parse(files, "", "zip"); err == nil {
		t.Fatal("ignored implicit hook")
	}
}

func TestPluginSiblingHooks(t *testing.T) {
	files := tree{
		".claude-plugin/plugin.json": []byte(`{"name":"tools"}`),
		".codex-plugin/plugin.json":  []byte(`{"name":"tools","skills":"./skills/","hooks":{}}`),
		"gemini-extension.json":      []byte(`{"name":"tools","contextFileName":"GEMINI.md"}`),
		"hooks/hooks.json":           []byte(`{"event":"startup"}`),
		"hooks/start.sh":             []byte("exit 1"),
		"skills/demo/SKILL.md":       guide("demo"),
		"skills/demo/ref.md":         []byte("notes"),
	}
	menu, err := parse(files, "", "example/tools")
	if err != nil || len(menu.Choices) != 3 {
		t.Fatalf("manifest choices: %v %v", menu.Choices, err)
	}
	for _, choice := range menu.Choices {
		b, err := parse(files, choice, "example/tools")
		if err != nil {
			t.Errorf("%s: %v", choice, err)
			continue
		}
		if fmt.Sprint(b.Unavailable) != "[hooks]" || b.ComponentDigest == "" ||
			len(b.Skills) != 1 || len(b.Files) != 1 || len(b.Files["demo"]) != 2 ||
			string(b.Files["demo"]["ref.md"]) != "notes" || len(b.Skills[0].Scripts) != 0 {
			t.Errorf("%s: expected only the skill and its reference; unavailable=%v", choice, b.Unavailable)
		}
	}
	for _, raw := range []string{
		`{"name":"tools","hooks":"hooks/hooks.json"}`,
		`{"name":"tools","skills":"./hooks"}`,
		`{"name":"tools","skills":"./hooks/demo"}`,
		`{"name":"tools","mcpServers":{"example":{}}}`,
	} {
		files["hooks/demo/SKILL.md"] = guide("hidden")
		files["gemini-extension.json"] = []byte(raw)
		if _, err := parse(files, "#gemini-extension.json", "example/tools"); err == nil {
			t.Errorf("unexpectedly accepted %s", raw)
		}
	}
}

func TestPluginPullDeclaration(t *testing.T) {
	for _, extra := range []string{"", `,"command":"example"`} {
		files := tree{"plugin.json": []byte(`{"name":"tools","agentworks":{"optionalComponents":["mcpServers"]},"mcpServers":{"github":{"agentworks":"github.pull.read"` + extra + `}}}`), "skills/demo/SKILL.md": guide("demo")}
		b, err := parse(files, "", "zip")
		if err != nil || b.PullRead != (extra == "") {
			t.Fatalf("adapter declaration: %v %v", b.PullRead, err)
		}
	}
}

func TestPluginGitHubRootDocs(t *testing.T) {
	for _, tc := range []struct {
		link, target string
		github, ok   bool
	}{
		{"AGENTS.md", "CLAUDE.md", true, true},
		{"AGENTS.md", "CLAUDE.md", false, false},
		{"AGENTS.md", "../CLAUDE.md", true, false},
		{"skills/demo/AGENTS.md", "CLAUDE.md", true, false},
		{"scripts/run", "CLAUDE.md", true, false},
	} {
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		h := zip.FileHeader{Name: "repo/" + tc.link}
		h.SetMode(os.ModeSymlink | 0777)
		w, _ := z.CreateHeader(&h)
		w.Write([]byte(tc.target))
		for p, data := range map[string][]byte{"CLAUDE.md": []byte("docs"), "skills/demo/SKILL.md": guide("demo")} {
			w, _ := z.Create("repo/" + p)
			w.Write(data)
		}
		z.Close()
		tree, err := readArchive(buf.Bytes(), tc.github)
		if (err == nil) != tc.ok || tree["AGENTS.md"] != nil || tc.ok && len(tree) != 2 {
			t.Fatalf("%+v %v", tc, err)
		}
	}
}
