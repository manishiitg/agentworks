package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
)

// A guide that points to an unpackaged reference cannot teach either Builder
// transport. The same source package must survive native and MCP delivery.
func TestSharedPanelReferencesReachBothTransports(t *testing.T) {
	for _, name := range skills.WorkspacePanelNames() {
		native := skills.BuiltinDefinition(name)
		references := map[string]string{}
		for _, file := range native.SupportingFiles {
			references[file.RelPath] = string(file.Content)
		}
		// "`panel-access` → `references/sharing/SKILL.md`" points into another
		// panel's package, so it must exist there instead.
		for _, match := range regexp.MustCompile("(?:`(panel-[a-z-]+)` → )?(?:\\]\\(|`)(references/[^)`]+)(?:\\)|`)").FindAllStringSubmatch(native.Content, -1) {
			owner, have := name, references[match[2]] != ""
			if match[1] != "" && match[1] != name {
				owner, have = match[1], false
				for _, file := range skills.BuiltinDefinition(match[1]).SupportingFiles {
					have = have || (file.RelPath == match[2] && len(file.Content) > 0)
				}
			}
			if !have {
				t.Fatalf("%s points to missing %s/%s", name, owner, match[2])
			}
		}
		topic := externalGuidanceTopicByName(name)
		if topic == nil {
			continue
		}
		delivered, err := externalGuidanceSkillFiles(nil, *topic)
		if err != nil {
			t.Fatal(err)
		}
		files := map[string]string{}
		for _, raw := range delivered {
			file := raw.(map[string]any)
			files[file["path"].(string)] = file["content"].(string)
		}
		for path, content := range references {
			if files[path] != builderProductSelection(nil).Text(content) {
				t.Fatalf("%s/%s differs between transports", name, path)
			}
		}
	}
}

// The transport must refuse before touching the personal phone. A nil manager
// gives an authorized Builder a distinct unavailable response without pairing
// or disconnecting a real device in a test.
func TestSharedWhatsAppControlsRequireCurrentBuilder(t *testing.T) {
	for _, product := range []string{"agentworks", "work"} {
		t.Run(product, func(t *testing.T) {
			var f *externalToolsFixture
			root := "Workflow/invoices"
			if product == "work" {
				f, _ = newExternalCrewCommandFixture(t)
				root = externalCommandCrewRoot
			} else {
				f = newExternalToolsFixture(t)
			}
			withMemoryUserDirectory(t, `{"users":[{"id":"owner","role":"member","products":["agentworks","work"]},{"id":"reader","role":"member","products":["agentworks","work"]},{"id":"foreign","role":"member","products":["agentworks","work"]}]}`)
			for _, action := range []string{"whatsapp_status", "whatsapp_routing", "whatsapp_unpair"} {
				for _, user := range []string{"owner", "reader", "foreign"} {
					req := httptest.NewRequest(http.MethodPost, "/api/external/call", nil)
					req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: user, Username: user}))
					out := httptest.NewRecorder()
					f.api.externalMessagingCall(out, req, map[string]any{"action": action}, externalMessagingTarget{kind: product, path: root})
					want := http.StatusForbidden
					if user == "owner" {
						want = http.StatusServiceUnavailable
					}
					if out.Code != want {
						t.Fatalf("%s %s: status=%d, want %d: %s", user, action, out.Code, want, out.Body.String())
					}
				}
			}
		})
	}
}
