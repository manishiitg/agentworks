package server

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
)

// #6205: only the person in the Mac app may bring setup in from another folder. An agent's token is refused: it could
// pull another folder's .env keys into a project whose sandbox can't reach that folder.
func TestOtherFolderOnlyForThePerson(t *testing.T) {
	other := t.TempDir()
	cases := []struct {
		name   string
		claims *UserClaims
		from   string
		want   int
	}{
		{"person in the app", &UserClaims{UserID: "owner"}, other, 200},
		{"agent token", &UserClaims{UserID: "owner", AccessToken: &accesstokens.Token{}}, other, 403},
		{"missing folder", &UserClaims{UserID: "owner"}, other + "/gone", 404},
	}
	for _, c := range cases {
		w := httptest.NewRecorder()
		ok := otherFolderAllowed(w, c.claims, "FOLDER_SETUP", "example", c.from, folderSetupOtherRefusal)
		got := w.Code
		if ok {
			got = 200
		}
		if got != c.want {
			t.Fatalf("%s: status %d, want %d", c.name, got, c.want)
		}
	}
}

// #7241: Claude chats kept in a second Claude folder (a second login's) are read from the folder the person names,
// given as the folder or its projects/; a folder with no Claude chats is refused with a reason.
func TestClaudeChatsFromAnotherClaudeFolder(t *testing.T) {
	second := t.TempDir()
	if err := os.MkdirAll(filepath.Join(second, "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	person := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "owner"})
	for _, c := range []struct {
		dir  string
		want int
	}{{second, 200}, {filepath.Join(second, "projects"), 200}, {t.TempDir(), 404}} {
		w := httptest.NewRecorder()
		r, ok := withClaudeChatsDir(w, httptest.NewRequest("GET", "/", nil).WithContext(person), "example", c.dir)
		got := w.Code
		if ok {
			got = 200
			if dir, _ := r.Context().Value(claudeChatsDirKey{}).(string); dir != second {
				t.Fatalf("%s read from %q, want %q", c.dir, dir, second)
			}
		}
		if got != c.want {
			t.Fatalf("%s: status %d, want %d", c.dir, got, c.want)
		}
	}
}
