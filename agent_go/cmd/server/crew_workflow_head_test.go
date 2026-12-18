package server

import (
	"strings"
	"testing"
)

// #8041: an agent's workflow save needs what names it in the Apps list and on its page, like a page (#8967).
func TestAgentWorkflowSaveNeedsDescriptionAndIcon(t *testing.T) {
	if err := workflowHeadComplete("Finds new leads.", "🧲"); err != nil {
		t.Fatalf("complete head refused: %v", err)
	}
	err := workflowHeadComplete(" ", "")
	if err == nil || !strings.Contains(err.Error(), "description") || !strings.Contains(err.Error(), "icon") {
		t.Fatalf("want both missing named, got %v", err)
	}
}
