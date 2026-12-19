package server

// Use the same vocabulary in the agent's own chat and external clients. These
// hints describe the patch; the live agent-rule handler decides actual access.
func crewAccessChangesToolSchema() map[string]any {
	return map[string]any{
		"type": "array", "minItems": 1, "maxItems": crewTeamAudienceMaxPeople,
		"description": "agent_rule: share your agent with specific recipients in one change. Resolve exact IDs first. Show who gets which permission and explain history exposure before applying. Use ask for questions; never substitute the whole Team for a person. Do not combine with pair, people, share, ask_people or org_* in one call; when_others_ask, when_asks and questions_only can go with it. Check the returned access, including inherited access.",
		"items": map[string]any{
			"type": "object", "additionalProperties": false,
			"required": []string{"target", "level"},
			"properties": map[string]any{
				"target": map[string]any{
					"type": "string", "enum": []string{"person", "team", "org_person", "org_team", "org"},
					"description": "person is a member of this Team; team means the whole Team. Organization recipients are Ask-only on eligible online agents.",
				},
				"id": map[string]any{"type": "string", "minLength": 1, "description": "Required for person, org_person and org_team. Omit for team and org."},
				"level": map[string]any{
					"type": "string", "enum": []string{"ask", "view", "collaborate", "none"},
					"description": "Can ask: no chat history. Can view: read all past and future messages. Can collaborate: read the whole chat and reply. none removes the direct grant.",
				},
			},
		},
	}
}
