package server

import (
	"context"
	"strings"
	"time"
)

// Co-owners reach each other's agents (owner, 29 Nov, #4774). In a Crew that lives on the server, the main owner and
// its co-owners may message any agent of each other's that they can see in the project's menu, with no Team. Users
// keep reaching only their own chats.
//
// The grant is never stored. Its id names the agent and the sender, and authorizeShare recomputes it at every send,
// delivery, read and reply from the current seats and menu, so removing a co-owner, a seat becoming a User, the agent
// going Only me or being removed ends it at once. It rides on the existing share fence (conversationShareErr,
// externalAuthorizeSharedPeer, the per-sender quota), so there is no second cross-person path.
const crewSeatSharePrefix = "seat:"

func crewSeatShareID(agentID, subject string) string {
	return crewSeatSharePrefix + agentID + ":" + subject
}

func crewSeatShare(shareID string) bool { return strings.HasPrefix(shareID, crewSeatSharePrefix) }

var errCrewSeatEnded = admissionRefused("That agent can no longer be reached: the owner and co-owners of a project reach each other's agents only while both still build it and the agent shows in its menu.")

// crewSeatBuilder: the main owner or a co-owner of the Crew at root, never one of its Users.
func crewSeatBuilder(root, userID string) bool {
	return crewSeatBuilderWithTeamSet(root, userID, nil)
}

func crewSeatBuilderWithTeamSet(root, userID string, teamSet *crewCallerTeamProjectSet) bool {
	return strings.TrimSpace(userID) != "" && crewProjectOwnedByCallerWithTeamSet(userID, root, teamSet) && !crewIsProjectUserWithTeamSet(root, userID, teamSet)
}

// crewSeatReaches says whether sender may message this hosted agent of another builder of the same server Crew: both
// build it, and the agent's chat is one the sender's menu lists (crewOwnerChatRecords: Only me agents are not).
func crewSeatReaches(ctx context.Context, sender string, a namedMessageAgent) bool {
	if IsLocalMode() || a.Hosted == nil || a.Hosted.Profile != crewProfileID || sanitizeUserIDForPath(sender) == sanitizeUserIDForPath(a.UserID) || !crewLivesOnServer(a.Hosted.Project) {
		return false
	}
	record, err := currentHostedBridgeRecord(ctx, a.UserID, *a.Hosted)
	if err != nil {
		return false
	}
	root := record.WorkspacePath
	if crewSeatBuilder(root, sender) && crewSeatBuilder(root, a.UserID) {
		tabs, err := crewOwnerChatRecords(ctx, sender, a.Hosted.Profile, a.Hosted.Project, root)
		if err == nil {
			for _, tab := range tabs {
				if sanitizeUserIDForPath(tab.OwnerID) == sanitizeUserIDForPath(a.UserID) && tab.Record.ConversationKey == a.Hosted.Chat {
					return true
				}
			}
		}
		return crewServerAskAdmits(a.Hosted.Project, a.UserID, a.Hosted.Chat, sender)
	}
	return crewServerExplicitAskOrChosen(a.Hosted.Project, a.UserID, a.Hosted.Chat, sender)
}

// crewSeatTarget is the message target for another builder's agent, carrying the seat grant like a share.
func crewSeatTarget(sender string, a namedMessageAgent) triggerTarget {
	return triggerTarget{NamedAgentID: a.ID, Hosted: a.Hosted, Kind: triggerCallerUser, Label: agentLabel(a), ShareOwnerUserID: a.UserID, ShareID: crewSeatShareID(a.ID, sender)}
}

// authorizeSeatShare is authorizeShare for a seat grant: a share-shaped answer computed now, with the agent's person
// as owner and the sender as its only subject.
func (s agentMessageStore) authorizeSeatShare(shareID string, version int, now time.Time) (agentShare, error) {
	agentID, subject, ok := strings.Cut(strings.TrimPrefix(shareID, crewSeatSharePrefix), ":")
	if !ok || version != 0 || agentID == "" || subject == "" {
		return agentShare{}, errCrewSeatEnded
	}
	for _, a := range s.Agents {
		if a.ID != agentID {
			continue
		}
		if !crewSeatReaches(context.Background(), subject, a) {
			return agentShare{}, errCrewSeatEnded
		}
		return agentShare{ID: shareID, OwnerUserID: a.UserID, AgentID: a.ID, SubjectUserID: subject, Capability: shareCapabilityChat, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}, nil
	}
	return agentShare{}, errCrewSeatEnded
}
