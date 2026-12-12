package companyskills

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestPublishGetListDeleteAndScriptPermissions(t *testing.T) {
	store, err := New(filepath.Join(t.TempDir(), "company-skills"))
	if err != nil {
		t.Fatal(err)
	}

	skillMD := "---\nname: release-notes\ndescription: Write release notes from merged PRs\n---\n# Steps\n"
	logo := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3}
	textFiles := []SkillFileInput{
		{Path: "SKILL.md", Content: skillMD},
		{Path: "references/style.md", Content: "Be brief.\n"},
		{Path: "assets/logo.png", ContentBase64: base64.StdEncoding.EncodeToString(logo)},
	}

	// Non-admin can publish text-only skill.
	sum, err := store.Publish("priya", false, "", textFiles)
	if err != nil {
		t.Fatalf("non-admin text publish failed: %v", err)
	}
	if sum.Slug != "release-notes" || sum.HasScripts || sum.FileCount != 3 || sum.Version == "" {
		t.Fatalf("unexpected summary: %+v", sum)
	}

	// Non-admin cannot publish a skill with scripts.
	withScript := append(append([]SkillFileInput{}, textFiles...), SkillFileInput{Path: "scripts/run.py", Content: "print('hi')\n"})
	if _, err := store.Publish("priya", false, "release-notes", withScript); err == nil {
		t.Fatal("expected non-admin script publish to be refused")
	}

	// Admin can publish a skill with scripts.
	sum2, err := store.Publish("admin", true, "release-notes", withScript)
	if err != nil {
		t.Fatalf("admin script publish failed: %v", err)
	}
	if !sum2.HasScripts || sum2.FileCount != 4 || sum2.Version == sum.Version {
		t.Fatalf("unexpected updated summary: %+v", sum2)
	}

	// Non-admin cannot overwrite an existing script skill with text-only files.
	if _, err := store.Publish("priya", false, "release-notes", textFiles); err == nil {
		t.Fatal("expected non-admin overwrite of script skill to be refused")
	}

	// The company's page look is set by administrators only (#7189).
	lookFiles := []SkillFileInput{{Path: "SKILL.md", Content: "---\nname: page-look\ndescription: Company page look\n---\nAccent #0f9d8a\n"}}
	if _, err := store.Publish("priya", false, PageLookSlug, lookFiles); err == nil {
		t.Fatal("expected non-admin page look publish to be refused")
	}
	if _, err := store.Publish("admin", true, PageLookSlug, lookFiles); err != nil {
		t.Fatalf("admin page look publish failed: %v", err)
	}
	if err := store.Delete("admin", true, PageLookSlug); err != nil {
		t.Fatalf("admin page look delete failed: %v", err)
	}

	// Executables are rejected even for admin.
	elf := append(append([]SkillFileInput{}, textFiles...), SkillFileInput{Path: "assets/prog", ContentBase64: base64.StdEncoding.EncodeToString([]byte{0x7f, 'E', 'L', 'F', 1, 2, 3, 4})})
	if _, err := store.Publish("admin", true, "bad-exec", elf); err == nil {
		t.Fatal("expected ELF executable to be rejected")
	}

	// List & Get work.
	list, err := store.List("merged PRs")
	if err != nil || len(list) != 1 || list[0].Slug != "release-notes" {
		t.Fatalf("unexpected list: %+v err=%v", list, err)
	}
	pkg, err := store.Get("release-notes")
	if err != nil || len(pkg.Files) != 4 {
		t.Fatalf("unexpected get: %+v err=%v", pkg, err)
	}

	// Non-admin cannot delete a script skill; admin can.
	if err := store.Delete("priya", false, "release-notes"); err == nil {
		t.Fatal("expected non-admin delete of script skill to fail")
	}
	if err := store.Delete("admin", true, "release-notes"); err != nil {
		t.Fatalf("admin delete failed: %v", err)
	}
	listAfter, _ := store.List("")
	if len(listAfter) != 0 {
		t.Fatalf("expected 0 skills after delete, got %d", len(listAfter))
	}
}

func TestImportFromBrainSkillsDir(t *testing.T) {
	brainLive := filepath.Join(t.TempDir(), "Brain")
	src := filepath.Join(brainLive, "Skills", "incident-triage")
	if err := os.MkdirAll(filepath.Join(src, "references"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "SKILL.md"), []byte("---\nname: incident-triage\ndescription: Triage production alerts\n---\nCheck logs.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "references", "checklist.md"), []byte("1. Check p95\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// Nested <Folder>/Skills/<slug>/SKILL.md and standalone <Folder>/Skills/<slug>.md (plus readme.md skipped).
	nestedPkg := filepath.Join(brainLive, "Shared", "Skills", "deploy-checks")
	if err := os.MkdirAll(nestedPkg, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nestedPkg, "SKILL.md"), []byte("---\nname: deploy-checks\ndescription: Pre-deploy verification\n---\nVerify.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	deptSkills := filepath.Join(brainLive, "Engineering", "Skills")
	if err := os.MkdirAll(deptSkills, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deptSkills, "pr-review.md"), []byte("---\nname: pr-review\ndescription: Review pull requests\n---\nCheck tests.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deptSkills, "readme.md"), []byte("# Skills index\n"), 0600); err != nil {
		t.Fatal(err)
	}

	store, err := New(filepath.Join(t.TempDir(), "company-skills"))
	if err != nil {
		t.Fatal(err)
	}
	n, err := store.ImportFromBrainSkillsDir(brainLive)
	if err != nil || n != 3 {
		t.Fatalf("expected 3 imported skills, got %d err=%v", n, err)
	}
	// Idempotent second call imports 0.
	n2, err := store.ImportFromBrainSkillsDir(brainLive)
	if err != nil || n2 != 0 {
		t.Fatalf("expected 0 on repeat import, got %d err=%v", n2, err)
	}
	pkg, err := store.Get("incident-triage")
	if err != nil || pkg.Description != "Triage production alerts" || len(pkg.Files) != 2 {
		t.Fatalf("unexpected imported package: %+v err=%v", pkg, err)
	}
	if nested, err := store.Get("deploy-checks"); err != nil || nested.Description != "Pre-deploy verification" {
		t.Fatalf("unexpected nested imported package: %+v err=%v", nested, err)
	}
	if standalone, err := store.Get("pr-review"); err != nil || standalone.Description != "Review pull requests" || len(standalone.Files) != 1 {
		t.Fatalf("unexpected standalone imported skill: %+v err=%v", standalone, err)
	}
	if _, err := store.Get("readme"); err == nil {
		t.Fatal("expected readme.md to be skipped during Brain skills import")
	}
	// Original Brain file stays untouched.
	if _, err := os.Stat(filepath.Join(src, "SKILL.md")); err != nil {
		t.Fatal("expected Brain/Skills source to remain untouched")
	}
	if pkg.DisplayVersion != "1.0" {
		t.Fatalf("expected imported skill display_version=1.0, got %q", pkg.DisplayVersion)
	}
}

func TestStoreMajorMinorVersioning(t *testing.T) {
	store, err := New(filepath.Join(t.TempDir(), "company-skills"))
	if err != nil {
		t.Fatal(err)
	}
	author := Actor{UserID: "u-alice", Name: "Alice"}
	v1, err := store.PublishWithOptions(author, "release-notes", []SkillFileInput{{Path: "SKILL.md", Content: "---\nname: release-notes\n---\nInitial\n"}}, PublishOptions{})
	if err != nil || v1.DisplayVersion != "1.0" {
		t.Fatalf("expected 1.0, got %+v err=%v", v1, err)
	}
	// Re-publishing identical content keeps 1.0.
	same, err := store.PublishWithOptions(author, "release-notes", []SkillFileInput{{Path: "SKILL.md", Content: "---\nname: release-notes\n---\nInitial\n"}}, PublishOptions{})
	if err != nil || same.DisplayVersion != "1.0" {
		t.Fatalf("expected unchanged 1.0, got %+v err=%v", same, err)
	}
	// Updating content auto-bumps minor to 1.1.
	v11, err := store.PublishWithOptions(author, "release-notes", []SkillFileInput{{Path: "SKILL.md", Content: "---\nname: release-notes\n---\nUpdated\n"}}, PublishOptions{})
	if err != nil || v11.DisplayVersion != "1.1" {
		t.Fatalf("expected 1.1, got %+v err=%v", v11, err)
	}
	// Major bump moves to 2.0.
	v20, err := store.PublishWithOptions(author, "release-notes", []SkillFileInput{{Path: "SKILL.md", Content: "---\nname: release-notes\n---\nMajor\n"}}, PublishOptions{Bump: "major"})
	if err != nil || v20.DisplayVersion != "2.0" {
		t.Fatalf("expected 2.0, got %+v err=%v", v20, err)
	}
	// Explicit version overrides.
	v25, err := store.PublishWithOptions(author, "release-notes", []SkillFileInput{{Path: "SKILL.md", Content: "---\nname: release-notes\n---\nExplicit\n"}}, PublishOptions{DisplayVersion: "v2.5"})
	if err != nil || v25.DisplayVersion != "2.5" {
		t.Fatalf("expected 2.5, got %+v err=%v", v25, err)
	}
	// Invalid version rejected.
	if _, err := store.PublishWithOptions(author, "release-notes", []SkillFileInput{{Path: "SKILL.md", Content: "---\nname: release-notes\n---\nBad\n"}}, PublishOptions{DisplayVersion: "abc"}); err == nil {
		t.Fatal("expected invalid version error")
	}
}

func TestStorePerUserACLsAndPublisherMetadata(t *testing.T) {
	store, err := New(filepath.Join(t.TempDir(), "company-skills"))
	if err != nil {
		t.Fatal(err)
	}
	admin := Actor{UserID: "u-admin", Name: "Alex Rivera", Email: "alex@example.com", IsAdmin: true}
	priya := Actor{UserID: "u-priya", Name: "Priya Nair", Email: "priya@example.com"}
	sam := Actor{UserID: "u-sam", Name: "Sam Chen", Email: "sam@example.com"}

	// Priya publishes a restricted skill shared only with Sam.
	summary, err := store.PublishFor(priya, "finance-close", []SkillFileInput{
		{Path: "SKILL.md", Content: "---\nname: finance-close\ndescription: Month-end close\n---\nBody\n"},
	}, AccessUsers, []string{sam.UserID})
	if err != nil {
		t.Fatalf("publish failed: %v", err)
	}
	if summary.PublishedBy != priya.UserID || summary.PublishedByName != "Priya Nair" || summary.PublishedByEmail != "priya@example.com" {
		t.Fatalf("unexpected publisher metadata: %+v", summary)
	}
	if summary.Access != AccessUsers || len(summary.AllowedUsers) != 1 || summary.AllowedUsers[0] != sam.UserID {
		t.Fatalf("unexpected access metadata: %+v", summary)
	}

	maya := Actor{UserID: "u-maya", Name: "Maya Brooks", Email: "maya@example.com"}
	// Maya cannot see or get the restricted skill.
	if list, _ := store.ListFor(maya, ""); len(list) != 0 {
		t.Fatalf("expected maya to see 0 skills, got %d", len(list))
	}
	if _, err := store.GetFor(maya, "finance-close"); err == nil {
		t.Fatal("expected maya GetFor to fail with forbidden")
	}
	// Sam (allowed), Priya (author), and Admin can all see and get it.
	for _, allowed := range []Actor{sam, priya, admin} {
		if list, _ := store.ListFor(allowed, ""); len(list) != 1 {
			t.Fatalf("expected %s to see 1 skill, got %d", allowed.UserID, len(list))
		}
		if _, err := store.GetFor(allowed, "finance-close"); err != nil {
			t.Fatalf("expected %s GetFor to succeed: %v", allowed.UserID, err)
		}
	}

	// Non-author (Sam) cannot overwrite Priya's skill or change its access.
	if _, err := store.PublishFor(sam, "finance-close", []SkillFileInput{
		{Path: "SKILL.md", Content: "---\nname: finance-close\ndescription: Hijacked\n---\n"},
	}, "", nil); err == nil {
		t.Fatal("expected non-author overwrite to fail")
	}
	if _, err := store.UpdateAccess(sam, "finance-close", AccessCompany, nil); err == nil {
		t.Fatal("expected non-author UpdateAccess to fail")
	}

	// Admin updates access to company-wide and preserves original publisher.
	updated, err := store.UpdateAccess(admin, "finance-close", AccessCompany, nil)
	if err != nil {
		t.Fatalf("admin UpdateAccess failed: %v", err)
	}
	if updated.Access != AccessCompany || len(updated.AllowedUsers) != 0 || updated.PublishedByName != "Priya Nair" {
		t.Fatalf("unexpected updated summary: %+v", updated)
	}
	if list, _ := store.ListFor(maya, ""); len(list) != 1 {
		t.Fatalf("expected maya to see skill after opening to company, got %d", len(list))
	}

	// Team scoping: restrict to team-eng and verify generation counter bumps.
	genBefore := store.Generation()
	if _, err := store.UpdateAccess(admin, "finance-close", AccessUsers, nil, []string{"team-eng"}); err != nil {
		t.Fatalf("UpdateAccess team failed: %v", err)
	}
	if store.Generation() <= genBefore {
		t.Fatalf("expected generation to increment after UpdateAccess")
	}
	if list, _ := store.ListFor(maya, ""); len(list) != 0 {
		t.Fatalf("expected maya without team-eng to see 0 skills, got %d", len(list))
	}
	mayaInEng := Actor{UserID: "u-maya", Name: "Maya Brooks", Email: "maya@example.com", TeamIDs: []string{"team-eng"}}
	if list, _ := store.ListFor(mayaInEng, ""); len(list) != 1 {
		t.Fatalf("expected maya in team-eng to see 1 skill, got %d", len(list))
	}
}

func TestStoreConcurrentReadsTeamRefsAndSlugChanges(t *testing.T) {
	dir := t.TempDir()
	store, err := New(dir)
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	admin := Actor{UserID: "u-admin", Name: "Admin", IsAdmin: true}
	member := Actor{UserID: "u-member", Name: "Member", TeamIDs: []string{"team-alpha"}}

	// No team-scoped skills initially -> zero-I/O nil refs.
	if refs := store.ReferencedTeamIDs(); len(refs) != 0 {
		t.Fatalf("expected no team refs initially, got %v", refs)
	}

	s1, err := store.PublishFor(admin, "alpha-skill", []SkillFileInput{
		{Path: "SKILL.md", Content: "---\nname: alpha-skill\ndescription: Alpha\n---\n# v1\n"},
	}, AccessCompany, nil)
	if err != nil {
		t.Fatalf("publish alpha-skill failed: %v", err)
	}
	if refs := store.ReferencedTeamIDs(); len(refs) != 0 {
		t.Fatalf("expected no team refs for company-wide skill, got %v", refs)
	}

	// Publishing an unrelated team-scoped skill populates ReferencedTeamIDs
	// but does NOT mark alpha-skill as changed for workspaces that only installed alpha-skill.
	installed := map[string]string{"alpha-skill": s1.Version}
	if _, err := store.PublishFor(admin, "beta-skill", []SkillFileInput{
		{Path: "SKILL.md", Content: "---\nname: beta-skill\ndescription: Beta\n---\n# beta\n"},
	}, AccessUsers, nil, []string{"team-alpha"}); err != nil {
		t.Fatalf("publish beta-skill failed: %v", err)
	}
	if refs := store.ReferencedTeamIDs(); len(refs) != 1 || refs[0] != "team-alpha" {
		t.Fatalf("expected ReferencedTeamIDs=[team-alpha], got %v", refs)
	}
	if store.HasSlugChanges(installed) {
		t.Fatalf("expected HasSlugChanges=false when only unrelated beta-skill changed")
	}

	// Updating alpha-skill flips HasSlugChanges to true.
	s1v2, err := store.PublishFor(admin, "alpha-skill", []SkillFileInput{
		{Path: "SKILL.md", Content: "---\nname: alpha-skill\ndescription: Alpha v2\n---\n# v2\n"},
	}, AccessCompany, nil)
	if err != nil {
		t.Fatalf("republish alpha-skill failed: %v", err)
	}
	if !store.HasSlugChanges(installed) {
		t.Fatalf("expected HasSlugChanges=true after alpha-skill updated")
	}
	installed["alpha-skill"] = s1v2.Version
	if store.HasSlugChanges(installed) {
		t.Fatalf("expected HasSlugChanges=false after syncing installed version")
	}

	// Concurrent ListFor and GetFor reads run in parallel under RLock without lock contention.
	var wg sync.WaitGroup
	errCh := make(chan error, 32)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			list, err := store.ListFor(member, "")
			if err != nil || len(list) != 2 {
				errCh <- err
				return
			}
			if _, err := store.GetFor(member, "beta-skill"); err != nil {
				errCh <- err
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent read failed: %v", err)
		}
	}

	// Deleting beta-skill clears ReferencedTeamIDs; deleting alpha-skill marks installed as changed.
	if err := store.DeleteFor(admin, "beta-skill"); err != nil {
		t.Fatalf("delete beta-skill failed: %v", err)
	}
	if refs := store.ReferencedTeamIDs(); len(refs) != 0 {
		t.Fatalf("expected ReferencedTeamIDs empty after deleting team-scoped skill, got %v", refs)
	}
	if err := store.DeleteFor(admin, "alpha-skill"); err != nil {
		t.Fatalf("delete alpha-skill failed: %v", err)
	}
	if !store.HasSlugChanges(installed) {
		t.Fatalf("expected HasSlugChanges=true after installed skill deleted")
	}
}
