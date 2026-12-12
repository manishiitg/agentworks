// Typed `#` reference tags for projects, workflows, reachable agents, and Team people.
//
// A bare `#Name` reads like a Slack channel to the agent, so the composer
// inserts `#project:<label>`, `#workflow:<label>`, `#agent:<label>`, or `#person:<label>`
// and sends the structured reference so the server can authorize and list it cleanly.

export type ReferenceKind = 'crew' | 'workflow' | 'agent' | 'person'

export type ReferenceContextItem = {
  presetId: string
  label: string
  workspacePath: string
  /** Set for `#agent:` picks: exact directory target, re-verified by the server on send. */
  target?: string
  /** Set when an `#agent:` was picked via `#` project -> agent drill-down for one-turn agent-only reach. */
  projectId?: string
  /** Display name of the drilled project (UI chip metadata only). */
  projectName?: string
  /** Stable agent identifier (chat_id / target) used by the one-click Link shortcut on drilled agent chips. */
  agentId?: string
}

export type WorkflowContextRef = { path: string; label: string; kind: 'crew' | 'workflow' }

export type AgentContextRef = { target: string; label: string; project_id?: string }

// Picker items use `agent:<target>` for agents, `person:<owner>` for teammates, `crew:<projectId>` for Crews, and workflows otherwise.
export function referenceKind(item: Pick<ReferenceContextItem, 'presetId'>): ReferenceKind {
  if (item.presetId.startsWith('agent:')) return 'agent'
  if (item.presetId.startsWith('person:')) return 'person'
  return item.presetId.startsWith('crew:') ? 'crew' : 'workflow'
}

export function referenceTag(item: Pick<ReferenceContextItem, 'presetId' | 'label'>): string {
  const kind = referenceKind(item)
  const prefix = kind === 'crew' ? 'project' : kind
  return `#${prefix}:${item.label}`
}

// Tags this reference may appear as in the composer text: the typed tag, the
// legacy `#crew:<label>` form, and the legacy bare `#label` from older drafts.
export function referenceTagForms(item: Pick<ReferenceContextItem, 'presetId' | 'label'>): string[] {
  const kind = referenceKind(item)
  if (kind === 'crew') {
    return [`#project:${item.label}`, `#crew:${item.label}`, `#${item.label}`]
  }
  return [referenceTag(item), `#${item.label}`]
}

export function textMentionsReference(text: string, item: Pick<ReferenceContextItem, 'presetId' | 'label'>): boolean {
  return referenceTagForms(item).some(tag => text.includes(tag))
}

export function removeReferenceTags(text: string, item: Pick<ReferenceContextItem, 'presetId' | 'label'>): string {
  let next = text
  for (const tag of referenceTagForms(item)) next = next.split(tag).join('')
  return next.replace(/  +/g, ' ').trim()
}

export function workflowContextPaths(items: ReferenceContextItem[]): string[] {
  return items
    .filter(item => {
      const kind = referenceKind(item)
      return kind !== 'agent' && kind !== 'person' && Boolean(item.workspacePath)
    })
    .map(item => item.workspacePath)
}

export function workflowContextRefs(items: ReferenceContextItem[]): WorkflowContextRef[] {
  return items
    .filter((item): item is ReferenceContextItem => {
      const kind = referenceKind(item)
      return kind !== 'agent' && kind !== 'person' && Boolean(item.workspacePath)
    })
    .map(item => ({ path: item.workspacePath, label: item.label, kind: referenceKind(item) === 'crew' ? 'crew' : 'workflow' }))
}

export function agentContextRefs(items: ReferenceContextItem[]): AgentContextRef[] {
  return items
    .filter(item => {
      const kind = referenceKind(item)
      return (kind === 'agent' || kind === 'person') && Boolean(item.target)
    })
    .map(item => ({
      target: item.target!,
      label: item.label,
      ...(item.projectId ? { project_id: item.projectId } : {}),
    }))
}
