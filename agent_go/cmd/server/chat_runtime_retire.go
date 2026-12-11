package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/security"
	"github.com/manishiitg/coding-agent-loop/workspace/slots"
)

// A deleted chat's private CLI runtime folders (<state>/cli-runtimes/v1/<digest>) go with it (GitHub #7108): they
// hold its native CLI session, caches and settings, which nothing can use once the chat is gone. The folder is
// renamed to .deleted-<digest>-<time> at once, so it is out of the way, and then removed right away, on servers too
// (owner, 11 Dec). A slot's folder holds files its CLI wrote, which the server account cannot delete, so that slot
// removes it first, through slotctl and its Landlock launcher; then the server removes what is its own. Whatever is
// still left stays under its .deleted- name for the nightly disk job, where a host runs one.

var chatRuntimeDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

const deletedChatRuntimePrefix = ".deleted-"

// chatRuntimeDirsForConversation names the runtime folders a saved chat's coding agents ran in, read from the
// transcript before it is removed. A runtime handed over from another chat (NativeHandoff) is that chat's too, so
// it is left for the nightly idle sweep.
func chatRuntimeDirsForConversation(conversationPath string) []string {
	data, err := readConversationFileHeaderDirect(conversationPath)
	if err != nil {
		return nil
	}
	var record struct {
		Runtime *ChatHistoryAgentRuntime `json:"runtime"`
	}
	if json.Unmarshal(data, &record) != nil || record.Runtime == nil {
		return nil
	}
	seen := map[string]bool{}
	dirs := []string{}
	var collect func(runtime *ChatHistoryAgentRuntime)
	collect = func(runtime *ChatHistoryAgentRuntime) {
		if runtime == nil || runtime.NativeHandoff {
			return
		}
		candidates := []string{runtime.ProjectDirID}
		if handle := runtime.AgentSessionHandle; handle != nil {
			candidates = append(candidates, handle.Provider.WorkingDir, handle.Provider.ProjectDirID)
		}
		for _, dir := range candidates {
			dir = strings.TrimSpace(dir)
			if dir != "" && filepath.IsAbs(dir) && !seen[filepath.Clean(dir)] {
				seen[filepath.Clean(dir)] = true
				dirs = append(dirs, filepath.Clean(dir))
			}
		}
		for _, other := range runtime.OtherAgentSessions {
			collect(other)
		}
	}
	collect(record.Runtime)
	return dirs
}

// chatRuntimeStateKind reports where a runtime folder lives: "app" (the server's own state root) or "slot" (a slot
// account's state folder, with that slot's name), or "" when it is not a chat runtime folder this server made.
func chatRuntimeStateKind(dir string) (kind, slot string) {
	if !chatRuntimeDigest.MatchString(filepath.Base(dir)) {
		return "", ""
	}
	v1 := filepath.Dir(dir)
	if filepath.Base(v1) != "v1" || filepath.Base(filepath.Dir(v1)) != "cli-runtimes" {
		return "", ""
	}
	state := filepath.Dir(filepath.Dir(v1))
	if root, err := workflowCLIStateRoot(); err == nil && sameResolvedPath(root, state) {
		return "app", ""
	}
	if cfg, err := slots.LoadExecConfig(slots.ConfigPath()); err == nil && cfg.SlotStateRoot != "" {
		if slot := slots.SlotOfDir(cfg.SlotStateRoot, state); slot != "" && sameResolvedPath(filepath.Join(cfg.SlotStateRoot, slot), state) {
			return "slot", slot
		}
	}
	return "", ""
}

// removeChatRuntimeAsSlot removes a deleted chat's runtime folder as the slot that owns it; a variable so tests run
// without slot accounts.
var removeChatRuntimeAsSlot = security.RemoveSlotChatRuntime

// removeRetiredChatRuntime removes a renamed runtime folder: a slot's folder as that slot first (its CLI's files),
// then as the server (the platform's own files), and as the slot once more for anything the server's pass opened up.
// It reports whether the folder is gone.
func removeRetiredChatRuntime(tomb, kind, slot string) (gone bool, err error) {
	if kind == "slot" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		err = removeChatRuntimeAsSlot(ctx, slot, tomb)
		if _, statErr := os.Lstat(tomb); os.IsNotExist(statErr) {
			return true, nil
		}
		_ = os.RemoveAll(tomb)
		if _, statErr := os.Lstat(tomb); os.IsNotExist(statErr) {
			return true, nil
		}
		if again := removeChatRuntimeAsSlot(ctx, slot, tomb); again != nil {
			err = again
		}
	} else {
		err = os.RemoveAll(tomb)
	}
	_, statErr := os.Lstat(tomb)
	return os.IsNotExist(statErr), err
}

func sameResolvedPath(a, b string) bool {
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}

// retireChatRuntimes removes a deleted chat's runtime folders. A chat with a turn still running keeps them (the
// nightly idle sweep removes them later); its persistent CLI is closed first, since the chat is gone.
func retireChatRuntimes(sessionID string, dirs []string) {
	if len(dirs) == 0 {
		return
	}
	if api := runningServerAPI; api != nil && sessionID != "" && (api.hasActiveTurnCancel(sessionID) || api.storedAgentTurnInProgress(sessionID)) {
		log.Printf("[CHAT_RUNTIME] event=retire_skipped session=%s dirs=%d reason=turn_running", sessionID, len(dirs))
		return
	}
	closed := false
	for _, dir := range dirs {
		kind, slot := chatRuntimeStateKind(dir)
		if kind == "" {
			continue // a project folder or another program's folder: never this cleanup's
		}
		digest := filepath.Base(dir)
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue // already gone (the chat's other transcript copy was deleted first)
		}
		if !closed && sessionID != "" {
			closeAllCodingCLIInteractiveSessionsForOwner(sessionID, "chat_deleted")
			closed = true
		}
		// .deleted-<digest>-<time>: a name of its own, even when an earlier folder of that digest still waits.
		tomb := filepath.Join(filepath.Dir(dir), fmt.Sprintf("%s%s-%d", deletedChatRuntimePrefix, digest, time.Now().UnixNano()))
		if err := os.Rename(dir, tomb); err != nil {
			log.Printf("[CHAT_RUNTIME] event=retire_failed session=%s runtime=%s state=%s reason=rename_failed err=%q", sessionID, digest[:12], kind, err.Error())
			continue
		}
		go func(session, short, kind, slot, tomb string) {
			started := time.Now()
			gone, err := removeRetiredChatRuntime(tomb, kind, slot)
			if !gone {
				reason := "remove_failed"
				if err == nil {
					err = fmt.Errorf("folder still present")
				}
				log.Printf("[CHAT_RUNTIME] event=retire_failed session=%s runtime=%s state=%s slot=%s reason=%s left=nightly err=%q", session, short, kind, slot, reason, err.Error())
				return
			}
			log.Printf("[CHAT_RUNTIME] event=retired session=%s runtime=%s state=%s slot=%s removed=now ms=%d", session, short, kind, slot, time.Since(started).Milliseconds())
		}(sessionID, digest[:12], kind, slot, tomb)
	}
}
