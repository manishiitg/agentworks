package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

func TestPersonalContinuationMac(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("DEFAULT_USER_ID", "owner")
	ctx := context.Background()
	owner := &UserClaims{UserID: "owner", Username: "owner"}
	list := func() []continuePlace {
		w := httptest.NewRecorder()
		f.api.handleContinueDestinations(w, adminRequest("GET", "/", "", owner, map[string]string{"project": "team"}))
		var out struct {
			Places []continuePlace `json:"places"`
			Access bool            `json:"access_supported"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Access {
			t.Fatalf("list failed: %d %s", w.Code, w.Body.String())
		}
		return out.Places
	}
	save := func(c ...desktopConnection) {
		t.Helper()
		if err := writeDesktopConnections("owner", c); err != nil {
			t.Fatal(err)
		}
	}
	save()
	if rows := list(); len(rows) != 1 || rows[0].Problem != noPersonalServer {
		t.Fatalf("no server: %+v", rows)
	}
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("account") != "actor" {
			http.Error(w, "wrong account", 403)
			return
		}
		switch r.URL.Path {
		case "/api/online-spaces/mine/team":
			if r.URL.Query().Get("via") != "mac" {
				t.Error("not mac source")
			}
			v := mineSpaceView{Account: "actor"}
			if r.Method == "POST" {
				v.Project = "mine"
			}
			json.NewEncoder(w).Encode(v)
		case "/api/online-spaces/mine/team/continue-from-mac":
			if r.Method == "GET" {
				json.NewEncoder(w).Encode(onlineProjectCheck{PrivateProject: r.URL.Query().Get("project")})
				return
			}
			var in continuationInput
			if json.NewDecoder(r.Body).Decode(&in) != nil || in.ProjectID != "mine" || in.MacProject != "team" || in.AccessTicket != "" {
				t.Error("wrong destination")
			}
			json.NewEncoder(w).Encode(continueOnlineReply{ChatID: "side"})
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer remote.Close()
	c := desktopConnection{ID: "first", Name: "Example", Server: remote.URL, Token: "fixture", User: UserInfo{ID: "actor"}}
	save(c)
	rows := list()
	if len(rows) != 1 || rows[0].Problem != "" || rows[0].Name != c.Name || rows[0].Team != "" || rows[0].Space != "mine" || rows[0].Kind != "server" || rows[0].Connection != c.ID {
		t.Fatalf("places %+v", rows)
	}
	planFor := func(pick *continuePick) *continueOnlinePlan {
		p := &continueOnlinePlan{macProject: "team", macName: "Example"}
		f.api.continueOnlineDestination(context.WithValue(ctx, continuePickKey{}, pick), "owner", p)
		return p
	}
	other := c
	other.ID = "second"
	save(c, other)
	rows = list()
	if len(rows) != 2 || rows[0].Name == rows[1].Name {
		t.Fatal("servers not distinguished")
	}
	if planFor(&continuePick{place: continuePlace{Kind: "server", Space: "mine"}}).Problem == "" {
		t.Fatal("guessed server")
	}
	p := planFor(&continuePick{place: rows[1], ref: "pick:private"})
	if p.Problem != "" || p.conn.ID != rows[1].Connection || !p.NewProject || !p.macMine() {
		t.Fatalf("selection failed %s", p.Problem)
	}
	for i := 0; i < 2; i++ {
		data, err := f.api.createContinuationProject(ctx, "owner", p)
		if err != nil || !strings.Contains(data, "mine") {
			t.Fatalf("create/retry %s %v", data, err)
		}
	}
	p.ProjectID = "mine"
	if _, err := p.checkOnlineProject(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	for _, chat := range []string{"", "side"} {
		var reply continueOnlineReply
		if err := f.api.continueOnlineRemote(ctx, "owner", p.conn, p.team, continuationInput{MacProject: "team", ProjectID: "mine", ChatID: chat, Message: "test"}, &reply); err != nil || reply.ChatID != "side" {
			t.Fatalf("private route: %v", err)
		}
	}
	other.User.ID = "different"
	c.User.ID = "different"
	save(c, other)
	if _, err := p.checkOnlineProject(ctx, "owner"); err == nil {
		t.Fatal("accepted changed account")
	}
	if rows = list(); rows[0].Problem == "" || rows[1].Problem == "" {
		t.Fatal("stale server account offered")
	}
	c.User.ID = "actor"
	save(c)
	if err := crewroot.WriteSync("team", crewroot.SyncBinding{Mode: "relay", PairID: "test", Side: "local", Editing: "local", ConnectionID: "gone", PeerProjectID: "peer", PeerServer: remote.URL}); err != nil {
		t.Fatal(err)
	}
	if rows = list(); len(rows) != 1 || rows[0].Problem == "" || rows[0].Space == "mine" {
		t.Fatal("fell back from invalid binding")
	}
}

func TestPersonalContinuationServer(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: crewProfileID, OwnerID: "owner", ProjectID: "mine", Folder: "personal", Private: true, Shared: true, MineFor: "mac:source"}); err != nil {
		t.Fatal(err)
	}
	owner := &UserClaims{UserID: "owner", Username: "owner"}
	for _, tc := range []struct {
		actor, source, project string
		want                   bool
	}{
		{"owner", "source", "mine", true}, {"other", "source", "mine", false}, {"owner", "different", "mine", false}, {"owner", "source", "team", false},
	} {
		w := httptest.NewRecorder()
		f.api.handleContinueFromMacCheck(w, adminRequest("GET", "/?account=owner&project="+tc.project, "", &UserClaims{UserID: tc.actor, Username: tc.actor}, map[string]string{"source": tc.source}))
		if (w.Code == 200) != tc.want || tc.want && !strings.Contains(w.Body.String(), `"private_project":"mine"`) {
			t.Fatalf("check %+v: %d %s", tc, w.Code, w.Body.String())
		}
	}
	for _, in := range []continuationInput{
		{ProjectID: "mine", MacProject: "different"}, {ProjectID: "team", MacProject: "source"}, {ProjectID: "mine", MacProject: "source", AccessTicket: "unexpected"}, {ProjectID: "mine", MacProject: "source", ChatID: "missing"},
	} {
		in.Message = "test"
		b, _ := json.Marshal(in)
		w := httptest.NewRecorder()
		f.api.handleContinueFromMac(w, adminRequest("POST", "/?account=owner", string(b), owner, map[string]string{"source": "source"}))
		if w.Code != 409 {
			t.Fatalf("expected refusal, got %d", w.Code)
		}
	}
	w := httptest.NewRecorder()
	f.api.handleMineSpace(w, adminRequest("POST", "/?via=mac&account=other", "{}", owner, map[string]string{"project": "source"}))
	if w.Code != 403 {
		t.Fatal("wrong account could create")
	}
}
