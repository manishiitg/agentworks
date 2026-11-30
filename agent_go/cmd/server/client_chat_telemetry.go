package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	maxClientChatTelemetryBody   = 64 << 10
	maxClientChatTelemetryEvents = 100
)

type clientChatTelemetryBatch struct {
	PageID string                     `json:"page_id"`
	Events []clientChatTelemetryEvent `json:"events"`
}

type clientChatTelemetryEvent struct {
	Sequence         int64   `json:"sequence"`
	Phase            string  `json:"phase"`
	SessionID        string  `json:"session_id"`
	EventID          string  `json:"event_id,omitempty"`
	EventType        string  `json:"event_type,omitempty"`
	Transport        string  `json:"transport,omitempty"`
	TabID            string  `json:"tab_id,omitempty"`
	TargetTabID      string  `json:"target_tab_id,omitempty"`
	ClientTime       string  `json:"client_time"`
	PerformanceMS    float64 `json:"performance_ms"`
	ServerEventTime  string  `json:"server_event_time,omitempty"`
	SubmissionID     string  `json:"submission_id,omitempty"`
	ElapsedMS        float64 `json:"elapsed_ms,omitempty"`
	DeliveryStatus   string  `json:"delivery_status,omitempty"`
	Provider         string  `json:"provider,omitempty"`
	DeliverySource   string  `json:"delivery_source,omitempty"`
	ServerReceivedAt string  `json:"server_received_at,omitempty"`
	CLIAcceptedAt    string  `json:"cli_accepted_at,omitempty"`
	ServerToCLIMs    float64 `json:"server_to_cli_ms,omitempty"`
}

var allowedClientChatTelemetryPhases = map[string]bool{
	"send_decision":    true, // where a send went (server, blocked), logged before any await
	"send_staged":      true, // the visible row was staged and the send entered the submission lane
	"receipt_shown":    true, // the browser rendered a delivery receipt (e.g. Not delivered) for a message
	"submitted":        true,
	"api_acknowledged": true,
	"api_failed":       true,
	"sse_received":     true,
	"poll_received":    true,
	"catchup_received": true,
	"processed":        true,
	"painted":          true,
	"tab_reorder":      true,
	"tab_mark":         true, // a chat tab's working mark turned on, or is still on after a minute, and the signal behind it
	"view_switch":      true, // the click on the chat/terminal switch to the first paint of the new view
	"terminal_ready":   true, // one of the terminal view's own loads (metadata, history)
}

const clientChatTimelineSlowMS = 2000

// shouldLogClientChatTimelineEvent keeps server logs quiet on routine happy-path
// per-event client beacons (sse_received, poll_received, painted, etc.) while
// logging every failure, blocked send, delivery receipt, stuck tab mark, tab
// reorder, and slow (>2s) delivery (#5024, #5046).
func shouldLogClientChatTimelineEvent(event clientChatTelemetryEvent) bool {
	switch event.Phase {
	case "api_failed", "receipt_shown", "tab_mark", "tab_reorder":
		return true
	case "send_decision":
		if strings.EqualFold(strings.TrimSpace(event.Transport), "blocked") {
			return true
		}
	}
	status := strings.ToLower(strings.TrimSpace(event.DeliveryStatus))
	if status != "" && status != "ok" && status != "sent" && status != "delivered" && status != "accepted" && status != "drop" {
		return true
	}
	if event.ElapsedMS >= clientChatTimelineSlowMS || event.ServerToCLIMs >= clientChatTimelineSlowMS {
		return true
	}
	return false
}

func boundedTelemetryField(value string, max int) string {
	value = strings.TrimSpace(value)
	if len(value) > max {
		return value[:max]
	}
	return value
}

// handleClientChatTelemetry closes the browser-observability gap in chat
// delivery. The payload is deliberately a fixed, content-free schema: message
// text, tool arguments, and arbitrary metadata are never accepted or logged.
func (api *StreamingAPI) handleClientChatTelemetry(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxClientChatTelemetryBody))
	if err != nil {
		http.Error(w, "telemetry payload too large", http.StatusRequestEntityTooLarge)
		return
	}
	var batch clientChatTelemetryBatch
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&batch); err != nil {
		http.Error(w, "invalid telemetry payload", http.StatusBadRequest)
		return
	}
	if len(batch.Events) == 0 || len(batch.Events) > maxClientChatTelemetryEvents {
		http.Error(w, "invalid telemetry event count", http.StatusBadRequest)
		return
	}

	pageID := boundedTelemetryField(batch.PageID, 80)
	serverTime := time.Now().UTC().Format(time.RFC3339Nano)
	for _, event := range batch.Events {
		if !allowedClientChatTelemetryPhases[event.Phase] {
			http.Error(w, "invalid telemetry phase", http.StatusBadRequest)
			return
		}
		if !shouldLogClientChatTimelineEvent(event) {
			continue
		}
		entry := map[string]interface{}{
			"server_time":        serverTime,
			"page_id":            pageID,
			"sequence":           event.Sequence,
			"phase":              event.Phase,
			"session_id":         boundedTelemetryField(event.SessionID, 160),
			"event_id":           boundedTelemetryField(event.EventID, 200),
			"event_type":         boundedTelemetryField(event.EventType, 80),
			"transport":          boundedTelemetryField(event.Transport, 32),
			"tab_id":             boundedTelemetryField(event.TabID, 160),
			"target_tab_id":      boundedTelemetryField(event.TargetTabID, 160),
			"client_time":        boundedTelemetryField(event.ClientTime, 40),
			"performance_ms":     event.PerformanceMS,
			"server_event_time":  boundedTelemetryField(event.ServerEventTime, 40),
			"submission_id":      boundedTelemetryField(event.SubmissionID, 256),
			"elapsed_ms":         event.ElapsedMS,
			"delivery_status":    boundedTelemetryField(event.DeliveryStatus, 48),
			"provider":           boundedTelemetryField(event.Provider, 80),
			"delivery_source":    boundedTelemetryField(event.DeliverySource, 400),
			"server_received_at": boundedTelemetryField(event.ServerReceivedAt, 40),
			"cli_accepted_at":    boundedTelemetryField(event.CLIAcceptedAt, 40),
			"server_to_cli_ms":   event.ServerToCLIMs,
		}
		encoded, _ := json.Marshal(entry)
		logfWithContext(api.httpRequestLogContext(r), "[CLIENT_CHAT_TIMELINE] %s", encoded)
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_, _ = fmt.Fprint(w, `{"accepted":true}`)
}
