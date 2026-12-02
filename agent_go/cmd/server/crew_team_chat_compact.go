package server

import (
	"bytes"
	"encoding/json"
	"net/http"
)

// crewTeamChatCompactWriter trims a Team view for an agent's chat: the screen's writer picker (own_agents) and the
// prompt sent to the writer are dropped, so a chat call costs a few hundred bytes instead of ~15 KB (Ask the team
// returned both on every poll, 2 Dec). The screen keeps calling without it and gets the full view.
type crewTeamChatCompactWriter struct {
	http.ResponseWriter
	buf    bytes.Buffer
	status int
}

func (w *crewTeamChatCompactWriter) WriteHeader(status int) { w.status = status }

func (w *crewTeamChatCompactWriter) Write(b []byte) (int, error) { return w.buf.Write(b) }

func (w *crewTeamChatCompactWriter) flush() {
	out := w.buf.Bytes()
	var view map[string]any
	if w.status < 400 && json.Unmarshal(out, &view) == nil {
		delete(view, "own_agents")
		delete(view, "prompt")
		for _, key := range []string{"ask", "run"} {
			if inner, ok := view[key].(map[string]any); ok {
				delete(inner, "prompt")
			}
		}
		if trimmed, err := json.Marshal(view); err == nil {
			out = append(trimmed, '\n')
		}
	}
	if w.status != 0 {
		w.ResponseWriter.WriteHeader(w.status)
	}
	_, _ = w.ResponseWriter.Write(out)
}
