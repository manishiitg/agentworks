package server

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
)

func TestConfirmedCatalogRead(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	const chat = "confirmed-guide"
	const root = externalCommandCrewRoot
	const guide = "---\nname: sample-guide\ndescription: example\n---\nPrivate text"
	var marker, doc string
	var edited bool
	_, _ = newExternalCrewCommandFixture(t, func(r *gin.Engine) {
		r.POST("/api/skills/workspace/list", func(c *gin.Context) {
			c.JSON(200, gin.H{"documents": []any{gin.H{"folder_name": "sample-guide", "file_path": "skills/sample-guide/SKILL.md", "document": doc, "brain_source": marker, "brain_edited": edited}}})
		})
		r.POST("/api/skills/workspace/files", func(c *gin.Context) { c.JSON(200, gin.H{"files": []any{}}) })
	})
	store, err := companySkillsStore()
	if err != nil {
		t.Fatal(err)
	}
	summary, err := store.PublishFor(companyskills.Actor{UserID: "owner"}, "sample-guide", []companyskills.SkillFileInput{{Path: "SKILL.md", Content: guide}}, "company", nil)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(companySkillRecord{Slug: "sample-guide", Version: summary.Version})
	marker = string(data)
	markOwnChatTurn(chat, "owner", root, true)
	defer markOwnChatTurn(chat, "owner", root, false)
	read := installedSkillResolver(root, chat, "owner")
	check := func(want int) {
		t.Helper()
		got := confirmedCatalogReads("owner", root, chat, false)
		if got == nil || len(got) != want || want > 0 && got[0] != (catalogPluginRef{"company:sample-guide", summary.Version}) {
			t.Fatalf("unexpected evidence %v", got)
		}
	}
	check(0)
	doc = guide + " changed"
	if _, err = read("sample-guide", "SKILL.md"); err != nil {
		t.Fatal(err)
	}
	check(0)
	doc = guide
	edited = true
	if _, err = read("sample-guide", ""); err != nil {
		t.Fatal(err)
	}
	check(0)
	edited = false
	for i := 0; i < 2; i++ {
		if _, err = read("sample-guide", ""); err != nil {
			t.Fatal(err)
		}
	}
	check(1)
	path, _, _ := catalogReadPath("owner", chat)
	raw, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(raw), "Private text") || strings.Contains(string(raw), root) {
		t.Fatal("non-portable data persisted")
	}
	for _, refs := range [][]catalogPluginRef{confirmedCatalogReads("other", root, chat, false), confirmedCatalogReads("owner", "another", chat, false), confirmedCatalogReads("owner", root, chat, true)} {
		if refs == nil || len(refs) > 0 {
			t.Fatal("unexpected disclosure or discovery")
		}
	}
	if err := deleteCatalogReads("owner", chat); err != nil {
		t.Fatal(err)
	}
	check(0)
}
