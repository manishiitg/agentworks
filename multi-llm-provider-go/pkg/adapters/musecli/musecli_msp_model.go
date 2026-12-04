package musecli

import (
	"context"
	"log"
	"strings"
)

// museMSPFingerprint is what decides whether a chat's live serve process can
// be reused. The model is left out: a model change switches the live session
// with session/setModel instead of restarting Muse.
func museMSPFingerprint(argv []string, workdir, mcpConfig string) string {
	kept := make([]string, 0, len(argv)+2)
	for i := 0; i < len(argv); i++ {
		if argv[i] == "--model" {
			i++
			continue
		}
		kept = append(kept, argv[i])
	}
	return strings.Join(append(kept, workdir, mcpConfig), "\x00")
}

// museMSPSwitchModel moves a reused live session to the chat's chosen model.
// Muse applies it from the next model call; on failure the chat keeps the
// session's current model and the mismatch is logged.
func (a *MuseCLIAdapter) museMSPSwitchModel(ctx context.Context, s *museMSPSession, model string) {
	model = strings.TrimSpace(model)
	if model == "" || a.museExecProvider() == "echo" {
		return
	}
	s.mu.Lock()
	current, rpc, sessionID := s.sessionModel, s.rpc, s.sessionID
	s.mu.Unlock()
	if rpc == nil || sessionID == "" || strings.EqualFold(current, model) {
		return
	}
	params := map[string]any{"commandId": museCommandID(), "sessionId": sessionID, "model": map[string]any{"modelId": model}}
	if err := rpc.call(ctx, "session/setModel", params, nil); err != nil {
		log.Printf("[MUSE] event=set_model_failed lane=msp session=%s requested=%s actual=%s reason=live_switch error=%v", sessionID, model, current, err)
		logMuseModelMismatch(a.logger, "msp", sessionID, model, current)
		return
	}
	log.Printf("[MUSE] event=model_switched lane=msp session=%s from=%s to=%s restart=false", sessionID, current, model)
	s.mu.Lock()
	s.sessionModel = model
	s.requestedModel = model
	s.mu.Unlock()
}
