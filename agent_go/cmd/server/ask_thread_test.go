package server

import "testing"

func TestAskThreadScopeAndAdmission(t *testing.T) {
	e := agentMessageEndpoint{ID: "project", UserID: "maker", PublishedAgent: "project:chat:agent", PublishedAsker: "caller", ReplyInbox: "inbox-1", Session: "ask"}
	e.ChatKey = askThreadKey(e)
	if !boundAskThread(e) || !hiddenFromTabStrip(e.ChatKey) || e.ChatKey == e.PublishedAgent {
		t.Fatal("expected hidden side session")
	}
	for _, change := range []func(*agentMessageEndpoint){
		func(d *agentMessageEndpoint) { d.PublishedAsker = "another" },
		func(d *agentMessageEndpoint) { d.ReplyInbox = "inbox-2" },
		func(d *agentMessageEndpoint) { d.PublishedAgent = "project:chat:other" },
		func(d *agentMessageEndpoint) { d.UserID = "other" },
		func(d *agentMessageEndpoint) { d.ID = "elsewhere" },
	} {
		d := e
		change(&d)
		if boundAskThread(d) {
			t.Fatal("thread accepted a substituted participant or inbox")
		}
	}
}

func TestAskThreadLane(t *testing.T) {
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("AGENTWORKS_ASK_THREADS", "1")
	source := agentMessageEndpoint{UserID: "caller", External: true}
	dest := agentMessageEndpoint{Kind: triggerCallerCrew, UserID: "maker", Session: "main", ID: "project", ChatKey: "project:chat:tab"}
	c := agentConversation{ID: "inbox-1", Endpoints: [2]agentMessageEndpoint{source, dest}}
	m := agentMessage{MessageType: "request"}
	if askLaneDestination(c, m).Session != "" || c.Endpoints[1].Session != "main" {
		t.Fatal("first ask waits behind main or mutates routing")
	}
	if askLaneDestination(c, agentMessage{MessageType: "notification"}).Session != "main" {
		t.Fatal("notice moved")
	}
	d := dest
	d.ReplyInbox, d.PublishedAgent, d.PublishedAsker = c.ID, d.ChatKey, source.UserID
	d.ChatKey, d.Session = askThreadKey(d), "side"
	d.AskMainSession = "main"
	c.Endpoints[1] = d
	t.Setenv("AGENTWORKS_ASK_THREADS", "0")
	if askLaneDestination(c, m).Session != "main" || c.Endpoints[1].Session != "side" {
		t.Fatal("rollback lost binding or failed to use Main")
	}
	d.AskMainSession = "main"
	c.Endpoints[1] = dest
	if askLaneDestination(c, m).Session != "main" {
		t.Fatal("flag off changed routing")
	}
}
