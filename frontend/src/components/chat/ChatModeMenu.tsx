import { memo, useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import * as Menu from '@radix-ui/react-dropdown-menu'
import { Check, ChevronDown, ChevronLeft, ChevronRight, Cog, Gauge, ListChecks, Sparkles, X } from 'lucide-react'
import { useMobileViewport } from '../../hooks/useMobileViewport'
import { useChatContextView } from '../../products/work/useChatContextView'
import { changeChatContext, menuLabelClass, menuRowClass } from '../../products/work/ChatContextItems'
import api, { workFolderApi } from '../../services/api'
import type { ChatAccessMode, ChatMessageLimitView, ChatReplyStyle, ChatUnrelatedTask, WorkFolderGrant } from '../../services/api-types'
import { useWorkflowStore } from '../../stores/useWorkflowStore'
import { useChatStore } from '../../stores/useChatStore'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { useSessionSSHMachine } from '../../products/work/chatMachinePlace'
import { remoteProjectConnection } from '../../utils/remoteSessions'
import { TID } from '../../testids'
import { desktopLabels, desktopPlatform } from '../../utils/desktopPlatform'
import { useDeveloperMode } from '../../products/work/useDeveloperTools'

// The chat's mode beside the model (#3885; two-tab redesign #5766): splits per-chat controls ("This chat") from
// global reply preferences ("Replies") so the popover stays compact and gives Worker room to explain itself.
// What the chat can reach is the project's access, set in Folders on this Mac; Shift+Tab still switches Plan.

type Row = { id: ChatAccessMode | 'plan' | 'goal'; label: string; chip: string; short: string; detail: string }

const ROWS: Row[] = [
  { id: 'project', label: 'Auto', chip: 'Auto', short: 'Works without asking', detail: 'Works without asking, inside the folders it can reach.' },
  { id: 'auto_review', label: 'Auto-review', chip: 'Auto-review', short: 'App checks each action', detail: 'The coding app’s own reviewer approves each action and refuses risky ones.' },
  { id: 'plan', label: 'Plan', chip: 'Plan', short: 'Proposes a plan first', detail: 'Proposes a plan and changes nothing until you approve it.' },
  // Goal (#4604): the coding app's own goal command; the next message is the goal. Only apps the server says have one.
  { id: 'goal', label: 'Autopilot goal', chip: '🎯 Autopilot goal', short: 'Runs until the objective is done', detail: 'Keeps working on its own until an objective you set is done. Your next message is the objective.' },
]

// Reply style (owner, 26 Nov, like Claude Desktop's Output style), for every coding app.
const STYLES: Record<ChatReplyStyle, { label: string; detail: string }> = {
  default: { label: 'Default', detail: 'The coding app’s usual replies.' },
  concise: { label: 'Concise', detail: 'Short replies that lead with the result.' },
  explanatory: { label: 'Explanatory', detail: 'Explains its choices and the code as it goes.' },
  learning: { label: 'Learning', detail: 'Teaches as it goes and leaves small parts for you to write.' },
  proactive: { label: 'Proactive', detail: 'Names the next steps and does the safe, related ones.' },
}

// When the person asks for unrelated work (owner, 26 Nov, like Claude Desktop's setting), for every coding app.
const UNRELATED: Record<ChatUnrelatedTask, { label: string; detail: string }> = {
  ask: { label: 'Ask me', detail: 'Asks whether to open a new tab for it or do it here.' },
  new_tab: { label: 'New tab', detail: 'Opens a new tab for it, so each piece of work keeps its own chat.' },
  here: { label: 'Here', detail: 'Does it in this chat.' },
}

const chipClass = 'inline-flex items-center gap-1 rounded px-1 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring data-[state=open]:bg-muted'

function SwitchPill({ on }: { on: boolean }) {
  return <span aria-hidden="true" className={`relative inline-flex h-[17px] w-[30px] shrink-0 items-center rounded-full transition-colors ${on ? 'bg-primary' : 'bg-input'}`}>
    <span className={`h-[13px] w-[13px] rounded-full bg-card shadow-sm transition-transform ${on ? 'translate-x-[15px]' : 'translate-x-[2px]'}`} />
  </span>
}

/** The project's access, for the line under the modes: the folders attached on this Mac and the whole-Mac row. */
function useReach(open: boolean, reloadTick: number) {
  const [reach, setReach] = useState<{ folders: WorkFolderGrant[]; home: string } | null>(null)
  useEffect(() => {
    if (!open) return
    let cancelled = false
    void Promise.all([
      workFolderApi.listWorkFolders().then(response => response.folders || []).catch(() => [] as WorkFolderGrant[]),
      api.get<{ available: boolean; home?: string }>('/api/work/mac-downloads').then(({ data }) => (data.available ? data.home || '' : '')).catch(() => ''),
    ]).then(([folders, home]) => { if (!cancelled) setReach({ folders, home: home.replace(/\/+$/, '') }) })
    return () => { cancelled = true }
  }, [open, reloadTick])
  return reach
}

export const openCrewMacFoldersEvent = 'agentworks:open-crew-mac-folders'
/** Opens this menu at Limit for each message ({ sessionId }) (#4897), e.g. from the Context section. */
export const openMessageLimitEvent = 'agentworks:open-message-limit'
/** Opens this menu ({ sessionId }) from the phone's + menu, where it has no button of its own (#6909). */
export const openChatModeMenuEvent = 'agentworks:open-chat-mode'

/** "Auto", "Plan", "Goal"… for a mode; Auto when none is saved. */
export function chatModeLabel(mode?: string): string {
  return (ROWS.find(item => item.id === mode) || ROWS[0]).label
}

const LIMIT_USD = [1, 5, 10, 0]
const LIMIT_STEPS = [10, 50, 200, 500, 0]

/** "$5.00 · 200 steps", or "None". */
export function messageLimitText(limit: Pick<ChatMessageLimitView, 'usd' | 'steps' | 'steps_only'>): string {
  const parts = [!limit.steps_only && limit.usd > 0 ? `$${limit.usd.toFixed(2)}` : '', limit.steps > 0 ? `${limit.steps} steps` : '']
  return parts.filter(Boolean).join(' · ') || 'None'
}

const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform)
/** ⌥↵ (Alt+↵): send this message with a limit for it alone (owner, 30 Nov). */
export const messageLimitKey = isMac ? '⌥↵' : 'Alt+↵'

/** The empty chat box's placeholder with its keys: ↵ sends (or steers while busy), ⌘↵ queues while work is running,
 * and in project chats ⌥↵ sends with a limit (plus the chat's own limit for every message). On phones where key hints
 * are hidden, an empty placeholder falls back to "Message…". */
export function composerKeyHint(placeholder: string, busy: boolean, limit?: ChatMessageLimitView): string {
  const isTouchPhone = typeof window !== 'undefined' && Boolean(window.matchMedia?.('(max-width: 767px)').matches)
  if (isTouchPhone) return placeholder || 'Message…'
  const parts: string[] = [placeholder || (busy ? '↵ to steer' : '↵ to send')]
  if (busy) parts.push(`${isMac ? '⌘↵' : 'Ctrl+↵'} to queue`)
  if (limit) {
    const text = messageLimitText(limit)
    if (text !== 'None') parts.push(`limit ${text} each message`)
    parts.push(`${messageLimitKey} to send with a limit`)
  }
  return parts.join('   ·   ')
}

/**
 * ⌥↵ (owner, 30 Nov): pick a limit and the message is sent with it, for that message only; it replaces the chat's own
 * limit (Mode menu) for that one message. Opened by the chat box; picking calls onPick, which sets it and sends.
 */
export function SendWithLimitMenu({ open, onOpenChange, stepsOnly, onPick, onClosed }: {
  open: boolean
  onOpenChange: (open: boolean) => void
  stepsOnly?: boolean
  onPick: (limit: { usd: number; steps: number }) => void
  onClosed?: () => void
}) {
  const item = (key: string, label: string, limit: { usd: number; steps: number }) => <Menu.Item key={key} data-testid={`send-with-limit-${key}`}
    onSelect={() => onPick(limit)} className={menuRowClass}><span className="min-w-0 flex-1">{label}</span></Menu.Item>
  return <Menu.Root modal={false} open={open} onOpenChange={onOpenChange}>
    <Menu.Trigger asChild><span aria-hidden="true" className="pointer-events-none inline-block h-0 w-0" /></Menu.Trigger>
    <Menu.Portal><Menu.Content side="top" align="start" sideOffset={8} collisionPadding={12} data-testid="send-with-limit-menu"
      onCloseAutoFocus={event => { event.preventDefault(); onClosed?.() }}
      className="z-[101] w-[min(260px,calc(100vw-24px))] rounded-xl border border-border bg-popover p-1.5 text-popover-foreground shadow-lg">
      <p className="px-2.5 pb-1 pt-1 text-xs text-muted-foreground">Send with a limit for this message only. It pauses and asks you at the limit.</p>
      <Menu.Label className={menuLabelClass}>Steps</Menu.Label>
      {LIMIT_STEPS.filter(Boolean).map(steps => item(`steps-${steps}`, `${steps} steps`, { usd: 0, steps }))}
      {!stepsOnly && <>
        <Menu.Label className={menuLabelClass}>Spend</Menu.Label>
        {LIMIT_USD.filter(Boolean).map(usd => item(`usd-${usd}`, `$${usd}`, { usd, steps: 0 }))}
      </>}
      <p className="px-2.5 pb-1 pt-1.5 text-[11px] text-muted-foreground">A limit for every message in this chat is in the Mode menu.</p>
    </Menu.Content></Menu.Portal>
  </Menu.Root>
}

export const ChatModeMenu = memo(function ChatModeMenu({ sessionId, projectId, plan, planReady, onPlanToggle, goal, onGoalToggle, onGoalCommand, onReviewWith }: {
  sessionId?: string
  // The Crew project this chat belongs to: its side panel opens Folders on this Mac.
  projectId?: string
  // Plan: shown only when this chat's coding app can plan first.
  plan?: { on: boolean }
  planReady?: boolean
  onPlanToggle: () => void
  // Goal: shown only when this chat's coding app has its own goal command; on, the next message is sent as the goal.
  // running: the chat's goal while it works (the pinned goal bar's state); stopOnly when the app can only stop it.
  goal?: { on: boolean; running?: { objective: string; stopOnly?: boolean } }
  onGoalToggle?: () => void
  // Sends the same /goal command the goal bar sends.
  onGoalCommand?: (command: string) => void
  onStart?: () => void
  // Opens the second-model review picker above the composer (/review).
  onReviewWith?: () => void
}) {
  const phone = useMobileViewport()
  const developerMode = useDeveloperMode()
  const view = useChatContextView(sessionId || '')
  const access = view?.access
  const [open, setOpen] = useState(false)
  const [tab, setTab] = useState<'chat' | 'replies'>('replies')
  const [subView, setSubView] = useState<'main' | 'limit'>('main')
  const [workerDetails, setWorkerDetails] = useState(false)
  const [saving, setSaving] = useState(false)
  const [granting, setGranting] = useState(false)
  const [reachReload, setReachReload] = useState(0)
  const skipCloseAutoFocusRef = useRef(false)

  // Reset transient popover state on tab/session switch so ChatModeMenu can stay mounted across tabs (#8300).
  useEffect(() => {
    setOpen(false)
    setTab('replies')
    setSubView('main')
    setWorkerDetails(false)
    setSaving(false)
    setGranting(false)
  }, [sessionId, projectId])

  useEffect(() => {
    if (!phone || !open) return
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setOpen(false)
        setTab('replies')
        setSubView('main')
        setWorkerDetails(false)
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [phone, open])

  useEffect(() => {
    const listener = (event: Event) => {
      if (!sessionId || (event as CustomEvent<{ sessionId?: string }>).detail?.sessionId !== sessionId) return
      setTab('chat')
      setSubView('limit')
      setOpen(true)
    }
    const opener = (event: Event) => {
      if (sessionId && (event as CustomEvent<{ sessionId?: string }>).detail?.sessionId === sessionId) setOpen(true)
    }
    window.addEventListener(openMessageLimitEvent, listener)
    window.addEventListener(openChatModeMenuEvent, opener)
    return () => {
      window.removeEventListener(openMessageLimitEvent, listener)
      window.removeEventListener(openChatModeMenuEvent, opener)
    }
  }, [sessionId])

  const sessionSSH = useSessionSSHMachine(sessionId)
  const projectConnId = projectId ? remoteProjectConnection(projectId) : undefined
  const projectSSH = useConnectedWorkStore(state =>
    projectConnId ? state.connections.find(item => item.id === projectConnId && item.kind === 'ssh') : undefined,
  )
  const sshMachine = sessionSSH || projectSSH
  const isRemoteLinux = access?.machine_kind === 'linux' || Boolean(sshMachine)
  const remoteMachineName = access?.machine_name || sshMachine?.name || ''
  const isLocalMac = !access?.on_server && !isRemoteLinux && desktopPlatform() === 'darwin'
  const hideMacFolders = Boolean(access?.on_server || isRemoteLinux || isLocalMac)
  const reach = useReach(open && !hideMacFolders, reachReload)
  const mode: ChatAccessMode = access?.mode || 'project'
  const current: Row['id'] = plan?.on ? 'plan' : (developerMode && goal?.on) ? 'goal' : (!developerMode && mode === 'auto_review') ? 'project' : mode
  const row = ROWS.find(item => item.id === current) || ROWS[0]
  const displayRowLabel = (r: Row) => (!developerMode ? (r.id === 'project' ? 'Just do it' : r.id === 'plan' ? 'Plan first' : r.label) : r.label)
  const displayRowChip = (r: Row) => (!developerMode ? (r.id === 'project' ? 'Just do it' : r.id === 'plan' ? 'Plan first' : r.chip) : r.chip)
  const replies = view?.replies
  const worker = developerMode ? view?.worker : undefined
  if (!access && !plan && !goal && !view?.message_limit && !worker && !onReviewWith) return null

  const activeTab: 'chat' | 'replies' = replies ? tab : 'chat'

  const handleOpenChange = (next: boolean) => {
    setOpen(next)
    if (!next) {
      setTab('replies')
      setSubView('main')
      setWorkerDetails(false)
    }
  }

  const pick = async (id: string) => {
    setOpen(false)
    if (id === 'plan') {
      if (goal?.on) onGoalToggle?.()
      if (!plan?.on) onPlanToggle()
      return
    }
    if (plan?.on) onPlanToggle()
    if (id === 'goal') {
      if (!goal?.on) onGoalToggle?.()
      return
    }
    if (goal?.on) onGoalToggle?.()
    if (!sessionId || id === mode) return
    setSaving(true)
    try { await changeChatContext(sessionId, { access_mode: id as ChatAccessMode }) } finally { setSaving(false) }
  }

  const saveReplies = async (change: { reply_style?: ChatReplyStyle; next_steps?: boolean; unrelated_task?: ChatUnrelatedTask; goal_plan?: boolean; suggest_learning?: boolean; track_steps?: boolean }) => {
    if (!sessionId) return
    setSaving(true)
    try { await changeChatContext(sessionId, change) } finally { setSaving(false) }
  }

  const option = (id: Row['id']) => access?.options.find(item => item.mode === id)
  // While a goal works, its card is replaced by the running strip with Pause/Clear actions.
  const running = developerMode ? goal?.running : undefined
  const rows = ROWS.filter(item => {
    if (!developerMode && (item.id === 'auto_review' || item.id === 'goal')) return false
    return item.id === 'plan' ? Boolean(plan) : item.id === 'goal' ? Boolean(goal) && !running : Boolean(access)
  })
  const goalChip = developerMode && goal?.on ? '🎯 Goal' : running && !plan?.on ? '🎯 Goal running' : ''
  // The saved mode this app cannot run here (Auto-review in a Codex chat) runs as Auto: say so.
  const fallback = access && access.mode !== access.effective && !plan?.on && !goal?.on
  const wholeMac = Boolean(reach?.home) && Boolean(reach?.folders.some(folder => folder.path.replace(/\/+$/, '') === reach?.home && folder.access === 'read_write'))
  const others = (reach?.folders || []).filter(folder => folder.path.replace(/\/+$/, '') !== reach?.home)

  // A Crew project's side panel is its own (WorkSurface listens for this event); other chats use the workflow pane.
  const giveWholeMac = async () => {
    if (!reach?.home) return
    setGranting(true)
    try {
      await workFolderApi.addWorkFolder({ path: reach.home, alias: 'mac', access: 'read_write' })
      setReachReload(n => n + 1)
    } catch {
      useChatStore.getState().addToast('Could not grant Mac folder access. Try again.', 'error')
    } finally { setGranting(false) }
  }

  const openFolders = () => {
    setOpen(false)
    if (projectId) window.dispatchEvent(new CustomEvent(openCrewMacFoldersEvent, { detail: { projectId } }))
    else useWorkflowStore.getState().openWorkspaceView('mcp', 'mac-folders')
  }

  const limit = developerMode ? view?.message_limit : undefined
  const saveLimit = async (change: { usd?: number; steps?: number }) => {
    if (!sessionId || !limit) return
    setSaving(true)
    try { await changeChatContext(sessionId, { message_limit: { usd: change.usd ?? limit.usd, steps: change.steps ?? limit.steps } }) } finally { setSaving(false) }
  }

  const planChip = current === 'plan' ? (planReady ? 'Plan ready' : developerMode ? 'Plan' : 'Plan first') : ''
  const pillBtn = (active: boolean) => `rounded-md border px-2.5 py-1 text-xs transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-45 ${active ? 'border-primary bg-primary font-medium text-primary-foreground' : 'border-border bg-background/50 text-foreground hover:bg-muted'}`
  const triggerClass = `${chipClass} ${current === 'plan' ? 'bg-info/15 text-info hover:bg-info/20' : ''}`
  const triggerLabel = `Mode: ${displayRowLabel(row)}. ${row.detail}`
  const triggerTitle = `${displayRowLabel(row)}: ${row.detail}${plan ? ' Shift+Tab switches Plan.' : ''}`
  const triggerInner = <>
    {current === 'plan' && <ListChecks className="h-3 w-3" aria-hidden="true" />}
    {goalChip
      ? <span className="font-medium text-success" data-testid="chat-mode-goal-chip">{goalChip}</span>
      : planChip
        ? <span className="font-medium">{planChip}</span>
        : <span className={fallback ? 'line-through decoration-muted-foreground/60' : undefined}>{displayRowChip(row)}</span>}
    <ChevronDown className="h-3 w-3 shrink-0" aria-hidden="true" />
  </>

  const menuBody = <>
        {replies && <div role="tablist" aria-label="Chat settings sections" className="grid grid-cols-2 gap-1 border-b border-border bg-muted/35 p-1.5">
          <button type="button" role="tab" aria-selected={activeTab === 'replies'} data-testid="chat-mode-tab-replies"
            onClick={() => { setTab('replies'); setSubView('main') }}
            className={`flex items-center justify-center gap-1.5 rounded-lg px-2 py-1 text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${activeTab === 'replies' ? 'bg-card text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'}`}>
            <span>Replies</span>
            <span className="rounded-full bg-muted px-1.5 text-[10px] font-normal text-muted-foreground">All</span>
          </button>
          <button type="button" role="tab" aria-selected={activeTab === 'chat'} data-testid="chat-mode-tab-chat"
            onClick={() => { setTab('chat'); setSubView('main') }}
            className={`flex items-center justify-center gap-1.5 rounded-lg px-2 py-1 text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${activeTab === 'chat' ? 'bg-card text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'}`}>
            This chat
          </button>
        </div>}

        {activeTab === 'chat' && subView === 'limit' && limit && <div className="space-y-2.5 p-2.5" data-testid="chat-message-limit-menu">
          <div className="flex items-center gap-1.5 border-b border-border pb-1.5">
            <button type="button" data-testid="chat-message-limit-back" onClick={() => setSubView('main')}
              className="inline-flex items-center gap-0.5 rounded-md py-0.5 pl-0.5 pr-1.5 text-xs text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
              <ChevronLeft className="h-3.5 w-3.5" aria-hidden="true" />Back
            </button>
            <span className="flex-1 text-xs font-semibold">Limit for each message</span>
          </div>
          <p className="text-[11.5px] leading-snug text-muted-foreground">Counts from zero every time you send. Finishes the current step, then pauses and asks you.</p>
          {!limit.steps_only ? <div>
            <span className="mb-1.5 block text-[11px] font-semibold text-muted-foreground">Spend up to</span>
            <div className="flex flex-wrap gap-1">
              {LIMIT_USD.map(value => <button key={value} type="button" disabled={saving} data-testid={`chat-message-limit-usd-${value}`}
                onClick={() => void saveLimit({ usd: value })} className={pillBtn(limit.usd === value)}>
                {value ? `$${value}` : 'No limit'}
              </button>)}
            </div>
          </div> : <p className="rounded-md bg-muted/55 px-2 py-1.5 text-[11.5px] text-muted-foreground">This chat runs on a subscription, so it costs nothing extra: only steps count.</p>}
          <div>
            <span className="mb-1.5 block text-[11px] font-semibold text-muted-foreground">Steps up to</span>
            <div className="flex flex-wrap gap-1">
              {LIMIT_STEPS.map(value => <button key={value} type="button" disabled={saving} data-testid={`chat-message-limit-steps-${value}`}
                onClick={() => void saveLimit({ steps: value })} className={pillBtn(limit.steps === value)}>
                {value ? `${value} steps` : 'No limit'}
              </button>)}
            </div>
          </div>
        </div>}

        {activeTab === 'chat' && subView === 'main' && <>
          <div className="space-y-2 p-2">
            {rows.length > 0 && <div className={`grid gap-1.5 ${rows.length === 1 ? 'grid-cols-1' : 'grid-cols-2'}`}>
              {rows.map(item => {
                const state: { available: boolean; why?: string } | undefined = item.id === 'plan' || item.id === 'goal' ? { available: true } : option(item.id)
                const disabled = saving || state?.available === false
                const active = current === item.id
                const activeTone = item.id === 'plan'
                  ? 'border-sky-500/70 bg-sky-500/10'
                  : item.id === 'goal'
                    ? 'border-emerald-500/70 bg-emerald-500/10'
                    : 'border-primary bg-primary/10'
                return <button key={item.id} type="button" disabled={disabled} data-disabled={disabled ? '' : undefined}
                  aria-pressed={active} data-testid={`chat-mode-${item.id}`} title={state?.available === false && state.why ? state.why : item.detail}
                  onClick={() => void pick(item.id)}
                  className={`flex flex-col gap-0.5 rounded-lg border px-2.5 py-1.5 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-45 ${active ? activeTone : 'border-border bg-background/45 hover:border-input hover:bg-muted/70'}`}>
                  <span className="flex items-center justify-between gap-1 text-xs font-semibold">
                    <span>{displayRowLabel(item)}</span>
                    {active && <Check className="h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" />}
                  </span>
                  <span className="text-[11px] leading-tight text-muted-foreground">{state?.available === false && state.why ? state.why : item.short}</span>
                </button>
              })}
            </div>}

            {running && <div data-testid="chat-mode-goal-running" className="rounded-lg border border-emerald-500/35 bg-emerald-500/10 px-2.5 py-2 text-xs">
              <div className="flex items-center gap-1.5 font-medium text-emerald-700 dark:text-emerald-400">
                <span aria-hidden="true">●</span><span>Goal running</span>
              </div>
              <p className="mt-0.5 break-words text-xs text-foreground/90">Running: {running.objective}</p>
              {onGoalCommand && <div className="mt-1.5 flex gap-3 text-xs">
                <button type="button" data-testid="chat-mode-goal-pause" onClick={() => { setOpen(false); onGoalCommand('/goal pause') }}
                  className="rounded text-primary underline underline-offset-2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">{running.stopOnly ? 'Stop' : 'Pause'}</button>
                <button type="button" data-testid="chat-mode-goal-clear" onClick={() => { setOpen(false); onGoalCommand('/goal clear') }}
                  className="rounded text-primary underline underline-offset-2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">Clear goal</button>
              </div>}
            </div>}

            {fallback && <p className="px-0.5 text-[11.5px] leading-snug text-amber-700 dark:text-amber-400" data-testid="chat-mode-fallback">This coding app has no reviewer that works here, so this chat runs as Auto.</p>}
            {!fallback && current === 'goal' && !running && <p className="px-0.5 text-[11.5px] leading-snug text-muted-foreground">Your next message becomes the goal.</p>}

            {/* A chat under another chat works for it: its questions and approvals go to that chat, not the person. */}
            {worker && sessionId && <div className={`space-y-1.5 rounded-lg border px-2.5 py-2 ${worker.on ? 'border-primary/40 bg-primary/[0.06]' : 'border-border bg-muted/35'}`}>
              <button type="button" role="switch" aria-checked={worker.on} disabled={saving} data-disabled={saving ? '' : undefined}
                data-testid="chat-worker"
                onClick={() => { setSaving(true); void changeChatContext(sessionId, { worker: !worker.on }).finally(() => setSaving(false)) }}
                className="flex w-full items-center gap-1.5 rounded text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50">
                <Cog className="h-3.5 w-3.5 shrink-0 text-muted-foreground" strokeWidth={1.75} aria-hidden="true" />
                <span className="min-w-0 flex-1 truncate text-xs font-medium" title={`Worker for ${worker.parent}`}>Worker for {worker.parent}</span>
                <SwitchPill on={worker.on} />
              </button>
              <div className="flex items-baseline justify-between gap-2 text-[11.5px] leading-snug text-muted-foreground">
                <span>{worker.on ? `Questions & approvals in ${worker.parent}’s tasks go to it, not you.` : 'Off — its questions come straight to you.'}</span>
                <button type="button" data-testid="chat-worker-details-toggle" onClick={() => setWorkerDetails(v => !v)}
                  className="shrink-0 text-[11.5px] font-medium text-primary hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
                  {workerDetails ? 'Hide ▴' : 'What happens? ▾'}
                </button>
              </div>
              {/* How long its own questions (from you, a schedule or another agent) wait on you before going to the parent (#6139). */}
              {worker.on && <div className="flex flex-wrap items-center gap-1.5 border-t border-border pt-1.5 text-[11.5px] text-muted-foreground" data-testid="chat-worker-forward">
                <span className="min-w-0 flex-1">If you don't answer its questions, send them to {worker.parent} after</span>
                <div role="radiogroup" aria-label={`Send unanswered questions to ${worker.parent} after`} className="flex gap-0.5">
                  {[0, 5, 10, 15].map(minutes => <button key={minutes} type="button" role="radio" aria-checked={(worker.forward_minutes ?? 15) === minutes} disabled={saving}
                    data-testid={`chat-worker-forward-${minutes}`}
                    onClick={() => { setSaving(true); void changeChatContext(sessionId, { worker_forward_minutes: minutes }).finally(() => setSaving(false)) }}
                    className={`rounded px-1.5 py-0.5 text-[11px] font-medium focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50 ${(worker.forward_minutes ?? 15) === minutes ? 'bg-primary text-primary-foreground' : 'hover:bg-muted'}`}>
                    {minutes === 0 ? 'Off' : `${minutes} min`}
                  </button>)}
                </div>
              </div>}
              {workerDetails && <ul data-testid="chat-worker-details" className="space-y-1 border-t border-border pt-1.5 text-[11.5px] leading-snug text-muted-foreground">
                <li className="flex gap-1.5"><span className="font-bold text-primary" aria-hidden="true">•</span><span><strong className="font-medium text-foreground">Tasks from {worker.parent}:</strong> questions, plans &amp; forms go to it — no “Needs you” alerts.</span></li>
                <li className="flex gap-1.5"><span className="font-bold text-primary" aria-hidden="true">•</span><span><strong className="font-medium text-foreground">Messages you type:</strong> work like a normal chat. If you don't answer its question in time, it goes to {worker.parent}; your own decisions (access, money, deploys, deleting data) stay with you.</span></li>
                <li className="flex gap-1.5"><span className="font-bold text-primary" aria-hidden="true">•</span><span><strong className="font-medium text-foreground">Override anytime:</strong> answer a waiting card yourself or turn this off.</span></li>
              </ul>}
            </div>}

            {((developerMode && onReviewWith) || limit) && <>
              {(rows.length > 0 || running || fallback || (worker && sessionId)) && <div className="-mx-2 h-px bg-border" />}
              <div className="space-y-0.5">
                {developerMode && onReviewWith && <button type="button" data-testid="chat-mode-review-with"
                  onClick={() => { skipCloseAutoFocusRef.current = true; setOpen(false); onReviewWith() }}
                  className="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-xs hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
                  <Sparkles className="h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" />
                  <span className="min-w-0 flex-1 font-medium">Review with…</span>
                  <span className="shrink-0 font-mono text-[11px] text-muted-foreground">/review</span>
                </button>}
                {limit && <button type="button" data-testid="chat-message-limit" onClick={() => setSubView('limit')}
                  className="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-xs hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
                  <Gauge className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
                  <span className="min-w-0 flex-1 font-medium">Limit per message</span>
                  <span className="shrink-0 text-xs text-muted-foreground" data-testid="chat-message-limit-value">{messageLimitText(limit)}</span>
                  <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
                </button>}
              </div>
            </>}
          </div>

          {access && !isLocalMac && <div className="space-y-1.5 border-t border-border bg-muted/30 px-2.5 py-2">
            <div className="flex items-center justify-between gap-2 text-[11.5px] text-muted-foreground">
              <span className="min-w-0 flex-1 truncate" data-testid="chat-mode-reach"
                title={isRemoteLinux
                  ? `Runs on ${remoteMachineName || 'this remote machine'}. Every chat in this project reaches the same project folders.`
                  : access.on_server
                    ? 'Runs on the server. Every chat in this project reaches the same project folders.'
                    : `Set in Folders on ${desktopLabels().thisComputer}. Every chat reaches the same folders; the mode does not change them.`}>
                Can reach: {isRemoteLinux
                  ? (remoteMachineName ? `this project on ${remoteMachineName}` : 'this project’s folders')
                  : access.on_server
                    ? 'this project’s folders'
                    : wholeMac
                      ? desktopLabels().yourWholeComputer
                      : `this project${others.length ? ` · ${others.map(folder => folder.alias || folder.path).join(' · ')}` : ''}`}
              </span>
              {!hideMacFolders && <button type="button" data-testid="chat-mode-manage-folders" onClick={openFolders}
                className="shrink-0 text-[11.5px] font-medium text-primary hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">Change</button>}
            </div>
            {/* One click to the whole Mac (owner, 26 Nov), the same grant as Folders on this Mac's "Your whole Mac". */}
            {developerMode && !hideMacFolders && reach?.home && !wholeMac && <button type="button" data-testid="chat-mode-whole-mac" disabled={granting}
              onClick={() => void giveWholeMac()}
              className="w-full rounded-md border border-border bg-card px-2 py-1.5 text-left text-[11.5px] hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50">
              <span className="block font-medium text-foreground">Give access to {desktopLabels().yourWholeComputer}</span>
              <span className="block text-muted-foreground">Read &amp; write your home folder for all projects.</span>
            </button>}
          </div>}
        </>}

        {activeTab === 'replies' && replies && <div className="space-y-2.5 p-2.5">
          <div className="rounded-md bg-muted/55 px-2 py-1.5 text-[11.5px] text-muted-foreground">
            Saved for <strong className="font-medium text-foreground" data-testid="chat-replies-scope">All your chats</strong> across every project. Teammates keep their own.
          </div>

          <div data-testid="chat-reply-style">
            <span className="mb-1.5 block text-[11px] font-semibold text-muted-foreground">Reply style</span>
            <div className="flex flex-wrap gap-1">
              {replies.styles.filter(style => STYLES[style] && (developerMode || (style !== 'explanatory' && style !== 'learning'))).map(style => <button key={style} type="button" disabled={saving}
                data-testid={`chat-reply-style-${style}`} aria-pressed={replies.style === style}
                onClick={() => void saveReplies({ reply_style: style as ChatReplyStyle })}
                className={pillBtn(replies.style === style)}>
                {STYLES[style].label}
              </button>)}
            </div>
            <p className="mt-1 text-[11.5px] leading-snug text-muted-foreground">{STYLES[replies.style]?.detail || STYLES.default.detail}</p>
          </div>

          {replies.unrelated_task && <div data-testid="chat-unrelated-task">
            <span className="mb-1.5 block text-[11px] font-semibold text-muted-foreground">Unrelated tasks</span>
            <div className="grid grid-cols-3 gap-0.5 rounded-lg bg-muted p-0.5">
              {(replies.unrelated_tasks || ['ask', 'new_tab', 'here']).filter(choice => UNRELATED[choice]).map(choice => <button key={choice} type="button" disabled={saving}
                data-testid={`chat-unrelated-task-${choice}`} aria-pressed={replies.unrelated_task === choice}
                onClick={() => void saveReplies({ unrelated_task: choice as ChatUnrelatedTask })}
                className={`rounded-md px-1.5 py-1 text-xs transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-45 ${replies.unrelated_task === choice ? 'bg-card font-medium text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'}`}>
                {UNRELATED[choice].label}
              </button>)}
            </div>
            <p className="mt-1 text-[11.5px] leading-snug text-muted-foreground">{UNRELATED[replies.unrelated_task]?.detail || UNRELATED.ask.detail}</p>
          </div>}

          <div className="-mx-2.5 h-px bg-border" />

          <div className="space-y-1">
            <button type="button" role="switch" aria-checked={replies.next_steps} disabled={saving} data-disabled={saving ? '' : undefined}
              data-testid="chat-next-steps"
              onClick={() => void saveReplies({ next_steps: !replies.next_steps })}
              className="flex w-full items-start gap-2.5 rounded-lg px-1 py-1 text-left hover:bg-muted/60 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-45">
              <span className="min-w-0 flex-1">
                <span className="block text-xs font-medium">Summary and next steps</span>
                <span className="block text-[11.5px] leading-snug text-muted-foreground">Short summary and one-click answers after a reply.</span>
              </span>
              <span className="pt-0.5"><SwitchPill on={replies.next_steps} /></span>
            </button>

            {developerMode && replies.goal_plan !== undefined && <button type="button" role="switch"
              aria-checked={replies.goal_plan && replies.next_steps}
              disabled={saving || !replies.next_steps} data-disabled={saving || !replies.next_steps ? '' : undefined}
              data-testid="chat-goal-plan"
              title={replies.next_steps ? undefined : 'Turn on Summary and next steps first: the suggestions are answers on that card.'}
              onClick={() => void saveReplies({ goal_plan: !replies.goal_plan })}
              className="ml-3 flex w-[calc(100%-0.75rem)] items-start gap-2.5 border-l-2 border-border py-1 pl-2.5 pr-1 text-left hover:bg-muted/60 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-45">
              <span className="min-w-0 flex-1">
                <span className="block text-xs font-medium">Suggest Goal or Plan first</span>
                <span className="block text-[11.5px] leading-snug text-muted-foreground">{replies.next_steps ? 'For big work, options can start a goal or plan.' : 'Turn on Summary and next steps first.'}</span>
              </span>
              <span className="pt-0.5"><SwitchPill on={replies.goal_plan && replies.next_steps} /></span>
            </button>}

            {replies.suggest_learning !== undefined && <button type="button" role="switch"
              aria-checked={replies.suggest_learning && replies.next_steps}
              disabled={saving || !replies.next_steps} data-disabled={saving || !replies.next_steps ? '' : undefined}
              data-testid="chat-suggest-learning"
              title={replies.next_steps ? undefined : 'Turn on Summary and next steps first: learning suggestions appear on that card.'}
              onClick={() => void saveReplies({ suggest_learning: !replies.suggest_learning })}
              className="ml-3 flex w-[calc(100%-0.75rem)] items-start gap-2.5 border-l-2 border-border py-1 pl-2.5 pr-1 text-left hover:bg-muted/60 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-45">
              <span className="min-w-0 flex-1">
                <span className="block text-xs font-medium">Suggest learning</span>
                <span className="block text-[11.5px] leading-snug text-muted-foreground">{replies.next_steps ? 'Offer to save durable lessons on the card; /learn always works.' : 'Turn on Summary and next steps first.'}</span>
              </span>
              <span className="pt-0.5"><SwitchPill on={replies.suggest_learning && replies.next_steps} /></span>
            </button>}

            {developerMode && replies.track_steps !== undefined && <button type="button" role="switch" aria-checked={replies.track_steps} disabled={saving} data-disabled={saving ? '' : undefined}
              data-testid="chat-track-steps"
              onClick={() => void saveReplies({ track_steps: !replies.track_steps })}
              className="flex w-full items-start gap-2.5 rounded-lg px-1 py-1 text-left hover:bg-muted/60 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-45">
              <span className="min-w-0 flex-1">
                <span className="block text-xs font-medium">Track steps</span>
                <span className="block text-[11.5px] leading-snug text-muted-foreground">Live to-do list pinned above the message box.</span>
              </span>
              <span className="pt-0.5"><SwitchPill on={replies.track_steps} /></span>
            </button>}
          </div>
        </div>}
  </>

  const planExit = current === 'plan' && <button type="button" onClick={onPlanToggle} data-testid="plan-mode-exit" aria-label="Exit plan mode" title="Exit plan mode (Shift+Tab)" className="inline-flex h-5 w-5 items-center justify-center rounded text-sky-700 hover:bg-sky-500/15 hover:text-sky-900 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring dark:text-sky-400 dark:hover:text-sky-200"><X className="h-3 w-3" aria-hidden="true" /></button>

  // On phones a trigger-aligned dropdown overflows the right edge; show a viewport-fitted bottom sheet instead.
  if (phone) {
    return <span className="inline-flex items-center gap-0.5">
      {/* Auto needs no button on a phone: it is in the + menu. Plan and Goal show while they are on (#6909). */}
      {(!sessionId || goalChip || planChip) && <button type="button" data-testid={TID.COMPOSER_MODE_CHIP} data-mode={current} data-state={open ? 'open' : 'closed'} aria-expanded={open} aria-pressed={plan?.on} aria-label={triggerLabel} title={triggerTitle} className={triggerClass} onClick={() => handleOpenChange(!open)}>
        {triggerInner}
      </button>}
      {open && typeof document !== 'undefined' && createPortal(
        <div data-mobile-sheet="" className="fixed inset-0 z-[100] flex flex-col justify-end bg-overlay/60 backdrop-blur-[2px]" role="dialog" aria-modal="true" aria-label="Chat mode and settings" onClick={() => handleOpenChange(false)}>
          <div data-testid="chat-mode-menu" className="max-h-[82dvh] w-full max-w-none overflow-y-auto overscroll-contain rounded-t-3xl border-t border-border bg-popover text-popover-foreground shadow-2xl pb-[max(1.25rem,env(safe-area-inset-bottom))]" onClick={event => event.stopPropagation()}>
            <div aria-hidden="true" className="mx-auto mt-2.5 h-1 w-10 rounded-full bg-border" />
            <div className="flex items-center justify-between border-b border-border px-4 py-2.5">
              <span className="text-base font-bold text-foreground">Chat mode</span>
              <button type="button" aria-label="Close" onClick={() => handleOpenChange(false)} className="inline-flex h-10 w-10 items-center justify-center rounded-full text-muted-foreground transition-transform hover:bg-muted hover:text-foreground active:scale-95">
                <X className="h-5 w-5" aria-hidden="true" />
              </button>
            </div>
            {menuBody}
          </div>
        </div>,
        document.body,
      )}
      {planExit}
    </span>
  }

  return <span className="inline-flex items-center gap-0.5"><Menu.Root modal={false} open={open} onOpenChange={handleOpenChange}>
    <Menu.Trigger type="button" data-testid={TID.COMPOSER_MODE_CHIP} data-theme-composer-chip="" data-mode={current} aria-pressed={plan?.on} aria-label={triggerLabel} title={triggerTitle} className={triggerClass}>
      {triggerInner}
    </Menu.Trigger>
    <Menu.Portal>
      <Menu.Content side="top" align="start" sideOffset={8} collisionPadding={12} data-testid="chat-mode-menu"
        onCloseAutoFocus={event => {
          if (skipCloseAutoFocusRef.current) {
            skipCloseAutoFocusRef.current = false
            event.preventDefault()
          }
        }}
        className="z-[100] w-[min(336px,calc(100vw-24px))] overflow-hidden rounded-xl border border-border bg-popover p-0 text-popover-foreground shadow-lg">
        {menuBody}
      </Menu.Content>
    </Menu.Portal>
  </Menu.Root>{planExit}</span>
})
