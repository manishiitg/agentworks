package server

import (
	"context"
	"net/http"
	"os"
	"strings"
)

type unixSocketRequestContextKey struct{}

// isUnixSocketRequest reports whether r arrived on the server's private 0600
// Unix domain socket listener (--listen-unix / AGENTWORKS_LISTEN_UNIX).
func isUnixSocketRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	v, _ := r.Context().Value(unixSocketRequestContextKey{}).(bool)
	return v
}

// withUnixSocketRequest marks requests served over the private Unix domain
// socket and normalizes RemoteAddr to loopback so handlers expecting host:port
// (rate limiters, loopback checks) behave identically to local loopback calls.
func withUnixSocketRequest(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req := r.WithContext(context.WithValue(r.Context(), unixSocketRequestContextKey{}, true))
		req.RemoteAddr = "127.0.0.1:0"
		next.ServeHTTP(w, req)
	})
}

func resolveListenUnixPath(flagVal string) string {
	if p := strings.TrimSpace(flagVal); p != "" {
		return p
	}
	return strings.TrimSpace(os.Getenv("AGENTWORKS_LISTEN_UNIX"))
}
