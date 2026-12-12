package server

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/services"

	"github.com/gorilla/mux"
)

// Gmail is an outbound-only channel. Mail is always sent from a connected
// Google account to the address the caller names; there are no company-wide
// on/off, default-recipient or blocked-recipient settings (owner, 12 Dec, #7390).

// GmailTestResponse is the result of "Send me a test email".
type GmailTestResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

// GmailFeedbackRoutes wires up the Gmail status API. Tests go through one
// account (/connections/{id}/test).
func GmailFeedbackRoutes(router *mux.Router, api *StreamingAPI) {
	r := router.PathPrefix("/human-feedback/gmail").Subrouter()
	r.HandleFunc("/status", getGmailStatusHandler(api)).Methods("GET")
	r.HandleFunc("/service-catalog", getGoogleServiceCatalogHandler(api)).Methods("GET")
}

// getGoogleServiceCatalogHandler lists the additional Google Workspace
// services (beyond Gmail) a connection may request, so the UI's checkbox list
// stays in sync with the backend's scope catalog rather than hardcoding a
// second copy of it.
func getGoogleServiceCatalogHandler(api *StreamingAPI) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(services.GoogleServiceCatalog())
	}
}

// ensureGmailService returns the global Gmail service, initializing it lazily.
func ensureGmailService() (*services.GmailService, error) {
	if svc := services.GetGmailService(); svc != nil {
		return svc, nil
	}
	return services.InitGmailService()
}

// getGmailStatusHandler returns just the auto-detected auth state — useful for
// the UI to poll/refresh the connection badge without re-fetching config.
func getGmailStatusHandler(api *StreamingAPI) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		svc, err := ensureGmailService()
		if err != nil {
			http.Error(w, fmt.Sprintf("failed to initialize Gmail service: %v", err), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(svc.EffectiveAuthStatus(r.Context()))
	}
}

func writeGmailTest(w http.ResponseWriter, success bool, message string) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(GmailTestResponse{Success: success, Message: message})
}
