package server

import "testing"

// #5544 (owner, 3 Dec, reversing #2980's name-only filter): default and imported/auto-named project tabs stay
// discoverable in the agent directory so # tagging and cross-project messaging reach them, while internal/function
// tabs stay excluded and live presence still requires an authenticated owner view.
func TestHostedDirectoryListsProjectTabsAndTracksOwnerView(t *testing.T) {
	tab := crewOwnerChat{OwnerID: "owner", Record: ProductConversationRecord{SessionID: "view-test", Title: "Claude Code (example)", ConversationKey: "project:chat:view-test", ProfileID: "work", IsDefaultAgent: true}}
	if !hostedDirectoryTab(tab) {
		t.Fatal("default project tab hidden from directory")
	}
	tab.Record.IsDefaultAgent = false
	tab.Identity.Name = "Imported prompt title"
	tab.Identity.GeneratedName = true
	if !hostedDirectoryTab(tab) {
		t.Fatal("imported/generated-name tab hidden from directory")
	}
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	fnTab := tab
	fnTab.Record.ConversationKey = "project:chat:fn.review"
	if hostedDirectoryTab(fnTab) {
		t.Fatal("function tab listed in directory")
	}
	binding := hostedBindingForRecord(tab.Record)
	if hostedChatViewed("owner", binding) {
		t.Fatal("unviewed tab reported owner view")
	}
	other := observeHostedChatView("teammate", binding)
	defer other()
	if hostedChatViewed("owner", binding) {
		t.Fatal("teammate invented owner's presence")
	}
	closeFirst := observeHostedChatView("owner", binding)
	closeSecond := observeHostedChatView("owner", binding)
	if !hostedChatViewed("owner", binding) {
		t.Fatal("open owner chat absent")
	}
	closeFirst()
	closeFirst()
	if !hostedChatViewed("owner", binding) {
		t.Fatal("one closed stream removed another live view")
	}
	closeSecond()
	if hostedChatViewed("owner", binding) {
		t.Fatal("closed owner view left presence active")
	}
}
