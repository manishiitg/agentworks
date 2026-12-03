package server

import (
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

// UnifiedWebhookRoutes gives every webhook one address, /api/hooks/<id> (PLAT-871).
// A delivery checks Watchers first, then project chat webhooks (#5562), then
// workflow webhooks. The older /api/hooks/workflow/<id> address stays registered
// with the workflow receiver.
func UnifiedWebhookRoutes(router *mux.Router, workflows *SchedulerService, products *ProjectActionDispatcher) {
	receiver := webhookReceiver{find: findScheduleByIDAny, start: workflows.triggerSavedSchedule, existing: workflows.existingWebhookRun}
	router.HandleFunc("/hooks/{id}", func(w http.ResponseWriter, r *http.Request) {
		if id := strings.TrimSpace(mux.Vars(r)["id"]); products != nil && uuid.Validate(id) == nil {
			w.Header().Set("Cache-Control", "no-store")
			if products.conditionService().receiveWebhookWake(w, r, id) {
				return
			}
			if match, err := products.findProductWebhook(r.Context(), id); err == nil && match != nil {
				products.receiveProductWebhook(w, r)
				return
			}
		}
		receiver.receive(w, r)
	}).Methods("POST")
	router.HandleFunc("/hooks/{id}/runs/{run}", workflows.pollWebhookRun).Methods("GET")
	router.HandleFunc("/hooks/{id}/runs/{run}/artifact", workflows.downloadWebhookArtifact).Methods("GET", "HEAD")
}
