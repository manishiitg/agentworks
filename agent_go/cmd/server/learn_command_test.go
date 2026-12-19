package server

import (
	"bytes"
	"log"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/workproduct"
)

func TestParseLearnSlashCommand(t *testing.T) {
	cases := []struct {
		query   string
		matched bool
		extra   string
	}{
		{"/learn", true, ""},
		{"  /LEARN  ", true, ""},
		{"/learn always use --rebase", true, "always use --rebase"},
		{"/learn\nkeep it short", true, "keep it short"},
		{"/learning something", false, ""},
		{"/learn-more", false, ""},
		{"please /learn this", false, ""},
		{"", false, ""},
	}
	for _, tc := range cases {
		matched, extra := parseLearnSlashCommand(tc.query)
		if matched != tc.matched || extra != tc.extra {
			t.Errorf("parseLearnSlashCommand(%q) = (%v, %q), want (%v, %q)", tc.query, matched, extra, tc.matched, tc.extra)
		}
	}
}

func TestRenderLearnCommandPrompt(t *testing.T) {
	tmpl := workproduct.LearnCommandPrompt()
	if tmpl == "" {
		t.Fatal("LearnCommandPrompt returned empty string")
	}
	withoutCtx := renderLearnCommandPrompt(tmpl, "")
	if strings.Contains(withoutCtx, "{{context}}") || strings.Contains(withoutCtx, "What I want to learn") {
		t.Fatalf("expected empty context line to be dropped, got %q", withoutCtx)
	}
	if !strings.HasPrefix(withoutCtx, learnCommandExpandedPrefix) {
		t.Fatalf("expected expanded prefix %q, got %q", learnCommandExpandedPrefix, withoutCtx)
	}
	withCtx := renderLearnCommandPrompt(tmpl, "always quote paths")
	if !strings.Contains(withCtx, "always quote paths") || strings.Contains(withCtx, "{{context}}") {
		t.Fatalf("expected context substituted, got %q", withCtx)
	}
}

func TestApplyLearnCommandExpandsGuardsAndLogsWithoutContent(t *testing.T) {
	var buf bytes.Buffer
	origOut := log.Writer()
	origFlags := log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	defer func() {
		log.SetOutput(origOut)
		log.SetFlags(origFlags)
	}()

	secretPhrase := "TOP_SECRET_NEVER_LOG_ME"
	req := &QueryRequest{Query: "/learn " + secretPhrase}
	if !applyLearnCommand(req, workproduct.ProfileID, "sess-1", "alice", "proj-1", false) {
		t.Fatal("expected /learn to expand on owner turn")
	}
	if !strings.HasPrefix(req.Query, learnCommandExpandedPrefix) || !strings.Contains(req.Query, secretPhrase) {
		t.Fatalf("expected expanded learn prompt with context, got %q", req.Query)
	}
	if isSlashCommandQuery(req.Query) {
		t.Fatal("expanded /learn prompt must no longer start with a slash")
	}
	logged := buf.String()
	if !strings.Contains(logged, "[LEARN] trigger=manual target=auto outcome=started reason=slash_command_with_context session=sess-1 user=alice project=proj-1") {
		t.Fatalf("unexpected [LEARN] log: %q", logged)
	}
	if strings.Contains(logged, secretPhrase) {
		t.Fatalf("[LEARN] log leaked user content: %q", logged)
	}

	// Read-only Ask turn must refuse raw /learn without letting it pass through to a coding CLI.
	buf.Reset()
	askReq := &QueryRequest{Query: "/learn " + secretPhrase}
	if !applyLearnCommand(askReq, workproduct.ProfileID, "sess-2", "bob", "proj-1", true) {
		t.Fatal("expected raw /learn on read-only ask to be replaced with refusal")
	}
	if askReq.Query != learnReadOnlyRefusalPrompt {
		t.Fatalf("expected refusal prompt, got %q", askReq.Query)
	}
	if !strings.Contains(buf.String(), "[LEARN] trigger=manual target=none outcome=refused reason=read_only_ask") || strings.Contains(buf.String(), secretPhrase) {
		t.Fatalf("unexpected read-only [LEARN] log: %q", buf.String())
	}

	// Composer-expanded /learn logs once without modifying owner query, and refuses read-only ask turns.
	buf.Reset()
	expanded := renderLearnCommandPrompt(workproduct.LearnCommandPrompt(), "")
	compReq := &QueryRequest{Query: expanded}
	if applyLearnCommand(compReq, workproduct.ProfileID, "sess-3", "alice", "proj-1", false) {
		t.Fatal("composer-expanded owner /learn should keep query intact")
	}
	if compReq.Query != expanded {
		t.Fatal("composer-expanded owner query unexpectedly mutated")
	}
	if !strings.Contains(buf.String(), "[LEARN] trigger=manual target=auto outcome=started reason=composer_command") {
		t.Fatalf("expected composer_command [LEARN] log, got %q", buf.String())
	}

	buf.Reset()
	compAsk := &QueryRequest{Query: expanded}
	if !applyLearnCommand(compAsk, workproduct.ProfileID, "sess-4", "bob", "proj-1", true) {
		t.Fatal("composer-expanded /learn on read-only ask should be refused")
	}
	if compAsk.Query != learnReadOnlyRefusalPrompt {
		t.Fatalf("expected refusal prompt on composer read-only ask, got %q", compAsk.Query)
	}
	if !strings.Contains(buf.String(), "[LEARN] trigger=manual target=none outcome=refused reason=read_only_ask") {
		t.Fatalf("expected refused log for composer read-only ask, got %q", buf.String())
	}
}
