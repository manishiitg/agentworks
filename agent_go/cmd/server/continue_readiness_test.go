package server

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

func TestRunOnlinePinnedBranchWithoutSource(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "source")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	git := onlineGitFixture(t, root)
	bare := filepath.Join(base, "bare")
	git("init", "--bare", bare)
	git("checkout", "-b", "topic/online")
	git("commit", "--allow-empty", "-m", "topic")
	git("remote", "set-url", "--push", "origin", bare)
	git("push", "origin", "HEAD:refs/heads/topic/online")
	git("remote", "set-url", "--push", "origin", filepath.Join(base, "disabled"))
	var plan continueOnlinePlan
	continueOnlineCollectFiles(&plan, crewroot.Roots{Files: root})
	if len(plan.Repos) != 1 {
		t.Fatal("missing current checkout")
	}
	r := plan.Repos[0]
	head, err := continueOnlinePrepareGit(r)
	if err != nil || head != git("rev-parse", "HEAD") || !r.CheckoutOnly || r.Branch != "topic/online" {
		t.Fatalf("lost branch or head: %s %v", r.Branch, err)
	}
	edit := r
	edit.Files = []continueOnlineRepoFile{{Path: "change"}}
	edit.count()
	if edit.Branch == r.Branch || edit.CheckoutOnly {
		t.Fatal("snapshot would push to source branch")
	}
	git("checkout", "-b", "different")
	if _, err := continueOnlinePrepareGit(r); err == nil {
		t.Fatal("accepted changed branch with identical HEAD")
	}
	if err := os.Rename(root, root+"-offline"); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(base, "destination")
	if _, err := continueOnlineGitErr(base, time.Minute, "clone", "--no-checkout", bare, dest); err != nil {
		t.Fatal(err)
	}
	if _, err := continueOnlineGitErr(dest, time.Minute, "checkout", "-b", r.Branch, head); err != nil {
		t.Fatal(err)
	}
	if continueOnlineGit(dest, "rev-parse", "HEAD") != head || continueOnlineGit(dest, "branch", "--show-current") != r.Branch {
		t.Fatal("destination mismatch")
	}
}

func TestRunOnlineProjectGitHubNoFallback(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	f, _ := newExternalCrewCommandFixture(t)
	const id = "11111111111111111111111111111111"
	f.write(t, externalCommandCrewSettings+"/workflow.json", `{"id":"team","created_by":"owner","capabilities":{"github_connection_id":"`+id+`"}}`)
	if err := writeGitHubRecord("owner", githubAccountRecord{ID: id, Login: "selected-account", SecretName: "FIXTURE_SELECTED"}); err != nil {
		t.Fatal(err)
	}
	oldValue, oldRun := githubTokenValue, workspaceGitDeliveryRunForTest
	t.Cleanup(func() { githubTokenValue = oldValue; workspaceGitDeliveryRunForTest = oldRun })
	githubTokenValue = func(rec *githubAccountRecord) string {
		if rec.ID != id {
			t.Fatal("unexpected identity")
		}
		return "fixture-only"
	}
	root := t.TempDir()
	git := onlineGitFixture(t, root)
	git("remote", "set-url", "origin", "git@github.com:example/project.git")
	t.Setenv("GIT_SSH_COMMAND", "false")
	git("commit", "--allow-empty", "-m", "local")
	p := &continueOnlinePlan{macRoot: externalCommandCrewRoot}
	continueOnlineCollectFiles(p, crewroot.Roots{Files: root})
	ctx := t.Context()
	selection, err := p.continueGitSelection(ctx, "owner")
	if err != nil || selection != id || len(p.Repos) != 1 {
		t.Fatalf("missing selection: %v", err)
	}
	r := p.Repos[0]
	pushes := 0
	workspaceGitDeliveryRunForTest = func(cmd *exec.Cmd) error {
		pushes++
		args := strings.Join(cmd.Args, " ")
		if strings.Contains(args, "fixture-only") || !strings.Contains(args, "https://github.com/example/project.git "+r.Head+":refs/heads/"+r.Branch) {
			t.Fatal("wrong push target")
		}
		if pushes == 1 {
			return errors.New("private diagnostic")
		}
		return nil
	}
	if _, err := p.prepareGit(ctx, "owner", r); err == nil || pushes != 0 {
		t.Fatal("accepted changed selection")
	}
	p.githubSelection = selection
	if _, err := p.prepareGit(ctx, "owner", r); err == nil || !strings.Contains(err.Error(), "selected account") || pushes != 1 {
		t.Fatal("rejection not preserved")
	}
	if head, err := p.prepareGit(ctx, "owner", r); err != nil || head != r.Head || pushes != 2 {
		t.Fatalf("retry: %v", err)
	}
	if git("rev-parse", "refs/remotes/origin/"+r.Branch) != r.Head {
		t.Fatal("tracking ref missing")
	}
	githubTokenValue = func(*githubAccountRecord) string { return "" }
	if _, err := p.prepareGit(ctx, "owner", r); err == nil || pushes != 2 {
		t.Fatal("missing credential fell back")
	}
}

func TestRunOnlineDestinationEvidence(t *testing.T) {
	report := agentDestinationReport{}
	(&StreamingAPI{}).resolveDestinationAI(t.Context(), "owner", desktopConnection{}, &report)
	if report.AccountScope != "source_account_portability_only" || report.SameAccountVerified || report.model != nil {
		t.Fatal("invented account match")
	}
	for _, tc := range []struct {
		text  string
		err   error
		state string
		ready bool
	}{
		{"Ready, working online", nil, "replied", true},
		{"Not ready, working online requires another tool", nil, "replied", false},
		{"", nil, "unconfirmed", false},
		{"Ready, working online", errors.New("sign in required"), "failed", false},
	} {
		reply := continueTurnOutcome(tc.text, tc.err)
		out := continueOnlineReplyOut(map[string]any{}, reply, "server")
		if out["destination_turn"] != tc.state || reply.readyPrefix() != tc.ready {
			t.Errorf("unexpected outcome %s", tc.state)
		}
		if tc.err != nil && (out["online_agent_error"] == nil || out["online_agent_reply"] != nil) {
			t.Error("lost failure")
		}
	}
}

func TestRunOnlinePreparedRoute(t *testing.T) {
	required := &destinationModel{Provider: "coding", Model: "chosen", Connection: "own"}
	req := map[string]any{"provider": "coding", "model_id": "chosen", "connection_id": "own"}
	if !matchesContinuedModel(req, required) {
		t.Fatal("same account rejected")
	}
	for k, v := range map[string]string{"provider": "different", "connection_id": "global:coding", "model_id": "other"} {
		orig := req[k]
		req[k] = v
		if matchesContinuedModel(req, required) {
			t.Errorf("accepted changed %s", k)
		}
		req[k] = orig
	}
	delete(req, "connection_id")
	if matchesContinuedModel(req, required) {
		t.Fatal("missing personal account accepted")
	}
	required.Connection = "global:coding"
	if !matchesContinuedModel(req, required) || !matchesContinuedModel(req, nil) {
		t.Fatal("canonical global/default rejected")
	}
}

func TestRunOnlineAnswerKeepsBoundAccount(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AUTH_SECRET", "account-test-only-secret")
	t.Setenv("LLM_CONFIG_LOCKED", "")
	api, req, profile, chat := accountSwitchTestSetup(t, "main")
	const company = "global:muse-cli"
	input := AgentProfileChatRequest{Message: "first", Engine: "muse-cli", ConnectionID: company}
	if _, err := prepareProductConversationTurn(req.Context(), "alice", profile, input, chat); err != nil {
		t.Fatal(err)
	}
	chat, err := api.resolveAgentProfileConversation(req, profile, "main", "")
	if err != nil || chat.ConnectionID != company {
		t.Fatalf("initial route not recorded: %v", err)
	}
	own := storedProviderConnection{ProviderConnection: ProviderConnection{ID: "personal", Provider: "muse-cli", OwnerUserID: "alice", Scope: "user", AuthMethod: "cli_login", UpdatedAt: time.Now()}}
	if err := saveProviderConnections(req.Context(), []storedProviderConnection{own}); err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(req.Context(), continuedAnswerKey{}, chat.ConversationKey)
	if continuedAnswerAccount(req.Context(), chat) != "" || continuedAnswerAccount(context.WithValue(ctx, continuedAnswerKey{}, "other"), chat) != "" {
		t.Fatal("leaked into another turn")
	}
	input.ConnectionID = ""
	q, err := prepareProductConversationTurn(ctx, "alice", profile, input, chat)
	if err != nil || q.ConnectionID != company {
		t.Fatalf("answer changed login: %v", err)
	}
	input.ConnectionID = "personal"
	if _, err := prepareProductConversationTurn(ctx, "alice", profile, input, chat); err == nil {
		t.Fatal("silently changed login")
	}
	after, err := api.resolveAgentProfileConversation(req, profile, "main", "")
	if err != nil || after.ConnectionID != company {
		t.Fatal("rebound before refusal")
	}
}
