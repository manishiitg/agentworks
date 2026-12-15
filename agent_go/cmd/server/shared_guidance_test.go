package server

import (
	"context"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
)

func TestSharedGuidanceNextUseAndLastGrant(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AGENTWORKS_INSTALL_RING", "test")
	newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","products":["work"]},{"id":"other","products":["work"]}]}`)
	store, err := companySkillsStore()
	if err != nil {
		t.Fatal(err)
	}
	owner := companyskills.Actor{UserID: "owner"}
	person := &UserClaims{UserID: "other"}
	ctx := context.WithValue(context.Background(), UserContextKey, person)
	setTeam := func(id string, member bool) {
		team := crewTeam{ProjectID: id, OwnerID: "owner", On: true, Folder: crewTeamFolder{ID: "shared", Folders: []string{"team"}}}
		if member {
			team.People = []crewTeamPerson{{UserID: person.UserID}}
		}
		if e := writeCrewTeam(team); e != nil {
			t.Fatal(e)
		}
	}
	setTeam("first", true)
	setTeam("second", true)
	var stream sharedSubscription
	frames := 0
	refresh := func(want int) {
		t.Helper()
		err := stream.update(ctx, person, "", func(frame any) error {
			if len(frame.(map[string]any)) != 3 {
				t.Error("notification contains more than revision and routing")
			}
			frames++
			return nil
		})
		if err != nil || frames != want {
			t.Fatalf("frames=%d want=%d err=%v", frames, want, err)
		}
	}
	refresh(1)
	publish := func(body string) {
		files := []companyskills.SkillFileInput{{Path: "plugin.json", Content: `{"name":"toolkit","description":"Example package"}`}, {Path: "skills/one/SKILL.md", Content: "---\nname: one\ndescription: example\n---\n" + body}, {Path: "skills/one/references/info.md", Content: body}}
		opts := companyskills.PublishOptions{AllowPlugin: true, Access: "users", AllowedTeams: []string{"first", "second"}}
		preview, e := store.PublishWithOptions(owner, "", files, opts)
		if e != nil {
			t.Fatal(e)
		}
		opts.PluginPreview = preview.PluginPreview
		if _, e = store.PublishWithOptions(owner, "", files, opts); e != nil {
			t.Fatal(e)
		}
		select {
		case <-stream.changed:
		default:
			t.Fatal("committed release did not notify connected clients")
		}
	}
	publish("v1")
	refresh(2)
	list, e := serveSharedGuidance(ctx, "", "")
	if e != nil || len(list.Guides) != 1 || list.Guides[0].ID != "toolkit:one" {
		t.Fatalf("overlapping grants: %v %#v", e, list.Guides)
	}
	check := func(body string) {
		t.Helper()
		got, e := serveSharedGuidance(ctx, "toolkit:one", "")
		if e != nil || !strings.HasSuffix(got.Content, body) {
			t.Fatalf("missing current guide %s: %v", body, e)
		}
		ref, e := serveSharedGuidance(ctx, "toolkit:one", "references/info.md")
		if e != nil || ref.Content != body || got.Version != ref.Version {
			t.Fatalf("wrong supporting file %s: %v", body, e)
		}
	}
	check("v1")
	publish("v2")
	refresh(3)
	check("v2")
	setTeam("first", false)
	refresh(3)
	check("v2")
	setTeam("second", false)
	refresh(4)
	if _, err := serveSharedGuidance(ctx, "toolkit:one", ""); err == nil {
		t.Fatal("revocation did not remove indexed content")
	}
	if _, err := store.PublishFor(owner, "example", []companyskills.SkillFileInput{{Path: "SKILL.md", Content: "---\nname: example\ndescription: example\n---\ncompany"}}, "company", nil); err != nil {
		t.Fatal(err)
	}
	if got, e := serveSharedGuidance(ctx, "example", ""); e != nil || !strings.HasSuffix(got.Content, "company") {
		t.Fatal("company skill requires install", e)
	}
}

func TestSharedPickerPreservesPersonalNamesAndHidesOptOut(t *testing.T) {
	out := nativeSkillCatalog{Skills: []nativeSkillChoice{{ID: "project:one", Name: "one"}, {ID: "company:quiet", Name: "quiet"}}}
	mergeSharedChoices(&out, []sharedGuide{{ID: "toolkit:one"}, {ID: "quiet", Hidden: true}}, "codex-cli")
	if len(out.Skills) != 2 || out.Skills[0].ID != "project:one" || out.Skills[1].Name != "toolkit:one" || out.Skills[1].Shortcut != "one" {
		t.Fatal(out.Skills)
	}
}
