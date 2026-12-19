import { useCallback, useEffect } from 'react'
import { create } from 'zustand'
import { CONDITION_TRIGGERS_CHANGED_EVENT } from '../../api/conditionTriggers'
import type { AgentRun, AgentRunsResponse } from '../../generated/team'
import { useLiveRefetch } from '../../hooks/useLiveRefetch'
import api from '../../services/api'
import { remoteProjectConnection } from '../../utils/remoteSessions'

export type { AgentRun, AgentRunsResponse } from '../../generated/team'

const path = (session: string) => `/api/sessions/${encodeURIComponent(session)}/agent-runs`

/** "What it runs" for each open agent (#9057), one copy for the right panel, the agent's menu and Share. The server lists
 * and words the rows. fixing holds the failed run the person asked the agent to fix, until the row runs again. */
const useAgentRunsStore = create<{
  lists: Record<string, AgentRunsResponse>
  failed: Record<string, boolean>
  fixing: Record<string, string>
}>(() => ({ lists: {}, failed: {}, fixing: {} }))

const runKey = (session: string, run: AgentRun) => `${session}\n${run.id}`
const reading = new Map<string, Promise<void>>()

function keep(session: string, list: AgentRunsResponse) {
  useAgentRunsStore.setState(state => {
    const fixing = { ...state.fixing }
    for (const run of list.runs) {
      const key = runKey(session, run)
      if (key in fixing && (run.status !== 'failed' || (run.last_run_at || '') !== fixing[key])) delete fixing[key]
    }
    return { lists: { ...state.lists, [session]: list }, failed: { ...state.failed, [session]: false }, fixing }
  })
}

function read(session: string): Promise<void> {
  const running = reading.get(session)
  if (running) return running
  const request = api.get(path(session))
    .then(response => keep(session, response.data as AgentRunsResponse))
    .catch(() => useAgentRunsStore.setState(state => ({ failed: { ...state.failed, [session]: true } })))
    .finally(() => reading.delete(session))
  reading.set(session, request)
  return request
}

export async function setAgentRunEnabled(session: string, run: AgentRun, enabled: boolean): Promise<void> {
  const response = await api.post(path(session), { id: run.id, enabled })
  keep(session, response.data as AgentRunsResponse)
  window.dispatchEvent(new CustomEvent(CONDITION_TRIGGERS_CHANGED_EVENT, { detail: {} }))
}

export function markAgentRunFixing(session: string, run: AgentRun) {
  useAgentRunsStore.setState(state => ({ fixing: { ...state.fixing, [runKey(session, run)]: run.last_run_at || '' } }))
}

/** The open agent's list. list is undefined until it is read; list.on is false where the older lists stay. */
export function useAgentRuns(session: string | undefined, projectId: string | undefined, enabled = true) {
  const id = enabled && session ? session : ''
  const list = useAgentRunsStore(state => id ? state.lists[id] : undefined)
  const failed = useAgentRunsStore(state => id ? state.failed[id] === true : false)
  const refresh = useCallback(() => { if (id) void read(id) }, [id])
  useEffect(() => {
    refresh()
    window.addEventListener(CONDITION_TRIGGERS_CHANGED_EVENT, refresh)
    return () => window.removeEventListener(CONDITION_TRIGGERS_CHANGED_EVENT, refresh)
  }, [refresh])
  useLiveRefetch(refresh, {
    kinds: ['crew_panel', 'schedules'], project: projectId || null, connection: projectId ? remoteProjectConnection(projectId) : undefined,
    enabled: !!id && !!projectId, fallbackMs: 60_000, minIntervalMs: 10_000, wakeDelayMs: 200,
  })
  return { list, failed, refresh }
}

const PANEL_HIDDEN_KEY = 'agentworks:what-it-runs-hidden'
/** Whether the person hid "What it runs" from the right panel (owner, 19 Dec). It stays in the agent's card, where it can
 * be shown again. */
export const useRunsPanelHidden = create<{ hidden: boolean; setHidden: (hidden: boolean) => void }>(set => ({
  hidden: (() => { try { return localStorage.getItem(PANEL_HIDDEN_KEY) === '1' } catch { return false } })(),
  setHidden: hidden => {
    try { localStorage.setItem(PANEL_HIDDEN_KEY, hidden ? '1' : '0') } catch { /* this screen only */ }
    console.info('[AGENT_RUNS] event=panel_visibility', { hidden })
    set({ hidden })
  },
}))

export function useAgentRunFixing(session: string, run: AgentRun): boolean {
  return useAgentRunsStore(state => runKey(session, run) in state.fixing)
}

/** "today 09:00", "Friday 17:00", "7 Nov". */
export function runTimeWords(iso: string, now = new Date()): string {
  const at = new Date(iso)
  if (Number.isNaN(at.getTime())) return ''
  const day = (date: Date) => new Date(date.getFullYear(), date.getMonth(), date.getDate()).getTime()
  const days = Math.round((day(at) - day(now)) / 86_400_000)
  const time = at.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
  if (days === 0) return `today ${time}`
  if (days === -1) return `yesterday ${time}`
  if (days === 1) return `tomorrow ${time}`
  if (Math.abs(days) < 7) return `${at.toLocaleDateString([], { weekday: 'long' })} ${time}`
  return at.toLocaleDateString([], { day: 'numeric', month: 'short' })
}

/** The grey line under a row: its state now, else when it runs and when it last did. */
export function agentRunLine(run: AgentRun, fixing = false, now = new Date()): string {
  const last = run.last_run_at ? runTimeWords(run.last_run_at, now) : ''
  if (run.group === 'app') return last ? `Updated ${last}` : ''
  if (!run.enabled && run.can_pause) return 'Paused'
  if (fixing) return 'The agent is fixing it'
  if (run.status === 'running') return 'Running now'
  if (run.status === 'failed') return [`Failed${last ? ` ${last}` : ''}`, run.error].filter(Boolean).join(': ')
  const when = run.when ? run.when[0].toUpperCase() + run.when.slice(1) : ''
  const ran = last && (run.kind === 'schedule' || run.kind === 'workflow') ? `last ran ${last}` : ''
  return [when, ran].filter(Boolean).join(' · ')
}

export function fixAgentRunPrompt(run: AgentRun): string {
  return [
    `Fix “${run.title}”, which failed (id: ${run.id}).`,
    run.error ? `Last error: ${run.error}` : '',
    'Look at its saved settings and recent runs with the automations tool, fix the cause, run or check it once to confirm it works, and keep it on. Tell me in one short line what you fixed, or what you need from me.',
  ].filter(Boolean).join('\n')
}

export function addPlacePrompt(where: string): string {
  return `Set up one place where other people can reach you: ${JSON.stringify(where.trim())}. Read panel-channels and panel-automations first. Use a connection I already have; if one is missing, tell me the one thing to connect. List this chat's automations first and update a matching one instead of adding a second. Start its title with [Share:<service>] (slack, github, gmail, google_chat, google_docs, google_sheets, google_calendar, linear or notion), bind it to this chat and turn it on. Ask me before you send replies unless I said otherwise. Then tell me in one short line where you answer now.`
}
