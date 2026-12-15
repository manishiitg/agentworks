import { create } from 'zustand'
import type { SidebarWorkflowRow, WorkflowRowStatus } from './SidebarProjectWorkflows'

/** What one app uses, from its saved links on the server (GET /api/crew-app-uses, #8041). */
export type AppUse = {
  agents: { id: string; name: string }[]; workflows: string[]; tables: number
  /** Set once the app was moved online: the online project, the app's ID there and its link. */
  online?: { project: string; dashboard: string; url?: string }
  /** Schedules of the linked workflows and linked message schedules; clicking one opens Schedules (owner, 15 Dec). */
  schedules?: { id: string; name: string; cron?: string; enabled: boolean; workflow?: string }[]
  /** Move online is offered: the project's Team is on (owner, 15 Dec). */
  can_move?: boolean
}
export type AppGroup = AppUse & { title: string }

/** Left-menu app groups (#8041, owner-approved mockup 14 Dec): the Apps section saves each app's uses here; the
 * Workflows section saves its rows and their last-run status. Apps then show their linked workflows with status,
 * Workflows leaves those out (each item is listed once), and agent rows get a small mark naming their app. */
type State = {
  apps: Record<string, Record<string, AppGroup>>
  workflows: Record<string, { rows: SidebarWorkflowRow[]; statuses: Record<string, WorkflowRowStatus> }>
  setApps: (key: string, apps: Record<string, AppGroup>) => void
  setWorkflows: (key: string, rows: SidebarWorkflowRow[], statuses: Record<string, WorkflowRowStatus>) => void
}

export const sidebarGroupKey = (projectId: string, connection?: string) => JSON.stringify([connection ?? '', projectId])

export const useSidebarAppGroups = create<State>(set => ({
  apps: {},
  workflows: {},
  setApps: (key, apps) => set(state => JSON.stringify(state.apps[key]) === JSON.stringify(apps) ? state : { apps: { ...state.apps, [key]: apps } }),
  setWorkflows: (key, rows, statuses) => set(state => {
    const before = state.workflows[key]
    if (before && JSON.stringify(before.rows) === JSON.stringify(rows) && JSON.stringify(before.statuses) === JSON.stringify(statuses)) return state
    return { workflows: { ...state.workflows, [key]: { rows, statuses } } }
  }),
}))

/** Workflow IDs that belong to an app in this project, joined into one stable string for selectors. */
export function linkedWorkflowIds(apps: Record<string, AppGroup> | undefined): string {
  const ids = new Set<string>()
  for (const app of Object.values(apps ?? {})) for (const id of app.workflows) ids.add(id)
  return [...ids].sort().join('\n')
}

/** The app an agent row belongs to: its conversation key is `<project>:chat:<tab>`, and apps link the tab. */
export function appOfAgent(apps: Record<string, AppGroup> | undefined, projectId: string | undefined, agentKey: string | undefined): string | undefined {
  if (!apps || !projectId || !agentKey) return undefined
  const prefix = `${projectId}:chat:`
  if (!agentKey.startsWith(prefix)) return undefined
  const tab = agentKey.slice(prefix.length)
  return Object.values(apps).find(app => app.agents.some(agent => agent.id === tab))?.title
}

/** appOfAgent across every connection's copy of this project (an agent row does not know its connection). */
export function appOfAgentAnywhere(all: Record<string, Record<string, AppGroup>>, projectId: string | undefined, agentKey: string | undefined): string | undefined {
  if (!projectId || !agentKey) return undefined
  for (const [key, apps] of Object.entries(all)) {
    let project = ''
    try { project = (JSON.parse(key) as string[])[1] ?? '' } catch { continue }
    if (project !== projectId) continue
    const title = appOfAgent(apps, projectId, agentKey)
    if (title) return title
  }
  return undefined
}
