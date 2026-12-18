package server

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
)

// agentAdmissionRefusal is a recheck's confirmed refusal (access removed, a Watcher removed, the sending connection
// no longer authorized), as opposed to a store or runtime error that may pass: a held message is dropped only on this.
type agentAdmissionRefusal struct{ err error }

func (e agentAdmissionRefusal) Error() string { return e.err.Error() }
func (e agentAdmissionRefusal) Unwrap() error { return e.err }

func admissionRefused(text string) error { return agentAdmissionRefusal{err: errors.New(text)} }

type agentAdmissionRuleError struct {
	Rule string
	Err  error
}

func (e agentAdmissionRuleError) Error() string { return e.Err.Error() }
func (e agentAdmissionRuleError) Unwrap() error { return e.Err }
func agentAdmissionErrorClass(err error) string {
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "deadline"
	}
	var refusal agentAdmissionRefusal
	if errors.As(err, &refusal) {
		return "refused"
	}
	return "unavailable"
}

// Resolve authority again immediately before a queued delivery enters a turn.
// Persist only the connection ID, never its bearer token. Own named-agent mail
// follows current account access across CLI sign-in replacement; narrowed keys,
// other people and project callers retain their original grant checks.
func (api *StreamingAPI) recheckAgentMessageAdmission(ctx context.Context, c agentConversation, m agentMessage) (retErr error) {
	check := "destination"
	defer func() {
		if retErr == nil && ctx.Err() != nil {
			retErr = ctx.Err()
		}
		if retErr != nil {
			// A canceled lookup is not proof that a sender lost permission.
			// In particular Team discovery can fail closed after its request expires.
			var nested agentAdmissionRuleError
			if errors.As(retErr, &nested) {
				check += "." + nested.Rule
			}
			var team crewTeamReachRefusal
			if errors.As(retErr, &team) {
				check += ".team_" + team.reason
			}
			if ctx.Err() != nil {
				retErr = ctx.Err()
			}
			retErr = agentAdmissionRuleError{Rule: check, Err: retErr}
			// Retries of the same message log once per change (log check 9 Dec: one message to a paused watcher
			// wrote four lines a minute for hours).
			if logOnChange("agent_message_admission|"+m.ID, "[AGENT_MESSAGE] action=admission_failed thread=%s message=%s rule=%s class=%s err=%v", c.ID, m.ID, check, agentAdmissionErrorClass(retErr), retErr) {
				logAgentMessageIdentityRefusal(c.ID, "delivery", check, nil, "")
			}
		}
	}()
	source, dest := c.Endpoints[m.From], c.Endpoints[1-m.From]
	if err := validateMessageDestination(ctx, dest); err != nil {
		return err
	}
	check = "shared_contact"
	if err := recheckAgentConversationContact(ctx, c); err != nil {
		return err
	}
	if source.ConditionJob != "" {
		if api.projectActions == nil {
			return fmt.Errorf("watcher caller unavailable")
		}
		job, err := api.projectActions.Job(ctx, source.UserID, source.ConditionJob)
		if err != nil {
			if strings.HasPrefix(err.Error(), "product schedule ") && strings.HasSuffix(err.Error(), "not found for this user") {
				return err
			}
			return conditiontrigger.HoldError{Err: err}
		}
		if job.Schedule.Condition == nil {
			return admissionRefused("watcher caller was removed")
		}
		if !job.Effective().Enabled {
			// Automatic completion stops future checks, not the exact action
			// already accepted by this one-time watcher. All access checks below
			// still apply; a manual pause before acceptance still holds delivery.
			l, err := api.projectActions.conditionService().engine.Read(ctx, conditionKey(job))
			if err != nil {
				return conditiontrigger.HoldError{Err: err}
			}
			cfg := job.Schedule.Condition
			onceDone := cfg.Once && !l.OnceCompletedAt.IsZero() && l.OnceRevision == cfg.Revision() && m.Submission == conditiontrigger.Submission(conditionKey(job), l.OnceEventID)
			if !onceDone && !watchEndedAfterMessage(cfg, l, m.SentAt) {
				return conditiontrigger.ErrPaused
			}
		}
		if err := api.projectActions.conditionService().authorize(ctx, job, *job.Schedule.Condition); err != nil {
			var permanent conditiontrigger.PermanentError
			if errors.As(err, &permanent) {
				return err
			}
			return conditiontrigger.HoldError{Err: err}
		}
	}
	if source.ShareID != "" || dest.ShareID != "" {
		store, err := readAgentMessageStore(ctx)
		if err != nil {
			return fmt.Errorf("sharing is unavailable")
		}
		if err := store.conversationShareErr(c, time.Now().UTC()); err != nil {
			return err
		}
	}
	check = "sender_login"
	if m.SenderWebsiteSession != "" && sessionRevoked(m.SenderWebsiteSession) {
		return admissionRefused("sending login is no longer authorized")
	}
	if m.SenderConnectionID != "" {
		check = "sender_connection"
		claims, err := agentMessageConnectionClaims(ctx, m.SenderConnectionID)
		if err != nil && source.External && source.NamedAgentID != "" && source.UserID == dest.UserID && strings.HasPrefix(m.SenderConnectionID, "oauth-") {
			// The historical CLI grant proves provenance only. It is never made
			// live again and gives no authority to a different account or agent.
			store, e := openMCPOAuthStore()
			if e == nil {
				var user, client string
				e = store.db.QueryRowContext(ctx, `SELECT user_id,client_id FROM tokens WHERE family_id=? LIMIT 1`, strings.TrimPrefix(m.SenderConnectionID, "oauth-")).Scan(&user, &client)
				store.Close()
				if e == nil && user == source.UserID && client == cliOAuthClientID {
					person := &UserClaims{UserID: source.UserID}
					access := userAccessForClaims(person)
					if !access.Disabled && (IsMultiUserMode() && access.Known || !IsMultiUserMode() && user == GetDefaultUserID()) {
						claims = person
						err = nil
					}
				}
			}
		}
		if err != nil || claims.UserID != source.UserID {
			return admissionRefused("sending connection is no longer authorized")
		}
		if source.NamedAgentID != "" {
			check = "sender_named_binding"
			agent, err := namedAgentByID(ctx, source.UserID, source.NamedAgentID)
			if err != nil || !namedAgentConnectionAllowed(agent, claims) {
				return admissionRefused("sending named agent is no longer authorized")
			}
		}
		// A published runtime may reply only in the inbox already admitted for
		// this exact asker (checked above). That message delivery does not need
		// or grant product tools in the asker's private Crew.
		if source.PublishedAgent == "" {
			check = "sender_peer_grant"
			view := hostedInboxReplyClaims(claims, c, m.From)
			peer, peerErr := publishedAgentAuthorizationPeer(ctx, dest)
			if peerErr != nil {
				return peerErr
			}
			_ = peer // publication identity was checked above; mailbox authority stays scoped to c
			if err := api.externalAuthorizeConversationPeer(context.WithValue(ctx, UserContextKey, claims), view, c, m.From, view == claims); err != nil {
				return err
			}
		}
	}
	for _, e := range c.Endpoints {
		if e.Hosted != nil {
			check = "hosted_participant_binding"
			if err := validateMessageDestination(ctx, e); err != nil {
				return err
			}
		}
		check = "participant_account"
		claims := &UserClaims{UserID: e.UserID}
		if userAccessForClaims(claims).Disabled {
			return fmt.Errorf("message participant account is disabled")
		}
		if e.External {
			if e.NamedAgentID != "" {
				if _, err := namedAgentByID(ctx, e.UserID, e.NamedAgentID); err != nil {
					return err
				}
			}
			continue
		}
		actor := firstNonEmptyTrimmed(e.Guest, e.UserID)
		if userAccessForClaims(&UserClaims{UserID: actor}).Disabled {
			return fmt.Errorf("message participant account is disabled")
		}
		if e.Kind == triggerCallerWorkflow {
			if strings.Contains(e.ChatKey, codeChatSideMarker) {
				return admissionRefused("Workflow chat tabs are retired. Use a project agent instead.")
			}
			manifest, found, err := ReadWorkflowManifest(ctx, e.Path)
			if err != nil || !found || manifest == nil || manifest.ID != e.ID {
				return fmt.Errorf("message workflow is unavailable or was replaced")
			}
			if workflowAccessForManifest(claims, manifest) == WorkflowAccessNone {
				return fmt.Errorf("message participant no longer has workflow access")
			}
		} else if e.Kind == triggerCallerCrew {
			check = "crew_runtime"
			if api.projectActions == nil || api.projectActions.registry == nil {
				return fmt.Errorf("Project runtime unavailable")
			}
			check = "crew_profile"
			profile, err := api.projectActions.registry.Resolve(e.Profile, 0, actor)
			if err != nil || !userAllowedProduct(&UserClaims{UserID: actor}, profile.Product) {
				return fmt.Errorf("message participant no longer has project access")
			}
			// A Team member on their Mac is an endpoint of a Crew they don't own (owner, 6 Nov: any two people in a Team can
			// message each other's agents). Their Team record is the access, checked again at each delivery.
			if crewTeamMemberOnMac(e.ID, e.UserID) {
				continue
			}
			check = "crew_binding"
			binding, err := resolveCrewProjectBinding(ctx, actor, profile, e.ID, "")
			if err != nil || (binding.OwnerID != e.UserID && !(binding.OwnedByCaller && isSideChatConversationKey(e.ChatKey) && crewIsCoOwner(binding.Binding.WorkspacePath, e.UserID))) || canonicalCrewWorkspaceRoot(agentProfileRuntimeWorkspace(binding.OwnerID, binding.Binding.WorkspacePath)) != canonicalCrewWorkspaceRoot(e.Path) {
				return fmt.Errorf("message project is unavailable or ownership changed")
			}
		}
	}
	return nil
}

func agentMessageConnectionClaims(ctx context.Context, id string) (*UserClaims, error) {
	if strings.HasPrefix(id, "oauth-") {
		// A saved message or already-authenticated stream follows the sign-in,
		// not the short-lived access token used when it started. Incoming HTTP
		// still authenticates its bearer separately. LiveFamily rechecks the
		// parent/binding, revocation, refresh expiry and current account access.
		store, err := openMCPOAuthStore()
		if err != nil {
			return nil, err
		}
		defer store.Close()
		grant, err := store.LiveFamily(ctx, strings.TrimPrefix(id, "oauth-"))
		if err != nil {
			return nil, err
		}
		return accessTokenClaims(mcpOAuthTokenForGrant(grant))
	}
	store, err := openAccessTokens()
	if err != nil {
		return nil, err
	}
	defer store.Close()
	token, err := store.Active(ctx, id, time.Now())
	if err != nil {
		return nil, err
	}
	return accessTokenClaims(token)
}

// watchEndedAfterMessage: a chat's watch that ended on its own (its time ran out, or it got the reply it waited for)
// is switched off right after it sends its last message. That message was held as "watcher is paused" and retried
// forever (#8946). It is delivered when it was sent before the watch ended; a watch the person paused has no end time
// and still holds its messages.
func watchEndedAfterMessage(cfg *conditiontrigger.Config, l conditiontrigger.Ledger, sentAt time.Time) bool {
	return cfg != nil && cfg.Native() && !l.CompletedAt.IsZero() && !sentAt.IsZero() && !sentAt.After(l.CompletedAt.Add(time.Minute))
}
