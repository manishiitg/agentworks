package server

import (
	"context"
	"encoding/json"
	"log"
	"path/filepath"
	"sync"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspaceref"
)

// chatRepliesPreferences are a person's Replies settings (owner, 29 Nov: "make all per user"): reply style, what to do
// with unrelated work, the summary and next-steps card and whether that card may suggest a goal or a plan first. One
// choice for every chat the person owns, in every project, changed from any chat's mode menu, its tool or MCP.
// Teammates keep their own. Until the person first changes one, each chat keeps what it had saved for itself;
// the first change copies that chat's choices into the person's file.
type chatRepliesPreferences struct {
	ReplyStyle    string `json:"reply_style,omitempty"`
	NextSteps     string `json:"next_steps,omitempty"`
	UnrelatedTask string `json:"unrelated_task,omitempty"`
	// GoalPlanOff stops the card's Start as goal and Plan first answers; they are on unless turned off.
	GoalPlanOff bool `json:"goal_plan_off,omitempty"`
	// SuggestLearningOff stops the card's optional learn pill suggestion (#9152); on unless turned off.
	SuggestLearningOff bool `json:"suggest_learning_off,omitempty"`
	// TrackStepsOff stops asking the agent to keep a to-do list for longer work; on unless turned off.
	TrackStepsOff bool `json:"track_steps_off,omitempty"`
}

var chatRepliesPreferencesMu sync.Mutex

func chatRepliesPreferencesPath(user string) string {
	return filepath.ToSlash(filepath.Join(workspaceref.PhysicalPath(user, "preferences"), "replies.json"))
}

// loadChatRepliesPreferences reads a person's Replies settings; saved is false when they never changed one.
func loadChatRepliesPreferences(ctx context.Context, user string) (pref chatRepliesPreferences, saved bool) {
	if user == "" {
		return pref, false
	}
	raw, exists, err := readFileFromWorkspace(ctx, chatRepliesPreferencesPath(user))
	if err != nil || !exists {
		return pref, false
	}
	if json.Unmarshal([]byte(raw), &pref) != nil {
		return chatRepliesPreferences{}, false
	}
	return pref, true
}

// chatRepliesFor is the chat's identity with the person's Replies settings in place of the chat's own.
func chatRepliesFor(ctx context.Context, owner string, identity ProductAgentIdentity) ProductAgentIdentity {
	pref, saved := loadChatRepliesPreferences(ctx, owner)
	if !saved {
		return identity
	}
	return pref.applyTo(identity)
}

func (p chatRepliesPreferences) applyTo(identity ProductAgentIdentity) ProductAgentIdentity {
	identity.ReplyStyle = p.ReplyStyle
	identity.NextSteps = p.NextSteps
	identity.UnrelatedTask = p.UnrelatedTask
	identity.GoalPlanOff = p.GoalPlanOff
	identity.SuggestLearningOff = p.SuggestLearningOff
	identity.TrackStepsOff = p.TrackStepsOff
	return identity
}

// chatRepliesChange is one change to the person's Replies settings; nil keeps a value.
type chatRepliesChange struct {
	ReplyStyle      *string
	NextSteps       *bool
	UnrelatedTask   *string
	GoalPlan        *bool
	SuggestLearning *bool
	TrackSteps      *bool
}

// saveChatRepliesPreferences changes the person's Replies settings for all their chats. from is the chat the change
// was made in: the first change starts from that chat's own choices. Values must already be normalized.
func saveChatRepliesPreferences(ctx context.Context, user string, from ProductAgentIdentity, change chatRepliesChange) (chatRepliesPreferences, error) {
	chatRepliesPreferencesMu.Lock()
	defer chatRepliesPreferencesMu.Unlock()
	pref, saved := loadChatRepliesPreferences(ctx, user)
	pref = pref.changed(saved, from, change)
	raw, _ := json.Marshal(pref)
	if err := writeRawFileToWorkspace(ctx, chatRepliesPreferencesPath(user), string(raw)); err != nil {
		return pref, err
	}
	log.Printf("[CHAT_REPLIES] %s set replies for all their chats style=%q next_steps=%q unrelated_task=%q goal_plan=%t suggest_learning=%t track_steps=%t", user, pref.ReplyStyle, pref.NextSteps, pref.UnrelatedTask, !pref.GoalPlanOff, !pref.SuggestLearningOff, !pref.TrackStepsOff)
	return pref, nil
}

// changed is the settings after a change; the first change (saved false) starts from the chat's own choices.
func (p chatRepliesPreferences) changed(saved bool, from ProductAgentIdentity, change chatRepliesChange) chatRepliesPreferences {
	if !saved {
		p = chatRepliesPreferences{ReplyStyle: from.ReplyStyle, NextSteps: from.NextSteps, UnrelatedTask: from.UnrelatedTask}
	}
	if change.ReplyStyle != nil {
		p.ReplyStyle = *change.ReplyStyle
	}
	if change.NextSteps != nil {
		p.NextSteps = "off"
		if *change.NextSteps {
			p.NextSteps = "on"
		}
	}
	if change.UnrelatedTask != nil {
		p.UnrelatedTask = *change.UnrelatedTask
	}
	if change.GoalPlan != nil {
		p.GoalPlanOff = !*change.GoalPlan
	}
	if change.SuggestLearning != nil {
		p.SuggestLearningOff = !*change.SuggestLearning
	}
	if change.TrackSteps != nil {
		p.TrackStepsOff = !*change.TrackSteps
	}
	return p
}
