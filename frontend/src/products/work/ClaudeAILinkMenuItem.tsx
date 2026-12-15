import { useEffect, useState } from 'react'
import * as Menu from '@radix-ui/react-dropdown-menu'
import { Check, ExternalLink, Smartphone } from 'lucide-react'
import api from '../../services/api'
import { menuRowClass } from './ChatContextItems'

type ClaudeAILinkStatus = {
  visible: boolean
  eligible: boolean
  enabled: boolean
  reason?: string
  claude_session_id?: string
  url?: string
}

const PATH = '/api/chat/claude-ai-link'

/** Per-chat opt-in toggle ("Show on claude.ai", #8241). Off by default; the server decides visibility and
 * eligibility (personal Mac claude.ai subscription login only). */
export function ClaudeAILinkMenuItem({ sessionId, accountId }: { sessionId: string; accountId?: string }) {
  const [status, setStatus] = useState<ClaudeAILinkStatus | null>(null)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    const abort = new AbortController()
    const params = new URLSearchParams({ session_id: sessionId })
    if (accountId) params.set('account_id', accountId)
    void api
      .get<ClaudeAILinkStatus>(`${PATH}?${params.toString()}`, { connection: 'local', signal: abort.signal })
      .then(({ data }) => { if (!abort.signal.aborted) setStatus(data) })
      .catch(() => { if (!abort.signal.aborted) setStatus(null) })
    return () => abort.abort()
  }, [sessionId, accountId])

  if (!status?.visible) return null

  const toggle = async () => {
    if (saving || !status.eligible) return
    setSaving(true)
    setError(null)
    try {
      const { data } = await api.post<ClaudeAILinkStatus>(
        PATH,
        { session_id: sessionId, enabled: !status.enabled, account_id: accountId || '' },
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

  return <>
    <Menu.Item
      data-testid="chat-claude-ai-link-toggle"
      data-enabled={status.enabled ? 'true' : 'false'}
      className={menuRowClass}
      disabled={saving || !status.eligible}
      onSelect={event => {
        event.preventDefault()
        void toggle()
      }}
    >
      <Smartphone className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
      <span className="min-w-0 flex-1 truncate">Show on claude.ai</span>
      {status.enabled && <Check className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />}
    </Menu.Item>
    {!status.eligible && (
      <p className="px-2.5 pb-1 text-[11px] leading-snug text-muted-foreground">
        Requires your personal Claude subscription login on this Mac.
      </p>
    )}
    {status.enabled && status.url && (
      <Menu.Item
        data-testid="chat-claude-ai-link-open"
        className={menuRowClass}
        onSelect={() => { window.open(status.url, '_blank', 'noopener,noreferrer') }}
      >
        <ExternalLink className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
        <span className="min-w-0 flex-1 truncate">Open on claude.ai</span>
      </Menu.Item>
    )}
    {error && <p role="alert" className="px-2.5 pb-1 text-[11px] text-destructive">{error}</p>}
  </>
}
