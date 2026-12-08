package agycli

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/llmerrors"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/acpcli"
)

// agyACPOutcome classifies agy turn failures for the ACP connector: the
// typed stop reason plus this prompt's own error step in agy's conversation
// store (quota, rate limit, server errors and their reset times).
type agyACPOutcome struct{ home string }

func (o agyACPOutcome) BeginTurn(sessionID string) func(model, stopReason string) error {
	return beginAgyACPOutcome(o.home, sessionID).failure
}

// BeginFinished checks, for a prompt that went silent, whether agy's record ends with this turn's reply written and
// done (a planner response, status done, after the turn's floor): agy sometimes never answers session/prompt.
func (o agyACPOutcome) BeginFinished(sessionID string) func() bool {
	return beginAgyACPOutcome(o.home, sessionID).replyFinished
}

func (o agyACPOutcome) RPCFailure(model, sessionID string, err error) error {
	return agyACPRPCFailure(model, sessionID, err)
}

var agyNativeSessionID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// The Go harness renders a Google API error as "Error NNN, Message: ..., Status: X", where X is a gRPC code or an HTTP
// status line such as "502 Bad Gateway" (T3 Code #33596). Antigravity 1.5 with a Google account writes
// "STATUS (code NNN): message" instead (T3 Code #39869).
var agyAPIError = regexp.MustCompile(`(?s)Error (\d{3}), Message: (.*?), Status: ([A-Z_]+|\d{3}[^,\n]*)`)
var agyStatusError = regexp.MustCompile(`(?:^|[^A-Z_])([A-Z_]+) \(code (\d{3})\): ([^\x00-\x1f\x7f]+)`)

// agyAPIErrorParts reads the HTTP status, message and status name from either rendering.
func agyAPIErrorParts(carrier string) (status int, message, name string, ok bool) {
	if match := agyAPIError.FindStringSubmatch(carrier); match != nil {
		status, _ = strconv.Atoi(match[1])
		return status, match[2], match[3], true
	}
	if match := agyStatusError.FindStringSubmatch(carrier); match != nil {
		status, _ = strconv.Atoi(match[2])
		return status, match[3], match[1], true
	}
	return 0, "", "", false
}

// agyErrorText is the error's own message, trimmed to one readable line.
func agyErrorText(message string) string {
	message = strings.Join(strings.Fields(message), " ")
	if runes := []rune(message); len(runes) > 300 {
		message = string(runes[:300]) + "…"
	}
	return strings.TrimSpace(message)
}

// agyResumableError is a failure the native conversation can carry on from: the turn sends "continue" once into the
// same conversation before it fails (T3 Code #39869: a 404 after the model already answered in this turn is a
// transient edge error, not an unknown model). A bare 400 INVALID_ARGUMENT after the model answered is treated the
// same way: Google rejected one model request mid-turn, and "continue" in the same conversation carried on.
type agyResumableError struct{ failure *llmerrors.Error }

func (e agyResumableError) Error() string      { return e.failure.Error() }
func (e agyResumableError) Unwrap() error      { return e.failure }
func (e agyResumableError) ResumeWith() string { return "continue" }

var agyResetStamp = regexp.MustCompile(`\bquotaResetTimeStamp:([0-9TtZz:+.\-]+)`)
var agyResetDelay = regexp.MustCompile(`\b(?:quotaResetDelay|retryDelay):([0-9a-z.µμ]+)`)

// Only typed refusal or this prompt's own error-step payload is an error carrier.
// An assistant discussing quota limits is ordinary text, not a quota verdict.
func agyACPOutcomeError(model, stop, carrier string, now time.Time) error {
	return agyACPOutcomeErrorAfter(model, stop, carrier, now, false)
}

// agyUnreadableMediaInput matches Gemini's 400 INVALID_ARGUMENT when an attached
// file or media payload (such as a password-protected, empty, or corrupted PDF/image)
// cannot be decoded. Retrying in the same conversation will always fail with the same 400.
func agyUnreadableMediaInput(text string) bool {
	lower := strings.ToLower(text)
	return strings.Contains(lower, "file or media data is empty, corrupted, or malformed") ||
		(strings.Contains(lower, "unable to process input") && strings.Contains(lower, "media"))
}

// reachedModel: the model answered within this turn before the error.
func agyACPOutcomeErrorAfter(model, stop, carrier string, now time.Time, reachedModel bool) error {
	quota := stop == "refusal" || strings.Contains(carrier, "reason:QUOTA_EXHAUSTED") || strings.Contains(carrier, "QUOTA_EXHAUSTED")
	if !quota && carrier == "" {
		return nil
	}
	kind, status, message := llmerrors.KindUnknown, 0, "Antigravity stopped this turn because of an error."
	transientNotFound := false
	if code, text, name, ok := agyAPIErrorParts(carrier); ok {
		status = code
		if text := agyErrorText(text); text != "" {
			label := strings.TrimSpace(name)
			if !strings.HasPrefix(label, strconv.Itoa(status)) {
				label = strconv.Itoa(status) + " " + label
			}
			message = fmt.Sprintf("Antigravity stopped this turn: %s (%s).", strings.TrimRight(text, "."), label)
		}
		unreadableMedia := status == 400 && agyUnreadableMediaInput(text)
		badAPIKey := strings.Contains(carrier, "API_KEY_INVALID") || strings.Contains(strings.ToLower(text), "api key not valid")
		// A 404 before the model answered is an unknown or unentitled model; after, a transient edge error. A bare
		// 400 INVALID_ARGUMENT after the model answered is the same kind of one-off rejection (not a bad key or
		// an unreadable file/media attachment already in conversation history).
		transientNotFound = reachedModel && !badAPIKey && !unreadableMedia && (status == 404 ||
			status == 400 && strings.Contains(carrier, "INVALID_ARGUMENT"))
		switch {
		case badAPIKey:
			// Google answers a bad Gemini key with 400 API_KEY_INVALID. It is the account's sign-in, not the request: say so,
			// so the chat reads "This account's API key was rejected. Update this account's key in Providers." instead of a
			// bare "stopped because of an error".
			kind, message = llmerrors.KindAuth, "Antigravity's Gemini API key was rejected: API key not valid."
		case unreadableMedia:
			kind = llmerrors.KindInvalidRequest
			message = "Antigravity could not process an attached file or media (empty, corrupted, malformed, or password-protected PDF). Rewind or fork this chat before that file was read, or extract its text first (400 INVALID_ARGUMENT)."
		case transientNotFound:
			kind = llmerrors.KindServerError
		case status == 429:
			kind = llmerrors.KindRateLimit
		case status >= 500:
			kind = llmerrors.KindServerError
		case status == 401 || status == 403:
			kind = llmerrors.KindAuth
		default:
			kind = llmerrors.KindInvalidRequest
		}
	}
	if quota {
		kind = llmerrors.KindQuotaExhausted
		message = "You have reached your Antigravity quota for this period."
	}
	failure := &llmerrors.Error{Provider: "agy-cli", Model: model, Kind: kind, Status: status, Err: errors.New(message)}
	if match := agyResetStamp.FindStringSubmatch(carrier); match != nil {
		failure.RetryAt, _ = time.Parse(time.RFC3339Nano, match[1])
	}
	if failure.RetryAt.IsZero() {
		if match := agyResetDelay.FindStringSubmatch(carrier); match != nil {
			if delay, err := time.ParseDuration(strings.ReplaceAll(match[1], "μ", "µ")); err == nil && delay > 0 {
				failure.RetryAt = now.Add(delay)
				failure.RetryAfter = delay
			}
		}
	}
	if stop == "refusal" && !strings.Contains(carrier, "QUOTA_EXHAUSTED") && failure.RetryAt.IsZero() {
		failure.Err = errors.New("Antigravity stopped this turn; it may be out of quota.")
	}
	if transientNotFound && !quota {
		return agyResumableError{failure}
	}
	return failure
}

// A pre-prompt floor and unchanged, unlinked native file keep old/foreign errors
// out of the current turn. Read-only SQLite includes the live WAL. No polling.
type agyACPOutcomeWatch struct {
	home, session string
	before        os.FileInfo
	floor         int
	enabled       bool
}

func agyACPConversationFile(home, session string) (string, os.FileInfo, error) {
	if home == "" || !agyNativeSessionID.MatchString(session) {
		return "", nil, errors.New("unscoped native log")
	}
	root, err := filepath.EvalSymlinks(home)
	if err != nil {
		return "", nil, err
	}
	current := root
	for _, part := range []string{".gemini", "antigravity-cli", "conversations", session + ".db"} {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			return filepath.Join(root, ".gemini", "antigravity-cli", "conversations", session+".db"), nil, nil
		}
		if err != nil {
			return "", nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", nil, errors.New("linked native log")
		}
		if part == session+".db" {
			if !info.Mode().IsRegular() {
				return "", nil, errors.New("non-file native log")
			}
			return current, info, nil
		}
		if !info.IsDir() {
			return "", nil, errors.New("non-directory native log")
		}
	}
	return "", nil, errors.New("missing native log")
}
func agyACPOpenLog(path string) (*sql.DB, error) {
	// SQLite may read -wal/-shm companions. Neither may point at another file.
	for _, suffix := range []string{"-wal", "-shm"} {
		if info, err := os.Lstat(path + suffix); err == nil && (!info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0) {
			return nil, errors.New("linked native log companion")
		}
	}
	uri := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}
	if filepath.VolumeName(path) != "" {
		uri.Path = "/" + uri.Path
	}
	return sql.Open("sqlite", uri.String())
}
func beginAgyACPOutcome(home, session string) agyACPOutcomeWatch {
	w := agyACPOutcomeWatch{home: home, session: session, floor: -1}
	path, info, err := agyACPConversationFile(home, session)
	if err != nil {
		log.Printf("[AGY_OUTCOME] session=%s source=unavailable stage=before", session)
		return w
	}
	w.before = info
	if info != nil {
		db, err := agyACPOpenLog(path)
		if err != nil {
			log.Printf("[AGY_OUTCOME] session=%s source=unavailable stage=baseline_open", session)
			return w
		}
		defer db.Close()
		if err = db.QueryRowContext(context.Background(), `SELECT COALESCE(MAX(idx),-1) FROM steps`).Scan(&w.floor); err != nil {
			log.Printf("[AGY_OUTCOME] session=%s source=unavailable stage=baseline", session)
			return w
		}
	}
	w.enabled = true
	return w
}
func (w agyACPOutcomeWatch) failure(model, stop string) error {
	var carrier string
	reachedModel := false
	if w.enabled {
		path, info, err := agyACPConversationFile(w.home, w.session)
		if err == nil && info != nil && (w.before == nil || os.SameFile(w.before, info)) {
			db, err := agyACPOpenLog(path)
			if err == nil {
				var typ int
				var payload []byte
				var answered int
				err = db.QueryRowContext(context.Background(), `SELECT step_type,step_payload FROM steps WHERE idx>? AND ((step_type=? AND status=?) OR step_type IN (?,?)) ORDER BY idx DESC LIMIT 1`, w.floor, agyStepExecutorError, agyStepStatusDone, agyStepAssistant, agyStepToolCall).Scan(&typ, &payload)
				if err == nil && typ == agyStepExecutorError {
					// Whether the model answered within this turn (a planner response after the floor).
					_ = db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM steps WHERE idx>? AND step_type=?`, w.floor, agyStepAssistant).Scan(&answered)
					reachedModel = answered > 0
				}
				_ = db.Close()
				if err == nil && typ == 17 {
					if len(payload) > 16384 {
						payload = payload[:16384]
					}
					carrier = string(payload)
					if carrier == "" {
						carrier = "native type-17 error"
					}
				}
			}
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				log.Printf("[AGY_OUTCOME] session=%s source=unavailable stage=after", w.session)
			}
		} else {
			log.Printf("[AGY_OUTCOME] session=%s source=unavailable stage=identity", w.session)
		}
	}
	failure := agyACPOutcomeErrorAfter(model, stop, carrier, time.Now(), reachedModel)
	if failure != nil {
		reset := ""
		if at := llmerrors.RetryAtOrZero(failure); !at.IsZero() {
			reset = at.UTC().Format(time.RFC3339)
		}
		var resumable acpcli.ResumableFailure
		log.Printf("[AGY_OUTCOME] session=%s kind=%s resumable=%t reached_model=%t retry_at=%s",
			w.session, llmerrors.KindOf(failure), errors.As(failure, &resumable), reachedModel, reset)
	}
	return failure
}

func (w agyACPOutcomeWatch) replyFinished() bool {
	if !w.enabled {
		return false
	}
	path, info, err := agyACPConversationFile(w.home, w.session)
	if err != nil || info == nil || (w.before != nil && !os.SameFile(w.before, info)) {
		return false
	}
	db, err := agyACPOpenLog(path)
	if err != nil {
		return false
	}
	defer db.Close()
	var typ, status int
	if err := db.QueryRowContext(context.Background(), `SELECT step_type,COALESCE(status,-1) FROM steps WHERE idx>? ORDER BY idx DESC LIMIT 1`, w.floor).Scan(&typ, &status); err != nil {
		return false
	}
	finished := typ == agyStepAssistant && status == agyStepStatusDone
	log.Printf("[AGY_OUTCOME] session=%s silent_prompt_check last_step_type=%d status=%d finished=%t", w.session, typ, status, finished)
	return finished
}

func agyACPModelError(model, session string, err error) error {
	if err == nil {
		return nil
	}
	var rpc *acpcli.RPCError
	lower := strings.ToLower(err.Error())
	if errors.As(err, &rpc) && strings.Contains(lower, "model") && (rpc.Code == -32602 || strings.Contains(lower, "unknown") || strings.Contains(lower, "not available") || strings.Contains(lower, "not found") || strings.Contains(lower, "unavailable")) {
		log.Printf("[CLI_MODEL_ERROR] provider=agy-cli session=%s kind=model_not_found", session)
		return &llmerrors.Error{Provider: "agy-cli", Model: model, Kind: llmerrors.KindModelNotFound, Err: fmt.Errorf("Antigravity model %q is not available for this account; pick another model.", model)}
	}
	return err
}

func agyACPRPCFailure(model, session string, err error) error {
	if mapped := agyACPModelError(model, session, err); mapped != err {
		return mapped
	}
	var rpc *acpcli.RPCError
	if !errors.As(err, &rpc) {
		return err
	}
	carrier := rpc.Message + " " + string(rpc.Data)
	// Explicit quota/reset details win over a generic HTTP status (including 429).
	if strings.Contains(carrier, "QUOTA_EXHAUSTED") {
		return agyACPOutcomeError(model, "", carrier, time.Now())
	}
	if _, _, _, ok := agyAPIErrorParts(carrier); ok {
		return agyACPOutcomeError(model, "", carrier, time.Now())
	}
	if rpc.Code == 429 || (rpc.Code >= 500 && rpc.Code < 600) {
		kind := llmerrors.KindServerError
		if rpc.Code == 429 {
			kind = llmerrors.KindRateLimit
		}
		log.Printf("[AGY_OUTCOME] session=%s source=rpc kind=%s status=%d", session, kind, rpc.Code)
		message := "Antigravity could not finish this request."
		if text := agyErrorText(rpc.Message); text != "" {
			message = fmt.Sprintf("Antigravity could not finish this request: %s (%d).", strings.TrimRight(text, "."), rpc.Code)
		}
		return &llmerrors.Error{Provider: "agy-cli", Model: model, Kind: kind, Status: rpc.Code, Err: errors.New(message)}
	}
	return err
}
