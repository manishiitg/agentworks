package companyskills

import (
	"context"
	"testing"

	"github.com/manishiitg/coding-agent-loop/workspace/pluginbundle"
)

func TestGuidePluginPublication(t *testing.T) {
	root := t.TempDir()
	store, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	author := Actor{UserID: "publisher"}
	recipient := Actor{UserID: "reader", TeamIDs: []string{"engineering"}}
	files := []SkillFileInput{
		{Path: "plugin.json", Content: `{"name":"toolkit","description":"A sample package"}`},
		{Path: "skills/one/SKILL.md", Content: "---\nname: one\ndescription: first\n---\nFirst guide"},
		{Path: "skills/two/SKILL.md", Content: "---\nname: two\ndescription: second\n---\nSecond guide"},
		{Path: "skills/two/references/sample.md", Content: "example"},
	}
	opts := PublishOptions{AllowPlugin: true, Access: AccessUsers, AllowedTeams: []string{"engineering"}}
	preview, err := store.PublishWithOptions(author, "", files, opts)
	if err != nil || !preview.PreviewOnly || preview.PluginPreview == "" || len(preview.PluginGuides) != 2 || store.HasSkills() {
		t.Fatalf("preview must not publish: %v %v", preview, err)
	}
	opts.PluginPreview = preview.PluginPreview
	for _, mode := range []string{"audience", "body", "author", "arbitrary", "mixed", "missing", "runtime", "swapped", "scope"} {
		o := opts
		a := author
		f := append([]SkillFileInput(nil), files...)
		switch mode {
		case "audience":
			o.AllowedTeams = []string{"sales"}
		case "body":
			f[2].Content += " changed"
		case "author":
			a = recipient
		case "arbitrary":
			f = append(f, SkillFileInput{Path: "skills/one/scripts/run.sh", Content: "example"})
			o.PluginPreview = ""
		case "mixed":
			f = append(f, SkillFileInput{Path: "SKILL.md", Content: files[1].Content})
			o.PluginPreview = ""
		case "missing":
			f[2].Path = "skills/other/SKILL.md"
			o.PluginPreview = ""
		case "runtime":
			f[0].Content = `{"name":"toolkit","description":"sample","hooks":{}}`
			o.PluginPreview = ""
		case "swapped":
			f[1].Content, f[2].Content = f[2].Content, f[1].Content
			o.PluginPreview = ""
		case "scope":
			o.Access = ""
			o.PluginPreview = ""
		}
		if _, err := store.PublishWithOptions(a, "", f, o); err == nil || store.HasSkills() {
			t.Fatal("accepted", mode)
		}
	}
	release, err := store.PublishWithOptions(author, "", files, opts)
	if err != nil || release.PreviewOnly || release.PluginPreview != "" || release.Version != preview.Version {
		t.Fatal("publish", err)
	}
	if _, err := store.PublishWithOptions(author, "", files, opts); err == nil {
		t.Fatal("replay accepted")
	}
	store, err = New(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.GetFor(Actor{UserID: "other"}, "toolkit"); err == nil {
		t.Fatal("access widened")
	}
	pkg, err := store.GetFor(recipient, "toolkit")
	if err != nil {
		t.Fatal(err)
	}
	archive, err := PluginArchive(pkg)
	if err != nil {
		t.Fatal(err)
	}
	b, err := pluginbundle.Inspect(context.Background(), pluginbundle.Request{Source: "company-plugin:toolkit", Archive: archive})
	if err != nil || len(b.Skills) != 2 || b.Source != "company-plugin:toolkit" || b.Version != release.Version || string(b.Files["two"]["references/sample.md"]) != "example" {
		t.Fatal("archive roundtrip", err)
	}
	pkg.Files[1].Content += " changed"
	if _, err := PluginArchive(pkg); err == nil {
		t.Fatal("tampered response")
	}
	if _, err := store.UpdateAccess(author, "toolkit", "users", []string{"publisher"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetFor(recipient, "toolkit"); err == nil {
		t.Fatal("revoked user retained catalog access")
	}
}
