package server

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspaceref"
)

// Catch up buttons (owner, 12 Dec, #7405): a person's own extra Catch up buttons. Each is a name and the prompt their
// agent follows ("what exactly should I get"), for one of the two kinds of Catch up: for me (what needs me, across my
// Teams) or others (what a person or Teams did). They are the person's, in every Team, changed from the Catch up
// window or by their agent with team_sync action=catch_up_buttons.

type catchUpButton struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"` // "me" or "others"
	Name   string `json:"name"`
	Prompt string `json:"prompt"`
}

const (
	catchUpButtonsMax      = 12
	catchUpButtonNameMax   = 40
	catchUpButtonPromptMax = 600
)

var (
	catchUpButtonsMu        sync.Mutex
	errCatchUpButtonInvalid = errors.New("give a kind (me or others), a name of up to 40 characters and a prompt of up to 600")
	errCatchUpButtonMissing = errors.New("no Catch up button with that id; list them first")
	errCatchUpButtonsFull   = errors.New("you have 12 Catch up buttons; remove one first")
)

func catchUpButtonsPath(user string) string {
	return filepath.ToSlash(filepath.Join(workspaceref.PhysicalPath(user, "preferences"), "catch_up_buttons.json"))
}

func loadCatchUpButtons(ctx context.Context, user string) []catchUpButton {
	out := []catchUpButton{}
	if user == "" {
		return out
	}
	raw, exists, err := readFileFromWorkspace(ctx, catchUpButtonsPath(user))
	if err != nil || !exists || json.Unmarshal([]byte(raw), &out) != nil {
		return []catchUpButton{}
	}
	return out
}

type catchUpButtonChange struct {
	Op     string `json:"op"` // add, change, remove
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Prompt string `json:"prompt"`
}

func (c catchUpButtonChange) button() (catchUpButton, bool) {
	b := catchUpButton{ID: c.ID, Kind: strings.TrimSpace(c.Kind), Name: strings.TrimSpace(c.Name), Prompt: strings.TrimSpace(c.Prompt)}
	ok := (b.Kind == "me" || b.Kind == "others") && b.Name != "" && b.Prompt != "" &&
		utf8.RuneCountInString(b.Name) <= catchUpButtonNameMax && utf8.RuneCountInString(b.Prompt) <= catchUpButtonPromptMax
	return b, ok
}

// changeCatchUpButtons adds, changes or removes one of the person's buttons and returns the saved list.
func changeCatchUpButtons(ctx context.Context, user string, c catchUpButtonChange) ([]catchUpButton, error) {
	catchUpButtonsMu.Lock()
	defer catchUpButtonsMu.Unlock()
	list := loadCatchUpButtons(ctx, user)
	at := -1
	for i, b := range list {
		if b.ID == c.ID {
			at = i
		}
	}
	var err error
	switch c.Op {
	case "add":
		b, ok := c.button()
		switch {
		case !ok:
			err = errCatchUpButtonInvalid
		case len(list) >= catchUpButtonsMax:
			err = errCatchUpButtonsFull
		default:
			b.ID = "cub-" + uuid.NewString()[:8]
			list = append(list, b)
			c.ID = b.ID
		}
	case "change":
		b, ok := c.button()
		switch {
		case at < 0:
			err = errCatchUpButtonMissing
		case !ok:
			err = errCatchUpButtonInvalid
		default:
			list[at] = b
		}
	case "remove":
		if at < 0 {
			err = errCatchUpButtonMissing
		} else {
			list = append(list[:at], list[at+1:]...)
		}
	default:
		err = errors.New("op must be add, change or remove")
	}
	if err != nil {
		log.Printf("[TEAM_CATCH_UP] event=button_refused user=%s op=%q id=%s reason=%q", logUsernameForUserID(user), c.Op, c.ID, err.Error())
		return list, err
	}
	raw, _ := json.Marshal(list)
	if err := writeRawFileToWorkspace(ctx, catchUpButtonsPath(user), string(raw)); err != nil {
		return list, err
	}
	log.Printf("[TEAM_CATCH_UP] event=button_saved user=%s op=%s id=%s kind=%s count=%d", logUsernameForUserID(user), c.Op, c.ID, strings.TrimSpace(c.Kind), len(list))
	return list, nil
}

// handleCatchUpButtons is GET/POST /api/catch-up-buttons: the signed-in person's own buttons; POST takes a change.
func (api *StreamingAPI) handleCatchUpButtons(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || claims.UserID == "" {
		http.Error(w, "sign in first", http.StatusUnauthorized)
		return
	}
	list := loadCatchUpButtons(r.Context(), claims.UserID)
	if r.Method == http.MethodPost {
		var c catchUpButtonChange
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&c) != nil {
			http.Error(w, errCatchUpButtonInvalid.Error(), http.StatusBadRequest)
			return
		}
		var err error
		if list, err = changeCatchUpButtons(r.Context(), claims.UserID, c); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"buttons": list})
}

// catchUpButtonsTool is team_sync action=catch_up_buttons for the caller's own buttons: list (no button_op) or a change.
func catchUpButtonsTool(ctx context.Context, user string, args map[string]any) (string, error) {
	list := loadCatchUpButtons(ctx, user)
	if op := externalArg(args, "button_op"); op != "" && op != "list" {
		var err error
		if list, err = changeCatchUpButtons(ctx, user, catchUpButtonChange{Op: op, ID: externalArg(args, "button_id"), Kind: externalArg(args, "button_kind"), Name: externalArg(args, "name"), Prompt: externalArg(args, "prompt")}); err != nil {
			return "", err
		}
	}
	raw, _ := json.Marshal(map[string]any{"buttons": list, "note": "These show as extra buttons in the person's Catch up window (kind me: For me; others: What others did)."})
	return string(raw), nil
}
