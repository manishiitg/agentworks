package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

func TestRCParallelTerminalsNeverInheritAnotherChatsAudience(t *testing.T) {
	d := rcCheckout{"/work", "repo", "main"}
	s := rcSession{ID: "cse_a", Checkout: d, Worker: "requires_action"}
	other := s
	other.ID = "cse_b"
	candidate := rcCandidate{Account: "one", Key: "terminal", Checkout: d, PrivateTerminal: true}
	rows := reconcileRCSessions("one", []rcSession{s, s}, []rcCandidate{candidate})
	if len(rows) != 1 || rows[0].Key != "terminal" || rows[0].State != apicontract.SidebarMacStateWaiting {
		t.Fatal(rows)
	}
	rows = reconcileRCSessions("one", []rcSession{s, other}, []rcCandidate{candidate})
	if len(rows) != 2 || rows[0].Key == rows[1].Key || rows[0].Key == "terminal" || rows[1].Key == "terminal" {
		t.Fatal(rows)
	}
	candidate.PrivateTerminal = false
	if reconcileRCSessions("one", []rcSession{s}, []rcCandidate{candidate})[0].Key == "terminal" {
		t.Fatal("matched shared row by checkout")
	}
	candidate.Session = s.ID
	if reconcileRCSessions("one", []rcSession{s}, []rcCandidate{candidate})[0].Key != "terminal" || reconcileRCSessions("two", []rcSession{s}, []rcCandidate{candidate})[0].Key == "terminal" {
		t.Fatal("account/session binding")
	}
}

func TestRCRepeatedCursorDoesNotPublishPartialInventory(t *testing.T) {
	pages := 0
	rows, err := readRCInventory(context.Background(), func(_ context.Context, path string, dest any) error {
		pages++
		if pages > 2 {
			t.Fatal("cursor loop")
		}
		return json.Unmarshal([]byte(`{"data":[{"id":"cse_a"}],"next_cursor":"same"}`), dest)
	})
	if err == nil || rows != nil || pages != 2 {
		t.Fatal("partial inventory")
	}
}

func TestRCInventoryEnrichesRepoFromSessionContext(t *testing.T) {
	rows, err := readRCInventory(context.Background(), func(_ context.Context, _ string, dest any) error {
		return json.Unmarshal([]byte(`{"data":[
			{"id":"cse_web","session_context":{"sources":[{"type":"git_repository","url":"https://github.com/example/app.git","branch":"main"}]}},
			{"id":"cse_out","session_context":{"outcomes":[{"type":"git_repository","git_info":{"repo":"example/other","branches":["dev"]}}]}},
			{"id":"cse_ext","external_metadata":{"dir":"/work","repo":"example/keep","branch":"feat"},"session_context":{"sources":[{"type":"git_repository","url":"https://github.com/example/ignored"}]}}
		]}`), dest)
	})
	if err != nil || len(rows) != 3 {
		t.Fatalf("readRCInventory() = (%d, %v), want 3 rows", len(rows), err)
	}
	if rows[0].Checkout.Repo != "https://github.com/example/app.git" || rows[0].Checkout.Branch != "main" {
		t.Fatalf("web checkout = %+v, want repo+branch from session_context.sources", rows[0].Checkout)
	}
	if rows[1].Checkout.Repo != "example/other" || rows[1].Checkout.Branch != "dev" {
		t.Fatalf("outcome checkout = %+v, want repo+branch from outcomes.git_info", rows[1].Checkout)
	}
	if rows[2].Checkout.Repo != "example/keep" || rows[2].Checkout.Branch != "feat" {
		t.Fatalf("external_metadata overwritten: %+v", rows[2].Checkout)
	}
}

func TestRCInventoryDecodesEnvironmentKindAndOrigin(t *testing.T) {
	rows, err := readRCInventory(context.Background(), func(_ context.Context, _ string, dest any) error {
		return json.Unmarshal([]byte(`{"data":[
			{"id":"cse_cloud_web","environment_kind":"anthropic_cloud","environment_id":"env_01A","config":{"origin":"web_claude_ai"},"tags":["remote-control-auto"]},
			{"id":"cse_cloud_desk","environment_kind":"anthropic_cloud","environment_id":"env_01B","config":{"origin":"desktop_app"}},
			{"id":"cse_cli_nodir","environment_kind":"bridge","environment_id":"","config":{"origin":"claude_code_cli"},"tags":["remote-control-auto"]},
			{"id":"cse_vscode","environment_kind":"bridge","environment_id":"","config":{"origin":"claude_code_vscode"}},
			{"id":"cse_desk_bridge","environment_kind":"bridge","environment_id":"","config":{"origin":"desktop_app"}}
		]}`), dest)
	})
	if err != nil || len(rows) != 5 {
		t.Fatalf("readRCInventory() = (%d, %v), want 5 rows", len(rows), err)
	}
	want := []string{"cloud", "cloud", "terminal", "vscode", "desktop"}
	for i, w := range want {
		if got := rcSessionSurface(rows[i]); got != w {
			t.Fatalf("row[%d] (%s) rcSessionSurface = %q, want %q (env=%q origin=%q)", i, rows[i].ID, got, w, rows[i].EnvironmentKind, rows[i].Config.Origin)
		}
	}
}

// Each Mac re-reads its Claude sessions every few seconds. An unchanged session state was logged again every 10 minutes
// per agent, which made most forwarded rc_status lines (PLAT-746-2041). It now repeats at most hourly; every real
// state change is still logged at once.
func TestRCStatusLogsChangesAndRepeatsSteadyStateHourly(t *testing.T) {
	const key = "rc_status|steady-row"
	logOnChangeLast.Delete(key)
	t.Cleanup(func() { logOnChangeLast.Delete(key) })
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })
	s := rcSession{ID: "cse_steady", Worker: "idle"}
	candidate := rcCandidate{Account: "one", Session: s.ID, Key: "steady-row"}
	lines := func() int { return strings.Count(buf.String(), "event=rc_status session=cse_steady ") }

	reconcileRCSessions("one", []rcSession{s}, []rcCandidate{candidate})
	reconcileRCSessions("one", []rcSession{s}, []rcCandidate{candidate})
	last, _ := logOnChangeLast.Load(key)
	entry := last.(logOnChangeEntry)
	entry.at = time.Now().Add(-15 * time.Minute)
	logOnChangeLast.Store(key, entry)
	reconcileRCSessions("one", []rcSession{s}, []rcCandidate{candidate})
	if got := lines(); got != 1 {
		t.Fatalf("an unchanged state within the hour logged again: %d lines\n%s", got, buf.String())
	}
	s.Worker = "running"
	reconcileRCSessions("one", []rcSession{s}, []rcCandidate{candidate})
	s.Worker = "idle"
	reconcileRCSessions("one", []rcSession{s}, []rcCandidate{candidate})
	if got := lines(); got != 3 {
		t.Fatalf("want a line for each state change, got %d\n%s", got, buf.String())
	}
}
