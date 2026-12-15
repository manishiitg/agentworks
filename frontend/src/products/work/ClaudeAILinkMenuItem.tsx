import { useCallback, useEffect, useState } from 'react'
import * as Menu from '@radix-ui/react-dropdown-menu'
import { ExternalLink, Smartphone } from 'lucide-react'
import api from '../../services/api'
import { menuRowClass } from './ChatContextItems'

type ClaudeAILinkStatus = {
  visible: boolean
  eligible: boolean
  enabled: boolean
  connected?: boolean
  reason?: string
  claude_session_id?: string
  url?: string
  /** The chat is itself a claude.ai session (moved in from the Claude menu): always on, nothing to turn off. */
  native?: boolean
}

const PATH = '/api/chat/claude-ai-link'

const inlineChipClass =
  'inline-flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50 data-[state=open]:bg-muted'

/** Inline composer chip ("Show on claude.ai", #8241) shown beside Model · Effort · Mode for eligible personal Mac
 * Claude chats. Off by default: one click turns it on; when on, shows live connection status (green when attached,
 * amber when waiting for next message) and opens a small menu to open on claude.ai or turn off. */
export function ClaudeAILinkChip({ sessionId, accountId }: { sessionId: string; accountId?: string }) {
  const [status, setStatus] = useState<ClaudeAILinkStatus | null>(null)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const refresh = useCallback(async (signal?: AbortSignal) => {
    const params = new URLSearchParams({ session_id: sessionId })
    if (accountId) params.set('account_id', accountId)
    try {
      const { data } = await api.get<ClaudeAILinkStatus>(`${PATH}?${params.toString()}`, { connection: 'local', signal })
      if (!signal?.aborted) setStatus(data)
    } catch {
      if (!signal?.aborted) setStatus(null)
    }
  }, [sessionId, accountId])

  useEffect(() => {
    const abort = new AbortController()
    void refresh(abort.signal)
    return () => abort.abort()
  }, [refresh])

  // While opted in but not yet attached (e.g. just toggled on a running bridge), re-check briefly so the dot flips
  // to green as soon as claude_ai_link.mjs finishes attaching (~1–2s).
  useEffect(() => {
    if (!status?.enabled || status.connected) return
    const t1 = window.setTimeout(() => { void refresh() }, 1500)
    const t2 = window.setTimeout(() => { void refresh() }, 4000)
    return () => { window.clearTimeout(t1); window.clearTimeout(t2) }
  }, [status?.enabled, status?.connected, refresh])

  if (!status?.visible || !status.eligible) return null

  const setEnabled = async (next: boolean) => {
    if (saving) return
    setSaving(true)
    setError(null)
    try {
      const { data } = await api.post<ClaudeAILinkStatus>(
        PATH,
        { session_id: sessionId, enabled: next, account_id: accountId || '' },
        { connection: 'local' },
      )
      setStatus(data)
    } catch (cause) {
      const data = (cause as { response?: { data?: { error?: { message?: string } } } })?.response?.data
      setError(data?.error?.message || 'Could not update Show on claude.ai.')
    } finally {
      setSaving(false)
    }
  }

  if (!status.enabled) {
    return (
      <button
        type="button"
        data-testid="chat-claude-ai-link-toggle"
        data-enabled="false"
        disabled={saving}
        title={error || 'Show this chat on claude.ai and the Claude app'}
        onClick={() => void setEnabled(true)}
        className={inlineChipClass}
      >
        <Smartphone className="h-3 w-3 shrink-0" aria-hidden="true" />
        <span className="whitespace-nowrap">Show on claude.ai</span>
      </button>
    )
  }

  const connected = status.connected === true

  return (
    <Menu.Root onOpenChange={open => { if (open) void refresh() }}>
      <Menu.Trigger asChild>
        <button
          type="button"
          data-testid="chat-claude-ai-link-toggle"
          data-enabled="true"
          data-connected={connected ? 'true' : 'false'}
          disabled={saving}
          title={connected ? 'Live on claude.ai' : 'Enabled — links when this chat runs its next message'}
          className={`${inlineChipClass} text-foreground`}
        >
          <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${connected ? 'bg-emerald-500' : 'bg-amber-500'}`} aria-hidden="true" />
          <span className="whitespace-nowrap">{connected ? 'On claude.ai' : 'claude.ai (next msg)'}</span>
        </button>
      </Menu.Trigger>
      <Menu.Portal>
        <Menu.Content
          side="top"
          align="start"
          sideOffset={6}
          collisionPadding={12}
          className="z-[100] min-w-[200px] rounded-xl border border-border bg-popover p-1.5 text-popover-foreground shadow-lg"
          data-theme-surface="menu"
        >
          {connected && status.url ? (
            <Menu.Item
              data-testid="chat-claude-ai-link-open"
              className={menuRowClass}
              onSelect={() => { window.open(status.url, '_blank', 'noopener,noreferrer') }}
            >
              <ExternalLink className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
              <span className="min-w-0 flex-1 truncate">Open on claude.ai</span>
            </Menu.Item>
          ) : (
            <p className="px-2.5 py-1 text-[11px] text-muted-foreground">
              {connected ? 'Connecting to claude.ai…' : 'Not linked yet — links on your next message.'}
            </p>
          )}
          {status.native ? (
            <p className="px-2.5 py-1 text-[11px] text-muted-foreground">This chat is a claude.ai session, so it is always there.</p>
          ) : <Menu.Item
            data-testid="chat-claude-ai-link-disable"
            className={menuRowClass}
            disabled={saving}
            onSelect={() => { void setEnabled(false) }}
          >
            <Smartphone className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
            <span className="min-w-0 flex-1 truncate">Turn off</span>
          </Menu.Item>}
          {error && <p role="alert" className="px-2.5 pt-1 text-[11px] text-destructive">{error}</p>}
        </Menu.Content>
      </Menu.Portal>
    </Menu.Root>
  )
}
