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

func TestWholePluginSharing(t *testing.T) {
	for _, external := range []bool{false, true} {
		root := t.TempDir()
		store, err := New(root)
		if err != nil {
			t.Fatal(err)
		}
		actor := Actor{UserID: "publisher", IsAdmin: true}
		recipient := Actor{UserID: "reader", TeamIDs: []string{"design"}}
		opts := PublishOptions{AllowPlugin: true, Access: AccessUsers, AllowedTeams: []string{"design"}}
		files := []SkillFileInput{
			{Path: "plugin.json", Content: `{"name":"kit","description":"preview","files":["commands/release.md","skills/check/SKILL.md","scripts/test.sh","templates/note.txt"]}`},
			{Path: "commands/release.md", Content: "Prepare a release."},
			{Path: "skills/check/SKILL.md", Content: "---\nname: check\ndescription: Check\n---\nReview"},
			{Path: "scripts/test.sh", Content: "echo test"},
			{Path: "templates/note.txt", Content: "Example"},
		}
		const url = "https://github.com/example/kit/tree/1234567890abcdef1234567890abcdef12345678"
		if external {
			files[0].Content = `{"name":"kit","description":"test","release":"v1.3.2","github":"` + url + `"}`
			if _, err := store.PublishWithOptions(actor, "", files, opts); err == nil {
				t.Fatal("mixed link and package")
			}
			files = files[:1]
		} else {
			if _, err := store.PublishWithOptions(actor, "", files[:4], opts); err == nil {
				t.Fatal("missing support file")
			}
			if _, err := store.PublishWithOptions(Actor{UserID: "writer"}, "", files, opts); err == nil {
				t.Fatal("script authority bypass")
			}
		}
		preview, err := store.PublishWithOptions(actor, "", files, opts)
		if err != nil || !preview.PreviewOnly || !preview.IsPlugin() || store.HasSkills() {
			t.Fatal("preview", err)
		}
		opts.PluginPreview = preview.PluginPreview
		s, err := store.PublishWithOptions(actor, "", files, opts)
		if err != nil {
			t.Fatal(err)
		}
		store, err = New(root)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.GetFor(Actor{UserID: "stranger"}, "kit"); err == nil {
			t.Fatal("wrong audience")
		}
		pkg, err := store.GetFor(recipient, "kit")
		if err != nil {
			t.Fatal(err)
		}
		raw, err := PluginArchive(pkg)
		if err != nil {
			t.Fatal(err)
		}
		if external {
			if pkg.CatalogVersion() != "v1.3.2" || pkg.PluginGitHub != url || len(pkg.Files) != 1 || raw[0] != '{' {
				t.Fatal("expected reference only")
			}
		} else {
			b, err := pluginbundle.Inspect(context.Background(), pluginbundle.Request{Source: "company-plugin:kit", Archive: raw})
			if err != nil || b.Version != s.Version || len(b.Skills) != 2 || string(b.Files["release"]["scripts/test.sh"]) != "echo test" || string(b.Files["check"]["templates/note.txt"]) != "Example" || string(b.Files["release"]["commands/release.md"]) != "Prepare a release." {
				t.Fatal("incomplete", err)
			}
		}
		pkg.Files[0].Content += " "
		if _, err := PluginArchive(pkg); err == nil {
			t.Fatal("tampered release")
		}
	}
	if CheckPublicationFiles([]SkillFileInput{{Path: "credentials.json", Content: "{}"}}) == nil {
		t.Fatal("private settings")
	}
}

func TestPluginRollbackAuthorization(t *testing.T) {
	root := t.TempDir()
	store, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	owner := Actor{UserID: "publisher"}
	publish := func(body string, team string) *SkillSummary {
		files := []SkillFileInput{
			{Path: "plugin.json", Content: `{"name":"toolkit","description":"A sample package"}`},
			{Path: "skills/one/SKILL.md", Content: "---\nname: one\ndescription: first\n---\n" + body},
		}
		opts := PublishOptions{AllowPlugin: true, Access: AccessUsers, AllowedTeams: []string{team}}
		preview, err := store.PublishWithOptions(owner, "", files, opts)
		if err != nil {
			t.Fatal(err)
		}
		opts.PluginPreview = preview.PluginPreview
		release, err := store.PublishWithOptions(owner, "", files, opts)
		if err != nil {
			t.Fatal(err)
		}
		return release
	}
	first := publish("first", "engineering")
	second := publish("second", "engineering")
	store, err = New(root)
	if err != nil {
		t.Fatal(err)
	}
	actor := Actor{UserID: "reader", TeamIDs: []string{"engineering"}}
	items, err := store.ListFor(actor, "")
	if err != nil || len(items) != 1 || items[0].PluginPreviousVersion != first.Version {
		t.Fatal("missing authorization after restart", err)
	}
	actor.TeamIDs = nil
	if rows, _ := store.ListFor(actor, ""); len(rows) != 0 {
		t.Fatal("former team member retained rollback")
	}
	if publish("third", "engineering").PluginPreviousVersion != second.Version {
		t.Fatal("history did not rotate")
	}
	if publish("fourth", "sales").PluginPreviousVersion != "" {
		t.Fatal("publication widened history")
	}
	publish("fifth", "sales")
	changed, err := store.UpdateAccess(owner, "toolkit", AccessCompany, nil)
	if err != nil || changed.PluginPreviousVersion != "" {
		t.Fatal("access edit widened history", err)
	}
}
