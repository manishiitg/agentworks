package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/voicestt"
	unifiedevents "github.com/manishiitg/mcpagent/events"
)

// Voice Vocabulary (#7978) phase 2: single changes to a list (from the app's
// save prompts, Keep on an underline, and the voice_vocabulary tool), the
// learn-from-fix suggestions, and the tool itself. Every save is the person's
// own click or their agent acting on their yes; nothing is learned silently.

const voiceVocabMaxKeep = 200

// voiceVocabChange is one change to a list.
type voiceVocabChange struct {
	Op        string               `json:"op"`    // add | remove | keep | unkeep | dismiss
	Scope     string               `json:"scope"` // personal | project
	Workspace string               `json:"workspace"`
	Words     []voicestt.VocabTerm `json:"words"`
	Phrase    string               `json:"phrase"`
	Source    string               `json:"source"` // manual | chip | sent_edit | undo | prepare | chat
}

type voiceVocabRefusal struct {
	status  int
	reason  string
	message string
}

func voiceVocabRefuse(user, scope, project, reason string, status int, message string) *voiceVocabRefusal {
	log.Printf("[VOICE] event=vocab_refused user=%s scope=%s project=%q reason=%s", user, scope, project, reason)
	return &voiceVocabRefusal{status: status, reason: reason, message: message}
}

// mergeVoiceTerms adds words (merging sounds-likes into an existing word, and
// taking the new spelling when only its case changed) or removes them (a word
// with sounds_like removes just those sounds-likes).
func mergeVoiceTerms(current, words []voicestt.VocabTerm, remove bool, source string) (next []voicestt.VocabTerm, added, updated, removed int) {
	next = append([]voicestt.VocabTerm{}, current...)
	find := func(text string) int {
		for i, t := range next {
			if strings.EqualFold(t.Text, text) {
				return i
			}
		}
		return -1
	}
	for _, w := range words {
		text := strings.Join(strings.Fields(w.Text), " ")
		if text == "" {
			continue
		}
		i := find(text)
		if remove {
			if i < 0 {
				continue
			}
			if len(w.SoundsLike) == 0 {
				next = append(next[:i], next[i+1:]...)
				removed++
				continue
			}
			var kept []string
			for _, s := range next[i].SoundsLike {
				if !containsFold(w.SoundsLike, s) {
					kept = append(kept, s)
				}
			}
			if len(kept) != len(next[i].SoundsLike) {
				next[i].SoundsLike = kept
				updated++
			}
			continue
		}
		if i < 0 {
			next = append(next, voicestt.VocabTerm{Text: text, SoundsLike: w.SoundsLike, Source: source})
			added++
			continue
		}
		changed := next[i].Text != text
		next[i].Text = text
		sl := append([]string{}, next[i].SoundsLike...)
		for _, s := range w.SoundsLike {
			if !containsFold(sl, s) && !strings.EqualFold(strings.TrimSpace(s), text) {
				sl = append(sl, s)
				changed = true
			}
		}
		next[i].SoundsLike = sl
		if changed {
			updated++
		}
	}
	return next, added, updated, removed
}

// changeVoiceVocabulary applies one change for user and logs it.
func changeVoiceVocabulary(ctx context.Context, user string, c voiceVocabChange) (map[string]any, *voiceVocabRefusal) {
	source := strings.TrimSpace(c.Source)
	if source == "" {
		source = "manual"
	}
	switch c.Op {
	case "dismiss":
		log.Printf("[VOICE] event=vocab_suggest_dismissed user=%s source=%s", user, source)
		return map[string]any{"ok": true}, nil
	case "keep", "unkeep":
		phrase := strings.Join(strings.Fields(c.Phrase), " ")
		if phrase == "" || len([]rune(phrase)) > voiceVocabMaxChars {
			return nil, voiceVocabRefuse(user, "personal", "", "invalid_term", http.StatusBadRequest, "Say which words to leave as heard.")
		}
		voiceVocabMu.Lock()
		defer voiceVocabMu.Unlock()
		v := loadPersonalVoiceVocab(ctx, user)
		keep := []string{}
		for _, k := range v.Keep {
			if !strings.EqualFold(k, phrase) {
				keep = append(keep, k)
			}
		}
		if c.Op == "keep" {
			if len(keep) >= voiceVocabMaxKeep {
				return nil, voiceVocabRefuse(user, "personal", "", "limit_reached", http.StatusBadRequest, "Your never-change list is full. Remove some in Settings → Voice.")
			}
			keep = append(keep, phrase)
		}
		v.Keep = keep
		raw, _ := json.Marshal(v)
		if err := writeRawFileToWorkspace(ctx, personalVoiceVocabPath(user), string(raw)); err != nil {
			log.Printf("[VOICE] event=vocab_refused user=%s scope=personal reason=write_failed err=%v", user, err)
			return nil, &voiceVocabRefusal{status: http.StatusInternalServerError, reason: "write_failed", message: "Couldn't save that. Try again."}
		}
		log.Printf("[VOICE] event=vocab_saved user=%s scope=personal source=%s op=%s keep=%d", user, source, c.Op, len(v.Keep))
		return map[string]any{"keep": v.Keep}, nil
	case "add", "remove":
	default:
		return nil, &voiceVocabRefusal{status: http.StatusBadRequest, reason: "invalid_op", message: "Use add, remove, keep or unkeep."}
	}

	voiceVocabMu.Lock()
	defer voiceVocabMu.Unlock()
	scope := c.Scope
	if scope == "" {
		scope = "personal"
	}
	var current []voicestt.VocabTerm
	root, project := "", ""
	switch scope {
	case "personal":
		current = loadPersonalVoiceVocab(ctx, user).Terms
	case "project":
		var ok bool
		root, ok = projectVoiceVocabRoot(c.Workspace)
		if !ok {
			return nil, voiceVocabRefuse(user, scope, "", "no_project", http.StatusBadRequest, "Open a chat in a project to change its words, or save to Just me.")
		}
		project = strings.TrimPrefix(root, crewSharedRootName+"/")
		canRead, canEdit := projectVoiceVocabAccess(ctx, user, root)
		if !canRead {
			return nil, voiceVocabRefuse(user, scope, project, "no_project_access", http.StatusForbidden, "You can't open that project. Save these words to Just me instead.")
		}
		if !canEdit {
			return nil, voiceVocabRefuse(user, scope, project, "project_vocab_read_only", http.StatusForbidden, "Only people who work in this project can change its list. Save these words to Just me instead.")
		}
		current = loadProjectVoiceVocab(ctx, root).Terms
	default:
		return nil, &voiceVocabRefusal{status: http.StatusBadRequest, reason: "invalid_scope", message: "Choose Just me or This project."}
	}
	merged, added, updated, removed := mergeVoiceTerms(current, c.Words, c.Op == "remove", source)
	next, problem := cleanVoiceVocabTerms(merged)
	if problem != "" {
		reason := "invalid_term"
		if len(merged) > voiceVocabMaxTerms {
			reason = "limit_reached"
		}
		return nil, voiceVocabRefuse(user, scope, project, reason, http.StatusBadRequest, problem)
	}
	var raw []byte
	path := personalVoiceVocabPath(user)
	if scope == "personal" {
		v := loadPersonalVoiceVocab(ctx, user)
		v.Terms = next
		raw, _ = json.Marshal(v)
	} else {
		raw, _ = json.Marshal(projectVoiceVocab{Terms: next})
		path = root + "/" + voiceVocabFile
	}
	if err := writeRawFileToWorkspace(ctx, path, string(raw)); err != nil {
		log.Printf("[VOICE] event=vocab_refused user=%s scope=%s project=%q reason=write_failed err=%v", user, scope, project, err)
		return nil, &voiceVocabRefusal{status: http.StatusInternalServerError, reason: "write_failed", message: "Couldn't save the words. Try again."}
	}
	log.Printf("[VOICE] event=vocab_saved user=%s scope=%s project=%q source=%s op=%s added=%d updated=%d removed=%d terms=%d",
		user, scope, project, source, c.Op, added, updated, removed, len(next))
	return map[string]any{"scope": scope, "added": added, "updated": updated, "removed": removed, "terms": len(next)}, nil
}

// handleVoiceVocabularySuggest is POST /api/voice/vocabulary/suggest
// {"before","after","workspace","source"}: the spelling fixes in the person's
// edit of dictated text that are worth offering to save. The text is compared
// and dropped, never stored or logged.
func (api *StreamingAPI) handleVoiceVocabularySuggest(w http.ResponseWriter, r *http.Request) {
	user := GetUserIDFromContext(r.Context())
	empty := map[string]any{"suggestions": []voicestt.VocabSuggestion{}}
	if !voiceVocabularyEnabled() || strings.TrimSpace(user) == "" {
		writeVoiceJSON(w, http.StatusOK, empty)
		return
	}
	var body struct {
		Before    string `json:"before"`
		After     string `json:"after"`
		Workspace string `json:"workspace"`
		Source    string `json:"source"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128*1024)).Decode(&body); err != nil {
		writeVoiceJSON(w, http.StatusBadRequest, map[string]string{"error": "That text could not be read."})
		return
	}
	found := voicestt.SuggestFixes(body.Before, body.After)
	if len(found) == 0 {
		writeVoiceJSON(w, http.StatusOK, empty)
		return
	}
	ctx := r.Context()
	personal := loadPersonalVoiceVocab(ctx, user)
	lists := [][]voicestt.VocabTerm{personal.Terms}
	projectWorkspace, project, canEditProject := "", "", false
	if root, ok := projectVoiceVocabRoot(body.Workspace); ok {
		if canRead, canEdit := projectVoiceVocabAccess(ctx, user, root); canRead {
			lists = append(lists, loadProjectVoiceVocab(ctx, root).Terms)
			projectWorkspace, project, canEditProject = root, strings.TrimPrefix(root, crewSharedRootName+"/"), canEdit
		}
	}
	// Skip fixes the lists already make.
	known := voicestt.NewVocabMatcher(lists, false, nil)
	out := []voicestt.VocabSuggestion{}
	for _, s := range found {
		if got, _ := known.Apply(s.Heard); got == s.Term {
			continue
		}
		out = append(out, s)
	}
	source := strings.TrimSpace(body.Source)
	if source != "sent_edit" {
		source = "chip"
	}
	log.Printf("[VOICE] event=vocab_suggest user=%s project=%q source=%s found=%d shown=%d", user, project, source, len(found), len(out))
	writeVoiceJSON(w, http.StatusOK, map[string]any{"suggestions": out, "project_workspace": projectWorkspace, "can_save_project": canEditProject})
}

// voiceVocabularyToolDefinition is the voice_vocabulary tool (settings
// action=voice_vocabulary). Only offered while the alpha is on.
func voiceVocabularyToolDefinition(add func(string, string, bool, bool, map[string]any, ...string)) {
	if !voiceVocabularyEnabled() {
		return
	}
	add("voice_vocabulary", "Voice words (alpha): names and project terms dictation should always spell one way, each with how speech-to-text mishears it (sounds-likes, e.g. Fluxboard: flux board, flux bored). voice_op=list shows the person's own list (Just me) and, with crew_id, the project's list. add saves words and merges new sounds-likes into existing ones; remove deletes words, or only the sounds-likes given. voice_list is me (default) or project (only people who work in it may change it). Propose words and get the person's yes before add; only names, coined words, acronyms and mixed-case terms, never ordinary English.", true, false, map[string]any{
		"voice_op":   map[string]any{"type": "string", "enum": []any{"list", "add", "remove"}},
		"voice_list": map[string]any{"type": "string", "enum": []any{"me", "project"}, "description": "Which list add/remove changes: me (Just me, the default) or project."},
		"words": map[string]any{"type": "array", "maxItems": voiceVocabMaxTerms, "description": "Words to add or remove.", "items": map[string]any{
			"type": "object", "additionalProperties": false, "required": []any{"text"},
			"properties": map[string]any{
				"text":        externalString("The correct spelling, e.g. Fluxboard."),
				"sounds_like": map[string]any{"type": "array", "maxItems": voiceVocabMaxSoundsLike, "items": map[string]any{"type": "string"}, "description": "How dictation writes it, e.g. flux board."},
			},
		}},
		"crew_id": externalString("Project ID from workspace action=list."),
		"source":  map[string]any{"type": "string", "enum": []any{"chat", "prepare"}, "description": "prepare when saving a reviewed Prepare with agent list; chat otherwise."},
	}, "voice_op")
}

// voiceVocabularyToolCall runs the tool for user. boundRoot is the calling
// chat's own project ("Crew/<id>") when the server knows it.
func (api *StreamingAPI) voiceVocabularyToolCall(ctx context.Context, user string, args map[string]any, boundRoot string) (map[string]any, *voiceVocabRefusal) {
	if !voiceVocabularyEnabled() {
		return nil, &voiceVocabRefusal{status: http.StatusNotFound, reason: "feature_off", message: "Voice words are not switched on here."}
	}
	var req struct {
		Op     string               `json:"voice_op"`
		List   string               `json:"voice_list"`
		Words  []voicestt.VocabTerm `json:"words"`
		CrewID string               `json:"crew_id"`
		Source string               `json:"source"`
	}
	data, _ := json.Marshal(args)
	if json.NewDecoder(bytes.NewReader(data)).Decode(&req) != nil {
		return nil, &voiceVocabRefusal{status: http.StatusBadRequest, reason: "invalid_arguments", message: "Use the offered voice_vocabulary fields."}
	}
	root := boundRoot
	if id := strings.TrimSpace(req.CrewID); id != "" {
		crew, _, _, ok := api.externalCrewResolve(ctx, GetUserFromContext(ctx), id)
		if !ok {
			return nil, voiceVocabRefuse(user, "project", id, "no_project_access", http.StatusNotFound, "You can't open that project. Use an ID from workspace action=list, or save to Just me.")
		}
		root = crew.Binding.WorkspacePath
	}
	switch req.Op {
	case "list":
		personal := loadPersonalVoiceVocab(ctx, user)
		out := map[string]any{"just_me": personal.Terms, "never_change": personal.Keep, "sound_alike": !personal.SoundAlikeOff}
		if r, ok := projectVoiceVocabRoot(root); ok {
			if canRead, canEdit := projectVoiceVocabAccess(ctx, user, r); canRead {
				out["project"] = map[string]any{"terms": loadProjectVoiceVocab(ctx, r).Terms, "can_change": canEdit}
			}
		}
		return out, nil
	case "add", "remove":
		scope := "personal"
		if req.List == "project" {
			scope = "project"
			if root == "" {
				return nil, voiceVocabRefuse(user, scope, "", "no_project", http.StatusBadRequest, "Add crew_id (workspace action=list shows it) to change a project's words, or use voice_list=me.")
			}
		}
		source := req.Source
		if source != "prepare" {
			source = "chat"
		}
		return changeVoiceVocabulary(ctx, user, voiceVocabChange{Op: req.Op, Scope: scope, Workspace: root, Words: req.Words, Source: source})
	default:
		return nil, &voiceVocabRefusal{status: http.StatusBadRequest, reason: "invalid_op", message: "Use voice_op list, add or remove."}
	}
}

// externalVoiceVocabulary is the MCP/bridge entry for voice_vocabulary.
func (api *StreamingAPI) externalVoiceVocabulary(w http.ResponseWriter, r *http.Request, args map[string]any) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || claims.UserID == "" {
		externalError(w, http.StatusUnauthorized, "unauthorized", "Sign in to change voice words.")
		return
	}
	out, refusal := api.voiceVocabularyToolCall(r.Context(), claims.UserID, args, "")
	if refusal != nil {
		externalErrorWithReason(w, refusal.status, "refused", refusal.reason, refusal.message)
		return
	}
	writeVoiceJSON(w, http.StatusOK, out)
}

// prepareUserMessageDictated is an event store preparer: it marks a stored
// user message that was dictated (the server added the dictation note to it)
// with metadata.dictated, so Edit can offer to save the person's spelling
// fixes (#7978).
func prepareUserMessageDictated(event *events.Event) {
	if event == nil || event.Type != string(unifiedevents.UserMessage) || event.Data == nil {
		return
	}
	message, ok := event.Data.Data.(*unifiedevents.UserMessageEvent)
	if !ok || message == nil || !strings.Contains(message.Content, dictatedTurnContextNote) {
		return
	}
	if message.Metadata == nil {
		message.Metadata = map[string]interface{}{}
	}
	message.Metadata["dictated"] = true
}
