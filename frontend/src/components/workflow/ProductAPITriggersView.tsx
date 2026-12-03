import { useCallback, useEffect, useRef, useState } from 'react'
import axios from 'axios'
import { Copy, ShieldCheck } from 'lucide-react'
import {
  productWebhooksApi,
  type ProductAPITrigger,
  type ProductTriggerScope,
  type RunDestinationChoice,
} from '../../api/productWebhooks'
import { apiTriggerURL } from '../../api/workflowWebhooks'
import { DetailLine, PageRow, RowButton } from '../automation/AutomationKit'
import { Switch } from '../ui/Switch'

function errorMessage(error: unknown): string {
  if (axios.isAxiosError(error) && typeof error.response?.data === 'string') return error.response.data
  return error instanceof Error ? error.message : 'Unable to update webhooks'
}

function destinationLabel(trigger: ProductAPITrigger, destinations: RunDestinationChoice[]): string {
  if (trigger.run_destination === 'new') return 'New chat per delivery'
  if (trigger.chat_id) {
    const match = destinations.find(choice => choice.id === trigger.chat_id)
    if (match) return match.label
  }
  return 'Main chat'
}

/**
 * Project chat webhooks (#5562): authenticated HTTP URLs that deliver directly
 * into a project chat tab (FIFO queue) or a new chat per delivery.
 */
export default function ProductAPITriggersView({
  scope,
  canManage = true,
  refreshToken = 0,
  onCounts,
}: {
  scope: ProductTriggerScope
  canManage?: boolean
  refreshToken?: number
  onCounts?: (counts: { active: number; paused: number }) => void
}) {
  const [triggers, setTriggers] = useState<ProductAPITrigger[]>([])
  const [destinations, setDestinations] = useState<RunDestinationChoice[]>([])
  const [openId, setOpenId] = useState<string | null>(null)
  const [issued, setIssued] = useState<ProductAPITrigger | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [copied, setCopied] = useState('')
  const requestGeneration = useRef(0)

  const refresh = useCallback(async () => {
    const generation = ++requestGeneration.current
    try {
      const result = await productWebhooksApi.list(scope)
      if (generation !== requestGeneration.current) return
      const publicHooks = (result.triggers ?? []).filter(item => !item.kind)
      setTriggers(publicHooks)
      setDestinations((result.run_destinations ?? []).filter(choice => choice.id !== 'isolated'))
      setError('')
    } catch (cause) {
      if (generation === requestGeneration.current) setError(errorMessage(cause))
    }
  }, [scope.profileId, scope.projectId])

  useEffect(() => {
    setIssued(null)
    setError('')
    setCopied('')
    void refresh()
    return () => { requestGeneration.current++ }
  }, [refresh])

  useEffect(() => {
    if (refreshToken) void refresh()
  }, [refreshToken, refresh])

  const activeCount = triggers.filter(item => item.enabled).length
  useEffect(() => {
    onCounts?.({ active: activeCount, paused: triggers.length - activeCount })
  }, [onCounts, activeCount, triggers.length])

  const save = async (
    trigger: ProductAPITrigger,
    patch: Partial<{ enabled: boolean; run_destination: 'chat' | 'new'; chat_id: string; rotate_secret: boolean }>,
  ) => {
    if (!canManage || busy) return
    setBusy(true)
    setError('')
    setCopied('')
    try {
      const result = await productWebhooksApi.save(scope, {
        name: trigger.name,
        message: trigger.message,
        enabled: patch.enabled ?? trigger.enabled,
        auth_mode: trigger.auth_mode ?? 'bearer',
        run_destination: patch.run_destination ?? (trigger.run_destination === 'new' ? 'new' : 'chat'),
        chat_id: patch.chat_id ?? trigger.chat_id,
        event_filter: trigger.event_filter,
        rotate_secret: patch.rotate_secret,
      }, trigger.id)
      if (result.secret) setIssued(result)
      await refresh()
    } catch (cause) {
      setError(errorMessage(cause))
    } finally {
      setBusy(false)
    }
  }

  const remove = async (id: string) => {
    if (!canManage || busy) return
    setBusy(true)
    setError('')
    try {
      await productWebhooksApi.delete(scope, id)
      if (issued?.id === id) setIssued(null)
      await refresh()
    } catch (cause) {
      setError(errorMessage(cause))
    } finally {
      setBusy(false)
    }
  }

  const copy = async (text: string, label: string) => {
    try {
      await navigator.clipboard.writeText(text)
      setCopied(label)
    } catch {
      setError('Clipboard access failed. Select and copy the displayed value.')
    }
  }

  if (!error && !issued && triggers.length === 0) return null

  return (
    <div data-testid="product-chat-webhooks">
      {error && <p role="alert" className="px-4 py-2 text-xs text-destructive">{error}</p>}
      {issued?.secret && (
        <div className="border-b border-border bg-emerald-500/5 px-4 py-3 text-xs space-y-1.5">
          <div className="flex items-center justify-between gap-2">
            <span className="inline-flex items-center gap-1.5 font-medium text-emerald-700 dark:text-emerald-300">
              <ShieldCheck className="h-3.5 w-3.5" aria-hidden="true" />
              New secret for {issued.name} (shown once)
            </span>
            <RowButton onClick={() => void copy(issued.secret || '', `secret-${issued.id}`)}>
              {copied === `secret-${issued.id}` ? 'Copied' : 'Copy secret'}
            </RowButton>
          </div>
          <code className="block break-all rounded bg-muted px-2 py-1 font-mono text-[11px]">{issued.secret}</code>
        </div>
      )}
      {triggers.map(trigger => {
        const isOpen = openId === trigger.id
        const url = trigger.path ? apiTriggerURL(trigger.path) : ''
        const authLabel = trigger.auth_mode === 'github' ? 'GitHub HMAC' : 'Bearer'
        const destLabel = destinationLabel(trigger, destinations)
        const filterLabel = trigger.event_filter && trigger.event_filter.length > 0
          ? `Filter: ${trigger.event_filter.join(', ')}`
          : ''
        const summary = trigger.enabled
          ? [destLabel, authLabel, filterLabel].filter(Boolean).join(' · ')
          : 'Off · calls to this address get 410'
        const currentSelectValue = trigger.run_destination === 'new' ? 'new' : (trigger.chat_id || 'main')

        return (
          <PageRow
            key={trigger.id}
            testId="product-webhook-row"
            dataId={trigger.id}
            dataEnabled={String(trigger.enabled)}
            lead={
              <Switch
                checked={trigger.enabled}
                disabled={!canManage || busy}
                aria-label={`Toggle ${trigger.name}`}
                onCheckedChange={checked => void save(trigger, { enabled: checked })}
              />
            }
            title={trigger.name}
            lines={[summary]}
            open={isOpen}
            onToggle={() => setOpenId(current => (current === trigger.id ? null : trigger.id))}
          >
            {url && (
              <DetailLine label="Address">
                <span className="inline-flex flex-wrap items-center gap-2">
                  <code className="break-all font-mono text-[11px]">{url}</code>
                  <button
                    type="button"
                    onClick={() => void copy(url, `url-${trigger.id}`)}
                    className="inline-flex items-center gap-1 text-primary hover:underline"
                  >
                    <Copy className="h-3 w-3" aria-hidden="true" />
                    {copied === `url-${trigger.id}` ? 'Copied' : 'Copy'}
                  </button>
                </span>
              </DetailLine>
            )}
            <DetailLine label="Chat">
              {canManage ? (
                <select
                  aria-label={`Target chat for ${trigger.name}`}
                  disabled={busy}
                  value={currentSelectValue}
                  onChange={e => {
                    const next = e.target.value
                    if (next === 'new') {
                      void save(trigger, { run_destination: 'new', chat_id: '' })
                    } else if (next === 'main') {
                      void save(trigger, { run_destination: 'chat', chat_id: 'main' })
                    } else {
                      void save(trigger, { run_destination: 'chat', chat_id: next })
                    }
                  }}
                  className="rounded-md border border-border bg-background px-2 py-1 text-xs text-foreground"
                >
                  <option value="main">Main chat (FIFO queue)</option>
                  {destinations
                    .filter(choice => choice.id !== 'new' && choice.id !== 'chat' && choice.id !== 'isolated')
                    .map(choice => (
                      <option key={choice.id} value={choice.id}>{choice.label}</option>
                    ))}
                  <option value="new">New chat per delivery</option>
                </select>
              ) : (
                <span>{destLabel}</span>
              )}
            </DetailLine>
            {trigger.event_filter && trigger.event_filter.length > 0 && (
              <DetailLine label="Filter">
                <code className="font-mono text-[11px]">{trigger.event_filter.join(', ')}</code>
                {' (other events ignored)'}
              </DetailLine>
            )}
            <DetailLine label="Message">{trigger.message}</DetailLine>
            {trigger.changed_by && <DetailLine label="History">{trigger.changed_by}</DetailLine>}
            {canManage && (
              <div className="flex flex-wrap items-center gap-2 pt-1">
                <RowButton disabled={busy} onClick={() => void save(trigger, { rotate_secret: true })}>
                  Rotate secret
                </RowButton>
                <RowButton disabled={busy} onClick={() => void remove(trigger.id)}>
                  Delete
                </RowButton>
              </div>
            )}
          </PageRow>
        )
      })}
    </div>
  )
}
