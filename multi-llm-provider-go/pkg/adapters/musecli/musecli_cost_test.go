package musecli

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// Rate card pinned 2026-09-10 (Vercel AI Gateway changelog + VentureBeat +
// DataCamp): contributor 0.10/0.20/0.002, standard 1.25/4.25/0.15 per 1M.
func TestMuseModelRateCard(t *testing.T) {
	cases := []struct {
		model                 string
		input, output, cached float64
	}{
		{"muse-spark-1.3-contributor", 0.10, 0.20, 0.002},
		{"muse-spark-1.3", 1.25, 4.25, 0.15},
	}
	for _, c := range cases {
		meta, err := GetMuseModelMetadata(c.model)
		if err != nil || meta == nil {
			t.Fatalf("%s: metadata err=%v", c.model, err)
		}
		if meta.InputCostPer1MTokens != c.input || meta.OutputCostPer1MTokens != c.output || meta.CachedInputCostPer1MTokens != c.cached {
			t.Fatalf("%s: rates = %v/%v/%v, want %v/%v/%v", c.model,
				meta.InputCostPer1MTokens, meta.OutputCostPer1MTokens, meta.CachedInputCostPer1MTokens,
				c.input, c.output, c.cached)
		}
		if !meta.SupportsReasoningEffort || !meta.SupportsToolCalls {
			t.Fatalf("%s: want reasoning-effort + tool-call support advertised", c.model)
		}
	}
	if meta, _ := GetMuseModelMetadata("muse-spark-future"); meta.InputCostPer1MTokens != 0 {
		t.Fatal("unknown model must carry zero rates, not guesses")
	}
}

func TestMuseExecEffortValidation(t *testing.T) {
	// Tier ladder values must pass through.
	for _, effort := range []string{"xhigh", "high", "medium"} {
		opts := &llmtypes.CallOptions{}
		llmtypes.WithReasoningEffort(effort)(opts)
		got, err := museExecEffort(opts)
		if err != nil || got != effort {
			t.Fatalf("effort %q -> (%q, %v)", effort, got, err)
		}
	}
	if got, err := museExecEffort(nil); err != nil || got != "" {
		t.Fatalf("nil opts -> (%q, %v), want empty", got, err)
	}
	if got, err := museExecEffort(&llmtypes.CallOptions{}); err != nil || got != "" {
		t.Fatalf("unset effort -> (%q, %v), want empty (CLI default)", got, err)
	}
	opts := &llmtypes.CallOptions{}
	llmtypes.WithReasoningEffort("turbo")(opts)
	if _, err := museExecEffort(opts); err == nil {
		t.Fatal("unknown effort must fail fast, not run at the wrong knob")
	}
}

// TestMuseAttachTurnCost replays the fixture usage shape (input includes the
// cache bucket, as proven live: warm-turn cached ~= prior-turn input) and
// pins the contributor-tier math.
func TestMuseAttachTurnCost(t *testing.T) {
	usage, ok := readMuseTranscriptUsage(writeMuseSampleLog(t), "run-r1")
	if !ok {
		t.Fatal("fixture usage missing")
	}
	gi := &llmtypes.GenerationInfo{}
	museAttachTurnCost(gi, "muse-spark-1.3-contributor", &usage)
	if gi.InputTokens == nil || *gi.InputTokens != 11 {
		t.Fatalf("input = %+v, want 11", gi.InputTokens)
	}
	if gi.CachedContentTokens == nil || *gi.CachedContentTokens != 3 {
		t.Fatalf("cached = %+v, want 3", gi.CachedContentTokens)
	}
	if marked, _ := gi.Additional["prompt_tokens_include_cache"].(bool); !marked {
		t.Fatal("cache present: input must be marked as including the cache bucket")
	}
	// (11-3)*0.10 + 7*0.20 + 3*0.002 per 1M = 2.206e-6.
	want := 2.206e-6
	got, _ := gi.Additional["cost_usd_estimated"].(float64)
	if math.Abs(got-want) > 1e-12 {
		t.Fatalf("cost = %v, want %v", got, want)
	}
	if id, _ := gi.Additional["cost_model_id"].(string); id != "muse-spark-1.3-contributor" {
		t.Fatalf("cost model = %q", id)
	}
	// No cache bucket, no marker; unknown model, no estimate.
	gi2 := &llmtypes.GenerationInfo{}
	plain := llmtypes.Usage{InputTokens: 100, OutputTokens: 10, TotalTokens: 110}
	museAttachTurnCost(gi2, "muse-spark-1.3-contributor", &plain)
	if _, marked := gi2.Additional["prompt_tokens_include_cache"]; marked {
		t.Fatal("no cache: marker must be absent")
	}
	gi3 := &llmtypes.GenerationInfo{}
	museAttachTurnCost(gi3, "muse-spark-future", &plain)
	if _, has := gi3.Additional["cost_usd_estimated"]; has {
		t.Fatal("zero-rate model must leave the estimate off, not invent one")
	}
	if id, _ := gi3.Additional["cost_model_id"].(string); id != "muse-spark-future" {
		t.Fatalf("zero-rate model must still record actual cost_model_id, got %q", id)
	}
	if id, _ := gi3.Additional["muse_effective_model"].(string); id != "muse-spark-future" {
		t.Fatalf("zero-rate model must still record muse_effective_model, got %q", id)
	}
	museAttachTurnCost(nil, "muse-spark-1.3-contributor", &plain)
	museAttachTurnCost(&llmtypes.GenerationInfo{}, "muse-spark-1.3-contributor", nil)
}

type museCaptureLogger struct {
	infos []string
}

func (l *museCaptureLogger) Infof(format string, args ...any) {
	l.infos = append(l.infos, fmt.Sprintf(format, args...))
}
func (l *museCaptureLogger) Errorf(string, ...any) {}
func (l *museCaptureLogger) Debugf(string, ...any) {}

func hasFlagValue(argv []string, flag, value string) bool {
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == flag && argv[i+1] == value {
			return true
		}
	}
	return false
}

// Regression for #5125: omitting --model when model == DefaultModelID let Muse
// fall back to its own CLI default (muse-wonder-1.0) instead of Spark. Every
// non-echo lane and resume path must pass the concrete model explicitly.
func TestMuseAlwaysPassesConcreteModelAcrossLanes(t *testing.T) {
	t.Setenv(EnvMuseCLIExecProvider, "meta")
	for _, configured := range []string{"", "muse-cli", DefaultModelID, "muse-ember-1.0"} {
		want := configured
		if want == "" || want == "muse-cli" {
			want = DefaultModelID
		}
		if want == "muse-ember-1.0" {
			want = "muse-ember-1.1"
		}
		adapter := NewMuseCLIAdapter("", configured, museTestLogger{})
		opts := &llmtypes.CallOptions{}

		mspArgs := adapter.museMSPLaunchArgs(opts)
		if !hasFlagValue(mspArgs, "--model", want) {
			t.Fatalf("configured=%q: msp args %v missing --model %s", configured, mspArgs, want)
		}
		startParams := museMSPStartParams("/work", "meta", adapter.resolvedModel(opts))
		if startParams["modelId"] != want {
			t.Fatalf("configured=%q: session/start modelId = %v, want %s", configured, startParams["modelId"], want)
		}
		resumeParams := museMSPResumeParams("sess-1", "meta", adapter.resolvedModel(opts))
		if resumeParams["modelId"] != want {
			t.Fatalf("configured=%q: session/resume modelId = %v, want %s", configured, resumeParams["modelId"], want)
		}
		execArgs := museExecArgv("meta", adapter.resolvedModel(opts), "sess-1", "", false)
		if !hasFlagValue(execArgs, "--model", want) {
			t.Fatalf("configured=%q: exec args %v missing --model %s", configured, execArgs, want)
		}
		tuiArgs := museTUIArgv("meta", adapter.resolvedModel(opts), "", nil, nil)
		if !hasFlagValue(tuiArgs, "--model", want) {
			t.Fatalf("configured=%q: bounded tui args %v missing --model %s", configured, tuiArgs, want)
		}
		pArgs := musePersistentTUIArgv("meta", adapter.resolvedModel(opts), "/work", "", nil, false, nil)
		resumeCmd := musePersistentTUICommand("/cfg", "/data", "sess-1", pArgs)
		if !hasFlagValue(resumeCmd, "--model", want) || !slices.Contains(resumeCmd, "resume") {
			t.Fatalf("configured=%q: persistent resume cmd %v missing resume/--model %s", configured, resumeCmd, want)
		}
	}

	// Echo test provider takes no --model flag or modelId param.
	t.Setenv(EnvMuseCLIExecProvider, "echo")
	echoAdapter := NewMuseCLIAdapter("", DefaultModelID, museTestLogger{})
	if slices.Contains(echoAdapter.museMSPLaunchArgs(&llmtypes.CallOptions{}), "--model") {
		t.Fatal("echo provider must not receive --model in msp args")
	}
	if _, has := museMSPStartParams("/work", "echo", DefaultModelID)["modelId"]; has {
		t.Fatal("echo provider must not receive modelId in session/start")
	}
	if _, has := museMSPResumeParams("sess-1", "echo", DefaultModelID)["modelId"]; has {
		t.Fatal("echo provider must not receive modelId in session/resume")
	}
	if slices.Contains(museExecArgv("echo", DefaultModelID, "", "", false), "--model") {
		t.Fatal("echo provider must not receive --model in exec args")
	}
	if slices.Contains(museTUIArgv("echo", DefaultModelID, "", nil, nil), "--model") {
		t.Fatal("echo provider must not receive --model in tui args")
	}
}

// Regression for #5125: foreground responses must record the actual model Muse
// ran (even when unpriced) and log a structured mismatch line when it differs
// from the requested model.
func TestMuseActualModelLedgerAndMismatchLog(t *testing.T) {
	t.Setenv(EnvMuseCLIExecProvider, "meta")

	// session.jsonl reader prefers run's model_completed over session_metadata.
	logPath := filepath.Join(t.TempDir(), "session.jsonl")
	raw := strings.Join([]string{
		`{"payload_type":"runtime.session","payload":{"kind":"session_start_intake_v4","payload":{"session_metadata":{"model_id":"muse-wonder-1.0"}}}}`,
		`{"payload_type":"runtime.session","payload":{"kind":"run","run_id":"run-1","event":{"kind":"model_completed","model":"muse-wonder-1.0"}}}`,
		`{"payload_type":"runtime.session","payload":{"kind":"run","run_id":"run-2","event":{"kind":"model_completed","model":"muse-spark-1.3-contributor"}}}`,
	}, "\n")
	if err := os.WriteFile(logPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readMuseTranscriptModel(logPath, "run-1"); got != "muse-wonder-1.0" {
		t.Fatalf("run-1 model = %q, want muse-wonder-1.0", got)
	}
	if got := readMuseTranscriptModel(logPath, "run-2"); got != "muse-spark-1.3-contributor" {
		t.Fatalf("run-2 model = %q, want muse-spark-1.3-contributor", got)
	}
	if got := readMuseTranscriptModel(logPath, "run-missing"); got != "muse-wonder-1.0" {
		t.Fatalf("fallback session_metadata model = %q, want muse-wonder-1.0", got)
	}

	// MSP response records actual unpriced model and emits mismatch log.
	logger := &museCaptureLogger{}
	adapter := NewMuseCLIAdapter("", DefaultModelID, logger)
	sess := &museMSPSession{sessionID: "sess-wonder", workdir: "/work", requestedModel: DefaultModelID}
	resp := adapter.museMSPResponse(sess, "ok", "ok", "muse-wonder-1.0", 1000, 100, 0, 0)
	gi := resp.Choices[0].GenerationInfo
	if got, _ := gi.Additional["cost_model_id"].(string); got != "muse-wonder-1.0" {
		t.Fatalf("msp cost_model_id = %q, want muse-wonder-1.0", got)
	}
	if got, _ := gi.Additional["muse_effective_model"].(string); got != "muse-wonder-1.0" {
		t.Fatalf("msp muse_effective_model = %q, want muse-wonder-1.0", got)
	}
	if _, has := gi.Additional["cost_usd_estimated"]; has {
		t.Fatal("unpriced actual model must not fabricate cost_usd_estimated")
	}
	if len(logger.infos) != 1 || !strings.Contains(logger.infos[0], "[MUSE] event=model_mismatch") ||
		!strings.Contains(logger.infos[0], "requested=muse-spark-1.3-contributor") ||
		!strings.Contains(logger.infos[0], "actual=muse-wonder-1.0") {
		t.Fatalf("mismatch logs = %v, want single [MUSE] event=model_mismatch", logger.infos)
	}

	// Matching model stays quiet and prices Spark normally.
	logger.infos = nil
	respOK := adapter.museMSPResponse(sess, "ok", "ok", DefaultModelID, 1000, 100, 0, 0)
	if len(logger.infos) != 0 {
		t.Fatalf("matching model emitted unexpected mismatch log: %v", logger.infos)
	}
	if got, _ := respOK.Choices[0].GenerationInfo.Additional["cost_model_id"].(string); got != DefaultModelID {
		t.Fatalf("matching cost_model_id = %q, want %s", got, DefaultModelID)
	}
	if cost, _ := respOK.Choices[0].GenerationInfo.Additional["cost_usd_estimated"].(float64); cost <= 0 {
		t.Fatalf("matching Spark turn cost = %v, want > 0", cost)
	}
}
