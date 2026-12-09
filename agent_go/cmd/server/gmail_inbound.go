package server

import (
	"context"
	"fmt"
	"log"
	"path/filepath"
	"sync"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/services"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/gmailinbound"
)

func userInboxClient(owner string) (services.GmailInboundClient, string, error) {
	svc := services.GetGmailService()
	if svc == nil {
		return services.GmailInboundClient{}, "", fmt.Errorf("Connect Gmail with read access to use personal Gmail Watchers")
	}
	conn, err := svc.AgentInboxConnection(owner)
	if err != nil {
		return services.GmailInboundClient{}, "", err
	}
	return services.GmailInboundClient{ConnectionID: conn.ID, OwnerID: owner}, conn.Email, nil
}

func (api *StreamingAPI) initGmailInbound(_ *mux.Router) func() {
	if IsLocalMode() {
		return func() {}
	}
	root, err := workflowCLIStateRoot()
	if err != nil {
		log.Printf("[GMAIL_INBOUND] state unavailable")
		return func() {}
	}
	store, err := gmailinbound.Open(filepath.Join(root, "gmail-inbound", "user-agent-email.db"))
	if err != nil {
		log.Printf("[GMAIL_INBOUND] store unavailable: %v", err)
		return func() {}
	}
	service := &gmailinbound.Service{
		Store: store,
		Client: func(ctx context.Context, m gmailinbound.Mailbox) (gmailinbound.Client, error) {
			client, email, err := userInboxClient(m.OwnerID)
			if err == nil && (client.ConnectionID != m.ConnectionID || email != m.Email) {
				err = fmt.Errorf("Gmail Watcher account changed; delivery stopped")
			}
			return client, err
		},
		Inboxes: func(ctx context.Context) ([]gmailinbound.Inbox, error) {
			all, err := store.Inboxes(ctx)
			if err != nil {
				return nil, err
			}
			personal := make([]gmailinbound.Inbox, 0, len(all))
			for _, inbox := range all {
				if inbox.PersonalGmail() {
					personal = append(personal, inbox)
				}
			}
			return personal, nil
		},
		Stored: func(ctx context.Context, i gmailinbound.Inbox) error { return api.wakeAgentInboxWatchers(ctx, i) },
	}
	api.gmailInbound = service
	ctx, cancel := context.WithCancel(context.Background())
	if ignored, countErr := store.NonPersonalInboxCount(ctx); countErr == nil {
		log.Printf("[GMAIL_INBOUND] event=agent_inboxes_ignored count=%d", ignored)
	}
	// Reconcile personal Gmail Watchers at startup; legacy non-personal agent inbox rows are deactivated
	// without deleting stored data. Ongoing Watcher changes reconcile directly via syncPersonalGmailOwner.
	active := map[string]bool{}
	if err := api.syncPersonalGmailWatchers(ctx, active); err != nil {
		log.Printf("[GMAIL_INBOUND] personal watcher reconcile needs attention: %v", err)
	} else if err := store.Reconcile(ctx, active); err != nil {
		log.Printf("[GMAIL_INBOUND] store reconcile needs attention: %v", err)
	}
	service.Start(ctx)
	var once sync.Once
	return func() {
		once.Do(func() { cancel(); service.Wait(); _ = store.Close() })
	}
}
