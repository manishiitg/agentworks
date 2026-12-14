package server

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestMineSpaceIsPersonalAndUnique(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	r := defaultProjectOwners()
	rec := projectOwnerRecord{Product: crewProfileID, Folder: "sample", OwnerID: "owner", ProjectID: "private", Private: true, Shared: true, MineFor: "mac"}
	if err := r.Register(rec); err != nil {
		t.Fatal(err)
	}
	call := func(user, method string) mineSpaceView {
		w := httptest.NewRecorder()
		f.api.handleMineSpace(w, adminRequest(method, "/", "{}", &UserClaims{UserID: user, Username: user}, map[string]string{"project": "mac"}))
		var got mineSpaceView
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("space: %d %s", w.Code, w.Body.String())
		}
		return got
	}
	if got := call("other", "GET"); got.Project != "" {
		t.Fatal("another person can discover Mine")
	}
	if got := call("owner", "POST"); got.Created || got.Project != "private" {
		t.Fatal("did not reuse the original space")
	}
	if err := r.SetPrivate(crewProfileID, "sample", false); err == nil {
		t.Fatal("opened Mine")
	}
	if _, err := r.AddUser(crewProfileID, "sample", "other"); err == nil {
		t.Fatal("added user to Mine")
	}
	if _, err := r.AddCoOwner(crewProfileID, "sample", "other"); err == nil {
		t.Fatal("added co-owner to Mine")
	}
	rec.Folder, rec.ProjectID = "sample2", "private2"
	if err := r.Register(rec); err == nil {
		t.Fatal("duplicate Mine for same owner and source")
	}
	rec.OwnerID = "other"
	if err := r.Register(rec); err != nil {
		t.Fatal(err)
	}
	if got := call("other", "GET"); got.Project != "private2" {
		t.Fatal("wrong space for second person")
	}
}
