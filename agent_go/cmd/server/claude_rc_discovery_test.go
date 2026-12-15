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
