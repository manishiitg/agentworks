package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

type askMacSideKey struct{}

func macSideHistory(history []llmtypes.MessageContent) []llmtypes.MessageContent {
	var safe []llmtypes.MessageContent
	for _, p := range askMainTail(history) {
		safe = append(safe, llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, p.Question), llmtypes.TextPart(llmtypes.ChatMessageTypeAI, p.Answer))
	}
	if len(safe) == 0 {
		safe = append(safe, llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "No background available."))
	}
	return safe
}

// A reply cursor is scoped to a single submission, sender and exact source
// session. Never read the side chat's transcript back through the relay.
type macSideReceipt struct {
	Started time.Time
	Answer  string
	Failed  bool
}

func macSidePath(owner string, main ProductConversationRecord, sender, submission string) (string, error) {
	if sender == "" || submission == "" {
		return "", fmt.Errorf("missing submission")
	}
	path, err := askBackgroundPath(owner, main.ConversationKey, main.SessionID)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(path), "mac-receipts", fmt.Sprintf("%x.json", sha256.Sum256([]byte(path+"\x00"+sender+"\x00"+submission)))), nil
}
func saveMacSide(path string, item macSideReceipt) error {
	raw, err := json.Marshal(item)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".receipt-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	ce := f.Close()
	if err != nil {
		return err
	}
	if ce != nil {
		return ce
	}
	return os.Rename(f.Name(), path)
}
func macSideResult(path string, since time.Time, after int) (map[string]any, bool) {
	if path == "" {
		return nil, false
	}
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, false
	}
	var item macSideReceipt
	invalid := err != nil || json.Unmarshal(raw, &item) != nil || item.Started.Before(since)
	failed := invalid || item.Failed || (item.Answer == "" && time.Since(item.Started) > teammateBtwWaitTimeout+30*time.Second)
	if failed {
		item.Answer = "The side check could not finish. Please ask again."
	}
	state := "processing"
	messages := []codeTurnItem{}
	if item.Answer != "" {
		state = "processed"
		if after < 1 {
			messages = append(messages, codeTurnItem{Seq: 1, Role: "assistant", Text: item.Answer})
			after = 1
		}
	}
	return map[string]any{"messages": messages, "delivery_state": state, "working": state == "processing", "turn_cursor": true, "next_after": after}, true
}
func (api *StreamingAPI) startMacSide(ctx context.Context, path, owner, project, tab, question, sender, name, guidance string) error {
	defer lockAgentMessageLane("side:" + path).Unlock()
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	rec := macSideReceipt{Started: time.Now().UTC()}
	if err := saveMacSide(path, rec); err != nil {
		return err
	}
	if tab == macDefaultTab {
		tab = ""
	}
	log.Printf("[ASK_THREAD] event=created source=agentbridge project=%s route=btw", project)
	go func() {
		bg, cancel := context.WithTimeout(context.WithValue(context.WithoutCancel(ctx), askMacSideKey{}, true), teammateBtwRelayTimeout)
		defer cancel()
		result, err := api.runTeammateBtwLocal(bg, owner, project, tab, question, sender, name, guidance)
		if err != nil || result.Status != "done" || strings.TrimSpace(result.Answer) == "" {
			rec.Failed = true
			log.Printf("[ASK_THREAD] event=failed source=agentbridge project=%s reason=side_check_failed", project)
		} else {
			rec.Answer = result.Answer
		}
		if saveMacSide(path, rec) != nil {
			log.Print("[ASK_THREAD] event=failed source=agentbridge reason=receipt_unavailable")
		}
	}()
	return nil
}
