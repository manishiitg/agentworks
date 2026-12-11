import { lazy, Suspense, useEffect, useMemo, useState } from 'react'
import { Check, Loader2, Search, Settings2, Star, X } from 'lucide-react'
import ModalPortal from '../../components/ui/ModalPortal'
import { llmConfigService, providerApiErrorText, type ByokModel, type ProviderConnection } from '../../services/llm-config-api'
import type { ByokService } from '../../utils/byok'
import { TID } from '../../testids'

const ByokModelBrowser = lazy(() => import('../../components/providers/ByokModelBrowser'))

const CATALOG_TTL_MS = 5 * 60 * 1000
const catalogCache = new Map<string, { models: ByokModel[]; fetchedAt: number }>()

export function clearByokComposerCatalogCache() {
  catalogCache.clear()
}

function shortModelLabel(modelId: string, modelName?: string): string {
  if (modelName && modelName !== modelId) return modelName
  const slash = modelId.indexOf('/')
  return slash >= 0 ? modelId.slice(slash + 1) : modelId
}

export interface ComposerByokInlinePickerProps {
  account: ProviderConnection
  service: ByokService
  pinnedModels: { id: string; label: string; isFree?: boolean }[]
  currentModel: string
  workspacePath?: string
  connection?: string
  disabled?: boolean
  onSelectPinned: (modelId: string) => void
  onUseCatalogModel: (modelId: string) => void | Promise<void>
  onTogglePin: (modelId: string) => void | Promise<void>
  onOpenBrowse: (initialSearch: string) => void
}

/**
 * Inline searchable model picker for a user's own BYOK key (NVIDIA NIM, OpenRouter,
 * Groq, Google AI Studio) inside the composer Model menu. Searches both pinned
 * favorites and the live service catalog; clicking an unpinned match auto-pins
 * and switches the chat immediately.
 */
export function ComposerByokInlinePicker({
  account,
  service,
  pinnedModels,
  currentModel,
  workspacePath,
  connection,
  disabled = false,
  onSelectPinned,
  onUseCatalogModel,
  onTogglePin,
  onOpenBrowse,
}: ComposerByokInlinePickerProps) {
  const [search, setSearch] = useState('')
  const [catalog, setCatalog] = useState<ByokModel[]>(() => {
    const key = `${connection || 'local'}:${account.id}`
    const hit = catalogCache.get(key)
    return hit && Date.now() - hit.fetchedAt < CATALOG_TTL_MS ? hit.models : []
  })
  const [loading, setLoading] = useState(false)
  const [busyModel, setBusyModel] = useState<string | null>(null)

  const cacheKey = `${connection || 'local'}:${account.id}`
  useEffect(() => {
    const hit = catalogCache.get(cacheKey)
    if (hit && Date.now() - hit.fetchedAt < CATALOG_TTL_MS) {
      setCatalog(hit.models)
      return
    }
    let cancelled = false
    setLoading(true)
    void llmConfigService.byokModels({ connection_id: account.id, workspace_path: workspacePath }, connection).then(res => {
      if (cancelled) return
      const list = res.models ?? []
      catalogCache.set(cacheKey, { models: list, fetchedAt: Date.now() })
      setCatalog(list)
    }).catch(() => undefined).finally(() => {
      if (!cancelled) setLoading(false)
    })
    return () => { cancelled = true }
  }, [cacheKey, account.id, workspacePath, connection])

  const pinnedIds = useMemo(() => new Set(pinnedModels.map(m => m.id)), [pinnedModels])
  const q = search.trim().toLowerCase()

  const matchingPinned = useMemo(
    () => pinnedModels.filter(m => !q || m.id.toLowerCase().includes(q) || m.label.toLowerCase().includes(q)),
    [pinnedModels, q],
  )

  const matchingMore = useMemo(() => {
    if (!q) return []
    return catalog
      .filter(m => !pinnedIds.has(m.model_id) && (m.model_id.toLowerCase().includes(q) || (m.model_name || '').toLowerCase().includes(q)))
      .slice(0, 25)
  }, [catalog, pinnedIds, q])

  const handleUseCatalog = async (modelId: string) => {
    if (disabled || busyModel) return
    setBusyModel(modelId)
    try {
      await onUseCatalogModel(modelId)
    } finally {
      setBusyModel(null)
    }
  }

  return (
    <div className="space-y-1.5 px-1 pb-1" onKeyDown={event => event.stopPropagation()}>
      <div className="relative px-1 pt-1">
        <Search className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
        <input
          type="text"
          aria-label={`Search ${service.label} models`}
          value={search}
          onChange={event => setSearch(event.target.value)}
          placeholder={catalog.length > 0 ? `Search ${catalog.length} ${service.label} models…` : `Search ${service.label} models…`}
          className="w-full rounded-md border border-border bg-background py-1.5 pl-7 pr-2.5 text-xs text-foreground placeholder:text-muted-foreground focus:outline-none focus:ring-1 focus:ring-primary"
        />
      </div>

      <div className="max-h-64 space-y-1 overflow-y-auto px-0.5">
        {matchingPinned.length > 0 && (
          <div>
            <p className="px-2 py-0.5 text-[10px] font-medium uppercase tracking-wide text-muted-foreground">
              Pinned favorites
            </p>
            {matchingPinned.map(model => {
              const selected = model.id === currentModel
              const canUnpin = pinnedModels.length > 1
              return (
                <div
                  key={model.id}
                  className={`flex items-center gap-1 rounded-md px-1.5 py-1 text-xs transition-colors hover:bg-accent ${selected ? 'bg-primary/5' : ''}`}
                >
                  <button
                    type="button"
                    disabled={disabled || !canUnpin}
                    title={canUnpin ? 'Unpin from quick list' : 'Keep at least one pinned model'}
                    aria-label={`Unpin ${model.label}`}
                    onClick={event => { event.stopPropagation(); void onTogglePin(model.id) }}
                    className="shrink-0 rounded p-0.5 text-amber-500 hover:bg-muted disabled:opacity-40"
                  >
                    <Star className="h-3.5 w-3.5" fill="currentColor" />
                  </button>
                  <button
                    type="button"
                    data-testid={TID.MODEL_OPTION}
                    data-id={model.id}
                    data-selected={selected ? 'true' : undefined}
                    disabled={disabled}
                    onClick={() => onSelectPinned(model.id)}
                    className="flex min-w-0 flex-1 items-center gap-1.5 text-left text-foreground disabled:opacity-50"
                  >
                    <span className="min-w-0 flex-1 truncate">{model.label}</span>
                    {model.isFree && (
                      <span className="shrink-0 rounded bg-emerald-500/10 px-1 py-0.5 text-[10px] font-medium text-emerald-700 dark:text-emerald-300">
                        Free
                      </span>
                    )}
                    {selected && <Check className="h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" />}
                  </button>
                </div>
              )
            })}
          </div>
        )}

        {q && matchingMore.length > 0 && (
          <div>
            <p className="px-2 py-0.5 text-[10px] font-medium uppercase tracking-wide text-muted-foreground">
              More from {service.label}
            </p>
            {matchingMore.map(model => {
              const label = shortModelLabel(model.model_id, model.model_name)
              const isBusy = busyModel === model.model_id
              return (
                <div
                  key={model.model_id}
                  className="flex items-center gap-1 rounded-md px-1.5 py-1 text-xs transition-colors hover:bg-accent"
                >
                  <button
                    type="button"
                    disabled={disabled || Boolean(busyModel)}
                    title="Pin to quick list"
                    aria-label={`Pin ${label}`}
                    onClick={event => { event.stopPropagation(); void onTogglePin(model.model_id) }}
                    className="shrink-0 rounded p-0.5 text-muted-foreground/60 hover:bg-muted hover:text-amber-500 disabled:opacity-40"
                  >
                    <Star className="h-3.5 w-3.5" />
                  </button>
                  <button
                    type="button"
                    data-testid={TID.MODEL_OPTION}
                    data-id={model.model_id}
                    disabled={disabled || Boolean(busyModel)}
                    onClick={() => void handleUseCatalog(model.model_id)}
                    className="flex min-w-0 flex-1 items-center gap-1.5 text-left text-foreground disabled:opacity-50"
                  >
                    <span className="min-w-0 flex-1 truncate">{label}</span>
                    {model.is_free && (
                      <span className="shrink-0 rounded bg-emerald-500/10 px-1 py-0.5 text-[10px] font-medium text-emerald-700 dark:text-emerald-300">
                        Free
                      </span>
                    )}
                    {isBusy && <Loader2 className="h-3 w-3 shrink-0 animate-spin text-muted-foreground" aria-hidden="true" />}
                  </button>
                </div>
              )
            })}
          </div>
        )}

        {q && matchingPinned.length === 0 && matchingMore.length === 0 && (
          <p className="px-2 py-3 text-center text-[11px] text-muted-foreground">
            {loading ? `Loading ${service.label} catalog…` : `No models match “${search.trim()}”.`}
          </p>
        )}
      </div>

      <div className="border-t border-border pt-1">
        <button
          type="button"
          onClick={() => onOpenBrowse(search)}
          className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs font-medium text-primary hover:bg-accent"
        >
          <Settings2 className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
          <span className="min-w-0 flex-1 truncate">
            Browse all {service.label} models{catalog.length > 0 ? ` (${catalog.length})` : ''}…
          </span>
        </button>
      </div>
    </div>
  )
}

export interface ComposerByokModalProps {
  account: ProviderConnection
  service: ByokService
  currentModel: string
  workspacePath?: string
  connection?: string
  initialSearch?: string
  onSavePicks: (picks: string[]) => Promise<void>
  onUseModel: (modelId: string) => Promise<void>
  onClose: () => void
}

/**
 * Direct Browse & Switch modal opened from the composer's Model menu.
 * Lets the user browse, filter, Try it, pin favorites, or switch the chat in 1 click
 * without detouring through Settings › AI accounts.
 */
export function ComposerByokModal({
  account,
  service,
  currentModel,
  workspacePath,
  connection,
  initialSearch = '',
  onSavePicks,
  onUseModel,
  onClose,
}: ComposerByokModalProps) {
  const [picks, setPicks] = useState<string[]>(account.allowed_models ?? [])
  const [usingModel, setUsingModel] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    setPicks(account.allowed_models ?? [])
  }, [account.id, account.allowed_models])

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => { if (event.key === 'Escape') onClose() }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onClose])

  const handleChangePicks = (next: string[]) => {
    if (next.length === 0) return
    const previous = picks
    setPicks(next)
    setError(null)
    void onSavePicks(next).catch(saveError => {
      setPicks(previous)
      setError(providerApiErrorText(saveError, 'Could not save pinned models.'))
    })
  }

  const handleUse = async (modelId: string) => {
    setUsingModel(modelId)
    setError(null)
    try {
      await onUseModel(modelId)
      onClose()
    } catch (useError) {
      setError(providerApiErrorText(useError, 'Could not switch to this model.'))
    } finally {
      setUsingModel(null)
    }
  }

  return (
    <ModalPortal>
      <div
        className="fixed inset-0 z-[1000] flex items-center justify-center bg-background/80 p-3 backdrop-blur-[1px]"
        onMouseDown={event => { if (event.target === event.currentTarget) onClose() }}
      >
        <div
          role="dialog"
          aria-modal="true"
          aria-label={`Browse ${service.label} models`}
          className="flex max-h-[85vh] w-full max-w-2xl flex-col overflow-hidden rounded-xl border border-border bg-card text-foreground shadow-2xl"
        >
          <div className="flex items-start justify-between gap-3 border-b border-border px-4 py-3">
            <div className="min-w-0">
              <h2 className="truncate text-sm font-semibold">{service.label} models</h2>
              <p className="mt-0.5 text-xs text-muted-foreground">
                {account.display_name} · pick any model for this chat or star favorites for your quick list.
              </p>
            </div>
            <button
              type="button"
              aria-label="Close"
              onClick={onClose}
              className="rounded-lg p-1 text-muted-foreground hover:bg-muted hover:text-foreground"
            >
              <X className="h-4 w-4" />
            </button>
          </div>
          <div className="flex-1 overflow-y-auto p-4">
            {error && (
              <p role="alert" className="mb-3 rounded-lg border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive">
                {error}
              </p>
            )}
            <Suspense fallback={<p className="py-4 text-xs text-muted-foreground">Loading {service.label} catalog…</p>}>
              <ByokModelBrowser
                request={{ connection_id: account.id, workspace_path: workspacePath }}
                service={account.underlying_provider}
                connection={connection}
                value={picks}
                onChange={handleChangePicks}
                manualIds={account.underlying_provider === 'openai-compatible'}
                initialSearch={initialSearch}
                currentModel={currentModel}
                onUse={handleUse}
                usingModel={usingModel}
              />
            </Suspense>
          </div>
          <div className="flex items-center justify-between gap-2 border-t border-border bg-muted/30 px-4 py-2 text-[11px] text-muted-foreground">
            <span>{picks.length} pinned in your quick list</span>
            <span>Changes save automatically</span>
          </div>
        </div>
      </div>
    </ModalPortal>
  )
}
