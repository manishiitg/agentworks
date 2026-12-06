import { useEffect } from 'react'
import { create } from 'zustand'
import { agentApi } from '../../services/api'
import type { AgentGroupsResponse } from '../../generated/sidebar'
import { liveFeed } from '../../services/liveFeed'

/** The person's own left-menu groups of one Crew's agents (#3288): conversation key → group name, as the server saved
 * them. Layout only; the server decides names (a new group may not reuse one, a rename may not take another's). */
type Groups = Record<string, string>
type Edit = Parameters<typeof agentApi.editAgentGroups>[1]

export const useAgentGroupsStore = create<{
  byProject: Record<string, Groups>
  load: (projectId: string) => Promise<void>
  edit: (projectId: string, edit: Edit) => Promise<void>
  moveGroupUnder: (projectId: string, group: string, targetKey: string, makeWorker?: boolean) => Promise<AgentGroupsResponse>
}>(set => ({
  byProject: {},
  load: async projectId => {
    try {
      const groups = await agentApi.agentGroups(projectId)
      set(state => ({ byProject: { ...state.byProject, [projectId]: groups } }))
    } catch { /* The menu stays as it was; the next focus reads again. */ }
  },
  edit: async (projectId, edit) => {
    try {
      const groups = await agentApi.editAgentGroups(projectId, edit)
      set(state => ({ byProject: { ...state.byProject, [projectId]: groups } }))
    } catch (cause) {
      const message = (cause as { response?: { data?: { error?: string } } })?.response?.data?.error
      throw new Error(message || 'Couldn’t save this group change. Try again.')
    }
  },
  moveGroupUnder: async (projectId, group, targetKey, makeWorker = false) => {
    try {
      const result = await agentApi.moveAgentGroupUnder(projectId, group, targetKey, makeWorker)
      set(state => ({ byProject: { ...state.byProject, [projectId]: result.groups } }))
      window.dispatchEvent(new CustomEvent('crew-agents-refresh', { detail: { projectId } }))
      return result
    } catch (cause) {
      const message = (cause as { response?: { data?: { error?: string } } })?.response?.data?.error
      throw new Error(message || 'Couldn’t move this group. Try again.')
    }
  },
}))

const empty: Groups = {}

/** The groups of one Crew, read when the menu shows it, when its list of agents changes and when the window comes back
 * (a chat may have changed them: an agent made beside its maker joins the maker's group on the server, and without a
 * fresh read it showed at the top of the menu). No project (another network's Crew, or a folded one) reads nothing. */
export function useAgentGroups(projectId: string | undefined, roster = ''): Groups {
  const groups = useAgentGroupsStore(state => projectId ? state.byProject[projectId] : undefined) ?? empty
  useEffect(() => {
    if (!projectId) return
    const load = () => { void useAgentGroupsStore.getState().load(projectId) }
    load()
    window.addEventListener('focus', load)
    // The server says when this person's groups change, e.g. a chat put its new fork in a group just after the
    // fork appeared in the menu (which read the groups too early).
    const unlive = liveFeed.subscribe(['agent_groups'], null, load, projectId)
    return () => { window.removeEventListener('focus', load); unlive() }
  }, [projectId, roster])
  return groups
}

/** Group names in the order the menu shows them. */
export function groupNames(groups: Groups): string[] {
  return [...new Set(Object.values(groups))].sort((a, b) => a.toLowerCase().localeCompare(b.toLowerCase()))
}
