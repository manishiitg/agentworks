package server

import "fmt"

// The opaque review returned to the Mac covers BOTH revisions, even when an
// agent echoes only review_key. Recompute it after a fresh, authorized read.
type appReviewSnapshot struct {
	Source, Destination, Audience, Revision, Target string
}

func (s appReviewSnapshot) key(rows []appSeed) string { return appDigest([]any{s, rows}) }

func (s appReviewSnapshot) check(key, revision, expected string, rows []appSeed) error {
	if key == "" {
		return fmt.Errorf("Review the app with the selected tables and pass that review_key to publish")
	}
	if s.Revision == "" || key != s.key(rows) || (revision != "" && revision != s.Revision) || (expected != "" && expected != s.Target) {
		return fmt.Errorf("This review no longer matches the app, destination or rows. Review the same destination again and use the new review_key; omit tables for an existing online app")
	}
	return nil
}

// Record only a completed publication (after agent checks and schedules).
// Replays perform the live destination lookup first and never install again.
type appPublishConfirmation struct {
	Snapshot                 appReviewSnapshot
	Request, Installed, Link string
	Moved, WorkflowRoutes    map[string]string
}

func (c *appPublishConfirmation) replay(s appReviewSnapshot, request, revision, expected string, dest appPublishResult, out *appPublishResult) bool {
	if c == nil || c.Request != request || c.Installed == "" || c.Installed != s.Target || c.Installed != dest.Target ||
		(revision != "" && revision != c.Snapshot.Revision) || (expected != "" && expected != c.Snapshot.Target) {
		return false
	}
	s.Target = c.Snapshot.Target
	if s != c.Snapshot {
		return false
	}
	for _, agent := range out.Routes {
		if !appSelected(appChoiceIDs(dest.Agents), agent) {
			return false
		}
	}
	out.Saved, out.Replayed, out.Link, out.Moved, out.WorkflowRoutes = true, true, c.Link, c.Moved, c.WorkflowRoutes
	out.Target = c.Installed
	return true
}
