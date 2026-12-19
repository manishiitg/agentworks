package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workflowtypes"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspaceref"
)

const (
	productConversationRegistryVersion = 1
	productConversationRegistryFile    = "product-conversations.json"
)

var (
	productConversationKeyPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,255}$`)
	productConversationLocks      sync.Map // Exact key -> *sync.RWMutex, retained for the process lifetime.
)

// ProductConversationRecord is the durable identity binding for one product
// conversation. ConversationID is the logical chat; SessionID is the current
// AgentWorks history/runtime owner. They are intentionally separate so a
// future runtime migration does not change the product conversation identity.
type ProductConversationRecord struct {
	// Resolved before taking the Crew file lock; not persisted or imported.
	agentExamples         []string          // current own identity metadata; not persisted on the conversation record
	runtimeInfo           *agentRuntimeInfo // backend projection only; never imported or persisted in chat history
	handoffAgentToolsMode string
	IsDefaultAgent        bool   `json:"-"`
	ConnectionID          string `json:"connection_id,omitempty"`
	ConversationID        string `json:"conversation_id"`
	ConversationKey       string `json:"conversation_key"`
	ProfileID             string `json:"profile_id"`
	ProfileVersion        int    `json:"profile_version"`
	SessionID             string `json:"session_id"`
	WorkspacePath         string `json:"workspace_path"`
	ResourceID            string `json:"resource_id,omitempty"`
	Title                 string `json:"title,omitempty"`
	Description           string `json:"description,omitempty"`
	// Provider is the coding-agent runtime the conversation most recently used.
	// Changing it relaunches the retained CLI while the AgentWorks conversation
	// history remains owned by this stable product session.
	Provider string `json:"provider,omitempty"`
	// ModelID and ReasoningEffort are the runtime options the conversation's
	// already-running tmux-backed CLI process was last launched with. Runtime
	// selections may change mid-chat, but the running process does not
	// notice on its own — the interactive adapter only builds its CLI flags
	// (--model, -c model_reasoning_effort) once, at first acquire, and every
	// later turn against the same owner session id silently reuses that
	// process. bindRuntime compares against these to know when the caller
	// must close the tmux session so the next turn relaunches with the new
	// flags.
	ModelID              string                          `json:"model_id,omitempty"`
	ReasoningEffort      string                          `json:"reasoning_effort,omitempty"`
	EnabledServers       []string                        `json:"enabled_servers,omitempty"`
	SelectedSkills       []string                        `json:"selected_skills,omitempty"`
	SkillFilesDigest     string                          `json:"skill_files_digest,omitempty"`
	WorkflowContextPaths []string                        `json:"workflow_context_paths,omitempty"`
	CurrentWorkflowRun   *productConversationWorkflowRun `json:"current_workflow_run,omitempty"`
	// ProjectLLMConfig is loaded from the project's runtime manifest for this request. It is not
	// duplicated into the conversation registry.
	ProjectLLMConfig            *workflowtypes.PresetLLMConfig `json:"-"`
	ProjectSelectedServers      []string                       `json:"-"`
	ProjectSelectedSkills       []string                       `json:"-"`
	ProjectWorkflowContextPaths []string                       `json:"-"`
	CreatedAt                   string                         `json:"created_at"`
	UpdatedAt                   string                         `json:"updated_at"`
}

// Current manual step-run selection, not a second execution registry. The
// workflow's existing run folder contains its inputs, progress and outputs.
type productConversationWorkflowRun struct {
	WorkflowID string `json:"workflow_id"`
	Folder     string `json:"run_folder"`
}

func (store productConversationRegistryStore) workflowStepRun(ctx context.Context, userID, sessionID, crewRoot, workflowID string, selected *string) (string, error) {
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	if selected == nil {
		mutex.RLock()
		document, err := store.directoryReadDocument(ctx, path)
		mutex.RUnlock()
		if err != nil {
			return "", err
		}
		for _, record := range document.Entries {
			if record.ProfileID != crewProfileID || record.SessionID != sessionID || record.WorkspacePath != crewRoot {
				continue
			}
			if record.CurrentWorkflowRun != nil && record.CurrentWorkflowRun.WorkflowID == workflowID {
				return record.CurrentWorkflowRun.Folder, nil
			}
			return "", nil
		}
		return "", fmt.Errorf("this chat is unavailable; reopen the project chat before running its steps")
	}
	mutex.Lock()
	defer mutex.Unlock()
	document, err := store.loadDocument(ctx, path)
	if err != nil {
		return "", err
	}
	for key, record := range document.Entries {
		if record.ProfileID != crewProfileID || record.SessionID != sessionID || record.WorkspacePath != crewRoot {
			continue
		}
		record.CurrentWorkflowRun = &productConversationWorkflowRun{WorkflowID: workflowID, Folder: *selected}
		document.Entries[key] = record
		return *selected, store.writeDocument(ctx, path, document)
	}
	return "", fmt.Errorf("this chat is unavailable; reopen the project chat before running its steps")
}

type productConversationRegistryDocument struct {
	Version int                                  `json:"version"`
	Entries map[string]ProductConversationRecord `json:"entries"`
	// Previous keeps, per entry, the conversations a rotation or a switch
	// moved out of the live slot, newest first, so a product can list,
	// reopen or forget its earlier chats. Identities only; the transcripts
	// stay in chat_history.
	Previous map[string][]ProductConversationRecord `json:"previous,omitempty"`
	// Agents holds, per slot, the name and purpose of an agent (a Crew chat tab). They belong to the slot,
	// not the session, so a new conversation in the same tab keeps its role (PLAT-571).
	Agents map[string]ProductAgentIdentity `json:"agents,omitempty"`
	// AgentGroups are the person's own left-menu folders (#3288): per project (its registry entry key), each agent's
	// conversation key and the name of the group it sits in. Layout only, never access (crew_agent_groups.go).
	AgentGroups map[string]map[string]string `json:"agent_groups,omitempty"`
	// SidebarOrder stores the person's own left-menu row order per project (group:<name> and agent:<key>) so web/mobile
	// stays synced with the Mac sidebar (#6517). Layout only, never access.
	SidebarOrder map[string][]string `json:"sidebar_order,omitempty"`
}

// ProductAgentIdentity is the name and one-line purpose of an agent in a project, with who last changed it.
type ProductAgentIdentity struct {
	// Import labels are not person-chosen agent names. Renaming clears this bit.
	GeneratedName bool `json:"generated_name,omitempty"`
	// AutoName is set while the server still names a chat opened without a name (#4439): "new" until the first
	// message, then "first_words" until the AI title arrives. Any rename by a person clears it.
	AutoName string   `json:"auto_name,omitempty"`
	Name     string   `json:"name,omitempty"`
	Purpose  string   `json:"purpose,omitempty"`
	Examples []string `json:"examples,omitempty"`
	// Instructions are this agent's own standing instructions, written by its person (or saved by the agent when its
	// person asks). They are added to this agent's prompt only, after its name and purpose (#3041).
	Instructions string `json:"instructions,omitempty"`
	UpdatedBy    string `json:"updated_by,omitempty"`
	UpdatedAt    string `json:"updated_at,omitempty"`
	// Position orders the person's side tabs in the strip (1 is first); 0 means not placed yet.
	Position int `json:"position,omitempty"`
	// Unpinned takes this side tab off the strip into the Agents menu; every tab starts pinned (owner, 2026-10-20), so
	// the saved bit is the opposite one and no tab needs a migration.
	Unpinned bool `json:"unpinned,omitempty"`
	// Engine, ModelID and ReasoningEffort are the model the person chose for this one chat on the Crew's Models page
	// (owner, 2026-10-19: chosen by hand only). Empty Engine means the chat follows the Crew's own model.
	ConnectionID    string `json:"connection_id,omitempty"`
	Engine          string `json:"engine,omitempty"`
	ModelID         string `json:"model_id,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	// AccessMode is what this chat's coding agent can reach and who approves its actions: "" (This project),
	// auto_review or full_access (chat_access_mode.go). The person's choice per chat (#3885).
	AccessMode string `json:"access_mode,omitempty"`
	// ReplyStyle, NextSteps and UnrelatedTask are the chat's own Replies choices from before they became one
	// choice per person (owner, 29 Nov); the person's settings replace them once saved (chatRepliesFor).
	// ReplyStyle is how this chat's agent writes its replies: "" (Default), concise, explanatory, learning or
	// proactive (chat_reply_style.go). NextSteps "on" turns on the summary and next-steps card; "" and "off" are off (opt-in, owner 27 Nov).
	ReplyStyle string `json:"reply_style,omitempty"`
	NextSteps  string `json:"next_steps,omitempty"`
	// UnrelatedTask is what the agent does when the person asks for a different piece of work in this chat:
	// "" (ask them), new_tab or here (chat_reply_style.go).
	UnrelatedTask string `json:"unrelated_task,omitempty"`
	// MessageLimitUSD and MessageLimitSteps are this chat's limit for each message (message_limit.go, #4897);
	// 0 is no limit.
	MessageLimitUSD   float64 `json:"message_limit_usd,omitempty"`
	MessageLimitSteps int     `json:"message_limit_steps,omitempty"`
	// GoalPlanOff is the person's Suggest Goal or Plan first switch, filled from their Replies settings
	// (chat_replies_preferences.go); never saved on the chat.
	GoalPlanOff bool `json:"-"`
	// SuggestLearningOff is the person's Suggest learning switch (#9152), filled like GoalPlanOff.
	SuggestLearningOff bool `json:"-"`
	// TrackStepsOff is the person's Track steps switch (chat_reply_style.go), filled like GoalPlanOff.
	TrackStepsOff bool `json:"-"`
	// ForkedFrom is the conversation key of the agent this one was forked from (#3288), so the left menu draws it under
	// its parent and the agent list says where it came from. Forks made before it was kept have none.
	ForkedFrom       string `json:"forked_from,omitempty"`
	ContinuedFromMac bool   `json:"continued_from_mac,omitempty"`
	// Only a new handoff may offer a watch. Consumed after setup and selected transfers.
	WatchOfferPending bool `json:"watch_offer_pending,omitempty"`
	// ContinuedOnlineAs is the online agent this Mac chat continued as (#8053): its sibling, never its worker.
	ContinuedOnlineAs string `json:"continued_online_as,omitempty"`
	// ForkNote is the one-time line that tells a new fork it is a fork and not its parent. It is shown to the fork's
	// agent on its first turn, then cleared (takeForkNote).
	ForkNote string `json:"fork_note,omitempty"`
	// Worker sends this chat's questions to the chat it sits under instead of the person (worker_chats.go, #5592):
	// nil is on for any chat with a parent (ForkedFrom); false turns it off. WorkerOnQuestion is "" (wait for the
	// parent's answer) or "assume" (carry on and say what was assumed).
	Worker           *bool  `json:"worker,omitempty"`
	WorkerOnQuestion string `json:"worker_on_question,omitempty"`
	// WorkerForwardMinutes is how long a worker's question waits on the person before it goes to the parent
	// (worker_forward.go, #6139): nil is the default 15, 0 is off, at most 15.
	WorkerForwardMinutes *int `json:"worker_forward_minutes,omitempty"`
	// SlackConnectionID is this chat's own personal Slack workspace (#7326): one of the owner's saved Slack
	// connections used on the turns they type here instead of the project's (chat_slack_account.go). "" follows the
	// project.
	SlackConnectionID string `json:"slack_connection_id,omitempty"`
	// GoogleConnectionID is this chat's own personal Google account (#7447): one of the owner's saved personal Google
	// accounts used on the turns they type here instead of the project's (chat_google_account.go). "" follows the
	// project.
	GoogleConnectionID string `json:"google_connection_id,omitempty"`
	// AskedBy and AskedByName identify the teammate who initiated a hidden teammate /btw side-check (#7215),
	// so the receiving owner sees who asked, the side question, and the reply (never the requester's private chat).
	AskedBy     string `json:"asked_by,omitempty"`
	AskedByName string `json:"asked_by_name,omitempty"`
}

const (
	productAgentNameMaxRunes    = 120
	productAgentPurposeMaxRunes = 300
	// agentLineMaxRunes: a purpose is the line teammates see in the Team panel under the agent's name (owner, 11
	// Dec). A longer one still saves; the agent is asked to shorten it.
	agentLineMaxRunes = 40
	// agentLineGuide tells every tool that sets a purpose how to write it.
	agentLineGuide = "the short line people see under the agent's name: what they can ask it about, in three to five plain words, at most 40 characters (for example \"Website bugs and releases\"); an agent without one is not listed in the Team panel"
	// productAgentInstructionsMaxRunes keeps one agent's own instructions short next to the Crew's and Team's rules.
	productAgentInstructionsMaxRunes = 4000
)

// setAgentIdentity changes an agent's name and/or purpose (nil keeps the field) and logs the change with its actor.
// An empty string clears the field.
func (store productConversationRegistryStore) setAgentIdentity(ctx context.Context, userID, profileID, conversationKey string, name, purpose *string, actor string, exampleUpdates ...[]string) (ProductAgentIdentity, error) {
	conversationKey = strings.TrimSpace(conversationKey)
	if conversationKey == "" || strings.TrimSpace(userID) == "" {
		return ProductAgentIdentity{}, fmt.Errorf("an agent is required")
	}
	clean := func(value *string, limit int, label string) (*string, error) {
		if value == nil {
			return nil, nil
		}
		trimmed := strings.Join(strings.Fields(*value), " ")
		if len([]rune(trimmed)) > limit {
			return nil, fmt.Errorf("the %s is longer than %d characters", label, limit)
		}
		return &trimmed, nil
	}
	cleanName, err := clean(name, productAgentNameMaxRunes, "name")
	if err != nil {
		return ProductAgentIdentity{}, err
	}
	cleanPurpose, err := clean(purpose, productAgentPurposeMaxRunes, "purpose")
	if err != nil {
		return ProductAgentIdentity{}, err
	}
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.Lock()
	defer mutex.Unlock()
	document, err := store.loadDocument(ctx, path)
	if err != nil {
		return ProductAgentIdentity{}, err
	}
	entryKey := productConversationRegistryEntryKey(profileID, conversationKey)
	if _, ok := document.Entries[entryKey]; !ok {
		return ProductAgentIdentity{}, fmt.Errorf("that agent no longer exists")
	}
	if document.Agents == nil {
		document.Agents = map[string]ProductAgentIdentity{}
	}
	identity := document.Agents[entryKey]
	if len(exampleUpdates) > 0 {
		examples, _, err := agentPurposeExamples(map[string]any{"examples": exampleUpdates[0]})
		if err != nil {
			return ProductAgentIdentity{}, err
		}
		identity.Examples = examples
	}
	if cleanName != nil {
		identity.Name = *cleanName
		identity.GeneratedName = false
		identity.AutoName = ""
	}
	if cleanPurpose != nil {
		identity.Purpose = *cleanPurpose
	}
	identity.UpdatedBy = strings.TrimSpace(actor)
	identity.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	document.Agents[entryKey] = identity
	document.Version = productConversationRegistryVersion
	if err := store.writeDocument(ctx, path, document); err != nil {
		return ProductAgentIdentity{}, err
	}
	log.Printf("[AGENT_IDENTITY] %s set the agent %s to name=%q purpose=%q", identity.UpdatedBy, entryKey, identity.Name, identity.Purpose)
	if cleanName != nil && identity.UpdatedBy != claudeAILinkActor {
		go claudeAILinkPushTitle(document.Entries[entryKey].SessionID, identity.Name)
	}
	if cleanName != nil {
		queueAppAutoLinkForAgent(profileID, conversationKey) // a named agent joins the app its name matches (#8041)
	}
	return identity, nil
}

// setAgentInstructions saves an agent's own standing instructions; an empty text clears them. Line breaks are kept.
// The log names the agent and the size, never the text.
func (store productConversationRegistryStore) setAgentInstructions(ctx context.Context, userID, profileID, conversationKey, text, actor string) (ProductAgentIdentity, error) {
	conversationKey = strings.TrimSpace(conversationKey)
	if conversationKey == "" || strings.TrimSpace(userID) == "" {
		return ProductAgentIdentity{}, fmt.Errorf("an agent is required")
	}
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if len([]rune(text)) > productAgentInstructionsMaxRunes {
		return ProductAgentIdentity{}, fmt.Errorf("the instructions are longer than %d characters", productAgentInstructionsMaxRunes)
	}
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.Lock()
	defer mutex.Unlock()
	document, err := store.loadDocument(ctx, path)
	if err != nil {
		return ProductAgentIdentity{}, err
	}
	entryKey := productConversationRegistryEntryKey(profileID, conversationKey)
	if _, ok := document.Entries[entryKey]; !ok {
		return ProductAgentIdentity{}, fmt.Errorf("that agent no longer exists")
	}
	if document.Agents == nil {
		document.Agents = map[string]ProductAgentIdentity{}
	}
	identity := document.Agents[entryKey]
	identity.Instructions = text
	identity.UpdatedBy = strings.TrimSpace(actor)
	identity.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	document.Agents[entryKey] = identity
	document.Version = productConversationRegistryVersion
	if err := store.writeDocument(ctx, path, document); err != nil {
		return ProductAgentIdentity{}, err
	}
	log.Printf("[AGENT_IDENTITY] %s set the agent %s instructions bytes=%d", identity.UpdatedBy, entryKey, len(text))
	return identity, nil
}

// adoptAgentIdentity gives a chat another agent's setup: its name, purpose, examples, own instructions, reply style and
// model. Order, terminal and access choices stay the chat's own.
func (store productConversationRegistryStore) adoptAgentIdentity(ctx context.Context, userID, profileID, conversationKey string, from ProductAgentIdentity, actor string) error {
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.Lock()
	defer mutex.Unlock()
	document, err := store.loadDocument(ctx, path)
	if err != nil {
		return err
	}
	entryKey := productConversationRegistryEntryKey(profileID, strings.TrimSpace(conversationKey))
	if _, ok := document.Entries[entryKey]; !ok {
		return fmt.Errorf("that chat no longer exists")
	}
	if document.Agents == nil {
		document.Agents = map[string]ProductAgentIdentity{}
	}
	identity := document.Agents[entryKey]
	identity.Name, identity.Purpose, identity.Examples, identity.Instructions = from.Name, from.Purpose, append([]string(nil), from.Examples...), from.Instructions
	identity.ConnectionID, identity.Engine, identity.ModelID, identity.ReasoningEffort = from.ConnectionID, from.Engine, from.ModelID, from.ReasoningEffort
	identity.ReplyStyle = from.ReplyStyle
	identity.UpdatedBy, identity.UpdatedAt = strings.TrimSpace(actor), time.Now().UTC().Format(time.RFC3339)
	document.Agents[entryKey] = identity
	document.Version = productConversationRegistryVersion
	return store.writeDocument(ctx, path, document)
}

// agentIdentity reads one chat's identity; a chat with none recorded returns the zero value.
func (store productConversationRegistryStore) agentIdentity(ctx context.Context, userID, profileID, conversationKey string) (ProductAgentIdentity, error) {
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.RLock()
	defer mutex.RUnlock()
	document, err := store.directoryReadDocument(ctx, path)
	if err != nil {
		return ProductAgentIdentity{}, err
	}
	identity := document.Agents[productConversationRegistryEntryKey(profileID, strings.TrimSpace(conversationKey))]
	identity.Examples = append([]string(nil), identity.Examples...)
	return identity, nil
}

// setAgentModel saves the model a person chose for one chat; an empty engine returns the chat to the Crew's model.
func (store productConversationRegistryStore) setAgentModel(ctx context.Context, userID, profileID, conversationKey, engine, modelID, reasoningEffort, connectionID, actor string) (ProductAgentIdentity, error) {
	conversationKey = strings.TrimSpace(conversationKey)
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.Lock()
	defer mutex.Unlock()
	document, err := store.loadDocument(ctx, path)
	if err != nil {
		return ProductAgentIdentity{}, err
	}
	entryKey := productConversationRegistryEntryKey(profileID, conversationKey)
	if _, ok := document.Entries[entryKey]; !ok {
		return ProductAgentIdentity{}, fmt.Errorf("that chat no longer exists")
	}
	if document.Agents == nil {
		document.Agents = map[string]ProductAgentIdentity{}
	}
	identity := document.Agents[entryKey]
	identity.Engine, identity.ModelID, identity.ReasoningEffort, identity.ConnectionID = strings.TrimSpace(engine), strings.TrimSpace(modelID), strings.TrimSpace(reasoningEffort), strings.TrimSpace(connectionID)
	if identity.Engine == "" {
		identity.ModelID, identity.ReasoningEffort, identity.ConnectionID = "", "", ""
	}
	identity.UpdatedBy = strings.TrimSpace(actor)
	identity.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	document.Agents[entryKey] = identity
	document.Version = productConversationRegistryVersion
	if err := store.writeDocument(ctx, path, document); err != nil {
		return ProductAgentIdentity{}, err
	}
	log.Printf("[AGENT_MODEL] %s set chat %s to engine=%q model=%q effort=%q connection_id=%q", identity.UpdatedBy, entryKey, identity.Engine, identity.ModelID, identity.ReasoningEffort, identity.ConnectionID)
	return identity, nil
}

// setChatContextOptions saves a chat's own switches (the Claude terminal) and logs the change with its actor.
// chatContextChange is the switches a chat's context options change; nil keeps one.
type chatContextChange struct {
	AccessMode        *string
	ReplyStyle        *string
	NextSteps         *string
	UnrelatedTask     *string
	ForkedFrom        *string
	ContinuedFromMac  bool
	WatchOfferPending bool
	// ContinuedOnlineAs records the online sibling on the Mac chat it came from (#8053).
	ContinuedOnlineAs *string
	ForkNote          *string
	MessageLimit      *chatMessageLimitRequest
	Worker            *bool
	OnQuestion        *string
	ForwardMinutes    *int
	// SlackConnection is the chat's own Slack workspace (#7326); "" follows the project again.
	SlackConnection *string
	// GoogleConnection is the chat's own personal Google account (#7447); "" follows the project again.
	GoogleConnection *string
	AskedBy          *string
	AskedByName      *string
}

func (store productConversationRegistryStore) setChatContextOptions(ctx context.Context, userID, profileID, conversationKey string, change chatContextChange, actor string) (ProductAgentIdentity, error) {
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.Lock()
	defer mutex.Unlock()
	document, err := store.loadDocument(ctx, path)
	if err != nil {
		return ProductAgentIdentity{}, err
	}
	entryKey := productConversationRegistryEntryKey(profileID, strings.TrimSpace(conversationKey))
	if _, ok := document.Entries[entryKey]; !ok {
		return ProductAgentIdentity{}, fmt.Errorf("that chat no longer exists")
	}
	if document.Agents == nil {
		document.Agents = map[string]ProductAgentIdentity{}
	}
	identity := document.Agents[entryKey]
	if change.AccessMode != nil {
		identity.AccessMode = strings.TrimSpace(*change.AccessMode)
	}
	if change.ReplyStyle != nil {
		identity.ReplyStyle = strings.TrimSpace(*change.ReplyStyle)
	}
	if change.NextSteps != nil {
		identity.NextSteps = strings.TrimSpace(*change.NextSteps)
	}
	if change.UnrelatedTask != nil {
		identity.UnrelatedTask = strings.TrimSpace(*change.UnrelatedTask)
	}
	if change.WatchOfferPending {
		identity.WatchOfferPending = true
	}
	if change.ContinuedFromMac {
		identity.ContinuedFromMac = true
	}
	if change.ContinuedOnlineAs != nil {
		identity.ContinuedOnlineAs = strings.TrimSpace(*change.ContinuedOnlineAs)
	}
	if change.ForkedFrom != nil {
		identity.ForkedFrom = strings.TrimSpace(*change.ForkedFrom)
	}
	if change.ForkNote != nil {
		identity.ForkNote = strings.TrimSpace(*change.ForkNote)
	}
	if change.MessageLimit != nil {
		identity.MessageLimitUSD, identity.MessageLimitSteps = change.MessageLimit.USD, change.MessageLimit.Steps
	}
	if change.Worker != nil {
		on := *change.Worker
		identity.Worker = &on
		if !on && change.ForkedFrom == nil && identity.ForkedFrom != "" {
			// Nested is a worker (#8963): Worker off takes the chat out from under its parent.
			log.Printf("[WORKER] event=worker_off_moved_out chat=%s from=%s", conversationKey, identity.ForkedFrom)
			identity.ForkedFrom = ""
		}
	}
	if change.OnQuestion != nil {
		identity.WorkerOnQuestion = strings.TrimSpace(*change.OnQuestion)
	}
	if change.AskedBy != nil {
		identity.AskedBy = strings.TrimSpace(*change.AskedBy)
	}
	if change.AskedByName != nil {
		identity.AskedByName = strings.TrimSpace(*change.AskedByName)
	}
	if change.ForwardMinutes != nil {
		minutes := clampWorkerForwardMinutes(*change.ForwardMinutes)
		identity.WorkerForwardMinutes = &minutes
	}
	if change.SlackConnection != nil {
		identity.SlackConnectionID = strings.TrimSpace(*change.SlackConnection)
	}
	if change.GoogleConnection != nil {
		identity.GoogleConnectionID = strings.TrimSpace(*change.GoogleConnection)
	}
	identity.UpdatedBy = strings.TrimSpace(actor)
	identity.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	document.Agents[entryKey] = identity
	document.Version = productConversationRegistryVersion
	if err := store.writeDocument(ctx, path, document); err != nil {
		return ProductAgentIdentity{}, err
	}
	log.Printf("[CHAT_CONTEXT] %s set chat %s access_mode=%q reply_style=%q next_steps=%q unrelated_task=%q forked_from=%s worker=%t on_question=%q", identity.UpdatedBy, entryKey, identity.AccessMode, identity.ReplyStyle, identity.NextSteps, identity.UnrelatedTask, identity.ForkedFrom, identity.workerOn(), identity.WorkerOnQuestion)
	return identity, nil
}

// takeForkNote returns, once, the line that tells a new fork it is a fork, and clears it.
func (store productConversationRegistryStore) takeForkNote(ctx context.Context, userID, profileID, conversationKey string) string {
	path := productConversationRegistryPath(userID)
	entryKey := productConversationRegistryEntryKey(profileID, strings.TrimSpace(conversationKey))
	mutex := productConversationRegistryMutex(path)
	mutex.RLock()
	readonlyDoc, readErr := store.directoryReadDocument(ctx, path)
	mutex.RUnlock()
	if readErr != nil {
		return ""
	}
	if identity, ok := readonlyDoc.Agents[entryKey]; !ok || identity.ForkNote == "" {
		return ""
	}
	mutex.Lock()
	defer mutex.Unlock()
	document, err := store.loadDocument(ctx, path)
	if err != nil {
		return ""
	}
	identity, ok := document.Agents[entryKey]
	if !ok || identity.ForkNote == "" {
		return ""
	}
	note := identity.ForkNote
	identity.ForkNote = ""
	document.Agents[entryKey] = identity
	if err := store.writeDocument(ctx, path, document); err != nil {
		return ""
	}
	return note
}

// setSideChatOrder saves the order of one project's side tabs as the person arranged them: conversationKeys come
// first to last. A key that is not an open side tab of this project is refused; tabs left out keep no position.
func (store productConversationRegistryStore) setSideChatOrder(ctx context.Context, userID, profileID, projectID string, conversationKeys []string) error {
	projectID = strings.TrimSpace(projectID)
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.Lock()
	defer mutex.Unlock()
	document, err := store.loadDocument(ctx, path)
	if err != nil {
		return err
	}
	if document.Agents == nil {
		document.Agents = map[string]ProductAgentIdentity{}
	}
	project := productConversationRegistryEntryKey(profileID, projectID)
	// A tab is any agent of the project, Main included (#4046), or a message schedule's own chat.
	isTab := func(entryKey string) bool {
		return entryKey == project || strings.HasPrefix(entryKey, project+codeChatSideMarker) || strings.HasPrefix(entryKey, project+scheduleOwnChatMarker)
	}
	positions := map[string]int{}
	for i, key := range conversationKeys {
		entryKey := productConversationRegistryEntryKey(profileID, strings.TrimSpace(key))
		if _, ok := document.Entries[entryKey]; !ok || !isTab(entryKey) {
			return fmt.Errorf("that tab is not open in this project")
		}
		positions[entryKey] = i + 1
	}
	for entryKey := range document.Entries {
		if !isTab(entryKey) {
			continue
		}
		identity := document.Agents[entryKey]
		if identity.Position == positions[entryKey] {
			continue
		}
		identity.Position = positions[entryKey]
		document.Agents[entryKey] = identity
	}
	document.Version = productConversationRegistryVersion
	return store.writeDocument(ctx, path, document)
}

// setSideChatPinned saves whether one side tab stays on the strip. otherOwners is true for a tab another owner of
// the Crew controls: the caller's pin is kept in the caller's own record and changes only the caller's strip.
func (store productConversationRegistryStore) setSideChatPinned(ctx context.Context, userID, profileID, projectID, conversationKey string, pinned, otherOwners bool) error {
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.Lock()
	defer mutex.Unlock()
	document, err := store.loadDocument(ctx, path)
	if err != nil {
		return err
	}
	if document.Agents == nil {
		document.Agents = map[string]ProductAgentIdentity{}
	}
	entryKey := productConversationRegistryEntryKey(profileID, strings.TrimSpace(conversationKey))
	project := productConversationRegistryEntryKey(profileID, strings.TrimSpace(projectID))
	isTab := entryKey == project || strings.HasPrefix(entryKey, project+codeChatSideMarker) || strings.HasPrefix(entryKey, project+scheduleOwnChatMarker)
	if _, ok := document.Entries[entryKey]; (!ok && !otherOwners) || !isTab {
		return fmt.Errorf("that tab is not open in this project")
	}
	identity, saved := document.Agents[entryKey]
	if saved && identity.Unpinned == !pinned {
		return nil
	}
	identity.Unpinned = !pinned
	document.Agents[entryKey] = identity
	document.Version = productConversationRegistryVersion
	return store.writeDocument(ctx, path, document)
}

// agentIdentities returns the saved identities of one project's agents, keyed by conversation key.
func (store productConversationRegistryStore) agentIdentities(ctx context.Context, userID, profileID, projectID string) (map[string]ProductAgentIdentity, error) {
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.RLock()
	defer mutex.RUnlock()
	document, err := store.directoryReadDocument(ctx, path)
	if err != nil {
		return nil, err
	}
	out := map[string]ProductAgentIdentity{}
	main := productConversationRegistryEntryKey(profileID, strings.TrimSpace(projectID))
	for entryKey, identity := range document.Agents {
		if entryKey == main || strings.HasPrefix(entryKey, main+":chat:") || strings.HasPrefix(entryKey, main+scheduleOwnChatMarker) {
			identity.Examples = append([]string(nil), identity.Examples...)
			out[strings.TrimPrefix(entryKey, strings.TrimSpace(profileID)+"/")] = identity
		}
	}
	return out, nil
}

// Website history renames also update the caller's current side-tab name and return its project, so the Team can
// learn the new name. Earlier sessions and another person's registry are never renamed here.
func (store productConversationRegistryStore) renameCurrentSideChat(ctx context.Context, userID, sessionID, name string) (string, error) {
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.Lock()
	defer mutex.Unlock()
	document, err := store.loadDocument(ctx, path)
	if err != nil {
		return "", err
	}
	for key, record := range document.Entries {
		// Any agent of the project, Main included: an older Main's key is the bare project id (#4046).
		agentKey := isSideChatConversationKey(record.ConversationKey) || !strings.ContainsAny(strings.TrimSpace(record.ConversationKey), ":")
		if record.SessionID != sessionID || !isProjectProfileID(record.ProfileID) || !agentKey {
			continue
		}
		if document.Agents == nil {
			document.Agents = map[string]ProductAgentIdentity{}
		}
		identity := document.Agents[key]
		identity.Name, identity.UpdatedBy, identity.UpdatedAt = name, userID, time.Now().UTC().Format(time.RFC3339)
		identity.GeneratedName = false
		identity.AutoName = ""
		document.Agents[key] = identity
		project, _, _ := strings.Cut(strings.TrimSpace(record.ConversationKey), codeChatSideMarker)
		return project, store.writeDocument(ctx, path, document)
	}
	return "", nil
}

// productConversationPreviousLimit bounds how many earlier conversations one
// slot remembers; the oldest fall off (their transcripts remain on disk).
const productConversationPreviousLimit = 200

// rememberPreviousConversation moves a record to the front of a slot's
// previous list, dropping any older copy of the same session.
func rememberPreviousConversation(document *productConversationRegistryDocument, entryKey string, record ProductConversationRecord) {
	if strings.TrimSpace(record.SessionID) == "" {
		return
	}
	if document.Previous == nil {
		document.Previous = map[string][]ProductConversationRecord{}
	}
	kept := make([]ProductConversationRecord, 0, len(document.Previous[entryKey])+1)
	kept = append(kept, record)
	for _, previous := range document.Previous[entryKey] {
		if previous.SessionID != record.SessionID {
			kept = append(kept, previous)
		}
	}
	if len(kept) > productConversationPreviousLimit {
		kept = kept[:productConversationPreviousLimit]
	}
	document.Previous[entryKey] = kept
}

// keepHandback preserves the selected server session before starting its kept
// copy afresh. The expected-session check and history update are one operation;
// the caller has already decided whether this hand back is allowed.
func (store productConversationRegistryStore) keepHandback(ctx context.Context, owner, pair string, record ProductConversationRecord) error {
	path := productConversationRegistryPath(owner)
	lock := productConversationRegistryMutex(path)
	lock.Lock()
	defer lock.Unlock()
	doc, err := store.loadDocument(ctx, path)
	if err != nil {
		return err
	}
	entry := productConversationRegistryEntryKey(crewProfileID, record.ConversationKey)
	current, ok := doc.Entries[entry]
	if !ok || current.SessionID != record.SessionID {
		return nil
	}
	rememberPreviousConversation(&doc, entry, current)
	now := time.Now().UTC()
	current.SessionID = "product-" + uuid.NewSHA1(uuid.NameSpaceOID, []byte(pair+"/handback-kept/"+record.ConversationKey+"/"+now.Format(time.RFC3339Nano))).String()
	current.UpdatedAt = now.Format(time.RFC3339Nano)
	doc.Entries[entry] = current
	return store.writeDocument(ctx, path, doc)
}

// crewWorkspaceChats selects the owner's current Crew records in one workspace.
// It includes isolated agent threads; projectChats
// intentionally excludes those threads and cannot replace this selection.
func (store productConversationRegistryStore) crewWorkspaceChats(ctx context.Context, owner, workspace string) ([]ProductConversationRecord, error) {
	path := productConversationRegistryPath(owner)
	lock := productConversationRegistryMutex(path)
	lock.RLock()
	defer lock.RUnlock()
	doc, err := store.directoryReadDocument(ctx, path)
	if err != nil {
		return nil, err
	}
	out := []ProductConversationRecord{}
	for _, record := range doc.Entries {
		if record.ProfileID == crewProfileID && canonicalCrewWorkspaceRoot(record.WorkspacePath) == workspace && record.SessionID != "" {
			out = append(out, copyDirectoryConversation(record))
		}
	}
	return out, nil
}

// loadDocument returns the registry as the caller's own copy, safe to change
// and save; an unchanged document is copied from the shared snapshot rather
// than decoded again.
func (store productConversationRegistryStore) loadDocument(ctx context.Context, path string) (productConversationRegistryDocument, error) {
	document, err := store.sharedDocument(ctx, path)
	if err != nil {
		return document, err
	}
	registryReadBatch.fullClones.Add(1)
	maybeLogRegistryReadBatch()
	return cloneProductConversationRegistry(document), nil
}

// lookupEntry reads a single registry entry without cloning the whole document.
// The returned record has its mutable slices cloned so callers may modify it safely.
func (store productConversationRegistryStore) lookupEntry(ctx context.Context, userID, profileID, conversationKey string) (ProductConversationRecord, bool, error) {
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.RLock()
	document, err := store.directoryReadDocument(ctx, path)
	mutex.RUnlock()
	if err != nil {
		return ProductConversationRecord{}, false, err
	}
	entryKey := productConversationRegistryEntryKey(profileID, strings.TrimSpace(conversationKey))
	record, ok := document.Entries[entryKey]
	if !ok {
		return ProductConversationRecord{}, false, nil
	}
	return copyDirectoryConversation(record), true, nil
}

// lookupEntryWithIdentity reads a single registry entry and its agent identity
// without cloning the whole document.
func (store productConversationRegistryStore) lookupEntryWithIdentity(ctx context.Context, userID, profileID, conversationKey string) (ProductConversationRecord, ProductAgentIdentity, bool, error) {
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.RLock()
	document, err := store.directoryReadDocument(ctx, path)
	mutex.RUnlock()
	if err != nil {
		return ProductConversationRecord{}, ProductAgentIdentity{}, false, err
	}
	entryKey := productConversationRegistryEntryKey(profileID, strings.TrimSpace(conversationKey))
	record, ok := document.Entries[entryKey]
	if !ok {
		return ProductConversationRecord{}, ProductAgentIdentity{}, false, nil
	}
	return copyDirectoryConversation(record), copyDirectoryIdentity(document.Agents[entryKey]), true, nil
}

// lookupSessionRecord scans the shared immutable registry for one session without
// cloning the whole document. If profileID is non-empty, only records for that profile match.
func (store productConversationRegistryStore) lookupSessionRecord(ctx context.Context, userID, profileID, sessionID string) (ProductConversationRecord, bool, error) {
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.RLock()
	document, err := store.directoryReadDocument(ctx, path)
	mutex.RUnlock()
	if err != nil {
		return ProductConversationRecord{}, false, err
	}
	for _, record := range document.Entries {
		if record.SessionID != sessionID {
			continue
		}
		if profileID != "" && record.ProfileID != profileID {
			continue
		}
		return copyDirectoryConversation(record), true, nil
	}
	return ProductConversationRecord{}, false, nil
}

func emptyProductConversationRegistry() productConversationRegistryDocument {
	return productConversationRegistryDocument{Version: productConversationRegistryVersion, Entries: map[string]ProductConversationRecord{}}
}

func decodeProductConversationRegistry(raw string) (productConversationRegistryDocument, error) {
	document := productConversationRegistryDocument{Version: productConversationRegistryVersion, Entries: map[string]ProductConversationRecord{}}
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &document); err != nil {
			return document, fmt.Errorf("decode product conversation registry: %w", err)
		}
		if document.Entries == nil {
			document.Entries = map[string]ProductConversationRecord{}
		}
	}
	return document, nil
}

// history reports a slot's live conversation (ok=false when none has been
// opened yet) and the ones moved out of it, newest first.
func (store productConversationRegistryStore) history(ctx context.Context, userID string, profile agentprofiles.Profile, binding productConversationBinding) (current ProductConversationRecord, ok bool, previous []ProductConversationRecord, err error) {
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.RLock()
	defer mutex.RUnlock()
	document, err := store.directoryReadDocument(ctx, path)
	if err != nil {
		return ProductConversationRecord{}, false, nil, err
	}
	entryKey := productConversationRegistryEntryKey(profile.ID, binding.ConversationKey)
	if rec, found := document.Entries[entryKey]; found {
		current = copyDirectoryConversation(rec)
		ok = true
	}
	if prev := document.Previous[entryKey]; len(prev) > 0 {
		previous = make([]ProductConversationRecord, len(prev))
		for i, rec := range prev {
			previous[i] = copyDirectoryConversation(rec)
		}
	}
	return current, ok, previous, nil
}

// removeSlot forgets the live and historical conversation identities for one
// product resource. Project deletion owns this operation; deleting an ordinary
// historical chat continues to use forget so it cannot remove the live slot.
func (store productConversationRegistryStore) removeSlot(ctx context.Context, userID string, profile agentprofiles.Profile, binding productConversationBinding) ([]ProductConversationRecord, error) {
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.Lock()
	defer mutex.Unlock()
	document, err := store.loadDocument(ctx, path)
	if err != nil {
		return nil, err
	}
	entryKey := productConversationRegistryEntryKey(profile.ID, binding.ConversationKey)
	records := append([]ProductConversationRecord(nil), document.Previous[entryKey]...)
	if current, ok := document.Entries[entryKey]; ok {
		records = append([]ProductConversationRecord{current}, records...)
	}
	delete(document.Entries, entryKey)
	delete(document.Previous, entryKey)
	delete(document.Agents, entryKey)
	document.Version = productConversationRegistryVersion
	if err := store.writeDocument(ctx, path, document); err != nil {
		return nil, err
	}
	return records, nil
}

// conversationIDs is every conversation the person's saved chats hold, live or earlier (#7895: a source journal
// folder whose conversation is in none of them belongs to a deleted chat).
func (store productConversationRegistryStore) conversationIDs(ctx context.Context, userID string) (map[string]bool, error) {
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.RLock()
	defer mutex.RUnlock()
	document, err := store.sharedDocument(ctx, path) // read only: no clone
	if err != nil {
		return nil, err
	}
	ids := map[string]bool{}
	for _, record := range document.Entries {
		ids[record.ConversationID] = true
	}
	for _, records := range document.Previous {
		for _, record := range records {
			ids[record.ConversationID] = true
		}
	}
	delete(ids, "")
	return ids, nil
}

// liveSessionIDs is every session a profile's slots currently point at — its
// main chat and any isolated ones (a check-in, a second phone).
func (store productConversationRegistryStore) liveSessionIDs(ctx context.Context, userID, profileID string) (map[string]bool, error) {
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.RLock()
	defer mutex.RUnlock()
	document, err := store.directoryReadDocument(ctx, path)
	if err != nil {
		return nil, err
	}
	live := map[string]bool{}
	prefix := strings.TrimSpace(profileID) + "/"
	for entryKey, record := range document.Entries {
		if strings.HasPrefix(entryKey, prefix) && strings.TrimSpace(record.SessionID) != "" {
			live[record.SessionID] = true
		}
	}
	return live, nil
}

type projectChatWithIdentity struct {
	Record   ProductConversationRecord
	Identity ProductAgentIdentity
}

func isProjectChatEntryKey(profileID, projectID, entryKey string) bool {
	main := productConversationRegistryEntryKey(profileID, projectID)
	side := main + ":chat:"
	return entryKey == main || (strings.HasPrefix(entryKey, side) && len(entryKey) > len(side) && !strings.Contains(entryKey[len(side):], ":"))
}

func (store productConversationRegistryStore) projectDefaultAgentKey(ctx context.Context, workspacePath string) (string, error) {
	raw, found, readErr := store.read(ctx, strings.TrimSuffix(workspacePath, "/")+"/product.json")
	if readErr != nil || !found {
		return "", readErr
	}
	var manifest productProjectManifest
	if err := json.Unmarshal([]byte(raw), &manifest); err != nil {
		return "", err
	}
	return manifest.DefaultAgentKey, nil
}

// projectChatsAndIdentities loads a project's main + side chats and their
// matching agent identities from a single registry read, avoiding a second
// registry read and avoiding scanning or cloning unrelated projects' agents.
func (store productConversationRegistryStore) projectChatsAndIdentities(ctx context.Context, userID, profileID, projectID string) ([]projectChatWithIdentity, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" || strings.Contains(projectID, ":") {
		return nil, fmt.Errorf("project id is required")
	}
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.RLock()
	defer mutex.RUnlock()
	document, err := store.directoryReadDocument(ctx, path)
	if err != nil {
		return nil, err
	}
	var chats []projectChatWithIdentity
	defaultKeys := map[string]string{}
	for entryKey, record := range document.Entries {
		if strings.TrimSpace(record.SessionID) == "" || !isProjectChatEntryKey(profileID, projectID, entryKey) {
			continue
		}
		defaultKey, known := defaultKeys[record.WorkspacePath]
		if !known {
			defaultKey, err = store.projectDefaultAgentKey(ctx, record.WorkspacePath)
			if err != nil {
				return nil, err
			}
			defaultKeys[record.WorkspacePath] = defaultKey
		}
		record.IsDefaultAgent = record.ConversationKey == defaultKey
		chats = append(chats, projectChatWithIdentity{
			Record:   copyDirectoryConversation(record),
			Identity: copyDirectoryIdentity(document.Agents[entryKey]),
		})
	}
	return chats, nil
}

// projectChats returns a project's main chat and its side chats
// ("<project>:chat:<id>", PLAT-571), not its isolated automation chats.
func (store productConversationRegistryStore) projectChats(ctx context.Context, userID, profileID, projectID string) ([]ProductConversationRecord, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" || strings.Contains(projectID, ":") {
		return nil, fmt.Errorf("project id is required")
	}
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.RLock()
	defer mutex.RUnlock()
	document, err := store.directoryReadDocument(ctx, path)
	if err != nil {
		return nil, err
	}
	var chats []ProductConversationRecord
	defaultKeys := map[string]string{}
	main := productConversationRegistryEntryKey(profileID, projectID)
	side := main + ":chat:"
	for entryKey, record := range document.Entries {
		if strings.TrimSpace(record.SessionID) == "" {
			continue
		}
		if entryKey == main || (strings.HasPrefix(entryKey, side) && len(entryKey) > len(side) && !strings.Contains(entryKey[len(side):], ":")) {
			defaultKey, known := defaultKeys[record.WorkspacePath]
			if !known {
				defaultKey = "" // Main comes only from the saved role pointer.
				if raw, found, readErr := store.read(ctx, strings.TrimSuffix(record.WorkspacePath, "/")+"/product.json"); readErr != nil {
					return nil, readErr
				} else if found {
					var manifest productProjectManifest
					if err := json.Unmarshal([]byte(raw), &manifest); err != nil {
						return nil, err
					}
					defaultKey = manifest.DefaultAgentKey
				}
				defaultKeys[record.WorkspacePath] = defaultKey
			}
			record.IsDefaultAgent = record.ConversationKey == defaultKey
			chats = append(chats, copyDirectoryConversation(record))
		}
	}
	return chats, nil
}

// scheduleOwnChatMarker sits between a project and a message schedule's id in the key of that schedule's own chat
// ("<project>:schedule:<schedule id>", isolatedAutomationConversationKey). A new chat each run adds the run's id, so
// only the one kept across runs has a single id after the marker.
const scheduleOwnChatMarker = ":schedule:"

// isScheduleOwnChatKey reports a message schedule's own chat, kept across runs (owner, 9 Nov: listed with the Crew's
// chats). Function, webhook and new-chat-each-run conversations stay out of chat lists.
func isScheduleOwnChatKey(key string) bool {
	project, id, ok := strings.Cut(strings.TrimSpace(key), scheduleOwnChatMarker)
	return ok && project != "" && !strings.Contains(project, ":") && id != "" && !strings.Contains(id, ":")
}

// scheduleOwnChats returns the person's message-schedule own chats of one project that have a conversation yet,
// keyed by conversation key.
func (store productConversationRegistryStore) scheduleOwnChats(ctx context.Context, userID, profileID, projectID string) (map[string]ProductConversationRecord, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" || strings.Contains(projectID, ":") {
		return nil, fmt.Errorf("project id is required")
	}
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.RLock()
	defer mutex.RUnlock()
	document, err := store.directoryReadDocument(ctx, path)
	if err != nil {
		return nil, err
	}
	out := map[string]ProductConversationRecord{}
	prefix := productConversationRegistryEntryKey(profileID, projectID) + scheduleOwnChatMarker
	for entryKey, record := range document.Entries {
		key := strings.TrimPrefix(entryKey, strings.TrimSpace(profileID)+"/")
		if strings.TrimSpace(record.SessionID) == "" || !strings.HasPrefix(entryKey, prefix) || !isScheduleOwnChatKey(key) {
			continue
		}
		out[key] = copyDirectoryConversation(record)
	}
	return out, nil
}

// switchTo makes an earlier conversation the slot's live one again; the one
// it replaces joins the previous list. A session not in that list is
// accepted only when the caller verified it is this slot's (a chat rotated
// before the registry kept history), and gets a fresh conversation id.
func (store productConversationRegistryStore) switchTo(ctx context.Context, userID string, profile agentprofiles.Profile, binding productConversationBinding, sessionID string, verified bool) (ProductConversationRecord, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return ProductConversationRecord{}, fmt.Errorf("session_id is required")
	}
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.Lock()
	defer mutex.Unlock()
	document, err := store.loadDocument(ctx, path)
	if err != nil {
		return ProductConversationRecord{}, err
	}
	entryKey := productConversationRegistryEntryKey(profile.ID, binding.ConversationKey)
	current, ok := document.Entries[entryKey]
	if !ok {
		// Work can reopen a historical project chat into a new tab-specific key.
		// The caller may only reach this branch after chat_history verified that
		// the selected session belongs to this binding's workspace. Bind that
		// trusted session directly instead of manufacturing an empty conversation
		// that would hide the transcript and launch a new provider-native session.
		if !verified {
			return ProductConversationRecord{}, fmt.Errorf("product conversation %q has not been opened yet", entryKey)
		}
		now := store.now().UTC().Format(time.RFC3339Nano)
		restored := ProductConversationRecord{
			ConversationID:              "conversation-" + store.newID(),
			ConversationKey:             binding.ConversationKey,
			ProfileID:                   profile.ID,
			ProfileVersion:              profile.Version,
			SessionID:                   sessionID,
			WorkspacePath:               binding.WorkspacePath,
			ResourceID:                  binding.ResourceID,
			Title:                       binding.Title,
			Description:                 binding.Description,
			ProjectLLMConfig:            binding.ProjectLLMConfig,
			ProjectSelectedServers:      append([]string(nil), binding.ProjectSelectedServers...),
			ProjectSelectedSkills:       append([]string(nil), binding.ProjectSelectedSkills...),
			ProjectWorkflowContextPaths: append([]string(nil), binding.ProjectWorkflowContextPaths...),
			CreatedAt:                   now,
			UpdatedAt:                   now,
		}
		if strings.TrimSpace(binding.ManifestPath) != "" {
			if err := store.writeManifestSessionID(ctx, binding.ManifestPath, restored.SessionID); err != nil {
				return ProductConversationRecord{}, err
			}
		}
		document.Version = productConversationRegistryVersion
		document.Entries[entryKey] = restored
		if err := store.writeDocument(ctx, path, document); err != nil {
			return ProductConversationRecord{}, err
		}
		return restored, nil
	}
	if current.SessionID == sessionID {
		return current, nil
	}
	now := store.now().UTC().Format(time.RFC3339Nano)
	var target *ProductConversationRecord
	remaining := make([]ProductConversationRecord, 0, len(document.Previous[entryKey]))
	for _, previous := range document.Previous[entryKey] {
		if previous.SessionID == sessionID && target == nil {
			found := previous
			target = &found
			continue
		}
		remaining = append(remaining, previous)
	}
	if target == nil {
		if !verified {
			return ProductConversationRecord{}, fmt.Errorf("session %q is not one of this conversation's earlier chats", sessionID)
		}
		restored := current
		restored.ConversationID = "conversation-" + store.newID()
		restored.SessionID = sessionID
		restored.CurrentWorkflowRun = nil
		restored.CreatedAt = now
		target = &restored
	}
	if document.Previous == nil {
		document.Previous = map[string][]ProductConversationRecord{}
	}
	document.Previous[entryKey] = remaining
	rememberPreviousConversation(&document, entryKey, current)
	target.UpdatedAt = now
	if strings.TrimSpace(binding.ManifestPath) != "" {
		if err := store.writeManifestSessionID(ctx, binding.ManifestPath, target.SessionID); err != nil {
			return ProductConversationRecord{}, err
		}
	}
	document.Version = productConversationRegistryVersion
	document.Entries[entryKey] = *target
	if err := store.writeDocument(ctx, path, document); err != nil {
		return ProductConversationRecord{}, err
	}
	return *target, nil
}

// forget drops an earlier conversation from a slot's previous list. The live
// conversation is refused: start a new chat first. A session the registry
// never listed (rotated before it kept history) is simply not there.
func (store productConversationRegistryStore) forget(ctx context.Context, userID string, profile agentprofiles.Profile, binding productConversationBinding, sessionID string) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return fmt.Errorf("session_id is required")
	}
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.Lock()
	defer mutex.Unlock()
	document, err := store.loadDocument(ctx, path)
	if err != nil {
		return err
	}
	entryKey := productConversationRegistryEntryKey(profile.ID, binding.ConversationKey)
	if current, ok := document.Entries[entryKey]; ok && current.SessionID == sessionID {
		return fmt.Errorf("this is the live conversation — start a new chat before deleting it")
	}
	remaining := make([]ProductConversationRecord, 0, len(document.Previous[entryKey]))
	for _, previous := range document.Previous[entryKey] {
		if previous.SessionID != sessionID {
			remaining = append(remaining, previous)
		}
	}
	if len(remaining) == len(document.Previous[entryKey]) {
		return nil
	}
	if document.Previous == nil {
		document.Previous = map[string][]ProductConversationRecord{}
	}
	document.Previous[entryKey] = remaining
	document.Version = productConversationRegistryVersion
	return store.writeDocument(ctx, path, document)
}

type productConversationBinding struct {
	ProjectDefaultAgentKey      string
	ProjectDefaultAddress       bool
	ConversationKey             string
	WorkspacePath               string
	ManifestPath                string
	ResourceID                  string
	Title                       string
	Description                 string
	AuthoritativeSessionID      string
	ProjectLLMConfig            *workflowtypes.PresetLLMConfig
	ProjectSelectedServers      []string
	ProjectSelectedSkills       []string
	ProjectWorkflowContextPaths []string
	ProjectNativeAgentTools     bool
}

type productConversationRegistryStore struct {
	read  func(context.Context, string) (string, bool, error)
	write func(context.Context, string, string) error
	now   func() time.Time
	newID func() string
}

func defaultProductConversationRegistryStore() productConversationRegistryStore {
	return productConversationRegistryStore{
		read:  readFileFromWorkspace,
		write: writeRawFileToWorkspace,
		now:   time.Now,
		newID: uuid.NewString,
	}
}

func productConversationRegistryPath(userID string) string {
	return filepath.ToSlash(filepath.Join(chatHistoryRoot(userID), productConversationRegistryFile))
}

func productConversationRegistryEntryKey(profileID, conversationKey string) string {
	return strings.TrimSpace(profileID) + "/" + strings.TrimSpace(conversationKey)
}

func productConversationRegistryMutex(path string) *sync.RWMutex {
	// Callers can hold a Builder reservation while reading the registry or
	// enqueueing a turn. Distinct keys must never share a mutex: hash buckets
	// made those nested operations deadlock against their own reservation.
	// Never acquire another registry key lock while holding one.
	lock, _ := productConversationLocks.LoadOrStore(path, &sync.RWMutex{})
	return lock.(*sync.RWMutex)
}

func (store productConversationRegistryStore) resolveOrCreate(
	ctx context.Context,
	userID string,
	profile agentprofiles.Profile,
	binding productConversationBinding,
	preferredSessionID string,
) (ProductConversationRecord, error) {
	var err error
	binding, err = store.resolveProjectMainAddress(ctx, userID, profile, binding)
	if err != nil {
		return ProductConversationRecord{}, err
	}
	path := productConversationRegistryPath(userID)
	entryKey := productConversationRegistryEntryKey(profile.ID, binding.ConversationKey)
	mutex := productConversationRegistryMutex(path)

	// Fast read-only path: when the entry already exists and none of its stored
	// fields need updating, borrow the shared decoded snapshot under RLock and
	// return a copy of that single entry without cloning or re-decoding the registry.
	mutex.RLock()
	readonlyDoc, readErr := store.directoryReadDocument(ctx, path)
	mutex.RUnlock()
	if readErr != nil {
		return ProductConversationRecord{}, readErr
	}
	if existing, ok := readonlyDoc.Entries[entryKey]; ok {
		if strings.TrimSpace(existing.ConversationID) == "" || strings.TrimSpace(existing.SessionID) == "" {
			return ProductConversationRecord{}, fmt.Errorf("product conversation %q has an incomplete durable identity", entryKey)
		}
		authoritative := strings.TrimSpace(binding.AuthoritativeSessionID)
		changed := existing.ProfileVersion != profile.Version ||
			existing.WorkspacePath != binding.WorkspacePath ||
			existing.ResourceID != binding.ResourceID ||
			existing.Title != binding.Title ||
			existing.Description != binding.Description ||
			(authoritative != "" && existing.SessionID != authoritative)
		if !changed {
			registryReadBatch.resolveFastHits.Add(1)
			maybeLogRegistryReadBatch()
			out := copyDirectoryConversation(existing)
			out.ProjectLLMConfig = binding.ProjectLLMConfig
			out.ProjectSelectedServers = append([]string(nil), binding.ProjectSelectedServers...)
			out.ProjectSelectedSkills = append([]string(nil), binding.ProjectSelectedSkills...)
			out.ProjectWorkflowContextPaths = append([]string(nil), binding.ProjectWorkflowContextPaths...)
			out.IsDefaultAgent = out.ConversationKey == binding.ProjectDefaultAgentKey
			return out, nil
		}
	}

	mutex.Lock()
	defer mutex.Unlock()

	document, err := store.loadDocument(ctx, path)
	if err != nil {
		return ProductConversationRecord{}, err
	}

	now := store.now().UTC().Format(time.RFC3339Nano)
	if existing, ok := document.Entries[entryKey]; ok {
		if strings.TrimSpace(existing.ConversationID) == "" || strings.TrimSpace(existing.SessionID) == "" {
			return ProductConversationRecord{}, fmt.Errorf("product conversation %q has an incomplete durable identity", entryKey)
		}
		changed := existing.ProfileVersion != profile.Version ||
			existing.WorkspacePath != binding.WorkspacePath ||
			existing.ResourceID != binding.ResourceID ||
			existing.Title != binding.Title ||
			existing.Description != binding.Description
		existing.ProfileVersion = profile.Version
		existing.WorkspacePath = binding.WorkspacePath
		existing.ResourceID = binding.ResourceID
		existing.Title = binding.Title
		existing.Description = binding.Description
		// A keyed project manifest owns its session identity. This also makes a
		// completed conversation rotation resilient to a process crash between
		// updating the manifest and this registry document.
		if authoritative := strings.TrimSpace(binding.AuthoritativeSessionID); authoritative != "" && existing.SessionID != authoritative {
			existing.SessionID = authoritative
			existing.CurrentWorkflowRun = nil
			changed = true
		}
		if changed {
			existing.UpdatedAt = now
			document.Entries[entryKey] = existing
			if err := store.writeDocument(ctx, path, document); err != nil {
				return ProductConversationRecord{}, err
			}
		}
		existing.ProjectLLMConfig = binding.ProjectLLMConfig
		existing.ProjectSelectedServers = append([]string(nil), binding.ProjectSelectedServers...)
		existing.ProjectSelectedSkills = append([]string(nil), binding.ProjectSelectedSkills...)
		existing.ProjectWorkflowContextPaths = append([]string(nil), binding.ProjectWorkflowContextPaths...)
		existing.IsDefaultAgent = existing.ConversationKey == binding.ProjectDefaultAgentKey
		return existing, nil
	}

	sessionID := strings.TrimSpace(binding.AuthoritativeSessionID)
	if sessionID == "" {
		sessionID = strings.TrimSpace(preferredSessionID)
	}
	if sessionID == "" {
		sessionID = "product-" + store.newID()
	}
	record := ProductConversationRecord{
		ConversationID:              "conversation-" + store.newID(),
		ConversationKey:             binding.ConversationKey,
		ProfileID:                   profile.ID,
		ProfileVersion:              profile.Version,
		SessionID:                   sessionID,
		WorkspacePath:               binding.WorkspacePath,
		ResourceID:                  binding.ResourceID,
		Title:                       binding.Title,
		Description:                 binding.Description,
		CreatedAt:                   now,
		UpdatedAt:                   now,
		ProjectLLMConfig:            binding.ProjectLLMConfig,
		ProjectSelectedServers:      append([]string(nil), binding.ProjectSelectedServers...),
		ProjectSelectedSkills:       append([]string(nil), binding.ProjectSelectedSkills...),
		ProjectWorkflowContextPaths: append([]string(nil), binding.ProjectWorkflowContextPaths...),
	}
	document.Version = productConversationRegistryVersion
	document.Entries[entryKey] = record
	if err := store.writeDocument(ctx, path, document); err != nil {
		return ProductConversationRecord{}, err
	}
	record.IsDefaultAgent = record.ConversationKey == binding.ProjectDefaultAgentKey
	return record, nil
}

// rotate starts a fresh durable conversation for a product chat. It retains
// the product/project and its files; it deliberately does not erase the old
// chat history, which remains an audit record but is no longer the active
// conversation for this product resource.
func (store productConversationRegistryStore) rotate(
	ctx context.Context,
	userID string,
	profile agentprofiles.Profile,
	binding productConversationBinding,
) (ProductConversationRecord, error) {
	// The Crew's own key addresses its Main; starting it again needs a Main to start. Like resolveOrCreate, this never
	// creates one (optional Main, PLAT-746-966): a Crew without a Main answers "Main isn't ready" and nothing is written.
	var addressErr error
	if binding, addressErr = store.resolveProjectMainAddress(ctx, userID, profile, binding); addressErr != nil {
		return ProductConversationRecord{}, addressErr
	}
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.Lock()
	defer mutex.Unlock()

	document := productConversationRegistryDocument{
		Version: productConversationRegistryVersion,
		Entries: map[string]ProductConversationRecord{},
	}
	if raw, exists, err := store.read(ctx, path); err != nil {
		return ProductConversationRecord{}, fmt.Errorf("read product conversation registry: %w", err)
	} else if exists && strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &document); err != nil {
			return ProductConversationRecord{}, fmt.Errorf("decode product conversation registry: %w", err)
		}
		if document.Entries == nil {
			document.Entries = map[string]ProductConversationRecord{}
		}
	}

	now := store.now().UTC().Format(time.RFC3339Nano)
	entryKey := productConversationRegistryEntryKey(profile.ID, binding.ConversationKey)
	createdAt := now
	if existing, ok := document.Entries[entryKey]; ok && strings.TrimSpace(existing.CreatedAt) != "" {
		createdAt = existing.CreatedAt
	}
	record := ProductConversationRecord{
		ConversationID:              "conversation-" + store.newID(),
		ConversationKey:             binding.ConversationKey,
		ProfileID:                   profile.ID,
		ProfileVersion:              profile.Version,
		SessionID:                   "product-" + store.newID(),
		WorkspacePath:               binding.WorkspacePath,
		ResourceID:                  binding.ResourceID,
		Title:                       binding.Title,
		Description:                 binding.Description,
		ProjectLLMConfig:            binding.ProjectLLMConfig,
		ProjectSelectedServers:      append([]string(nil), binding.ProjectSelectedServers...),
		ProjectSelectedSkills:       append([]string(nil), binding.ProjectSelectedSkills...),
		ProjectWorkflowContextPaths: append([]string(nil), binding.ProjectWorkflowContextPaths...),
		CreatedAt:                   createdAt,
		UpdatedAt:                   now,
	}

	// A project manifest is an authoritative runtime binding. Update it before
	// exposing the new record, so an ordinary resolve after this call cannot
	// restore the previous project session.
	if strings.TrimSpace(binding.ManifestPath) != "" {
		if err := store.writeManifestSessionID(ctx, binding.ManifestPath, record.SessionID); err != nil {
			return ProductConversationRecord{}, err
		}
	}
	// The conversation this one replaces stays listed, so the product can
	// reopen it (its transcript is still in chat_history).
	if existing, ok := document.Entries[entryKey]; ok {
		rememberPreviousConversation(&document, entryKey, existing)
	}
	document.Version = productConversationRegistryVersion
	document.Entries[entryKey] = record
	if err := store.writeDocument(ctx, path, document); err != nil {
		return ProductConversationRecord{}, err
	}
	record.IsDefaultAgent = record.ConversationKey == binding.ProjectDefaultAgentKey
	return record, nil
}

// bindRuntime records the runtime selected for a conversation. A provider,
// model or reasoning-effort change is accepted and recorded. restartNeeded
// reports that the tmux-backed CLI process was launched with older settings;
// the caller closes it before the next turn so the shared runner relaunches it.
func (store productConversationRegistryStore) bindRuntime(
	ctx context.Context,
	userID string,
	profile agentprofiles.Profile,
	conversationKey string,
	provider, modelID, reasoningEffort string,
) (boundProvider string, restartNeeded bool, err error) {
	return store.bindRuntimeConfiguration(ctx, userID, profile, conversationKey, provider, modelID, reasoningEffort, nil, nil, nil)
}

func (store productConversationRegistryStore) bindRuntimeConfiguration(
	ctx context.Context,
	userID string,
	profile agentprofiles.Profile,
	conversationKey string,
	provider, modelID, reasoningEffort string,
	enabledServers, selectedSkills, workflowContextPaths []string,
	account ...productConversationAccount,
) (boundProvider string, restartNeeded bool, err error) {
	boundProvider, restartNeeded, _, err = store.bindRuntimeConfigurationChange(ctx, userID, profile, conversationKey, provider, modelID, reasoningEffort, enabledServers, selectedSkills, workflowContextPaths, account...)
	return boundProvider, restartNeeded, err
}

// bindRuntimeConfigurationChange is bindRuntimeConfiguration that also says whether the
// restart is needed only because the model or reasoning effort changed (same provider,
// tools, skills and account), which a Muse serve chat applies without restarting Muse.
func (store productConversationRegistryStore) bindRuntimeConfigurationChange(
	ctx context.Context,
	userID string,
	profile agentprofiles.Profile,
	conversationKey string,
	provider, modelID, reasoningEffort string,
	enabledServers, selectedSkills, workflowContextPaths []string,
	account ...productConversationAccount,
) (boundProvider string, restartNeeded bool, modelOnly bool, err error) {
	provider = strings.TrimSpace(provider)
	modelID = strings.TrimSpace(modelID)
	reasoningEffort = strings.TrimSpace(reasoningEffort)
	enabledServers = canonicalRuntimeSelection(enabledServers)
	selectedSkills = canonicalRuntimeSelection(selectedSkills)
	workflowContextPaths = canonicalRuntimeSelection(workflowContextPaths)
	path := productConversationRegistryPath(userID)
	mutex := productConversationRegistryMutex(path)
	mutex.Lock()
	defer mutex.Unlock()

	document := productConversationRegistryDocument{Version: productConversationRegistryVersion, Entries: map[string]ProductConversationRecord{}}
	raw, exists, readErr := store.read(ctx, path)
	if readErr != nil {
		return "", false, false, fmt.Errorf("read product conversation registry: %w", readErr)
	}
	if exists && strings.TrimSpace(raw) != "" {
		if decodeErr := json.Unmarshal([]byte(raw), &document); decodeErr != nil {
			return "", false, false, fmt.Errorf("decode product conversation registry: %w", decodeErr)
		}
		if document.Entries == nil {
			document.Entries = map[string]ProductConversationRecord{}
		}
	}
	entryKey := productConversationRegistryEntryKey(profile.ID, conversationKey)
	record, ok := document.Entries[entryKey]
	if !ok {
		return "", false, false, fmt.Errorf("product conversation %q is not registered", entryKey)
	}
	if bound := strings.TrimSpace(record.Provider); bound != "" {
		modelChanged := (modelID != "" && !strings.EqualFold(strings.TrimSpace(record.ModelID), modelID)) ||
			(reasoningEffort != "" && !strings.EqualFold(strings.TrimSpace(record.ReasoningEffort), reasoningEffort))
		otherChanged := !strings.EqualFold(bound, provider) ||
			!sameRuntimeSelection(record.EnabledServers, enabledServers) ||
			!sameRuntimeSelection(record.SelectedSkills, selectedSkills)
		restartNeeded = modelChanged || otherChanged
		modelOnly = modelChanged && !otherChanged
	}
	if len(account) > 0 {
		next := strings.TrimSpace(account[0].ConnectionID)
		// Recording the account a chat with none recorded already ran on needs no relaunch.
		if record.ConnectionID != next && !(strings.TrimSpace(record.ConnectionID) == "" && account[0].FillsUnrecorded) {
			restartNeeded = true
			modelOnly = false
		}
		if record.SkillFilesDigest != account[0].SkillFilesDigest && record.Provider != "" {
			restartNeeded = true
			modelOnly = false
		}
		record.SkillFilesDigest = account[0].SkillFilesDigest
		record.ConnectionID = next
	}
	record.Provider = provider
	if modelID != "" {
		record.ModelID = modelID
	}
	if reasoningEffort != "" {
		record.ReasoningEffort = reasoningEffort
	}
	record.EnabledServers = enabledServers
	record.SelectedSkills = selectedSkills
	record.WorkflowContextPaths = workflowContextPaths
	record.UpdatedAt = store.now().UTC().Format(time.RFC3339Nano)
	document.Version = productConversationRegistryVersion
	document.Entries[entryKey] = record
	if writeErr := store.writeDocument(ctx, path, document); writeErr != nil {
		return "", false, false, writeErr
	}
	return provider, restartNeeded, modelOnly, nil
}

// productConversationAccount is the account a turn binds its chat to. FillsUnrecorded: the chat
// had none recorded and this is the default its turns already resolved to, so recording it is not
// a runtime change.
type productConversationAccount struct {
	SkillFilesDigest string
	ConnectionID     string
	FillsUnrecorded  bool
}

func canonicalRuntimeSelection(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, raw := range values {
		value := strings.TrimSpace(raw)
		if value == "" {
			continue
		}
		key := strings.ToLower(value)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, value)
	}
	sort.Slice(result, func(i, j int) bool { return strings.ToLower(result[i]) < strings.ToLower(result[j]) })
	return result
}

func sameRuntimeSelection(left, right []string) bool {
	left = canonicalRuntimeSelection(left)
	right = canonicalRuntimeSelection(right)
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if !strings.EqualFold(left[index], right[index]) {
			return false
		}
	}
	return true
}

func firstNonEmptyStrings(primary, fallback []string) []string {
	if primary != nil {
		return primary
	}
	return fallback
}

func (store productConversationRegistryStore) writeManifestSessionID(ctx context.Context, manifestPath, sessionID string) error {
	raw, exists, err := store.read(ctx, manifestPath)
	if err != nil {
		return fmt.Errorf("read product manifest: %w", err)
	}
	if !exists {
		return fmt.Errorf("product manifest was not found")
	}
	var manifest map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &manifest); err != nil {
		return fmt.Errorf("decode product manifest: %w", err)
	}
	encodedSessionID, err := json.Marshal(sessionID)
	if err != nil {
		return fmt.Errorf("encode product session id: %w", err)
	}
	manifest["session_id"] = encodedSessionID
	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("encode product manifest: %w", err)
	}
	if err := store.write(ctx, manifestPath, string(encoded)+"\n"); err != nil {
		return fmt.Errorf("write product manifest: %w", err)
	}
	return nil
}

func (store productConversationRegistryStore) writeDocument(ctx context.Context, path string, document productConversationRegistryDocument) error {
	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return fmt.Errorf("encode product conversation registry: %w", err)
	}
	if err := store.write(ctx, path, string(data)+"\n"); err != nil {
		return fmt.Errorf("write product conversation registry: %w", err)
	}
	return nil
}

// displayTitle is the project's one name, its title (owner, 2 Dec: there is no separate identity name).
func (m productProjectManifest) displayTitle() string {
	return strings.TrimSpace(m.Title)
}

// purpose is a product project's one-line description for people and prompts. A Crew has none (owner, 25 Nov, #4046:
// a project has a name; each agent, Main included, keeps its own purpose); an old description in its product.json is
// ignored.
func (m productProjectManifest) purpose() string {
	if strings.TrimSpace(m.Product) == crewProfileID {
		return ""
	}
	return strings.TrimSpace(m.Description)
}

// UnmarshalJSON reads a project saved before #4688, when its default agent was stored as main_chat_key. One-off: each
// project is rewritten with default_agent_key on its next save; delete this once every server has moved.
func (m *productProjectManifest) UnmarshalJSON(data []byte) error {
	type plain productProjectManifest
	var saved struct {
		plain
		LegacyDefaultAgentKey string `json:"main_chat_key"`
	}
	if err := json.Unmarshal(data, &saved); err != nil {
		return err
	}
	*m = productProjectManifest(saved.plain)
	if m.DefaultAgentKey == "" {
		m.DefaultAgentKey = saved.LegacyDefaultAgentKey
	}
	return nil
}

type productProjectManifest struct {
	EmailInboxEnabled            *bool           `json:"email_inbox_enabled,omitempty"`
	DefaultAgentKey              string          `json:"default_agent_key,omitempty"`
	KnowledgebaseContractHistory json.RawMessage `json:"knowledgebase_contract_history,omitempty"`
	SharedKnowledgebase          json.RawMessage `json:"shared_knowledgebase,omitempty"`
	KnowledgebaseMode            string          `json:"knowledgebase_mode,omitempty"`
	BrainAccess                  string          `json:"brain_access,omitempty"`
	SchemaVersion                int             `json:"schema_version"`
	Product                      string          `json:"product,omitempty"`
	// OwnerID is the project's owner (PLAT-442): carried so manifest rewrites keep it.
	OwnerID              string                     `json:"owner_id,omitempty"`
	ID                   string                     `json:"id"`
	Title                string                     `json:"title,omitempty"`
	Label                string                     `json:"label,omitempty"`
	Description          string                     `json:"description,omitempty"`
	ChatInstructions     string                     `json:"chat_instructions,omitempty"`
	SessionID            string                     `json:"session_id,omitempty"`
	CreatedAt            string                     `json:"created_at,omitempty"`
	UpdatedAt            string                     `json:"updated_at,omitempty"`
	Schedules            []productschedule.Schedule `json:"-"`
	Triggers             []productWebhookTrigger    `json:"triggers,omitempty"`
	WorkflowContextPaths []string                   `json:"workflow_context_paths,omitempty"`
	Capabilities         struct {
		GitHubConnectionID string                         `json:"github_connection_id,omitempty"`
		SlackConnectionID  string                         `json:"slack_connection_id,omitempty"`
		GmailConnectionID  string                         `json:"gmail_connection_id,omitempty"`
		LLMConfig          *workflowtypes.PresetLLMConfig `json:"llm_config,omitempty"`
		Notifications      *WorkflowNotificationConfig    `json:"notifications,omitempty"`
		SelectedServers    []string                       `json:"selected_servers,omitempty"`
		// ChosenVaultAppsOnly is "Use all my apps automatically" off (PLAT-856-394).
		ChosenVaultAppsOnly bool     `json:"chosen_vault_apps_only,omitempty"`
		SelectedSkills      []string `json:"selected_skills,omitempty"`
		// Pointer keeps an explicit empty selection when schedule updates rewrite the runtime manifest.
		SelectedGlobalSecretNames *[]string `json:"selected_global_secret_names,omitempty"`
		WorkflowContextPaths      []string  `json:"workflow_context_paths,omitempty"`
		// The UI writes these on creation; the struct must carry them so
		// server-side manifest rewrites (trigger saves, selection updates)
		// preserve rather than drop them.
		SelectedTools        []string `json:"selected_tools,omitempty"`
		BrowserMode          string   `json:"browser_mode,omitempty"`
		BrowserCDPPort       int      `json:"browser_cdp_port,omitempty"`
		UseCodeExecutionMode bool     `json:"use_code_execution_mode,omitempty"`
		// NativeAgentTools ("Native agent tools" in the crew UI) runs the crew's
		// coding agents in agent_tools mode full: their own tools in a sandbox
		// limited to the crew's folders. On by default: nil means on, only an
		// explicit false turns it off.
		NativeAgentTools *bool `json:"native_agent_tools,omitempty"`
		// DeveloperTools controls per-project developer surfaces: "auto" (default), "on", or "off" (#4970).
		DeveloperTools string `json:"developer_tools,omitempty"`
	} `json:"capabilities,omitempty"`
}

type productProjectStore struct {
	listPaths func(context.Context, string) ([]string, bool, error)
	read      func(context.Context, string) (string, bool, error)
}

func defaultProductProjectStore() productProjectStore {
	return productProjectStore{
		// Discovery needs only <root>/<project>/product.json (depth 1). Depth 3 returned four levels of every
		// Crew's files (.tmp, .calls, skills, code) several times per message, which kept the server's CPU busy
		// and made chats and terminals slow to open.
		listPaths: func(ctx context.Context, root string) ([]string, bool, error) {
			if root == workspaceref.SharedCrewRoot {
				paths, err := listSharedCrewManifestPaths(ctx, productProjectStore{}, "")
				return paths, len(paths) > 0, err
			}
			listing, exists, err := listWorkspaceFolder(ctx, root, 1)
			if err != nil || !exists {
				return nil, exists, err
			}
			paths := []string{}
			collectWorkspaceFilePaths(listing, &paths)
			return paths, true, nil
		},
		read: readFileFromWorkspace,
	}
}

func resolveProductProjectBinding(ctx context.Context, userID string, profile agentprofiles.Profile, projectID string) (productConversationBinding, error) {
	binding, err := resolveProductProjectBindingWithStore(ctx, userID, profile, projectID, defaultProductProjectStore())
	if err != nil {
		return binding, err
	}
	return binding, nil
}

// errProjectNotFound marks "no such project in this root", as opposed to a project that is there and broken
// (duplicate id, incomplete manifest, unreadable): only the former may fall through to another location.
var errProjectNotFound = errors.New("project not found")

func resolveProductProjectBindingWithStore(ctx context.Context, userID string, profile agentprofiles.Profile, projectID string, store productProjectStore) (productConversationBinding, error) {
	conversationKey := strings.TrimSpace(projectID)
	resourceProjectID, _, _ := strings.Cut(conversationKey, ":")
	if resourceProjectID == "" {
		return productConversationBinding{}, fmt.Errorf("project conversation key has no project id")
	}
	if isProjectProfileID(profile.ID) {
		owner := sanitizeUserIDForPath(userID)
		return resolveProductProjectBindingInRoot(ctx, profile, workspaceref.SharedCrewRoot, conversationKey, resourceProjectID, store, func(folder string) bool {
			record, found := defaultProjectOwners().sharedRootRecord(folder)
			return found && record.Product == profile.ID && record.OwnerID == owner
		})
	}
	projectsRoot, err := cleanAgentProfileWorkspace(profile.Runtime.Workspace.ProjectsRoot, userID)
	if err != nil {
		return productConversationBinding{}, err
	}
	return resolveProductProjectBindingInRoot(ctx, profile, agentProfileRuntimeWorkspace(userID, projectsRoot), conversationKey, resourceProjectID, store, nil)
}

// resolveProductProjectBindingInRoot finds one project in runtimeRoot by its manifest. ownerOK, when set, must accept
// the project's folder name: a shared root holds every owner's projects, and who owns one is the server's registry
// (PLAT-449), never the manifest.
func resolveProductProjectBindingInRoot(
	ctx context.Context,
	profile agentprofiles.Profile,
	runtimeRoot, conversationKey, resourceProjectID string,
	store productProjectStore,
	ownerOK func(folder string) bool,
) (productConversationBinding, error) {
	paths, exists, err := store.listPaths(ctx, runtimeRoot)
	if err != nil {
		return productConversationBinding{}, fmt.Errorf("list product projects: %w", err)
	}
	if !exists {
		return productConversationBinding{}, fmt.Errorf("product projects root does not exist: %w", errProjectNotFound)
	}
	sort.Strings(paths)

	var matched *productConversationBinding
	rootPrefix := strings.TrimSuffix(filepath.ToSlash(runtimeRoot), "/") + "/"
	seenCandidatePaths := make(map[string]struct{}, len(paths))
	for _, candidate := range paths {
		candidate = filepath.ToSlash(strings.TrimSpace(candidate))
		if !strings.HasPrefix(candidate, rootPrefix) || !strings.HasSuffix(candidate, "/product.json") {
			continue
		}
		if isProjectProfileID(profile.ID) && !projectDiscoveryRootIsCurrent(strings.TrimSuffix(candidate, "/product.json")) {
			continue
		}
		if ownerOK != nil {
			// The shared root: exactly <root>/<folder>/product.json, and not a hidden bookkeeping folder.
			folder := strings.TrimSuffix(strings.TrimPrefix(candidate, rootPrefix), "/product.json")
			if folder == "" || strings.Contains(folder, "/") || strings.HasPrefix(folder, ".") {
				continue
			}
			// The registry decides ownership by folder alone, so check it before reading the manifest: the shared
			// root holds every owner's Crews, and reading all of them to resolve one of the caller's made each
			// resolution cost one workspace read per Crew on the server.
			if !ownerOK(folder) {
				continue
			}
			// The registry identifies the requested Crew before any file read.
			// An unrelated missing or unreadable Crew must not block this one.
			record, found := defaultProjectOwners().sharedRootRecord(folder)
			if !found || record.ProjectID != resourceProjectID {
				continue
			}
		}
		// The workspace listing can return a folder both nested under its root
		// and as a top-level item, which repeats the same file path. That is one
		// manifest, not a duplicate project id. Different paths with the same id
		// remain a hard error below.
		if _, seen := seenCandidatePaths[candidate]; seen {
			continue
		}
		seenCandidatePaths[candidate] = struct{}{}
		raw, found, readErr := store.read(ctx, candidate)
		if readErr != nil {
			return productConversationBinding{}, fmt.Errorf("read project manifest %s: %w", candidate, readErr)
		}
		if !found {
			continue
		}
		var manifest productProjectManifest
		if json.Unmarshal([]byte(raw), &manifest) != nil ||
			strings.TrimSpace(manifest.Product) != profile.ID ||
			strings.TrimSpace(manifest.ID) != resourceProjectID {
			continue
		}
		if strings.TrimSpace(manifest.Title) == "" {
			return productConversationBinding{}, fmt.Errorf("project %q has an incomplete product manifest", resourceProjectID)
		}
		if isProjectProfileID(profile.ID) {
			runtimePath := filepath.ToSlash(filepath.Join(filepath.Dir(candidate), "workflow.json"))
			if runtimeRaw, runtimeFound, runtimeErr := store.read(ctx, runtimePath); runtimeErr != nil {
				return productConversationBinding{}, fmt.Errorf("read project runtime manifest %s: %w", runtimePath, runtimeErr)
			} else if runtimeFound {
				var runtimeManifest productProjectManifest
				if err := json.Unmarshal([]byte(runtimeRaw), &runtimeManifest); err != nil {
					return productConversationBinding{}, fmt.Errorf("decode project runtime manifest %s: %w", runtimePath, err)
				}
				manifest.Capabilities = runtimeManifest.Capabilities
				manifest.Schedules = runtimeManifest.Schedules
				manifest.Triggers = runtimeManifest.Triggers
				manifest.SharedKnowledgebase = runtimeManifest.SharedKnowledgebase
				manifest.KnowledgebaseMode = runtimeManifest.KnowledgebaseMode
				manifest.BrainAccess = runtimeManifest.BrainAccess
				manifest.KnowledgebaseContractHistory = runtimeManifest.KnowledgebaseContractHistory
				manifest.WorkflowContextPaths = runtimeManifest.WorkflowContextPaths
			}
		}
		if matched != nil {
			return productConversationBinding{}, fmt.Errorf("project id %q is duplicated", resourceProjectID)
		}
		workspacePath := filepath.ToSlash(filepath.Dir(candidate))
		matched = &productConversationBinding{
			ConversationKey:             conversationKey,
			WorkspacePath:               workspacePath,
			ManifestPath:                candidate,
			ResourceID:                  resourceProjectID,
			Title:                       strings.TrimSpace(manifest.Title),
			Description:                 manifest.purpose(),
			AuthoritativeSessionID:      strings.TrimSpace(manifest.SessionID),
			ProjectLLMConfig:            manifest.Capabilities.LLMConfig,
			ProjectSelectedServers:      teamWayServers(ctx, workspacePath, manifest.Capabilities.SelectedServers, manifest.Capabilities.ChosenVaultAppsOnly),
			ProjectSelectedSkills:       append([]string(nil), manifest.Capabilities.SelectedSkills...),
			ProjectWorkflowContextPaths: append([]string(nil), firstNonEmptyStrings(manifest.WorkflowContextPaths, manifest.Capabilities.WorkflowContextPaths)...),
			// No user switch for a Crew or a Code (user, 2026-09-29): native
			// agent tools are always on, even where an older project stored
			// "off".
			ProjectNativeAgentTools: true,
		}
		matched.ProjectDefaultAgentKey = strings.TrimSpace(manifest.DefaultAgentKey)
		matched.ProjectDefaultAddress = conversationKey == resourceProjectID
		// Only the legacy/default project chat is tied to product.json's one
		// session_id. Additional tabs are independent and live solely in the
		// shared product conversation registry.
		if conversationKey != resourceProjectID && conversationKey != matched.ProjectDefaultAgentKey {
			matched.ManifestPath = ""
			matched.AuthoritativeSessionID = ""
		}
		if matched.ProjectDefaultAgentKey != "" {
			matched.AuthoritativeSessionID = ""
		}
	}
	if matched == nil {
		return productConversationBinding{}, fmt.Errorf("project %q was not found: %w", resourceProjectID, errProjectNotFound)
	}
	return *matched, nil
}

// resolveIsolatedScheduleBinding is resolveProductConversationBinding's
// singleton case with a fixed "pulse" key instead of "main" — a second,
// independent registry entry (its own session, workspace binding otherwise
// identical) for a schedule that declared Isolated. Not reachable from the
// client-facing conversation_key parameter: that boundary's job is to reject
// exactly this kind of caller-chosen key on a singleton profile, so this is
// a distinct, server-internal path for the scheduler alone, not a relaxation
// of that check.
func resolveIsolatedScheduleBinding(ctx context.Context, userID string, profile agentprofiles.Profile) (productConversationBinding, error) {
	return resolveIsolatedProductBinding(ctx, userID, profile, "pulse", profile.Name+" (check-in)")
}

// resolveIsolatedProjectAutomationBinding gives one project schedule or
// trigger a conversation of its own. It inherits the Crew project's workspace
// and capability policy, but it is not authoritative for product.json's main
// session id. Every schedule, webhook and caller binding keeps one continuing
// chat across runs, keyed by its ID. None steers or writes into the Crew chat.
func resolveIsolatedProjectAutomationBinding(ctx context.Context, userID string, profile agentprofiles.Profile, projectID, kind, automationID, title string) (productConversationBinding, error) {
	base, err := resolveProductConversationBinding(ctx, userID, profile, projectID)
	if err != nil {
		return productConversationBinding{}, err
	}
	return isolateProjectAutomationBinding(base, projectID, kind, automationID, title)
}

// isolatedAutomationConversationKey is the conversation key of a schedule's or trigger's own conversation. The run
// and the run list both use it, so a reply typed there lands where the next run continues.
func isolatedAutomationConversationKey(projectID, kind, automationID string) string {
	return strings.TrimSpace(projectID) + ":" + strings.ToLower(strings.TrimSpace(kind)) + ":" + strings.TrimSpace(automationID)
}

func isolateProjectAutomationBinding(base productConversationBinding, projectID, kind, automationID, title string) (productConversationBinding, error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind != "schedule" && kind != "trigger" && kind != "function" && kind != "messages" {
		return productConversationBinding{}, fmt.Errorf("invalid isolated automation kind %q", kind)
	}
	key := isolatedAutomationConversationKey(projectID, kind, automationID)
	if !productConversationKeyPattern.MatchString(key) {
		return productConversationBinding{}, fmt.Errorf("invalid isolated automation conversation key %q", key)
	}
	base.ConversationKey = key
	// This key is an execution conversation, never the optional Main address.
	// Retaining Main-address resolution with an empty ManifestPath refused
	// product Ask/callback turns before they could reach their normal lane.
	base.ProjectDefaultAddress = false
	base.ProjectDefaultAgentKey = ""
	base.ManifestPath = ""
	base.AuthoritativeSessionID = ""
	base.Title = firstNonEmptyTrimmed(title, base.Title+" · "+kind)
	return base, nil
}

// resolveIsolatedProductBinding gives a singleton profile a further
// conversation of its own under a server-chosen key — a schedule's, or a
// second phone's — on the same workspace, apart from the profile's main
// conversation. Server-internal: the client-facing binding keeps rejecting
// keys for singleton profiles.
func resolveIsolatedProductBinding(ctx context.Context, userID string, profile agentprofiles.Profile, key, title string) (productConversationBinding, error) {
	if mode := strings.ToLower(strings.TrimSpace(profile.Runtime.Conversation.Mode)); mode != agentprofiles.ConversationModeSingleton {
		return productConversationBinding{}, fmt.Errorf("isolated conversations are only supported for singleton-conversation profiles, got %q", mode)
	}
	key = strings.TrimSpace(key)
	if key == "" || key == "main" || !productConversationKeyPattern.MatchString(key) {
		return productConversationBinding{}, fmt.Errorf("invalid isolated conversation key %q", key)
	}
	workspacePath, err := cleanAgentProfileWorkspace(profile.Runtime.Workspace.Root, userID)
	if err != nil {
		return productConversationBinding{}, fmt.Errorf("invalid product workspace root: %w", err)
	}
	return productConversationBinding{
		ConversationKey: key,
		WorkspacePath:   workspacePath,
		Title:           firstNonEmptyTrimmed(title, profile.Name),
	}, nil
}

func resolveProductConversationBinding(ctx context.Context, userID string, profile agentprofiles.Profile, requestedKey string) (productConversationBinding, error) {
	mode := strings.ToLower(strings.TrimSpace(profile.Runtime.Conversation.Mode))
	switch mode {
	case agentprofiles.ConversationModeSingleton:
		if key := strings.TrimSpace(requestedKey); key != "" && key != "main" {
			return productConversationBinding{}, fmt.Errorf("singleton product does not accept conversation_key %q", key)
		}
		workspacePath, err := cleanAgentProfileWorkspace(profile.Runtime.Workspace.Root, userID)
		if err != nil {
			return productConversationBinding{}, fmt.Errorf("invalid product workspace root: %w", err)
		}
		return productConversationBinding{
			ConversationKey: "main",
			WorkspacePath:   workspacePath,
			Title:           profile.Name,
		}, nil
	case agentprofiles.ConversationModeKeyed:
		key := strings.TrimSpace(requestedKey)
		if !productConversationKeyPattern.MatchString(key) {
			return productConversationBinding{}, fmt.Errorf("conversation_key is required and must be a stable product resource id")
		}
		if strings.ToLower(strings.TrimSpace(profile.Runtime.Conversation.KeyType)) != agentprofiles.ConversationKeyTypeProject {
			return productConversationBinding{}, fmt.Errorf("unsupported product conversation key type")
		}
		return resolveProductProjectBinding(ctx, userID, profile, key)
	default:
		return productConversationBinding{}, fmt.Errorf("agent profile does not declare a product conversation policy")
	}
}
