package acpcli

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"sync"
	"testing"
)

// Verifies LaunchSpec.AdditionalDirectories is sent on session/new when the
// agent advertises sessionCapabilities.additionalDirectories, LaunchSpec.DefaultMode
// switches the session mode after handshake, and planTurn restores back to that
// DefaultMode rather than "default".
func TestACPDefaultModeAndAdditionalDirectories(t *testing.T) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	defer c2sR.Close()
	defer c2sW.Close()
	defer s2cR.Close()
	defer s2cW.Close()

	var (
		mu             sync.Mutex
		gotAddDirs     []string
		modeSelections []string
	)
	go func() {
		dec := json.NewDecoder(c2sR)
		enc := json.NewEncoder(s2cW)
		for {
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if err := dec.Decode(&req); err != nil {
				return
			}
			switch req.Method {
			case "initialize":
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"protocolVersion": 1,
						"agentCapabilities": map[string]any{
							"loadSession": true,
							"sessionCapabilities": map[string]any{
								"additionalDirectories": map[string]any{},
							},
						},
						"agentInfo": map[string]any{"version": "1.5.30"},
					},
				})
			case "session/new":
				var p struct {
					AdditionalDirectories []string `json:"additionalDirectories"`
				}
				_ = json.Unmarshal(req.Params, &p)
				mu.Lock()
				gotAddDirs = append([]string(nil), p.AdditionalDirectories...)
				mu.Unlock()
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"sessionId": "native-1530",
						"modes": map[string]any{
							"currentModeId": "default",
							"availableModes": []map[string]any{
								{"id": "default"},
								{"id": "accept-edits"},
								{"id": "auto"},
								{"id": "plan"},
							},
						},
					},
				})
			case "session/set_mode":
				var p struct {
					ModeID string `json:"modeId"`
				}
				_ = json.Unmarshal(req.Params, &p)
				mu.Lock()
				modeSelections = append(modeSelections, p.ModeID)
				mu.Unlock()
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
			default:
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
			}
		}
	}()

	rpc := newConn("default-mode-chat", "agy", c2sW)
	close(rpc.exited)
	go rpc.read(s2cR)

	s := &session{
		agent:          Agent{ID: "agy", Label: "Antigravity"},
		rpc:            rpc,
		workdir:        "/tmp/ws",
		fullTools:      true,
		additionalDirs: []string{"/tmp/granted-a", "/tmp/granted-b"},
	}
	go s.pump()
	t.Cleanup(func() { rpc.finish(nil) })

	ctx := context.Background()
	if err := s.handshake(ctx, "", nil, ""); err != nil {
		t.Fatalf("handshake: %v", err)
	}
	if err := s.setDefaultMode(ctx, "accept-edits"); err != nil {
		t.Fatalf("setDefaultMode: %v", err)
	}
	restore, err := s.planTurn(ctx)
	if err != nil {
		t.Fatalf("planTurn: %v", err)
	}
	restore()

	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(gotAddDirs, []string{"/tmp/granted-a", "/tmp/granted-b"}) {
		t.Fatalf("session/new additionalDirectories = %v, want [/tmp/granted-a /tmp/granted-b]", gotAddDirs)
	}
	if !slices.Equal(modeSelections, []string{"accept-edits", "plan", "accept-edits"}) {
		t.Fatalf("session/set_mode sequence = %v, want [accept-edits plan accept-edits]", modeSelections)
	}
}
