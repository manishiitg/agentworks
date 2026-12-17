import { useCallback, useEffect, useState, type ReactNode } from 'react'
import * as Menu from '@radix-ui/react-dropdown-menu'
import { ExternalLink, Smartphone, X } from 'lucide-react'
import api from '../../services/api'
import { openWorkspaceSettings } from '../../utils/workspaceSettingsNavigation'
import { menuRowClass } from './ChatContextItems'

export type ClaudeAILinkStatus = {
  visible: boolean
  eligible: boolean
  enabled: boolean
  connected?: boolean
  reason?: string
  claude_session_id?: string
  url?: string
  /** The chat is itself a claude.ai session (moved in from the Claude menu): always on, nothing to turn off. */
  native?: boolean
  /** Mirror Bridge fields (#8814): present for paired teammates ("mirror") or owners seeing active viewers. */
  role?: 'owner' | 'mirror'
  access?: 'write' | 'read'
  owner_name?: string
  needs_claude_login?: boolean
  mirrored_viewers?: string[]
}

const PATH = '/api/chat/claude-ai-link'
/** Fired after the menu turns the link on or off, so the bar's dot re-reads the status. */
const CHANGED_EVENT = 'agentworks:claude-ai-link-changed'

/** Small phone (remote control) icon on the chat input bar while Show on claude.ai is on (owner, 16 Dec): green when live, amber until the
 * next message. Clicking it opens the chat on claude.ai once live; turning it on or off stays in the model menu. */
export function ClaudeAILinkDot({ sessionId, accountId, connection }: { sessionId: string; accountId?: string; connection?: string }) {
  const [status, setStatus] = useState<ClaudeAILinkStatus | null>(null)

  const refresh = useCallback(async (signal?: AbortSignal) => {
    const params = new URLSearchParams({ session_id: sessionId })
    if (accountId) params.set('account_id', accountId)
    try {
      const { data } = await api.get<ClaudeAILinkStatus>(`${PATH}?${params.toString()}`, { connection: connection || 'local', signal })
      if (!signal?.aborted) setStatus(data)
    } catch {
      if (!signal?.aborted) setStatus(null)
    }
  }, [sessionId, accountId, connection])

  useEffect(() => {
    const abort = new AbortController()
    void refresh(abort.signal)
    const onChanged = (event: Event) => { if ((event as CustomEvent<string>).detail === sessionId) void refresh() }
    window.addEventListener(CHANGED_EVENT, onChanged)
    return () => { abort.abort(); window.removeEventListener(CHANGED_EVENT, onChanged) }
  }, [refresh, sessionId])

  // Just turned on: re-check briefly so the dot turns green once the link attaches (~1–2s).
  useEffect(() => {
    if (!status?.enabled || status.connected) return
    const t1 = window.setTimeout(() => { void refresh() }, 1500)
    const t2 = window.setTimeout(() => { void refresh() }, 4000)
    return () => { window.clearTimeout(t1); window.clearTimeout(t2) }
  }, [status?.enabled, status?.connected, refresh])

  if (!status?.visible || !status.eligible || !status.enabled) return null
  const live = status.connected === true && Boolean(status.url)
  return (
    <button type="button" data-testid="chat-claude-ai-link-dot" data-connected={live ? 'true' : 'false'}
      title={live ? 'On claude.ai — click to open' : 'Shows on claude.ai from your next message'}
      aria-label={live ? 'Open on claude.ai' : 'Shows on claude.ai from your next message'}
      onClick={() => { if (live) window.open(status.url, '_blank', 'noopener,noreferrer') }}
      className="inline-flex h-5 w-5 shrink-0 items-center justify-center rounded hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
      <Smartphone className={`h-3.5 w-3.5 ${live ? 'text-emerald-500' : 'text-amber-500'}`} aria-hidden="true" />
    </button>
  )
}

/** "Show on claude.ai" (#8241) rows inside the model menu, for eligible Claude chats on this Mac or an online server
 * (connection: the server the chat runs on; owner, 16 Dec) (owner, 15 Dec:
 * moved off the chat input bar into the menu). Off by default: one click turns it on; when on, a dot shows the live
 * connection (green when attached, amber until the next message) with Open on claude.ai and Turn off. */
export function ClaudeAILinkMenuItems({ sessionId, accountId, connection, separator }: { sessionId: string; accountId?: string; connection?: string; separator?: ReactNode }) {
  const [status, setStatus] = useState<ClaudeAILinkStatus | null>(null)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const refresh = useCallback(async (signal?: AbortSignal) => {
    const params = new URLSearchParams({ session_id: sessionId })
    if (accountId) params.set('account_id', accountId)
    try {
      const { data } = await api.get<ClaudeAILinkStatus>(`${PATH}?${params.toString()}`, { connection: connection || 'local', signal })
      if (!signal?.aborted) setStatus(data)
    } catch {
      if (!signal?.aborted) setStatus(null)
    }
  }, [sessionId, accountId, connection])

  // The rows mount when the menu opens, so this reads the live status each time.
  useEffect(() => {
    const abort = new AbortController()
    void refresh(abort.signal)
    return () => abort.abort()
  }, [refresh])

  if (!status?.visible || !status.eligible) return null

  const setEnabled = async (next: boolean) => {
    if (saving) return
    setSaving(true)
    setError(null)
    try {
      const { data } = await api.post<ClaudeAILinkStatus>(
        PATH,
        { session_id: sessionId, enabled: next, account_id: accountId || '' },
        { connection: connection || 'local' },
      )
      setStatus(data)
      window.dispatchEvent(new CustomEvent(CHANGED_EVENT, { detail: sessionId }))
    } catch (cause) {
      const data = (cause as { response?: { data?: { error?: { message?: string } } } })?.response?.data
      setError(data?.error?.message || 'Could not update Show on claude.ai.')
    } finally {
      setSaving(false)
    }
  }

  const connected = status.connected === true
  // Turning it on or off keeps the menu open so the row shows the new state.
  const keepOpen = (event: Event, next: boolean) => { event.preventDefault(); void setEnabled(next) }

  return <>
    {separator}
    {!status.enabled ? (
      <Menu.Item data-testid="chat-claude-ai-link-toggle" data-enabled="false" className={menuRowClass} disabled={saving}
        onSelect={event => keepOpen(event, true)}>
        <Smartphone className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
        <span className="min-w-0 flex-1 truncate">Show on claude.ai</span>
      </Menu.Item>
    ) : <>
      {connected && status.url ? (
        <Menu.Item data-testid="chat-claude-ai-link-open" data-enabled="true" data-connected="true" className={menuRowClass}
          onSelect={() => { window.open(status.url, '_blank', 'noopener,noreferrer') }}>
          <span className="flex h-3.5 w-3.5 shrink-0 items-center justify-center" aria-hidden="true"><span className="h-1.5 w-1.5 rounded-full bg-emerald-500" /></span>
          <span className="min-w-0 flex-1 truncate">Open on claude.ai</span>
          <ExternalLink className="h-3 w-3 shrink-0 text-muted-foreground" aria-hidden="true" />
        </Menu.Item>
      ) : (
        <p data-testid="chat-claude-ai-link-open" data-enabled="true" data-connected="false" className="flex items-center gap-2 px-2.5 py-1 text-[11px] text-muted-foreground">
          <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-amber-500" aria-hidden="true" />
          {connected ? 'Connecting to claude.ai…' : 'On claude.ai from your next message'}
        </p>
      )}
      {status.native ? (
        <p className="px-2.5 py-1 text-[11px] text-muted-foreground">This chat is a claude.ai session, so it is always there.</p>
      ) : (
        <Menu.Item data-testid="chat-claude-ai-link-disable" className={menuRowClass} disabled={saving}
          onSelect={event => keepOpen(event, false)}>
          <Smartphone className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
          <span className="min-w-0 flex-1 truncate">Stop showing on claude.ai</span>
        </Menu.Item>
      )}
    </>}
    {error && <p role="alert" className="px-2.5 pt-1 text-[11px] text-destructive">{error}</p>}
  </>
}

/**
 * Paired teammate's 1-click "Show on my claude.ai" Mirror Bridge control (#8814).
 * Renders inside SharedChatComposer (Can type) and the View-only ModeStrip (View only):
 * - Zero confirmation walls: one click activates the mirror on the teammate's own claude.ai.
 * - If the teammate has no personal Claude login on the server yet, shows an inline 1-click
 *   "Sign in with Claude" button instead of a dead-end refusal.
 */
export function ClaudeAIMirrorControl({
  sessionId,
  projectId,
  connection,
  compact = false,
}: {
  sessionId?: string
  projectId?: string
  connection?: string
  compact?: boolean
}) {
  const [status, setStatus] = useState<ClaudeAILinkStatus | null>(null)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const refresh = useCallback(async (signal?: AbortSignal) => {
    if (!sessionId) return
    const params = new URLSearchParams({ session_id: sessionId })
    if (projectId) params.set('project_id', projectId)
    try {
      const { data } = await api.get<ClaudeAILinkStatus>(`${PATH}?${params.toString()}`, {
        connection: connection || 'local',
        signal,
      })
      if (!signal?.aborted) setStatus(data)
    } catch {
      if (!signal?.aborted) setStatus(null)
    }
  }, [sessionId, projectId, connection])

  useEffect(() => {
    if (!sessionId) { setStatus(null); return }
    const abort = new AbortController()
    void refresh(abort.signal)
    const onChanged = (event: Event) => {
      if ((event as CustomEvent<string>).detail === sessionId) void refresh()
    }
    window.addEventListener(CHANGED_EVENT, onChanged)
    return () => { abort.abort(); window.removeEventListener(CHANGED_EVENT, onChanged) }
  }, [refresh, sessionId])

  useEffect(() => {
    if (!status?.enabled || status.connected) return
    const t1 = window.setTimeout(() => { void refresh() }, 1500)
    const t2 = window.setTimeout(() => { void refresh() }, 4000)
    return () => { window.clearTimeout(t1); window.clearTimeout(t2) }
  }, [status?.enabled, status?.connected, refresh])

  if (!sessionId || !status?.visible || status.role !== 'mirror') return null

  const ownerLabel = status.owner_name || 'the chat owner'
  const viewOnly = status.access === 'read'
  const hint = `Runs on ${ownerLabel}'s Claude account${viewOnly ? ' · View only' : ''}`

  const toggle = async (next: boolean) => {
    if (saving) return
    setSaving(true)
    setError(null)
    try {
      const { data } = await api.post<ClaudeAILinkStatus>(
        PATH,
        { session_id: sessionId, project_id: projectId || '', enabled: next },
        { connection: connection || 'local' },
      )
      setStatus(data)
      window.dispatchEvent(new CustomEvent(CHANGED_EVENT, { detail: sessionId }))
    } catch (cause) {
      const payload = (cause as { response?: { data?: { error?: { message?: string } } } })?.response?.data
      setError(payload?.error?.message || 'Could not update claude.ai mirror.')
    } finally {
      setSaving(false)
    }
  }

  if (status.needs_claude_login) {
    return (
      <span className="inline-flex items-center gap-1" data-testid="claude-mirror-control">
        <button
          type="button"
          data-testid="claude-mirror-signin"
          title={`Connect your personal Claude login to show this chat on your claude.ai (${hint})`}
          onClick={() => openWorkspaceSettings('providers')}
          className={`inline-flex shrink-0 items-center gap-1 rounded-md border border-border bg-background font-medium text-foreground hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${compact ? 'px-2 py-0.5 text-[11px]' : 'px-2.5 py-1 text-xs'}`}
        >
          <Smartphone className="h-3 w-3 shrink-0 text-muted-foreground" aria-hidden="true" />
          <span>Sign in with Claude</span>
        </button>
      </span>
    )
  }

  if (!status.enabled) {
    return (
      <span className="inline-flex items-center gap-1.5" data-testid="claude-mirror-control">
        <button
          type="button"
          data-testid="claude-mirror-toggle"
          data-enabled="false"
          data-access={status.access || 'write'}
          disabled={saving}
          title={hint}
          onClick={() => void toggle(true)}
          className={`inline-flex shrink-0 items-center gap-1 rounded-md border border-border bg-background font-medium text-foreground hover:bg-muted disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${compact ? 'px-2 py-0.5 text-[11px]' : 'px-2.5 py-1 text-xs'}`}
        >
          <Smartphone className="h-3 w-3 shrink-0 text-muted-foreground" aria-hidden="true" />
          <span>Show on my claude.ai</span>
        </button>
        {!compact && <span className="hidden text-[11px] text-muted-foreground sm:inline">{hint}</span>}
        {error && <span role="alert" className="text-[11px] text-destructive">{error}</span>}
      </span>
    )
  }

  const live = status.connected === true && Boolean(status.url)
  return (
    <span className="inline-flex items-center gap-1" data-testid="claude-mirror-control">
      <button
        type="button"
        data-testid="claude-mirror-open"
        data-enabled="true"
        data-connected={live ? 'true' : 'false'}
        data-access={status.access || 'write'}
        title={live ? `Open on my claude.ai (${hint})` : `Connecting to claude.ai… (${hint})`}
        onClick={() => { if (live && status.url) window.open(status.url, '_blank', 'noopener,noreferrer') }}
        className={`inline-flex shrink-0 items-center gap-1.5 rounded-md border border-emerald-500/40 bg-emerald-500/10 font-medium text-emerald-700 hover:bg-emerald-500/15 dark:text-emerald-300 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${compact ? 'px-2 py-0.5 text-[11px]' : 'px-2.5 py-1 text-xs'}`}
      >
        <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${live ? 'bg-emerald-500' : 'bg-amber-500'}`} aria-hidden="true" />
        <span>{live ? 'Open on my claude.ai' : 'Connecting…'}</span>
        {live && <ExternalLink className="h-3 w-3 shrink-0" aria-hidden="true" />}
      </button>
      <button
        type="button"
        data-testid="claude-mirror-disable"
        aria-label="Stop showing on my claude.ai"
        title="Stop showing on my claude.ai"
        disabled={saving}
        onClick={() => void toggle(false)}
        className="inline-flex h-5 w-5 shrink-0 items-center justify-center rounded text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        <X className="h-3 w-3" aria-hidden="true" />
      </button>
      {error && <span role="alert" className="text-[11px] text-destructive">{error}</span>}
    </span>
  )
}

/** Fetches active mirror viewer user IDs for the owner's Pairing panel badge (#8814). */
export function useClaudeAIMirroredViewers(sessionId?: string, connection?: string, active = true): string[] {
  const [viewers, setViewers] = useState<string[]>([])
  useEffect(() => {
    if (!active || !sessionId) { setViewers([]); return }
    const abort = new AbortController()
    const params = new URLSearchParams({ session_id: sessionId })
    void api.get<ClaudeAILinkStatus>(`${PATH}?${params.toString()}`, {
      connection: connection || 'local',
      signal: abort.signal,
    }).then(({ data }) => {
      if (!abort.signal.aborted) setViewers(Array.isArray(data?.mirrored_viewers) ? data.mirrored_viewers : [])
    }).catch(() => {
      if (!abort.signal.aborted) setViewers([])
    })
    return () => abort.abort()
  }, [active, sessionId, connection])
  return viewers
}
