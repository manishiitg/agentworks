package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// Post a second-model review to GitHub (#5449, owner 2 Dec). The person
// confirms each post in the app; it goes out with this project's GitHub
// connection as a Comment or Request changes review, never an approval, so a
// model's opinion can't satisfy a required review. Findings that point at a
// line in the pull request's diff become line comments; the rest go in the
// summary. Merging stays immediate: a posted review does not gate it.

const (
	prPostMaxBody     = 60000
	prPostMaxComment  = 8000
	prPostMaxComments = 50
	prPostFilePages   = 3
)

type prPostComment struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Body string `json:"body"`
}

type prPostRequest struct {
	Repository string          `json:"repository"`
	Number     int             `json:"number"`
	Event      string          `json:"event"`
	Body       string          `json:"body"`
	Comments   []prPostComment `json:"comments"`
}

type prPostResult struct {
	URL          string `json:"url"`
	Event        string `json:"event"`
	LineComments int    `json:"line_comments"`
	InSummary    int    `json:"in_summary"`
	PostedAs     string `json:"posted_as,omitempty"`
}

// prReviewEvent is the GitHub review event for a requested kind; approvals are never posted.
func prReviewEvent(kind string) (string, bool) {
	switch strings.ToUpper(strings.TrimSpace(kind)) {
	case "", "COMMENT":
		return "COMMENT", true
	case "REQUEST_CHANGES":
		return "REQUEST_CHANGES", true
	}
	return "", false
}

// prDiffLines lists, per file, the lines of the new version that a review
// comment may point at: added and unchanged lines inside the patch's hunks.
func prDiffLines(patch string) map[int]bool {
	lines := map[int]bool{}
	next := 0
	for _, row := range strings.Split(patch, "\n") {
		if strings.HasPrefix(row, "@@") {
			// @@ -a,b +c,d @@
			next = 0
			if plus := strings.Index(row, "+"); plus >= 0 {
				field := row[plus+1:]
				if end := strings.IndexAny(field, ", "); end >= 0 {
					field = field[:end]
				}
				if n, err := strconv.Atoi(field); err == nil {
					next = n
				}
			}
			continue
		}
		if next == 0 || strings.HasPrefix(row, "\\") {
			continue
		}
		switch {
		case strings.HasPrefix(row, "-"):
		case strings.HasPrefix(row, "+"), strings.HasPrefix(row, " "):
			lines[next] = true
			next++
		}
	}
	return lines
}

// splitPRComments keeps comments on lines in the diff and returns the rest to
// go in the review summary.
func splitPRComments(comments []prPostComment, diff map[string]map[int]bool) (inline, summary []prPostComment) {
	for _, c := range comments {
		path := strings.TrimPrefix(strings.TrimSpace(c.Path), "./")
		if c.Line > 0 && diff[path][c.Line] {
			inline = append(inline, prPostComment{Path: path, Line: c.Line, Body: c.Body})
		} else {
			summary = append(summary, c)
		}
	}
	return inline, summary
}

// prReviewBody adds findings that are not on a diff line under the summary.
func prReviewBody(body string, rest []prPostComment) string {
	body = strings.TrimSpace(body)
	if len(rest) == 0 {
		return body
	}
	var b strings.Builder
	b.WriteString(body)
	b.WriteString("\n\n**Other findings**\n")
	for _, c := range rest {
		b.WriteString("\n- ")
		if where := strings.TrimSpace(c.Path); where != "" {
			if c.Line > 0 {
				where += ":" + strconv.Itoa(c.Line)
			}
			b.WriteString("`" + where + "` ")
		}
		b.WriteString(strings.ReplaceAll(strings.TrimSpace(c.Body), "\n", "\n  "))
	}
	return b.String()
}

func validPRPost(in prPostRequest) string {
	if !validGitHubRepo(in.Repository) || in.Number <= 0 {
		return "invalid_pull_request"
	}
	if strings.TrimSpace(in.Body) == "" && len(in.Comments) == 0 {
		return "empty_review"
	}
	if len(in.Body) > prPostMaxBody || len(in.Comments) > prPostMaxComments {
		return "too_long"
	}
	for _, c := range in.Comments {
		if strings.TrimSpace(c.Body) == "" || len(c.Body) > prPostMaxComment || c.Line < 0 || strings.Contains(c.Path, "..") {
			return "invalid_comment"
		}
	}
	return ""
}

func (api *StreamingAPI) servePostPullRequestReview(w http.ResponseWriter, r *http.Request, roots crewroot.Roots, history chatFileReview, sessionID string) {
	var in prPostRequest
	refuse := func(status int, code, why, message string) {
		log.Printf("[PR_REVIEW] event=refused session=%s repo=%s pr=%d reason=%s", sessionID, in.Repository, in.Number, why)
		externalError(w, status, code, message)
	}
	if r.Method != http.MethodPost {
		refuse(405, "method_not_allowed", "method", "Post a review with POST.")
		return
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if decoder.Decode(&in) != nil {
		refuse(400, "invalid_arguments", "invalid_json", "Choose a pull request and the findings to post.")
		return
	}
	in.Repository = strings.TrimSpace(in.Repository)
	if !history.CanReview {
		refuse(403, "forbidden", "cannot_control", "Only people who can run this chat can post its review.")
		return
	}
	event, ok := prReviewEvent(in.Event)
	if !ok {
		refuse(400, "invalid_event", "event_not_allowed", "A review from another model is posted as a comment or a change request, never an approval.")
		return
	}
	if why := validPRPost(in); why != "" {
		refuse(400, "invalid_review", why, "Check the review summary and line comments, then post again.")
		return
	}
	if !api.chatPullRequestRepos(history, sessionID, roots.Virtual)[strings.ToLower(in.Repository)] {
		refuse(404, "not_found", "not_this_chat", "This chat has no pull request in that repository.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	token, login := "", ""
	if rec, _ := projectGitHubConnection(ctx, roots.Owner, roots.Virtual); rec != nil {
		token, login = githubTokenValue(rec), rec.Login
	}
	if token == "" {
		refuse(409, "connect_github", "no_github", "Connect GitHub in this project to post the review.")
		return
	}
	path := "/repos/" + in.Repository + "/pulls/" + strconv.Itoa(in.Number)
	var head githubPRHead
	if !githubGET(ctx, token, path, &head) || head.Number != in.Number || head.Head.SHA == "" {
		refuse(502, "github_unavailable", "pr_unavailable", "GitHub did not answer for this pull request. Try again.")
		return
	}
	diff := map[string]map[int]bool{}
	for page := 1; page <= prPostFilePages; page++ {
		var files []struct {
			Filename string `json:"filename"`
			Patch    string `json:"patch"`
		}
		if !githubGET(ctx, token, path+"/files?per_page=100&page="+strconv.Itoa(page), &files) {
			break
		}
		for _, f := range files {
			diff[f.Filename] = prDiffLines(f.Patch)
		}
		if len(files) < 100 {
			break
		}
	}
	inline, rest := splitPRComments(in.Comments, diff)
	post := func(inline, rest []prPostComment) (string, error) {
		comments := make([]map[string]any, 0, len(inline))
		for _, c := range inline {
			comments = append(comments, map[string]any{"path": c.Path, "line": c.Line, "side": "RIGHT", "body": c.Body})
		}
		var out struct {
			URL string `json:"html_url"`
		}
		err := githubJSON(ctx, token, http.MethodPost, path+"/reviews", map[string]any{
			"commit_id": head.Head.SHA, "event": event, "body": prReviewBody(in.Body, rest), "comments": comments,
		}, &out)
		return out.URL, err
	}
	url, err := post(inline, rest)
	fallback := false
	if err != nil && len(inline) > 0 && strings.Contains(err.Error(), "422") {
		// GitHub refused a line (the diff moved since we read it): post everything in the summary.
		fallback = true
		rest, inline = append(append([]prPostComment(nil), inline...), rest...), nil
		url, err = post(nil, rest)
	}
	if err != nil {
		log.Printf("[PR_REVIEW] event=refused session=%s repo=%s pr=%d reason=github_refused review_event=%s", sessionID, in.Repository, in.Number, event)
		externalError(w, 502, "github_refused", fmt.Sprintf("GitHub did not take the review: %v", err))
		return
	}
	if url == "" {
		url = head.URL
	}
	log.Printf("[PR_REVIEW] event=posted session=%s repo=%s pr=%d review_event=%s line_comments=%d in_summary=%d diff_files=%d fallback=%t", sessionID, in.Repository, in.Number, event, len(inline), len(rest), len(diff), fallback)
	externalJSON(w, prPostResult{URL: url, Event: event, LineComments: len(inline), InSummary: len(rest), PostedAs: login})
}
