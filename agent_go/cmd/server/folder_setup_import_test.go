package server

import (
	"net/http/httptest"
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
