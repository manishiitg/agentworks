package server

import (
	"fmt"
	"log"
	"strings"
)

// logOnlineAgent writes one Online Agents decision line (#9057, spec §10):
// [ONLINE_AGENT] event=<event> k=v ... Values are IDs, levels and counts; never
// chat text, secret values or prompts.
func logOnlineAgent(event string, kv ...any) {
	log.Print(onlineAgentLine(event, kv...))
}

func onlineAgentLine(event string, kv ...any) string {
	var b strings.Builder
	b.WriteString("[ONLINE_AGENT] event=")
	b.WriteString(event)
	for i := 0; i+1 < len(kv); i += 2 {
		v := fmt.Sprint(kv[i+1])
		if v == "" || strings.ContainsAny(v, " \t\"=") {
			v = fmt.Sprintf("%q", v)
		}
		fmt.Fprintf(&b, " %v=%s", kv[i], v)
	}
	return b.String()
}
