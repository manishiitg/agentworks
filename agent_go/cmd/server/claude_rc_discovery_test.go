package server

import (
	"context"
	"encoding/json"
	"testing"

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
