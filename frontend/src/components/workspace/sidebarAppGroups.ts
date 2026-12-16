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
  /** Set when the server reports app groups for a project: one Apps section, workflows without a page as apps. */
  meta: Record<string, { canMove: boolean }>
  setMeta: (key: string, meta: { canMove: boolean }) => void
  workflows: Record<string, { rows: SidebarWorkflowRow[]; statuses: Record<string, WorkflowRowStatus> }>
  setApps: (key: string, apps: Record<string, AppGroup>) => void
  setWorkflows: (key: string, rows: SidebarWorkflowRow[], statuses: Record<string, WorkflowRowStatus>) => void
}

export const sidebarGroupKey = (projectId: string, connection?: string) => JSON.stringify([connection ?? '', projectId])

export const useSidebarAppGroups = create<State>(set => ({
  apps: {},
  meta: {},
  setMeta: (key, meta) => set(state => state.meta[key]?.canMove === meta.canMove ? state : { meta: { ...state.meta, [key]: meta } }),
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


