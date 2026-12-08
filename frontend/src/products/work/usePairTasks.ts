import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type { SessionBackgroundWorkItem } from '../../services/api-types'
import { useAuthStore } from '../../stores/useAuthStore'
import { useChatStore } from '../../stores/useChatStore'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { crewPairStopTask, crewPairTasks, teamAgentFor, teamFailure, useTeamTab } from './teamApi'

type PairTabMeta = { agentProfileTabCanWrite?: boolean; agentProfileTabOwnerID?: string; agentProfileProjectId?: string; agentProfileConversationKey?: string }

/** The paired chat's running work as the server shows it to a teammate, with what they may do with it (#6280). */
export interface PairTasksView {
  items: SessionBackgroundWorkItem[]
  now: number
  canDismiss: boolean
  canOpenConversation: boolean
  isStopping: (item: SessionBackgroundWorkItem) => boolean
  stopItem: (item: SessionBackgroundWorkItem) => Promise<void>
  /** Stops a helper by the background-work id the server listed for it. */
  stopTask: (id: string) => Promise<void>
}

const POLL_MS = 4000

/** While you pair in a teammate's chat, the sub-agents and background commands it runs show above the message box like
 * they do for its owner, and you may stop them (owner, 7 Dec: anyone pairing may stop the chat's turn). Undefined when
 * you are not pairing in this chat. The server decides the list and what each line allows. */
export function usePairTasks(meta?: PairTabMeta): PairTasksView | undefined {
  const viewer = useAuthStore(state => state.user?.id)
  const watching = meta?.agentProfileTabCanWrite === false && meta.agentProfileTabOwnerID !== viewer
  const team = useTeamTab(watching ? meta?.agentProfileProjectId : undefined)
  const agent = watching ? teamAgentFor(team.view?.agents, meta?.agentProfileConversationKey) : undefined
  const target = team.target
  const agentId = agent?.can_pair_write ? agent.id : undefined
  const scope = target && agentId ? `${target.project}\x00${target.connection ?? ''}\x00${agentId}` : ''
  const [state, setState] = useState<{ scope: string; items: SessionBackgroundWorkItem[]; canDismiss: boolean; canOpenConversation: boolean }>({ scope: '', items: [], canDismiss: false, canOpenConversation: false })
  const [stopping, setStopping] = useState<Record<string, boolean>>({})
  const [now, setNow] = useState(() => Date.now())
  const version = useRef(0)
  // The Team view is read again on its own schedule; its target object may change without the chat changing.
  const targetRef = useRef(target)
  targetRef.current = target

  const load = useCallback(async () => {
    const current = targetRef.current
    if (!scope || !current || !agentId || (typeof document !== 'undefined' && document.hidden)) return
    const identity = captureChatIdentity()
    const mine = ++version.current
    try {
      const reply = await crewPairTasks(current, agentId)
      if (mine !== version.current || !isChatIdentityCurrent(identity)) return
      setState({ scope, items: reply.items ?? [], canDismiss: reply.can_dismiss === true, canOpenConversation: reply.can_open_conversation === true })
    } catch { /* Keep the last list through a passing failure; a refusal ends pairing in the Pair box. */ }
  }, [agentId, scope])

  useEffect(() => {
    if (!scope) return
    void load()
    const timer = setInterval(() => { void load() }, POLL_MS)
    const onVisibility = () => { if (!document.hidden) void load() }
    document.addEventListener('visibilitychange', onVisibility)
    return () => { clearInterval(timer); document.removeEventListener('visibilitychange', onVisibility); version.current += 1 }
  }, [scope, load])

  const items = state.scope === scope ? state.items : []
  useEffect(() => {
    if (!items.length) return
    setNow(Date.now())
    const timer = setInterval(() => { if (!document.hidden) setNow(Date.now()) }, 1000)
    return () => clearInterval(timer)
  }, [items.length])

  const stopTask = useCallback(async (id: string) => {
    const current = targetRef.current
    if (!current || !agentId || stopping[id]) return
    setStopping(previous => ({ ...previous, [id]: true }))
    try {
      await crewPairStopTask(current, agentId, id)
      version.current += 1
      setState(previous => previous.scope === scope ? { ...previous, items: previous.items.filter(item => item.id !== id) } : previous)
    } catch (cause) {
      useChatStore.getState().addToast(teamFailure(cause).message || 'Could not stop it. Try again.', 'error')
    } finally {
      setStopping(previous => { const next = { ...previous }; delete next[id]; return next })
      void load()
    }
  }, [agentId, scope, stopping, load])

  return useMemo(() => scope ? {
    items,
    now,
    canDismiss: state.scope === scope && state.canDismiss,
    canOpenConversation: state.scope === scope && state.canOpenConversation,
    isStopping: (item: SessionBackgroundWorkItem) => Boolean(stopping[item.id]),
    stopItem: (item: SessionBackgroundWorkItem) => stopTask(item.id),
    stopTask,
  } : undefined, [scope, items, now, state, stopping, stopTask])
}
