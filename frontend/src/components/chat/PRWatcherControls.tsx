import * as Menu from '@radix-ui/react-dropdown-menu'
import { ChevronDown, Eye } from 'lucide-react'
import { useEffect, useState } from 'react'
import axios from 'axios'
import { CONDITION_TRIGGERS_CHANGED_EVENT, conditionTriggersApi, type ConditionTrigger } from '../../api/conditionTriggers'
import { useChatStore } from '../../stores/useChatStore'
import type { ReplyFileGroup } from '../../utils/replyFileChanges'
import { sendWorkspacePaneMessageToChat } from '../../utils/workspacePaneChat'

// Watch & fix (#4323): one click starts the server's PR Watcher for this chat. It wakes the chat to fix failing
// checks, conflicts, an out-of-date branch and review comments until the PR is merge-ready; it never merges
// (the person or their team does). The menu also offers talking it through first (custom watches).
export function PRWatcherControls({ compact = false, group, sessionId }: { compact?: boolean; group: Pick<ReplyFileGroup, 'root' | 'github_repo' | 'pr'>; sessionId: string }) {
  const [watchers, setWatchers] = useState<ConditionTrigger[]>([])
  const [busy, setBusy] = useState(false)
  const [sent, setSent] = useState(false)
  const [menu, setMenu] = useState(false)
  const [error, setError] = useState('')
  const projectId = useChatStore(state => {
    if (!sessionId) return ''
    for (const item of Object.values(state.chatTabs)) {
      if (item.sessionId === sessionId) {
        return item.metadata?.agentProfileId === 'work' ? item.metadata.agentProfileProjectId || '' : ''
      }
    }
    return ''
  })
  const eligible = !!projectId && group.pr?.state === 'open' && !!group.pr.number && !!group.github_repo
  const load = async () => {
    const result = await conditionTriggersApi.list(projectId!, 'work')
    return result.triggers.filter(item => !item.completed_at && item.github_pr && item.github_pr.repository === group.github_repo && item.github_pr.number === group.pr?.number && (item.github_pr.worktree ?? '') === group.root && item.github_pr.session_id === sessionId)
  }
  useEffect(() => {
    setWatchers([]); setSent(false); setError(''); setMenu(false)
    if (!eligible) return
    let live = true
    const refresh = () => {
      void load().then(items => { if (live) { setWatchers(items); setError('') } }).catch(() => { if (live) setError('Could not load PR watches. Try again.') })
    }
    refresh()
    const timer = window.setInterval(() => { if (document.visibilityState !== 'hidden') refresh() }, 60_000)
    const onChanged = (event: Event) => {
      const detail = (event as CustomEvent<{ projectId?: string }>).detail
      if (!detail?.projectId || detail.projectId === projectId) refresh()
    }
    window.addEventListener('focus', refresh)
    window.addEventListener(CONDITION_TRIGGERS_CHANGED_EVENT, onChanged)
    return () => {
      live = false
      window.clearInterval(timer)
      window.removeEventListener('focus', refresh)
      window.removeEventListener(CONDITION_TRIGGERS_CHANGED_EVENT, onChanged)
    }
  }, [eligible, projectId, sessionId, group.root, group.github_repo, group.pr?.number])
  if (!eligible) return null
  const showError = (e: unknown) => setError(axios.isAxiosError(e) && typeof e.response?.data === 'string' ? e.response.data : e instanceof Error ? e.message : 'Could not update this PR watch. Try again.')
  const ask = async () => {
    setBusy(true); setError(''); setSent(false)
    try {
      // Resolve again at click time: a retained card must never select a different chat.
      const original = Object.values(useChatStore.getState().chatTabs).find(item => item.sessionId === sessionId && item.metadata?.agentProfileProjectId === projectId && item.metadata.agentProfileId === 'work')
      if (!original) throw new Error('Open the original chat to set up this watch.')
      const url = group.pr?.url || `https://github.com/${group.github_repo}/pull/${group.pr?.number}`
      const message = `Help me set up background watching for PR #${group.pr?.number} in ${group.github_repo}: ${url}\nWorking folder: ${group.root || 'project root'}.\n\nUse what we’ve already discussed to decide what to monitor and what should happen; ask me if either is unclear. There may be several conditions or watchers. Check existing watches first, then create or update them through Watchers and confirm the conditions, actions and when they stop. Keep the chat free while waiting.`
      await sendWorkspacePaneMessageToChat({ tabId: original.tabId, message })
      setSent(true)
    } catch (e) { showError(e) } finally { setBusy(false) }
  }
  const setEnabled = async (targets: ConditionTrigger[], enabled: boolean) => {
    setBusy(true)
    try {
      for (const watcher of targets) {
        if (watcher.enabled !== enabled) {
          await conditionTriggersApi.manage(projectId!, 'update', watcher.id, { enabled }, watcher.revision, 'work')
        }
      }
      setWatchers(await load()); setError('')
    } catch (e) { showError(e) } finally { setBusy(false) }
  }
  const removeAll = async (targets: ConditionTrigger[]) => {
    setBusy(true)
    try {
      for (const watcher of targets) {
        await conditionTriggersApi.manage(projectId!, 'delete', watcher.id, undefined, watcher.revision, 'work')
      }
      setWatchers(await load()); setError('')
    } catch (e) { showError(e) } finally { setBusy(false) }
  }
  const start = async () => {
    setBusy(true); setError(''); setMenu(false)
    try { await conditionTriggersApi.watchPR(projectId!, sessionId, { repository: group.github_repo!, number: group.pr!.number!, worktree: group.root || undefined }, 'ready'); setWatchers(await load()) }
    catch (e) { showError(e) } finally { setBusy(false) }
  }
  const active = watchers.filter(item => item.enabled)
  const paused = watchers.filter(item => !item.enabled)
  const readyWatch = active.some(item => item.github_pr?.mode === 'ready')
  const iconBtn = compact
    ? 'inline-flex h-[18px] shrink-0 items-center gap-1 whitespace-nowrap px-1.5 text-[11px] leading-none text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring'
    : 'inline-flex h-6 shrink-0 items-center gap-1 whitespace-nowrap px-1.5 text-xs text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
  const pillBorder = compact ? 'rounded border border-border/70' : 'rounded-md border border-border'
  return <span className="relative inline-flex shrink-0 items-center gap-2">
    {active.length === 0 && paused.length === 0
      ? <span className={`inline-flex items-center ${pillBorder}`}>
        <button type="button" disabled={busy} data-testid="pr-watch-fix" title="Fix failing checks, conflicts and review comments until the PR is ready to merge. It never merges: you or your team do." className={`${iconBtn} ${compact ? 'rounded-l' : 'rounded-l-md'}`} onClick={() => void start()}><Eye className={compact ? 'h-3 w-3' : 'h-3.5 w-3.5'} aria-hidden="true" />Watch &amp; fix</button>
        <Menu.Root open={menu} onOpenChange={setMenu}>
          <Menu.Trigger asChild>
            <button type="button" disabled={busy} aria-label="More watch options" className={`${iconBtn} ${compact ? 'rounded-r border-l border-border/70 px-1' : 'rounded-r-md border-l border-border px-1'}`}><ChevronDown className={compact ? 'h-2.5 w-2.5' : 'h-3 w-3'} aria-hidden="true" /></button>
          </Menu.Trigger>
          <Menu.Portal>
            <Menu.Content align="start" sideOffset={4} collisionPadding={8} className="z-50 flex w-72 flex-col rounded-lg border border-border bg-popover p-1 text-left text-xs text-popover-foreground shadow-lg">
              <Menu.Item className="cursor-pointer rounded-md px-2 py-1.5 text-left outline-none hover:bg-muted focus:bg-muted" onSelect={() => void start()}><span className="block text-sm text-foreground">Watch &amp; fix until merge-ready</span><span className="text-muted-foreground">Fix checks, conflicts and review comments; tells you when it's ready. You merge.</span></Menu.Item>
              <Menu.Separator className="my-1 border-t border-border" />
              <Menu.Item className="cursor-pointer rounded-md px-2 py-1.5 text-left outline-none hover:bg-muted focus:bg-muted" onSelect={() => void ask()}><span className="block text-sm text-foreground">Talk it through first…</span><span className="text-muted-foreground">Ask the agent what to watch.</span></Menu.Item>
            </Menu.Content>
          </Menu.Portal>
        </Menu.Root>
      </span>
      : active.length > 0
        ? <span className={`inline-flex shrink-0 items-center gap-1 whitespace-nowrap ${compact ? 'text-[11px]' : 'text-xs'}`}>
          <span data-testid="pr-watch-status" className={`inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full bg-primary/10 text-primary ${compact ? 'px-1.5 py-0.5 leading-none' : 'px-2 py-0.5'}`}><span className="h-1.5 w-1.5 animate-pulse rounded-full bg-current" aria-hidden="true" />{readyWatch ? 'Watching · until merge-ready' : 'Watching · fixing'}</span>
          <button type="button" data-testid="pr-watch-pause" disabled={busy} className="shrink-0 whitespace-nowrap rounded px-1.5 text-muted-foreground hover:bg-muted hover:text-foreground" onClick={() => void setEnabled(active, false)}>Pause</button>
          <button type="button" data-testid="pr-watch-remove" disabled={busy} className="shrink-0 whitespace-nowrap rounded px-1.5 text-muted-foreground hover:bg-muted hover:text-destructive" onClick={() => void removeAll(watchers)}>Remove</button>
        </span>
        : <span className={`inline-flex shrink-0 items-center gap-1 whitespace-nowrap ${compact ? 'text-[11px]' : 'text-xs'}`}>
          <span data-testid="pr-watch-status" className={`inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full bg-muted text-muted-foreground ${compact ? 'px-1.5 py-0.5 leading-none' : 'px-2 py-0.5'}`}><span className="h-1.5 w-1.5 rounded-full bg-muted-foreground/50" aria-hidden="true" />Paused</span>
          <button type="button" data-testid="pr-watch-resume" disabled={busy} className="shrink-0 whitespace-nowrap rounded px-1.5 font-medium text-primary hover:bg-primary/10" onClick={() => void setEnabled(paused, true)}>Resume</button>
          <button type="button" data-testid="pr-watch-remove" disabled={busy} className="shrink-0 whitespace-nowrap rounded px-1.5 text-muted-foreground hover:bg-muted hover:text-destructive" onClick={() => void removeAll(watchers)}>Remove</button>
        </span>}
    {sent && <span role="status" className="text-xs text-muted-foreground">Sent to chat</span>}
    {error && <span role="alert" className="text-xs text-destructive">{error}</span>}
  </span>
}
