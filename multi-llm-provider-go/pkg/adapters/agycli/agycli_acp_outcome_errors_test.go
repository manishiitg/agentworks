package agycli

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/llmerrors"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/acpcli"
)

// T3 Code #33596 and #39869: a gateway error with an HTTP status line, and agy 1.5's "STATUS (code NNN): message",
// fail the turn with the error's own message instead of a generic one.
func TestAgyACPErrorsShowTheirOwnMessage(t *testing.T) {
	now := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		carrier, want string
		kind          llmerrors.Kind
		status        int
	}{
		{"Error 502, Message: Bad Gateway: Failed to connect to backend API, Status: 502 Bad Gateway, Details: []\nThe model is currently unreachable.", "Antigravity stopped this turn: Bad Gateway: Failed to connect to backend API (502 Bad Gateway).", llmerrors.KindServerError, 502},
		{"UNAVAILABLE (code 503): The service is currently unavailable.", "Antigravity stopped this turn: The service is currently unavailable (503 UNAVAILABLE).", llmerrors.KindServerError, 503},
		{"Error 400, Message: Request contains an invalid argument., Status: INVALID_ARGUMENT, Details: []", "Antigravity stopped this turn: Request contains an invalid argument (400 INVALID_ARGUMENT).", llmerrors.KindInvalidRequest, 400},
		{"PERMISSION_DENIED (code 403): The caller does not have permission", "Antigravity stopped this turn: The caller does not have permission (403 PERMISSION_DENIED).", llmerrors.KindAuth, 403},
	} {
		err := agyACPOutcomeError("example-model", "end_turn", tc.carrier, now)
		var failure *llmerrors.Error
		if !errors.As(err, &failure) || failure.Err.Error() != tc.want || failure.Kind != tc.kind || failure.Status != tc.status {
			t.Fatalf("%q -> %v, want %q (%s %d)", tc.carrier, err, tc.want, tc.kind, tc.status)
		}
	}
	// Quota and the rejected-key wording keep their own messages.
	if err := agyACPOutcomeError("example-model", "", "Error 429, Message: exhausted, Status: RESOURCE_EXHAUSTED reason:QUOTA_EXHAUSTED", now); !strings.Contains(err.Error(), "quota") {
		t.Fatalf("quota lost its message: %v", err)
	}
	if err := agyACPOutcomeError("example-model", "", "Error 400, Message: API key not valid. Please pass a valid API key., Status: INVALID_ARGUMENT", now); !strings.Contains(err.Error(), "API key was rejected") {
		t.Fatalf("bad key lost its message: %v", err)
	}
	// A failed prompt carrying a gateway error, and one with only a 5xx code, show the real text.
	rpc := agyACPRPCFailure("example-model", "native", &acpcli.RPCError{Code: -32603, Message: "Error 502, Message: Bad Gateway, Status: 502 Bad Gateway"})
	if llmerrors.KindOf(rpc) != llmerrors.KindServerError || !strings.Contains(rpc.Error(), "Bad Gateway") {
		t.Fatalf("rpc gateway error = %v", rpc)
	}
	if plain := agyACPRPCFailure("example-model", "native", &acpcli.RPCError{Code: 503, Message: "backend overloaded"}); !strings.Contains(plain.Error(), "backend overloaded (503)") || !llmerrors.IsRetryable(plain) {
		t.Fatalf("rpc 503 = %v", plain)
	}
}

// T3 Code #39869: a 404 after the model already answered in this turn is transient (retryable, resent once as
// "continue"); before any answer it is an unknown or unentitled model and fails as before.
func TestAgyACPMidTurn404IsResumable(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".gemini", "antigravity-cli", "conversations")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "native.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TABLE steps(idx INTEGER PRIMARY KEY,step_type INTEGER,status INTEGER,step_payload BLOB)`); err != nil {
		t.Fatal(err)
	}
	insert := func(idx, typ int, payload string) {
		t.Helper()
		if _, err := db.Exec(`INSERT INTO steps VALUES(?,?,3,?)`, idx, typ, []byte(payload)); err != nil {
			t.Fatal(err)
		}
	}
	const notFound = "Error 404, Message: Requested entity was not found., Status: NOT_FOUND, Details: []"
	insert(0, agyStepAssistant, "an earlier turn's reply")
	watch := beginAgyACPOutcome(home, "native")
	insert(1, agyStepUser, "write it")
	insert(2, agyStepExecutorError, notFound)
	early := watch.failure("example-model", "end_turn")
	var resumable acpcli.ResumableFailure
	if errors.As(early, &resumable) || llmerrors.KindOf(early) != llmerrors.KindInvalidRequest {
		t.Fatalf("404 before the model answered = %v, want a plain request error", early)
	}

	watch = beginAgyACPOutcome(home, "native")
	insert(3, agyStepUser, "write it")
	insert(4, agyStepAssistant, "Starting.")
	insert(5, agyStepExecutorError, notFound)
	mid := watch.failure("example-model", "end_turn")
	if !errors.As(mid, &resumable) || resumable.ResumeWith() != "continue" || !llmerrors.IsRetryable(mid) || !errors.As(mid, new(*llmerrors.Error)) {
		t.Fatalf("mid-turn 404 = %v, want resumable and retryable", mid)
	}
	if !strings.Contains(mid.Error(), "Requested entity was not found") {
		t.Fatalf("mid-turn 404 lost its message: %v", mid)
	}
}

// A bare 400 INVALID_ARGUMENT after the model already answered in this turn is a one-off rejection: resent once as
// "continue". Before any answer, and a rejected API key, it fails as before.
func TestAgyACPMidTurnInvalidArgumentIsResumable(t *testing.T) {
	const invalid = "Error 400, Message: Request contains an invalid argument., Status: INVALID_ARGUMENT, Details: []"
	now := time.Now()
	var resumable acpcli.ResumableFailure
	if early := agyACPOutcomeErrorAfter("example-model", "end_turn", invalid, now, false); errors.As(early, &resumable) || llmerrors.KindOf(early) != llmerrors.KindInvalidRequest {
		t.Fatalf("400 before the model answered = %v, want a plain request error", early)
	}
	mid := agyACPOutcomeErrorAfter("example-model", "end_turn", invalid, now, true)
	if !errors.As(mid, &resumable) || resumable.ResumeWith() != "continue" || !llmerrors.IsRetryable(mid) {
		t.Fatalf("mid-turn 400 INVALID_ARGUMENT = %v, want resumable and retryable", mid)
	}
	if !strings.Contains(mid.Error(), "Request contains an invalid argument") {
		t.Fatalf("mid-turn 400 lost its message: %v", mid)
	}
	key := "Error 400, Message: API key not valid. Please pass a valid API key., Status: INVALID_ARGUMENT, Details: [reason:API_KEY_INVALID]"
	if failure := agyACPOutcomeErrorAfter("example-model", "end_turn", key, now, true); errors.As(failure, &resumable) || llmerrors.KindOf(failure) != llmerrors.KindAuth {
		t.Fatalf("rejected key mid-turn = %v, want an auth error that is not resent", failure)
	}
	keyNoDetails := "Error 400, Message: API key not valid. Please pass a valid API key., Status: INVALID_ARGUMENT"
	if failure := agyACPOutcomeErrorAfter("example-model", "end_turn", keyNoDetails, now, true); errors.As(failure, &resumable) || llmerrors.KindOf(failure) != llmerrors.KindAuth {
		t.Fatalf("rejected key without details mid-turn = %v, want an auth error that is not resent", failure)
	}
	for _, media := range []string{
		"INVALID_ARGUMENT (code 400): Unable to process input: the file or media data is empty, corrupted, or malformed.",
		"Error 400, Message: Unable to process input: the file or media data is empty, corrupted, or malformed., Status: INVALID_ARGUMENT, Details: []",
	} {
		failure := agyACPOutcomeErrorAfter("example-model", "end_turn", media, now, true)
		if errors.As(failure, &resumable) || llmerrors.KindOf(failure) != llmerrors.KindInvalidRequest || llmerrors.IsRetryable(failure) {
			t.Fatalf("unreadable media mid-turn (%q) = %v, want non-retryable invalid_request", media, failure)
		}
		if !strings.Contains(failure.Error(), "password-protected PDF") || !strings.Contains(failure.Error(), "Rewind or fork") {
			t.Fatalf("unreadable media error missing actionable hint: %v", failure)
		}
	}
}
