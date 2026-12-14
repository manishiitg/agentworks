package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/voicestt"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspaceref"
)

// Voice Vocabulary (#7978): names and project terms dictation must spell a
// particular way. Two lists: the person's own ("Just me", in their
// preferences folder) and the project's ("This project", in the project's
// folder). Matching runs in the voice stream (pkg/voicestt/vocab.go).
//
// Local-only alpha (owner, 14 Dec): on only when AGENTWORKS_VOICE_VOCABULARY=1
// AND this is a local installation (Mac app or run from source). Servers
// ignore the switch. Off means no Settings card, no stream matching, and the
// API refuses.

const (
	voiceVocabMaxTerms      = 500
	voiceVocabMaxSoundsLike = 8
	voiceVocabMaxChars      = 64
	voiceVocabFile          = "voice-vocabulary.json"
)

var voiceVocabFeatureLogOnce sync.Once

func voiceVocabularyEnabled() bool {
	flag := strings.TrimSpace(strings.ToLower(os.Getenv("AGENTWORKS_VOICE_VOCABULARY")))
	on := flag == "1" || flag == "true"
	local := IsLocalMode()
	enabled := on && local
	voiceVocabFeatureLogOnce.Do(func() {
		reason := "on"
		if !on {
			reason = "flag_off"
		} else if !local {
			reason = "not_local"
		}
		log.Printf("[VOICE] event=vocab_feature enabled=%t reason=%s", enabled, reason)
	})
	return enabled
}

type personalVoiceVocab struct {
	Terms []voicestt.VocabTerm `json:"terms"`
	// SoundAlikeOff turns off "Also catch close sound-alikes" (on by default).
	SoundAlikeOff bool `json:"sound_alike_off,omitempty"`
	// Keep lists heard phrases the person chose never to change.
	Keep []string `json:"keep,omitempty"`
}

type projectVoiceVocab struct {
	Terms []voicestt.VocabTerm `json:"terms"`
}

var voiceVocabMu sync.Mutex

func personalVoiceVocabPath(user string) string {
	return filepath.ToSlash(filepath.Join(workspaceref.PhysicalPath(user, "preferences"), voiceVocabFile))
}

// projectVoiceVocabRoot accepts only a project root ("Crew/<project>").
func projectVoiceVocabRoot(workspace string) (string, bool) {
	root := strings.Trim(path.Clean("/"+strings.TrimSpace(workspace)), "/")
	parts := strings.Split(root, "/")
	if len(parts) != 2 || parts[0] != crewSharedRootName || parts[1] == "" || parts[1] == ".." {
		return "", false
	}
	return root, true
}

func loadPersonalVoiceVocab(ctx context.Context, user string) personalVoiceVocab {
	var v personalVoiceVocab
	if strings.TrimSpace(user) == "" {
		return v
	}
	if raw, ok, err := readFileFromWorkspace(ctx, personalVoiceVocabPath(user)); err == nil && ok {
		_ = json.Unmarshal([]byte(raw), &v)
	}
	return v
}

// projectVoiceVocabAccess reports whether the caller may read and change the
// project's list. Reading needs current access to the project; changing it
// needs to work in it (owner, co-owner or user), not only view it.
func projectVoiceVocabAccess(ctx context.Context, user, root string) (canRead, canEdit bool) {
	if requireCurrentCrewPathAccessFor(ctx, root+"/"+voiceVocabFile, false) != nil {
		return false, false
	}
	role := crewRoleOf(root, user)
	return true, role != crewRoleNone && role != crewRoleReader
}

func loadProjectVoiceVocab(ctx context.Context, root string) projectVoiceVocab {
	var v projectVoiceVocab
	if raw, ok, err := readFileFromWorkspace(ctx, root+"/"+voiceVocabFile); err == nil && ok {
		_ = json.Unmarshal([]byte(raw), &v)
	}
	return v
}

// cleanVoiceVocabTerms trims, drops empties and duplicates, and enforces the
// limits. It returns a plain reason when the list is not valid.
func cleanVoiceVocabTerms(in []voicestt.VocabTerm) ([]voicestt.VocabTerm, string) {
	if len(in) > voiceVocabMaxTerms {
		return nil, fmt.Sprintf("A list can hold up to %d words.", voiceVocabMaxTerms)
	}
	out := make([]voicestt.VocabTerm, 0, len(in))
	seen := map[string]bool{}
	for _, t := range in {
		text := strings.Join(strings.Fields(t.Text), " ")
		if text == "" {
			continue
		}
		if len([]rune(text)) > voiceVocabMaxChars {
			return nil, fmt.Sprintf("\"%s…\" is longer than %d characters.", string([]rune(text)[:20]), voiceVocabMaxChars)
		}
		key := strings.ToLower(text)
		if seen[key] {
			continue
		}
		seen[key] = true
		var sl []string
		slSeen := map[string]bool{key: true}
		for _, s := range t.SoundsLike {
			s = strings.Join(strings.Fields(s), " ")
			if s == "" || slSeen[strings.ToLower(s)] {
				continue
			}
			if len([]rune(s)) > voiceVocabMaxChars {
				return nil, fmt.Sprintf("A sounds-like for %s is longer than %d characters.", text, voiceVocabMaxChars)
			}
			slSeen[strings.ToLower(s)] = true
			sl = append(sl, s)
		}
		if len(sl) > voiceVocabMaxSoundsLike {
			return nil, fmt.Sprintf("%s can have up to %d sounds-likes.", text, voiceVocabMaxSoundsLike)
		}
		out = append(out, voicestt.VocabTerm{Text: text, SoundsLike: sl, Source: strings.TrimSpace(t.Source)})
	}
	return out, ""
}

// voiceVocabFilterFor builds the stream filter for one dictation session, or
// nil when the feature is off or both lists are empty.
func voiceVocabFilterFor(ctx context.Context, user, workspace string) voicestt.TextFilter {
	if !voiceVocabularyEnabled() {
		return nil
	}
	personal := loadPersonalVoiceVocab(ctx, user)
	var project projectVoiceVocab
	projectID := ""
	if root, ok := projectVoiceVocabRoot(workspace); ok {
		if canRead, _ := projectVoiceVocabAccess(ctx, user, root); canRead {
			project = loadProjectVoiceVocab(ctx, root)
			projectID = strings.TrimPrefix(root, crewSharedRootName+"/")
		} else {
			log.Printf("[VOICE] event=vocab_refused user=%s project=%q reason=no_project_access", user, strings.TrimPrefix(root, crewSharedRootName+"/"))
		}
	}
	m := voicestt.NewVocabMatcher([][]voicestt.VocabTerm{personal.Terms, project.Terms}, !personal.SoundAlikeOff, personal.Keep)
	log.Printf("[VOICE] event=vocab_loaded user=%s project=%q personal_terms=%d project_terms=%d sound_alike=%t keep=%d",
		user, projectID, len(personal.Terms), len(project.Terms), !personal.SoundAlikeOff, len(personal.Keep))
	if m.Empty() {
		return nil
	}
	return m
}

type voiceVocabResponse struct {
	Enabled  bool                 `json:"enabled"`
	Personal personalVoiceVocab   `json:"personal"`
	Project  *voiceVocabProjectRO `json:"project,omitempty"`
}

type voiceVocabProjectRO struct {
	Workspace string               `json:"workspace"`
	Terms     []voicestt.VocabTerm `json:"terms"`
	CanEdit   bool                 `json:"can_edit"`
}

// handleVoiceVocabulary is GET and PUT /api/voice/vocabulary.
//
// GET ?workspace=Crew/<project> returns both lists (the project one only when
// the caller can read the project). POST makes one change (voiceVocabChange:
// add/remove words, keep/unkeep a heard phrase, or log a dismissed save
// prompt). PUT saves one whole list:
// {"scope":"personal"|"project","workspace":..., "terms":[...], "sound_alike":bool, "keep":[...], "source":"manual"}.
func (api *StreamingAPI) handleVoiceVocabulary(w http.ResponseWriter, r *http.Request) {
	user := GetUserIDFromContext(r.Context())
	if !voiceVocabularyEnabled() {
		writeVoiceJSON(w, http.StatusOK, voiceVocabResponse{Enabled: false})
		return
	}
	if strings.TrimSpace(user) == "" {
		writeVoiceJSON(w, http.StatusUnauthorized, map[string]string{"error": "Sign in to use voice words."})
		return
	}
	ctx := r.Context()
	if r.Method == http.MethodPut {
		api.saveVoiceVocabulary(w, r, user)
		return
	}
	if r.Method == http.MethodPost {
		var change voiceVocabChange
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024)).Decode(&change); err != nil {
			writeVoiceJSON(w, http.StatusBadRequest, map[string]string{"error": "That change could not be read."})
			return
		}
		out, refusal := changeVoiceVocabulary(ctx, user, change)
		if refusal != nil {
			writeVoiceJSON(w, refusal.status, map[string]string{"error": refusal.message, "reason": refusal.reason})
			return
		}
		writeVoiceJSON(w, http.StatusOK, out)
		return
	}
	resp := voiceVocabResponse{Enabled: true, Personal: loadPersonalVoiceVocab(ctx, user)}
	if resp.Personal.Terms == nil {
		resp.Personal.Terms = []voicestt.VocabTerm{}
	}
	if root, ok := projectVoiceVocabRoot(r.URL.Query().Get("workspace")); ok {
		if canRead, canEdit := projectVoiceVocabAccess(ctx, user, root); canRead {
			p := loadProjectVoiceVocab(ctx, root)
			if p.Terms == nil {
				p.Terms = []voicestt.VocabTerm{}
			}
			resp.Project = &voiceVocabProjectRO{Workspace: root, Terms: p.Terms, CanEdit: canEdit}
		}
	}
	writeVoiceJSON(w, http.StatusOK, resp)
}

func (api *StreamingAPI) saveVoiceVocabulary(w http.ResponseWriter, r *http.Request, user string) {
	ctx := r.Context()
	var body struct {
		Scope      string               `json:"scope"`
		Workspace  string               `json:"workspace"`
		Terms      []voicestt.VocabTerm `json:"terms"`
		SoundAlike *bool                `json:"sound_alike"`
		Keep       []string             `json:"keep"`
		Source     string               `json:"source"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512*1024)).Decode(&body); err != nil {
		writeVoiceJSON(w, http.StatusBadRequest, map[string]string{"error": "That list could not be read."})
		return
	}
	source := strings.TrimSpace(body.Source)
	if source == "" {
		source = "manual"
	}
	terms, problem := cleanVoiceVocabTerms(body.Terms)
	if problem != "" {
		log.Printf("[VOICE] event=vocab_refused user=%s scope=%s reason=invalid_list", user, body.Scope)
		writeVoiceJSON(w, http.StatusBadRequest, map[string]string{"error": problem})
		return
	}
	voiceVocabMu.Lock()
	defer voiceVocabMu.Unlock()
	switch body.Scope {
	case "personal":
		prev := loadPersonalVoiceVocab(ctx, user)
		next := prev
		if body.Terms != nil {
			next.Terms = terms
		}
		if body.SoundAlike != nil {
			next.SoundAlikeOff = !*body.SoundAlike
		}
		if body.Keep != nil {
			next.Keep = body.Keep
		}
		raw, _ := json.Marshal(next)
		if err := writeRawFileToWorkspace(ctx, personalVoiceVocabPath(user), string(raw)); err != nil {
			log.Printf("[VOICE] event=vocab_refused user=%s scope=personal reason=write_failed err=%v", user, err)
			writeVoiceJSON(w, http.StatusInternalServerError, map[string]string{"error": "Couldn't save your words. Try again."})
			return
		}
		log.Printf("[VOICE] event=vocab_saved user=%s scope=personal source=%s terms=%d before=%d sound_alike=%t keep=%d",
			user, source, len(next.Terms), len(prev.Terms), !next.SoundAlikeOff, len(next.Keep))
		writeVoiceJSON(w, http.StatusOK, next)
	case "project":
		root, ok := projectVoiceVocabRoot(body.Workspace)
		if !ok {
			writeVoiceJSON(w, http.StatusBadRequest, map[string]string{"error": "Open a project to change its words."})
			return
		}
		project := strings.TrimPrefix(root, crewSharedRootName+"/")
		canRead, canEdit := projectVoiceVocabAccess(ctx, user, root)
		if !canRead || !canEdit {
			reason := "project_vocab_read_only"
			if !canRead {
				reason = "no_project_access"
			}
			log.Printf("[VOICE] event=vocab_refused user=%s scope=project project=%q reason=%s", user, project, reason)
			writeVoiceJSON(w, http.StatusForbidden, map[string]string{"error": "Only people who work in this project can change its list. You can add these words to Just me instead."})
			return
		}
		prev := loadProjectVoiceVocab(ctx, root)
		raw, _ := json.Marshal(projectVoiceVocab{Terms: terms})
		if err := writeRawFileToWorkspace(ctx, root+"/"+voiceVocabFile, string(raw)); err != nil {
			log.Printf("[VOICE] event=vocab_refused user=%s scope=project project=%q reason=write_failed err=%v", user, project, err)
			writeVoiceJSON(w, http.StatusInternalServerError, map[string]string{"error": "Couldn't save the project's words. Try again."})
			return
		}
		log.Printf("[VOICE] event=vocab_saved user=%s scope=project project=%q source=%s terms=%d before=%d", user, project, source, len(terms), len(prev.Terms))
		writeVoiceJSON(w, http.StatusOK, projectVoiceVocab{Terms: terms})
	default:
		writeVoiceJSON(w, http.StatusBadRequest, map[string]string{"error": "Choose Just me or This project."})
	}
}
