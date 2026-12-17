package server

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
)

// #8734: missing workspace skills log once per stable source/skill with
// reason=not_installed and log load_recovered once when later installed.
func TestSkillAttachLogOnChangeAndRecovery(t *testing.T) {
	logs := captureLogs(t)
	keys := []string{
		"skills_load|Crew/example|missing-a",
		"skills_load|Crew/example|missing-b",
		"skills_load|Crew/example|healthy-skill",
	}
	for _, k := range keys {
		logOnChangeLast.Delete(k)
	}
	t.Cleanup(func() {
		for _, k := range keys {
			logOnChangeLast.Delete(k)
		}
	})

	// Healthy loads without prior failure emit no noise.
	reportSkillAttachEvent(skills.AttachLogEvent{WorkspacePath: "Crew/example", Skill: "healthy-skill", Loaded: true})
	if logs.String() != "" {
		t.Fatalf("healthy load should not log, got:\n%s", logs.String())
	}

	// Repeated missing installs for the same source/skill log only once.
	for i := 0; i < 5; i++ {
		reportSkillAttachEvent(skills.AttachLogEvent{
			WorkspacePath: "Crew/example",
			Skill:         "missing-a",
			Loaded:        false,
			Reason:        "not_installed",
			Err:           skills.ErrSkillNotInstalled,
		})
	}
	if got := strings.Count(logs.String(), "[SKILLS] event=load_skipped source=Crew/example skill=missing-a reason=not_installed"); got != 1 {
		t.Fatalf("missing-a log count = %d, want 1:\n%s", got, logs.String())
	}

	// A different skill in the same workspace logs immediately.
	reportSkillAttachEvent(skills.AttachLogEvent{
		WorkspacePath: "Crew/example",
		Skill:         "missing-b",
		Loaded:        false,
		Reason:        "not_installed",
		Err:           skills.ErrSkillNotInstalled,
	})
	if got := strings.Count(logs.String(), "[SKILLS] event=load_skipped source=Crew/example skill=missing-b reason=not_installed"); got != 1 {
		t.Fatalf("missing-b log count = %d, want 1:\n%s", got, logs.String())
	}

	// Recovery logs once, and subsequent healthy loads remain silent.
	reportSkillAttachEvent(skills.AttachLogEvent{WorkspacePath: "Crew/example", Skill: "missing-a", Loaded: true})
	reportSkillAttachEvent(skills.AttachLogEvent{WorkspacePath: "Crew/example", Skill: "missing-a", Loaded: true})
	if got := strings.Count(logs.String(), "[SKILLS] event=load_recovered source=Crew/example skill=missing-a"); got != 1 {
		t.Fatalf("missing-a recovery log count = %d, want 1:\n%s", got, logs.String())
	}

	// Missing again after recovery logs again immediately.
	reportSkillAttachEvent(skills.AttachLogEvent{
		WorkspacePath: "Crew/example",
		Skill:         "missing-a",
		Loaded:        false,
		Reason:        "not_installed",
		Err:           skills.ErrSkillNotInstalled,
	})
	if got := strings.Count(logs.String(), "[SKILLS] event=load_skipped source=Crew/example skill=missing-a reason=not_installed"); got != 2 {
		t.Fatalf("missing-a second skip log count = %d, want 2:\n%s", got, logs.String())
	}

	// Non-missing errors include reason and error text, also deduplicated.
	reportSkillAttachEvent(skills.AttachLogEvent{
		WorkspacePath: "Crew/example",
		Skill:         "missing-a",
		Loaded:        false,
		Reason:        "load_failed",
		Err:           errors.New("workspace unreachable"),
	})
	reportSkillAttachEvent(skills.AttachLogEvent{
		WorkspacePath: "Crew/example",
		Skill:         "missing-a",
		Loaded:        false,
		Reason:        "load_failed",
		Err:           errors.New("workspace unreachable"),
	})
	if got := strings.Count(logs.String(), `[SKILLS] event=load_skipped source=Crew/example skill=missing-a reason=load_failed err="workspace unreachable"`); got != 1 {
		t.Fatalf("load_failed log count = %d, want 1:\n%s", got, logs.String())
	}
}

// #8734: shared guidance revision stream suppresses repeated unchanged
// connected logs while retaining real revision changes and outage recovery.
func TestSharedGuidanceRevisionLogOnChangeRetainsChangesAndRecovery(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AGENTWORKS_INSTALL_RING", "test")
	newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","products":["work"]},{"id":"viewer-8734","products":["work"]}]}`)

	person := &UserClaims{UserID: "viewer-8734"}
	key := "skills_stream|" + person.UserID
	logOnChangeLast.Delete(key)
	t.Cleanup(func() { logOnChangeLast.Delete(key) })

	logs := captureLogs(t)
	ctx := context.Background()
	writeNoop := func(any) error { return nil }

	// 1) Initial connect logs once; subsequent reconnects with unchanged revision stay silent.
	var s1, s2, s3 sharedSubscription
	if err := s1.update(ctx, person, "a1", writeNoop); err != nil {
		t.Fatal(err)
	}
	if err := s2.update(ctx, person, "a2", writeNoop); err != nil {
		t.Fatal(err)
	}
	if err := s3.update(ctx, person, "a3", writeNoop); err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(logs.String(), "[SKILLS] event=revision person=viewer-8734"); got != 1 {
		t.Fatalf("repeated connected revision count = %d, want 1:\n%s", got, logs.String())
	}
	if !strings.Contains(logs.String(), "reason=connected") {
		t.Fatalf("expected initial connected log:\n%s", logs.String())
	}

	// 2) Publish a company skill -> real revision change logs reason=changed once across open streams.
	store, err := companySkillsStore()
	if err != nil {
		t.Fatal(err)
	}
	files := []companyskills.SkillFileInput{{
		Path:    "SKILL.md",
		Content: "---\nname: demo-skill\ndescription: Demo\n---\nBody",
	}}
	if _, err := store.PublishWithOptions(
		companyskills.Actor{UserID: "owner", IsAdmin: true},
		"",
		files,
		companyskills.PublishOptions{Access: companyskills.AccessCompany},
	); err != nil {
		t.Fatal(err)
	}
	if err := s1.update(ctx, person, "a1", writeNoop); err != nil {
		t.Fatal(err)
	}
	if err := s2.update(ctx, person, "a2", writeNoop); err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(logs.String(), "reason=changed"); got != 1 {
		t.Fatalf("real revision change count = %d, want 1:\n%s", got, logs.String())
	}

	// 3) Reconnect after change with the same new revision does NOT re-log reason=connected.
	var s4 sharedSubscription
	if err := s4.update(ctx, person, "a4", writeNoop); err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(logs.String(), "reason=connected"); got != 1 {
		t.Fatalf("reconnect after change re-logged connected (%d):\n%s", got, logs.String())
	}

	// 4) Outage logs catalog_unavailable once; open-stream recovery to same revision logs reason=recovered.
	s1.unavailable = true
	logOnChangeEvery(key, 0, "[SKILLS] event=revision_skipped person=%s reason=catalog_unavailable", person.UserID)
	logOnChangeEvery(key, 0, "[SKILLS] event=revision_skipped person=%s reason=catalog_unavailable", person.UserID)
	if got := strings.Count(logs.String(), "[SKILLS] event=revision_skipped person=viewer-8734 reason=catalog_unavailable"); got != 1 {
		t.Fatalf("catalog_unavailable count = %d, want 1:\n%s", got, logs.String())
	}
	frames := 0
	if err := s1.update(ctx, person, "a1", func(any) error { frames++; return nil }); err != nil {
		t.Fatal(err)
	}
	if frames != 0 {
		t.Fatalf("open-stream same-revision recovery should not emit duplicate frame, got %d", frames)
	}
	if got := strings.Count(logs.String(), "reason=recovered"); got != 1 {
		t.Fatalf("recovery log count = %d, want 1:\n%s", got, logs.String())
	}

	// 5) Fresh-stream reconnect after a catalog_unavailable outage also logs recovery.
	logOnChangeEvery(key, 0, "[SKILLS] event=revision_skipped person=%s reason=catalog_unavailable", person.UserID)
	var s5 sharedSubscription
	if err := s5.update(ctx, person, "a5", writeNoop); err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(logs.String(), "reason=connected"); got != 2 {
		t.Fatalf("fresh-stream recovery after outage should log connected (got %d):\n%s", got, logs.String())
	}
}
