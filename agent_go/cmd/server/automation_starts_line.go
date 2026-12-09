package server

import (
	"context"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/projectactions"
)

// What a schedule or webhook starts, as the one plain line the Automations pages print (the server decides it, the
// page shows it). A schedule belongs to one workflow, so a run is "Runs the workflow" plus the saved setting (input preset) it
// uses; a message schedule names the agent that gets the message.

const automationStartsWorkflow = "Runs the workflow"

// automationStartsWorkflowLine is "Runs the workflow · <saved setting>", or "Runs the workflow" with none.
func automationStartsWorkflowLine(inputPreset string) string {
	if preset := strings.TrimSpace(inputPreset); preset != "" {
		return automationStartsWorkflow + " · " + preset
	}
	return automationStartsWorkflow
}

// automationStartsMessageLine is "Sends a message to <agent>".
func automationStartsMessageLine(agent string) string {
	return "Sends a message to " + firstNonEmptyTrimmed(agent, "the default agent")
}

// workflowScheduleStartsLine is the line for a schedule or webhook saved on a workflow. A Crew workflow always runs
// itself. An older workflow can also run one step, or send its own messages to the workflow's Builder chat.
func workflowScheduleStartsLine(manifest *WorkflowManifest, sched WorkflowSchedule) string {
	if manifest != nil && manifest.crewExecutable != nil {
		return automationStartsWorkflowLine(sched.InputPreset)
	}
	if sched.Webhook != nil && strings.TrimSpace(sched.Webhook.StepID) != "" {
		return "Runs one step of the workflow"
	}
	instructions := strings.ToLower(strings.Join(sched.Messages, "\n"))
	switch {
	case strings.Contains(instructions, "execute_step") || strings.Contains(instructions, "run only step-"):
		return "Runs one step of the workflow"
	case strings.TrimSpace(instructions) != "" && !strings.Contains(instructions, "run_full_workflow") && sched.WorkshopMode == "workshop" && sched.ScheduleType != "webhook":
		return automationStartsMessageLine("the Builder")
	}
	line := automationStartsWorkflowLine(sched.InputPreset)
	routes := []string{}
	for _, route := range sched.RouteSelections {
		if route = strings.TrimSpace(route); route != "" {
			routes = append(routes, route)
		}
	}
	if len(routes) == 1 {
		line += " · " + routes[0] + " route"
	} else if len(routes) > 1 {
		line += " · chosen routes"
	}
	return line
}

// productScheduleStartsLine is the line for a Crew (or product) schedule. A schedule with a workflow target runs the
// Crew's workflow; any other schedule sends its messages to an agent and says which chat (owner, 9 Nov): "Sends a
// message to Main · its own chat" for the schedule's own chat, or "· <chat name>" for an existing chat (the tab it
// was set in, else Main). A Watcher keeps checking something and is listed on its own page, so it has no line here.
func productScheduleStartsLine(job productScheduleJob) string {
	return productScheduleStartsLineWithChats(job, nil)
}

func productScheduleStartsLineWithChats(job productScheduleJob, chats []crewOwnerChat) string {
	sched := job.Effective()
	switch {
	case sched.Condition != nil:
		return ""
	case strings.TrimSpace(sched.WorkflowID) != "":
		return automationStartsWorkflowLine(sched.InputPreset)
	case strings.TrimSpace(job.ProjectID) == "":
		return automationStartsMessageLine(job.Profile.Name)
	}
	agent := firstNonEmptyTrimmed(job.AgentName, "the default agent")
	if job.Schedule.New {
		return automationStartsMessageLine(agent) + " · a new chat each time"
	}
	if job.Schedule.Isolated {
		return automationStartsMessageLine(agent) + " · its own chat"
	}
	chatKey := scheduleChatKey(job)
	if chatKey == "" {
		return automationStartsMessageLine("the default agent")
	}
	name := projectScheduleAgentNameFromChats(job, chatKey, chats)
	return automationStartsMessageLine(name) + " · " + name
}

// projectScheduleAgentName is the name of the tab a schedule sends to, as the Crew's tab list shows it.
func projectScheduleAgentName(job productScheduleJob, chatKey string) string {
	id := strings.TrimPrefix(chatKey, strings.TrimSpace(job.ProjectID)+codeChatSideMarker)
	if tab, found, err := crewTabForKey(context.Background(), job.UserID, job.Profile.ID, chatKey, job.WorkspacePath); err == nil && found {
		return firstNonEmptyTrimmed(tab.Identity.Name, job.AgentName, "Chat "+id)
	}
	return firstNonEmptyTrimmed(job.AgentName, "Chat "+id)
}

func projectScheduleAgentNameFromChats(job productScheduleJob, chatKey string, chats []crewOwnerChat) string {
	if chats == nil {
		return projectScheduleAgentName(job, chatKey)
	}
	id := strings.TrimPrefix(chatKey, strings.TrimSpace(job.ProjectID)+codeChatSideMarker)
	for _, chat := range chats {
		if chat.Record.ConversationKey != chatKey {
			continue
		}
		return firstNonEmptyTrimmed(chat.Identity.Name, job.AgentName, "Chat "+id)
	}
	return firstNonEmptyTrimmed(job.AgentName, "Chat "+id)
}

// automationActor is the person making this change, with the name they have now, for the automation's record. Nil
// when the change has no signed-in person (the server's own bookkeeping), so nothing is attributed to nobody.
func automationActor(ctx context.Context) *projectactions.Actor {
	id, _ := ctx.Value(automationActorKey{}).(string)
	if id = strings.TrimSpace(id); id == "" {
		id = strings.TrimSpace(GetUserIDFromContext(ctx))
	}
	if id == "" {
		return nil
	}
	return &projectactions.Actor{ID: id, Name: firstNonEmptyTrimmed(crewPersonShortName(id), id), At: time.Now().UTC().Format(time.RFC3339)}
}

// automationChangedByLine is the history line an automation's detail shows: "Made by <name>, <date>", plus
// " · changed by <name>, <date>" when someone changed it after ("" when the record has no one).
func automationChangedByLine(created, updated *projectactions.Actor) string {
	part := func(verb string, who *projectactions.Actor) string {
		line := verb + " " + who.Name
		if at, err := time.Parse(time.RFC3339, who.At); err == nil {
			line += ", " + at.UTC().Format("2 Jan 2006")
		}
		return line
	}
	var parts []string
	if created != nil && created.Name != "" {
		parts = append(parts, part("Made by", created))
	}
	if updated != nil && updated.Name != "" && (created == nil || updated.ID != created.ID || updated.At != created.At) {
		verb := "changed by"
		if len(parts) == 0 {
			verb = "Changed by"
		}
		parts = append(parts, part(verb, updated))
	}
	return strings.Join(parts, " · ")
}

// automationMadeBy names who made an automation for the person reading the list: "You" for their own, else the
// maker's current name ("" when the record has no maker). Co-owners see every automation in a project, so each row
// says whose it is (owner, 27 Nov).
func automationMadeBy(created *projectactions.Actor, viewer string) string {
	if created == nil || strings.TrimSpace(created.ID) == "" {
		return ""
	}
	if created.ID == viewer {
		return "You"
	}
	return firstNonEmptyTrimmed(crewPersonShortName(created.ID), created.Name)
}

// onlyYoursMadeBy reports whether every automation in a list was made by the reader: then the lists leave the
// "made by" out, since every row would say "You".
func onlyYoursMadeBy(names []string) bool {
	for _, name := range names {
		if name != "You" && name != "" {
			return false
		}
	}
	return true
}

type automationActorKey struct{}

// withAutomationActor names the person for a change that is saved under another identity (a Team member's Watcher is
// saved as the Crew owner), so the record says who did it.
func withAutomationActor(ctx context.Context, userID string) context.Context {
	return context.WithValue(ctx, automationActorKey{}, userID)
}
