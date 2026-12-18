package server

import (
	"context"
	"fmt"
)

// Only the interactive checklist route dispatches review actions.
func teamKnowledgeReview(_ context.Context, _ *UserClaims, _, _ string, _ map[string]any) (any, error) {
	return nil, fmt.Errorf("Team Knowledge has been replaced by GitHub-backed Knowledge Bases (open a GitHub PR to propose updates)")
}

// This rides on an existing turn. It never schedules a model call or creates a folder.
const knowledgePointer = "Team Knowledge exists: inspect the Knowledge Base mirror paths in ## Connected here directly with native file/search tools (or brain_search for ranked FTS5 search) and team_sync action=context for shared links. When we settle an important reusable decision, proactively show a non-private draft and the exact target GitHub repository. Offer a next card with Save / Skip in this chat. On Save, open a GitHub pull request to the Team's Knowledge Base repository using existing GitHub access (never silently write to an inherited Organization repository). Never copy private memory, change instructions or write on Skip."
