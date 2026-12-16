package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/knowledgebase"
)

// Drafts live in the Team state directory, not in the searchable Brain, shared
// files, personal memory or agent instructions. Bind each to the current folder.
type knowledgeDraft struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Note   string `json:"note"`
	Link   string `json:"link"`
	Folder string `json:"folder"`
}
type knowledgeQueue struct {
	Pending  []knowledgeDraft `json:"pending"`
	Reviewed map[string]bool  `json:"reviewed,omitempty"`
}

func knowledgeFolder(sources []teamSource) string {
	for _, s := range sources {
		if s.Kind == teamBrainKind {
			return s.Path
		}
	}
	return ""
}

func newKnowledgeDraft(folder, title, note, link string) (knowledgeDraft, error) {
	title, note, link = strings.TrimSpace(title), strings.TrimSpace(note), strings.TrimSpace(link)
	u, err := url.Parse(link)
	if folder == "" || err != nil || u.Scheme != "https" || u.Host != "github.com" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		len(link) > 500 || title == "" || len(title) > 160 || strings.ContainsAny(title, "\r\n") || note == "" || len(note) > 3000 {
		return knowledgeDraft{}, fmt.Errorf("Give a pull request link, short title and proposed decision")
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 4 || parts[0] == "" || parts[1] == "" || parts[2] != "pull" || parts[3] == "" || strings.Trim(parts[3], "0123456789") != "" {
		return knowledgeDraft{}, fmt.Errorf("Use the pull request URL without query parameters")
	}
	id := fmt.Sprintf("%x", sha256.Sum256([]byte(folder+"\x00"+link+"\x00"+title+"\x00"+note)))
	return knowledgeDraft{id, title, note, link, folder}, nil
}

func (q *knowledgeQueue) add(d knowledgeDraft) error {
	if q.Reviewed[d.ID] {
		return nil
	}
	for _, old := range q.Pending {
		if d.ID == old.ID {
			return nil
		}
	}
	if len(q.Pending) >= 100 {
		return fmt.Errorf("Review pending suggestions before adding more")
	}
	q.Pending = append(q.Pending, d)
	return nil
}

func (q *knowledgeQueue) decide(folder, id string, approve bool, publish func(knowledgeDraft) error) error {
	for i, d := range q.Pending {
		if d.Folder != folder || d.ID != id {
			continue
		}
		if approve {
			if err := publish(d); err != nil {
				return err
			}
		}
		if q.Reviewed == nil {
			q.Reviewed = map[string]bool{}
		}
		q.Reviewed[id] = true
		q.Pending = append(q.Pending[:i], q.Pending[i+1:]...)
		return nil
	}
	return fmt.Errorf("This proposal is no longer available. Refresh Knowledge")
}

// Only the interactive checklist route dispatches review actions. Team tools
// can stage a proposal, never approve one through this interface.
func teamKnowledgeReview(ctx context.Context, c *UserClaims, project, action string, args map[string]any) (any, error) {
	if !teamBrainOn() || c == nil || !knowledgebaseMCPAllowed(c) {
		return nil, fmt.Errorf("Team Knowledge is not available")
	}
	write := action != "knowledge_pending"
	if _, err := crewChecklistTeam(c, project, write); err != nil {
		return nil, err
	}
	dir, err := crewTeamDir(project)
	if err != nil {
		return nil, err
	}
	lock := crewTeamRecordMutex(dir)
	lock.Lock()
	defer lock.Unlock()
	if _, err := crewChecklistTeam(c, project, write); err != nil {
		return nil, err
	}
	book, err := readTeamSources(dir)
	if err != nil {
		return nil, err
	}
	folder := knowledgeFolder(book.Sources)
	if folder == "" {
		return nil, fmt.Errorf("Start Team Knowledge first")
	}
	ctx = context.WithValue(ctx, UserContextKey, c)
	if _, err := knowledgebaseExecute(ctx, c.UserID, false, knowledgebase.ToolBrowse, map[string]any{"action": "entries", "folder_path": folder, "depth": 0, "limit": 1}); err != nil {
		return nil, fmt.Errorf("Cannot open Team Knowledge with this account")
	}
	path := filepath.Join(dir, "_proposed", "queue.json")
	var q knowledgeQueue
	raw, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(raw, &q)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("Cannot load proposed updates")
	}
	switch action {
	case "knowledge_pending":
		rows := []knowledgeDraft{}
		for _, d := range q.Pending {
			if d.Folder == folder {
				rows = append(rows, d)
			}
		}
		return map[string]any{"pending": rows}, nil
	case "context_propose":
		d, err := newKnowledgeDraft(folder, externalArg(args, "source_title"), externalArg(args, "source_purpose"), externalArg(args, "source_url"))
		if err != nil {
			return nil, err
		}
		if err = q.add(d); err != nil {
			return nil, err
		}
	case "knowledge_approve", "knowledge_dismiss":
		err = q.decide(folder, externalArg(args, "source_id"), action == "knowledge_approve", func(d knowledgeDraft) error {
			_, err := knowledgebaseExecute(ctx, c.UserID, false, knowledgebase.ToolUpdate, map[string]any{
				"action": "create", "type": "note", "path": folder + "/decision-" + d.ID + ".md", "title": d.Title, "content": d.Note + "\n\nSource: " + d.Link + "\n", "request_id": d.ID,
			})
			return err
		})
		if err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("Unknown Knowledge action")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	if err := fsutil.WriteJSONAtomic(path, q, 0600); err != nil {
		return nil, err
	}
	log.Printf("[TEAM_KNOWLEDGE] event=review project=%s viewer=%s action=%s pending=%d", project, c.UserID, action, len(q.Pending))
	return map[string]any{"ok": true}, nil
}

// This rides on an existing turn. It never schedules a model call or creates a folder.
const knowledgePointer = "Team Knowledge exists: use team_sync action=context for shared decisions. When we settle an important reusable decision, proactively show a non-private draft and the exact destination. Offer a next card with Save / Skip in this chat. Save only the shown draft to that Team via brain_update after the person chooses Save. Never copy private memory, change instructions or write on Skip."
