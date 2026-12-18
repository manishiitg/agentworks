package server

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/url"
	"strings"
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

// Only the interactive checklist route dispatches review actions.
func teamKnowledgeReview(_ context.Context, _ *UserClaims, _, _ string, _ map[string]any) (any, error) {
	return nil, fmt.Errorf("Team Knowledge has been replaced by GitHub-backed Knowledge Bases (open a GitHub PR to propose updates)")
}

// This rides on an existing turn. It never schedules a model call or creates a folder.
const knowledgePointer = "Team Knowledge exists: inspect the Knowledge Base mirror paths in ## Connected here directly with native file/search tools (or brain_search for ranked FTS5 search) and team_sync action=context for shared links. When we settle an important reusable decision, proactively show a non-private draft and the exact target GitHub repository. Offer a next card with Save / Skip in this chat. On Save, open a GitHub pull request to the Team's Knowledge Base repository using existing GitHub access (never silently write to an inherited Organization repository). Never copy private memory, change instructions or write on Skip."
