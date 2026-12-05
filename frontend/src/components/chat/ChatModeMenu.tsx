import { useEffect, useRef, useState } from 'react'
import * as Menu from '@radix-ui/react-dropdown-menu'
import { Check, ChevronDown, ChevronRight, ListChecks, Sparkles, X } from 'lucide-react'
import { useChatContextView } from '../../products/work/useChatContextView'
import { changeChatContext, menuLabelClass, menuRowClass } from '../../products/work/ChatContextItems'
import api, { workFolderApi } from '../../services/api'
import type { ChatAccessMode, ChatMessageLimitView, ChatReplyStyle, ChatUnrelatedTask, WorkFolderGrant } from '../../services/api-types'
import { useWorkflowStore } from '../../stores/useWorkflowStore'
import { useChatStore } from '../../stores/useChatStore'
import { TID } from '../../testids'
import { desktopLabels } from '../../utils/desktopPlatform'

// The chat's mode beside the model (#3885): how this chat works (Auto, Auto-review, Plan, Goal). What it can reach is the
// project's access, set in Folders on this Mac (owner, 26 Nov: "access is at project level.. mode is chat level"); the
// menu shows it on one line with Change. Shift+Tab still switches Plan.

type Row = { id: ChatAccessMode | 'plan' | 'goal'; label: string; chip: string; detail: string }

const ROWS: Row[] = [
  { id: 'project', label: 'Auto', chip: 'Auto', detail: 'Works without asking, inside the folders it can reach.' },
  { id: 'auto_review', label: 'Auto-review', chip: 'Auto-review', detail: 'The coding app’s own reviewer approves each action and refuses risky ones.' },
  { id: 'plan', label: 'Plan', chip: 'Plan', detail: 'Proposes a plan and changes nothing until you approve it.' },
  // Goal (#4604): the coding app's own goal command; the next message is the goal. Only apps the server says have one.
  { id: 'goal', label: 'Goal', chip: '🎯 Goal', detail: 'Keeps working until a goal you set is done. Your next message is the goal.' },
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

/** The empty chat box's placeholder with its keys: ⌘↵ queues while work is running; in project chats ⌥↵ sends with a
 * limit, and the chat's own limit for every message is named. */
export function composerKeyHint(placeholder: string, busy: boolean, limit?: ChatMessageLimitView): string {
  const parts = [placeholder]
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

export function ChatModeMenu({ sessionId, projectId, plan, planReady, onPlanToggle, goal, onGoalToggle, onGoalCommand, onReviewWith }: {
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
  const view = useChatContextView(sessionId || '')
  const access = view?.access
  const [open, setOpen] = useState(false)
  const [saving, setSaving] = useState(false)
  const [granting, setGranting] = useState(false)
  const [reachReload, setReachReload] = useState(0)
  const [limitOpen, setLimitOpen] = useState(false)
  const skipCloseAutoFocusRef = useRef(false)
  useEffect(() => {
    const listener = (event: Event) => {
      if (!sessionId || (event as CustomEvent<{ sessionId?: string }>).detail?.sessionId !== sessionId) return
      setOpen(true)
      setLimitOpen(true)
    }
    window.addEventListener(openMessageLimitEvent, listener)
    return () => window.removeEventListener(openMessageLimitEvent, listener)
  }, [sessionId])
  const reach = useReach(open && !access?.on_server, reachReload)
  const mode: ChatAccessMode = access?.mode || 'project'
  const current: Row['id'] = plan?.on ? 'plan' : goal?.on ? 'goal' : mode
  const row = ROWS.find(item => item.id === current) || ROWS[0]
  const replies = view?.replies
  const worker = view?.worker
  if (!access && !plan && !goal && !view?.message_limit && !worker && !onReviewWith) return null

  const pick = async (id: string) => {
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
  const saveReplies = async (change: { reply_style?: ChatReplyStyle; next_steps?: boolean; unrelated_task?: ChatUnrelatedTask; goal_plan?: boolean; track_steps?: boolean }) => {
    if (!sessionId) return
    setSaving(true)
    try { await changeChatContext(sessionId, change) } finally { setSaving(false) }
  }
  const option = (id: Row['id']) => access?.options.find(item => item.mode === id)
  // While a goal works, its row shows the goal with the bar's actions instead of a choice.
  const running = goal?.running
  const rows = ROWS.filter(item => item.id === 'plan' ? Boolean(plan) : item.id === 'goal' ? Boolean(goal) && !running : Boolean(access))
  const goalChip = goal?.on ? '🎯 Goal' : running && !plan?.on ? '🎯 Goal running' : ''
  // The saved mode this app cannot run here (Auto-review in a Codex chat) runs as This project: say so.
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
  const openFolders = () => projectId
    ? window.dispatchEvent(new CustomEvent(openCrewMacFoldersEvent, { detail: { projectId } }))
    : useWorkflowStore.getState().openWorkspaceView('mcp', 'mac-folders')

  const limit = view?.message_limit
  const saveLimit = async (change: { usd?: number; steps?: number }) => {
    if (!sessionId || !limit) return
    setSaving(true)
    try { await changeChatContext(sessionId, { message_limit: { usd: change.usd ?? limit.usd, steps: change.steps ?? limit.steps } }) } finally { setSaving(false) }
  }

  const planChip = current === 'plan' ? (planReady ? 'Plan ready' : 'Plan') : ''
  return <span className="inline-flex items-center gap-0.5"><Menu.Root modal={false} open={open} onOpenChange={next => { setOpen(next); if (!next) setLimitOpen(false) }}>
    <Menu.Trigger type="button" data-testid={TID.COMPOSER_MODE_CHIP} data-mode={current} aria-pressed={plan?.on} aria-label={`Mode: ${row.label}. ${row.detail}`} title={`${row.label}: ${row.detail}${plan ? ' Shift+Tab switches Plan.' : ''}`} className={`${chipClass} ${current === 'plan' ? 'bg-sky-500/12 text-sky-700 hover:bg-sky-500/20 hover:text-sky-800 dark:text-sky-400 dark:hover:text-sky-300' : ''}`}>
      {current === 'plan' && <ListChecks className="h-3 w-3" aria-hidden="true" />}
      {goalChip
        ? <span className="font-medium text-emerald-700 dark:text-emerald-400" data-testid="chat-mode-goal-chip">{goalChip}</span>
        : planChip
          ? <span className="font-medium">{planChip}</span>
          : <span className={fallback ? 'line-through decoration-muted-foreground/60' : undefined}>{row.chip}</span>}
      <ChevronDown className="h-3 w-3 shrink-0" aria-hidden="true" />
    </Menu.Trigger>
    <Menu.Portal>
      <Menu.Content side="top" align="start" sideOffset={8} collisionPadding={12} data-testid="chat-mode-menu"
        onCloseAutoFocus={event => {
          if (skipCloseAutoFocusRef.current) {
            skipCloseAutoFocusRef.current = false
            event.preventDefault()
          }
        }}
        className="z-[100] w-[min(320px,calc(100vw-24px))] rounded-xl border border-border bg-popover p-1.5 text-popover-foreground shadow-lg">
        <Menu.Label className={menuLabelClass}>Mode</Menu.Label>
        <Menu.RadioGroup value={current} onValueChange={id => void pick(id)}>
          {rows.map(item => {
            const state: { available: boolean; why?: string } | undefined = item.id === 'plan' || item.id === 'goal' ? { available: true } : option(item.id)
            const disabled = saving || state?.available === false
            return <Menu.RadioItem key={item.id} value={item.id} disabled={disabled} data-testid={`chat-mode-${item.id}`} className={`${menuRowClass} items-start`}>
              <span className="min-w-0 flex-1">
                <span className="block font-medium">{item.label}</span>
                <span className="block text-xs text-muted-foreground">{state?.available === false && state.why ? state.why : item.detail}</span>
              </span>
              <Menu.ItemIndicator className="pt-0.5"><Check className="h-3.5 w-3.5" aria-hidden="true" /></Menu.ItemIndicator>
            </Menu.RadioItem>
          })}
        </Menu.RadioGroup>
        {running && <div className={`${menuRowClass} items-start`} data-testid="chat-mode-goal-running">
          <span className="min-w-0 flex-1">
            <span className="block font-medium">Goal</span>
            <span className="block break-words text-xs text-muted-foreground">Running: {running.objective}</span>
            {onGoalCommand && <span className="mt-1 flex gap-3 text-xs">
              <Menu.Item className="cursor-pointer rounded underline outline-none focus-visible:ring-2 focus-visible:ring-ring" onSelect={() => onGoalCommand('/goal pause')} data-testid="chat-mode-goal-pause">{running.stopOnly ? 'Stop' : 'Pause'}</Menu.Item>
              <Menu.Item className="cursor-pointer rounded underline outline-none focus-visible:ring-2 focus-visible:ring-ring" onSelect={() => onGoalCommand('/goal clear')} data-testid="chat-mode-goal-clear">Clear goal</Menu.Item>
            </span>}
          </span>
          <span className="pt-1 text-emerald-600" aria-hidden="true">●</span>
        </div>}
        {fallback && <p className="px-2.5 pt-1 text-xs text-amber-700 dark:text-amber-400" data-testid="chat-mode-fallback">This coding app has no reviewer that works here, so this chat runs as Auto.</p>}
        {onReviewWith && <>
          {(rows.length > 0 || running || fallback) && <Menu.Separator className="my-1 h-px bg-border" />}
          <Menu.Item
            className={`${menuRowClass} items-start`}
            data-testid="chat-mode-review-with"
            onSelect={() => {
              skipCloseAutoFocusRef.current = true
              onReviewWith()
            }}
          >
            <Sparkles className="mt-0.5 h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" />
            <span className="min-w-0 flex-1">
              <span className="block font-medium">Review with…</span>
              <span className="block text-xs text-muted-foreground">Ask another connected model for a fresh second opinion on this chat's work and its changes.</span>
            </span>
            <span className="shrink-0 pt-0.5 text-[11px] text-muted-foreground">/review</span>
          </Menu.Item>
        </>}
        {limit && <>
          <Menu.Separator className="my-1 h-px bg-border" />
          <Menu.Label className={`${menuLabelClass} flex items-center justify-between gap-2`}>
            <span>Limit</span>
            <span className="rounded-full border border-border px-1.5 text-[10px] font-normal">Each message</span>
          </Menu.Label>
          <Menu.Sub open={limitOpen} onOpenChange={setLimitOpen}>
            <Menu.SubTrigger className={`${menuRowClass} items-start data-[state=open]:bg-muted`} data-testid="chat-message-limit">
              <span className="min-w-0 flex-1">
                <span className="block">Limit for each message</span>
                <span className="block text-xs text-muted-foreground">Pauses and asks when one message spends or steps past it.</span>
              </span>
              <span className="shrink-0 pt-0.5 text-xs text-muted-foreground" data-testid="chat-message-limit-value">{messageLimitText(limit)}</span>
              <ChevronRight className="mt-0.5 h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
            </Menu.SubTrigger>
            <Menu.Portal><Menu.SubContent sideOffset={6} collisionPadding={12} data-testid="chat-message-limit-menu"
              className="z-[101] w-[min(280px,calc(100vw-24px))] rounded-xl border border-border bg-popover p-1.5 text-popover-foreground shadow-lg">
              <p className="px-2.5 pb-1 pt-1 text-xs text-muted-foreground">Counts from zero every time you send. At the limit it finishes the step it is on, pauses and asks you.</p>
              {!limit.steps_only && <>
                <Menu.Label className={menuLabelClass}>Spend up to</Menu.Label>
                <Menu.RadioGroup value={String(limit.usd)} onValueChange={value => void saveLimit({ usd: Number(value) })}>
                  {LIMIT_USD.map(value => <Menu.RadioItem key={value} value={String(value)} disabled={saving} onSelect={event => event.preventDefault()} data-testid={`chat-message-limit-usd-${value}`} className={menuRowClass}>
                    <span className="min-w-0 flex-1">{value ? `$${value}` : 'No limit'}</span>
                    <Menu.ItemIndicator><Check className="h-3.5 w-3.5" aria-hidden="true" /></Menu.ItemIndicator>
                  </Menu.RadioItem>)}
                </Menu.RadioGroup>
              </>}
              <Menu.Label className={menuLabelClass}>Steps up to</Menu.Label>
              <Menu.RadioGroup value={String(limit.steps)} onValueChange={value => void saveLimit({ steps: Number(value) })}>
                {LIMIT_STEPS.map(value => <Menu.RadioItem key={value} value={String(value)} disabled={saving} onSelect={event => event.preventDefault()} data-testid={`chat-message-limit-steps-${value}`} className={menuRowClass}>
                  <span className="min-w-0 flex-1">{value ? `${value} steps` : 'No limit'}</span>
                  <Menu.ItemIndicator><Check className="h-3.5 w-3.5" aria-hidden="true" /></Menu.ItemIndicator>
                </Menu.RadioItem>)}
              </Menu.RadioGroup>
              {limit.steps_only && <p className="px-2.5 pb-1 pt-1 text-xs text-muted-foreground">This chat runs on a subscription, so it costs nothing extra: only steps count.</p>}
            </Menu.SubContent></Menu.Portal>
          </Menu.Sub>
        </>}
        {replies && <>
          <Menu.Separator className="my-1 h-px bg-border" />
          <Menu.Label className={`${menuLabelClass} flex items-center justify-between gap-2`} title="Saved for you: every chat in every project uses these. Teammates keep their own.">
            <span>Replies</span>
            <span className="rounded-full border border-border px-1.5 text-[10px] font-normal" data-testid="chat-replies-scope">All your chats</span>
          </Menu.Label>
          <Menu.Sub>
            <Menu.SubTrigger className={`${menuRowClass} data-[state=open]:bg-muted`} data-testid="chat-reply-style">
              <span className="min-w-0 flex-1">Reply style</span>
              <span className="shrink-0 text-xs text-muted-foreground">{STYLES[replies.style]?.label || 'Default'}</span>
              <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
            </Menu.SubTrigger>
            <Menu.Portal><Menu.SubContent sideOffset={6} collisionPadding={12} data-testid="chat-reply-style-menu"
              className="z-[101] w-[min(280px,calc(100vw-24px))] rounded-xl border border-border bg-popover p-1.5 text-popover-foreground shadow-lg">
              <Menu.RadioGroup value={replies.style} onValueChange={style => void saveReplies({ reply_style: style as ChatReplyStyle })}>
                {replies.styles.filter(style => STYLES[style]).map(style => <Menu.RadioItem key={style} value={style} disabled={saving} data-testid={`chat-reply-style-${style}`} className={`${menuRowClass} items-start`}>
                  <span className="min-w-0 flex-1">
                    <span className="block font-medium">{STYLES[style].label}</span>
                    <span className="block text-xs text-muted-foreground">{STYLES[style].detail}</span>
                  </span>
                  <Menu.ItemIndicator className="pt-0.5"><Check className="h-3.5 w-3.5" aria-hidden="true" /></Menu.ItemIndicator>
                </Menu.RadioItem>)}
              </Menu.RadioGroup>
            </Menu.SubContent></Menu.Portal>
          </Menu.Sub>
          {replies.unrelated_task && <Menu.Sub>
            <Menu.SubTrigger className={`${menuRowClass} data-[state=open]:bg-muted`} data-testid="chat-unrelated-task" title="When you ask this chat for a different piece of work">
              <span className="min-w-0 flex-1">Unrelated tasks</span>
              <span className="shrink-0 text-xs text-muted-foreground">{UNRELATED[replies.unrelated_task]?.label || 'Ask me'}</span>
              <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
            </Menu.SubTrigger>
            <Menu.Portal><Menu.SubContent sideOffset={6} collisionPadding={12} data-testid="chat-unrelated-task-menu"
              className="z-[101] w-[min(280px,calc(100vw-24px))] rounded-xl border border-border bg-popover p-1.5 text-popover-foreground shadow-lg">
              <Menu.Label className={menuLabelClass}>When you ask for an unrelated task</Menu.Label>
              <Menu.RadioGroup value={replies.unrelated_task} onValueChange={choice => void saveReplies({ unrelated_task: choice as ChatUnrelatedTask })}>
                {(replies.unrelated_tasks || ['ask', 'new_tab', 'here']).filter(choice => UNRELATED[choice]).map(choice => <Menu.RadioItem key={choice} value={choice} disabled={saving} data-testid={`chat-unrelated-task-${choice}`} className={`${menuRowClass} items-start`}>
                  <span className="min-w-0 flex-1">
                    <span className="block font-medium">{UNRELATED[choice].label}</span>
                    <span className="block text-xs text-muted-foreground">{UNRELATED[choice].detail}</span>
                  </span>
                  <Menu.ItemIndicator className="pt-0.5"><Check className="h-3.5 w-3.5" aria-hidden="true" /></Menu.ItemIndicator>
                </Menu.RadioItem>)}
              </Menu.RadioGroup>
            </Menu.SubContent></Menu.Portal>
          </Menu.Sub>}
          <Menu.CheckboxItem className={`${menuRowClass} items-start`} checked={replies.next_steps} disabled={saving} data-testid="chat-next-steps"
            onSelect={event => event.preventDefault()} onCheckedChange={checked => void saveReplies({ next_steps: checked === true })}>
            <span className="min-w-0 flex-1">
              <span className="block">Summary and next steps</span>
              <span className="block text-xs text-muted-foreground">A short summary and one-click answers after a reply.</span>
            </span>
            <Menu.ItemIndicator className="pt-0.5"><Check className="h-3.5 w-3.5" aria-hidden="true" /></Menu.ItemIndicator>
          </Menu.CheckboxItem>
          {replies.goal_plan !== undefined && <Menu.CheckboxItem className={`${menuRowClass} ml-4 items-start border-l border-border`} checked={replies.goal_plan} disabled={saving || !replies.next_steps} data-testid="chat-goal-plan"
            title={replies.next_steps ? undefined : 'Turn on Summary and next steps first: the suggestions are answers on that card.'}
            onSelect={event => event.preventDefault()} onCheckedChange={checked => void saveReplies({ goal_plan: checked === true })}>
            <span className="min-w-0 flex-1">
              <span className="block">Suggest Goal or Plan first</span>
              <span className="block text-xs text-muted-foreground">For big work, the answers can start a goal or a plan first.</span>
            </span>
            <Menu.ItemIndicator className="pt-0.5"><Check className="h-3.5 w-3.5" aria-hidden="true" /></Menu.ItemIndicator>
          </Menu.CheckboxItem>}
          {replies.track_steps !== undefined && <Menu.CheckboxItem className={`${menuRowClass} items-start`} checked={replies.track_steps} disabled={saving} data-testid="chat-track-steps"
            onSelect={event => event.preventDefault()} onCheckedChange={checked => void saveReplies({ track_steps: checked === true })}>
            <span className="min-w-0 flex-1">
              <span className="block">Track steps</span>
              <span className="block text-xs text-muted-foreground">For longer work, the agent keeps a to-do list you can follow above the message box.</span>
            </span>
            <Menu.ItemIndicator className="pt-0.5"><Check className="h-3.5 w-3.5" aria-hidden="true" /></Menu.ItemIndicator>
          </Menu.CheckboxItem>}
        </>}
        {/* A chat under another chat works for it: its questions go to that chat, which asks you when needed. */}
        {worker && sessionId && <>
          <Menu.Separator className="my-1 h-px bg-border" />
          <Menu.CheckboxItem className={`${menuRowClass} items-start`} checked={worker.on} disabled={saving} data-testid="chat-worker"
            onSelect={event => event.preventDefault()} onCheckedChange={checked => { setSaving(true); void changeChatContext(sessionId, { worker: checked === true }).finally(() => setSaving(false)) }}>
            <span className="min-w-0 flex-1">
              <span className="block">Worker</span>
              <span className="block text-xs text-muted-foreground">Questions go to {worker.parent}, which asks you only when the decision is yours.</span>
            </span>
            <Menu.ItemIndicator className="pt-0.5"><Check className="h-3.5 w-3.5" aria-hidden="true" /></Menu.ItemIndicator>
          </Menu.CheckboxItem>
        </>}
        {access && <>
          <Menu.Separator className="my-1 h-px bg-border" />
          <Menu.Item className={`${menuRowClass} items-start`} data-testid="chat-mode-manage-folders" onSelect={openFolders}
            title={`Set in Folders on ${desktopLabels().thisComputer}. Every chat reaches the same folders; the mode does not change them.`}>
            <span className="min-w-0 flex-1 text-xs text-muted-foreground" data-testid="chat-mode-reach">
              Can reach: {access.on_server
                ? 'this project’s folders'
                : wholeMac
                  ? desktopLabels().yourWholeComputer
                  : `this project${others.length ? ` · ${others.map(folder => folder.alias || folder.path).join(' · ')}` : ''}`}
            </span>
            <span className="shrink-0 text-xs font-medium text-primary">Change</span>
          </Menu.Item>
          {/* One click to the whole Mac (owner, 26 Nov), the same grant as Folders on this Mac's "Your whole Mac". */}
          {!access.on_server && reach?.home && !wholeMac && <Menu.Item className={`${menuRowClass} items-start`} data-testid="chat-mode-whole-mac" disabled={granting} onSelect={() => void giveWholeMac()}>
            <span className="min-w-0 flex-1">
              <span className="block text-xs font-medium">Give access to {desktopLabels().yourWholeComputer}</span>
              <span className="block text-xs text-muted-foreground">Read &amp; write everything in your home folder, for all your projects. Turn it off in Folders on {desktopLabels().thisComputer}.</span>
            </span>
          </Menu.Item>}
        </>}
      </Menu.Content>
    </Menu.Portal>
  </Menu.Root>{current === 'plan' && <button type="button" onClick={onPlanToggle} data-testid="plan-mode-exit" aria-label="Exit plan mode" title="Exit plan mode (Shift+Tab)" className="inline-flex h-5 w-5 items-center justify-center rounded text-sky-700 hover:bg-sky-500/15 hover:text-sky-900 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring dark:text-sky-400 dark:hover:text-sky-200"><X className="h-3 w-3" aria-hidden="true" /></button>}</span>
}
