import { useCallback, useEffect, useMemo, useState } from 'react'
import { AlertTriangle, CheckCircle2, Loader2, RefreshCw } from 'lucide-react'
import api from '../../services/api'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'

export type MachineChatItem = {
  id: string
  native_id?: string
  provider: string
  account: string
  title: string
  updated_at: string
}

export type MachineChatFolder = {
  path: string
  name: string
  existing_project: boolean
  project_id?: string
  repo?: string
  already_imported: number
  chats: MachineChatItem[]
}

export type MachineChatsScan = {
  window_days: number
  total_chats: number
  already_imported: number
  truncated?: boolean
  folders: MachineChatFolder[]
}

export type MachineChatsImportError = {
  folder: string
  chat_id?: string
  title?: string
  reason: string
}

export type MachineChatsImportResult = {
  created_projects: number
  imported_chats: number
  skipped_duplicates: number
  project_ids: string[]
  errors: MachineChatsImportError[]
}

const PATH = '/api/agent-profiles/work/machine-chats'

function providerLabel(provider: string): string {
  if (provider === 'claude-code') return 'Claude Code'
  if (provider === 'codex-cli') return 'Codex'
  if (provider === 'cursor-cli') return 'Cursor'
  return provider
}

function relativeAge(iso: string): string {
  const ts = Date.parse(iso)
  if (!Number.isFinite(ts)) return ''
  const diffMin = Math.max(0, Math.floor((Date.now() - ts) / 60000))
  if (diffMin < 2) return 'Just now'
  if (diffMin < 60) return `${diffMin}m ago`
  const diffHr = Math.floor(diffMin / 60)
  if (diffHr < 24) return `${diffHr}h ago`
  return `${Math.floor(diffHr / 24)}d ago`
}

function isOfflineCause(cause: unknown): boolean {
  const err = cause as { response?: { status?: number }; code?: string } | undefined
  const status = err?.response?.status
  if (status === 502 || status === 503 || status === 504) return true
  if (!status && err?.code !== 'ERR_CANCELED') return true
  return false
}

function causeMessage(cause: unknown, fallback: string): string {
  const data = (cause as { response?: { data?: { error?: { message?: string } | string } } })?.response?.data
  if (typeof data?.error === 'string' && data.error) return data.error
  if (typeof data?.error === 'object' && data.error?.message) return data.error.message
  return fallback
}

export type MachineChatsScanState = {
  scan: MachineChatsScan | null
  loading: boolean
  offline: boolean
  error: string | null
  reload: () => void
}

/** Scans a connected SSH machine (or this Mac) for recent unimported CLI chats grouped by folder (#8767). */
export function useMachineChatsScan(connectionId: string | undefined, enabled = true): MachineChatsScanState {
  const [scan, setScan] = useState<MachineChatsScan | null>(null)
  const [loading, setLoading] = useState(false)
  const [offline, setOffline] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [nonce, setNonce] = useState(0)

  const reload = useCallback(() => setNonce(n => n + 1), [])

  useEffect(() => {
    if (!enabled || !connectionId) return
    const abort = new AbortController()
    setLoading(true)
    setError(null)
    setOffline(false)
    void api.get<MachineChatsScan>(PATH, { connection: connectionId, signal: abort.signal })
      .then(({ data }) => {
        if (abort.signal.aborted) return
        setScan({
          window_days: data?.window_days || 14,
          total_chats: data?.total_chats || 0,
          already_imported: data?.already_imported || 0,
          truncated: Boolean(data?.truncated),
          folders: Array.isArray(data?.folders) ? data.folders : [],
        })
      })
      .catch(cause => {
        if (abort.signal.aborted) return
        if (isOfflineCause(cause)) {
          setOffline(true)
        } else {
          setError(causeMessage(cause, 'Could not check chats on this machine.'))
        }
      })
      .finally(() => {
        if (!abort.signal.aborted) setLoading(false)
      })
    return () => abort.abort()
  }, [connectionId, enabled, nonce])

  return { scan, loading, offline, error, reload }
}

/**
 * 1-click machine chat import panel (#8767, approved Artifact `machine-claude-chats` rev `d44770d5`).
 * Used inside Settings -> Connected servers SSH machine cards and the ConnectSSHModal post-connect finish step.
 */
export function MachineChatsImportPanel({
  connectionId,
  machineName,
  online = true,
  mode = 'servers',
  scanState,
  onReconnect,
  onImported,
  onSkip,
}: {
  connectionId: string
  machineName: string
  online?: boolean
  mode?: 'servers' | 'postconnect'
  scanState?: MachineChatsScanState
  onReconnect?: () => void
  onImported?: (result: MachineChatsImportResult) => void
  onSkip?: () => void
}) {
  const internalScan = useMachineChatsScan(connectionId, !scanState && online)
  const state = scanState ?? internalScan
  const folders = state.scan?.folders ?? []

  const [selectedPaths, setSelectedPaths] = useState<Set<string>>(() => new Set())
  const [importing, setImporting] = useState(false)
  const [result, setResult] = useState<MachineChatsImportResult | null>(null)
  const [importError, setImportError] = useState<string | null>(null)
  const [lastAttemptedCount, setLastAttemptedCount] = useState(0)

  const folderSignature = useMemo(() => folders.map(f => f.path).join('\0'), [folders])
  useEffect(() => {
    setSelectedPaths(new Set(folders.map(f => f.path)))
  }, [folderSignature]) // eslint-disable-line react-hooks/exhaustive-deps

  const toggleFolder = (path: string) => {
    setSelectedPaths(prev => {
      const next = new Set(prev)
      if (next.has(path)) next.delete(path)
      else next.add(path)
      return next
    })
  }

  const runImport = async (retryFolders?: string[]) => {
    const chosen = retryFolders
      ? folders.filter(f => retryFolders.includes(f.path))
      : folders.filter(f => selectedPaths.has(f.path))
    if (chosen.length === 0) return
    const totalAttempted = chosen.reduce((sum, f) => sum + f.chats.length, 0)
    setLastAttemptedCount(totalAttempted)
    setImporting(true)
    setImportError(null)
    try {
      const { data } = await api.post<MachineChatsImportResult>(
        PATH,
        {
          folders: chosen.map(f => ({
            path: f.path,
            ...(f.project_id ? { project_id: f.project_id } : {}),
            chat_ids: f.chats.map(c => c.id),
          })),
          include_new_projects: true,
        },
        { connection: connectionId },
      )
      const normalized: MachineChatsImportResult = {
        created_projects: data?.created_projects || 0,
        imported_chats: data?.imported_chats || 0,
        skipped_duplicates: data?.skipped_duplicates || 0,
        project_ids: Array.isArray(data?.project_ids) ? data.project_ids : [],
        errors: Array.isArray(data?.errors) ? data.errors : [],
      }
      setResult(normalized)
      void useConnectedWorkStore.getState().refresh(true)
      for (const pid of normalized.project_ids) {
        window.dispatchEvent(new CustomEvent('crew-agents-refresh', { detail: { projectId: pid } }))
      }
      onImported?.(normalized)
    } catch (cause) {
      setImportError(causeMessage(cause, `Could not import chats from ${machineName}. Try again.`))
    } finally {
      setImporting(false)
    }
  }

  const handleReconnect = () => {
    if (onReconnect) {
      onReconnect()
    } else {
      void useConnectedWorkStore.getState().refresh(true)
    }
    state.reload()
  }

  if (!online || state.offline) {
    return (
      <div data-testid="machine-chats-offline" className="flex flex-wrap items-start justify-between gap-2 rounded-lg border border-amber-500/35 bg-amber-500/10 px-3 py-2.5 text-xs">
        <div className="flex min-w-0 flex-1 items-start gap-2">
          <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-amber-600 dark:text-amber-400" aria-hidden="true" />
          <div className="min-w-0">
            <p className="font-medium text-foreground">{machineName} is offline</p>
            <p className="mt-0.5 text-muted-foreground">Reconnect it to check for Claude, Codex, or Cursor chats. Your Mac projects stay untouched.</p>
          </div>
        </div>
        <button type="button" onClick={handleReconnect} className="shrink-0 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:opacity-90">
          Reconnect
        </button>
      </div>
    )
  }

  if (state.loading && !state.scan) {
    return (
      <div data-testid="machine-chats-loading" className="space-y-2 rounded-lg border border-border bg-muted/30 p-3">
        <div className="h-3.5 w-1/2 animate-pulse rounded bg-muted" />
        <div className="h-3.5 w-5/6 animate-pulse rounded bg-muted" />
        <div className="h-3.5 w-2/3 animate-pulse rounded bg-muted" />
      </div>
    )
  }

  if (state.error || importError) {
    return (
      <div role="alert" data-testid="machine-chats-error" className="flex flex-wrap items-start justify-between gap-2 rounded-lg border border-destructive/35 bg-destructive/10 px-3 py-2.5 text-xs">
        <div className="flex min-w-0 flex-1 items-start gap-2">
          <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-destructive" aria-hidden="true" />
          <div className="min-w-0">
            <p className="font-medium text-foreground">{importError || state.error}</p>
            <p className="mt-0.5 text-muted-foreground">Existing chats were kept as-is.</p>
          </div>
        </div>
        <button type="button" onClick={() => { setImportError(null); state.reload() }} className="shrink-0 rounded-md border border-border bg-background px-2.5 py-1 text-xs hover:bg-muted">
          Try again
        </button>
      </div>
    )
  }

  if (result && result.errors.length > 0) {
    const failedFolders = Array.from(new Set(result.errors.map(e => e.folder).filter(Boolean)))
    const firstErr = result.errors[0]
    return (
      <div role="alert" data-testid="machine-chats-partial-error" className="flex flex-wrap items-start justify-between gap-2 rounded-lg border border-destructive/35 bg-destructive/10 px-3 py-2.5 text-xs">
        <div className="flex min-w-0 flex-1 items-start gap-2">
          <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-destructive" aria-hidden="true" />
          <div className="min-w-0">
            <p className="font-medium text-foreground">
              Imported {result.imported_chats} of {Math.max(lastAttemptedCount, result.imported_chats + result.errors.length)} chats on {machineName}
            </p>
            <p className="mt-0.5 text-muted-foreground">
              {result.errors.length} {result.errors.length === 1 ? 'item' : 'items'} in <code>{firstErr.folder}</code> could not be imported ({firstErr.reason}). Existing chats were kept as-is.
            </p>
          </div>
        </div>
        <button
          type="button"
          disabled={importing}
          onClick={() => void runImport(failedFolders)}
          className="shrink-0 rounded-md border border-border bg-background px-2.5 py-1 text-xs font-medium hover:bg-muted disabled:opacity-50"
        >
          {importing ? 'Retrying…' : 'Retry failed'}
        </button>
      </div>
    )
  }

  if (result) {
    const syncedTotal = result.imported_chats + result.skipped_duplicates
    return (
      <div data-testid="machine-chats-synced" className="flex flex-wrap items-start justify-between gap-2 rounded-lg border border-emerald-500/35 bg-emerald-500/10 px-3 py-2.5 text-xs">
        <div className="flex min-w-0 flex-1 items-start gap-2">
          <CheckCircle2 className="mt-0.5 h-3.5 w-3.5 shrink-0 text-emerald-600 dark:text-emerald-400" aria-hidden="true" />
          <div className="min-w-0">
            <p className="font-medium text-foreground">
              Synced {result.imported_chats > 0 ? result.imported_chats : syncedTotal} {(result.imported_chats || syncedTotal) === 1 ? 'chat' : 'chats'} from {machineName}
            </p>
            <p className="mt-0.5 text-muted-foreground">
              {result.created_projects > 0 ? `Created ${result.created_projects} machine ${result.created_projects === 1 ? 'project' : 'projects'} and added chats to matching existing projects. ` : ''}
              {result.skipped_duplicates > 0 ? `${result.skipped_duplicates} already in AgentWorks. ` : ''}
              Running import again skips chats already in AgentWorks.
            </p>
          </div>
        </div>
        <button
          type="button"
          onClick={() => { setResult(null); state.reload() }}
          className="shrink-0 rounded-md border border-border bg-background px-2.5 py-1 text-xs hover:bg-muted"
        >
          Check again
        </button>
      </div>
    )
  }

  if (folders.length === 0) {
    return (
      <div data-testid="machine-chats-empty" className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-muted/30 px-3 py-2.5 text-xs">
        <div className="min-w-0">
          <p className="font-medium text-foreground">No unimported chats found on {machineName}</p>
          <p className="mt-0.5 text-muted-foreground">
            Checked active and last {state.scan?.window_days || 14} days of Claude Code, Codex, and Cursor chats.
          </p>
        </div>
        <button
          type="button"
          disabled={state.loading}
          onClick={state.reload}
          className="inline-flex shrink-0 items-center gap-1 rounded-md border border-border bg-background px-2.5 py-1 text-xs hover:bg-muted disabled:opacity-50"
        >
          <RefreshCw className={`h-3 w-3 ${state.loading ? 'animate-spin' : ''}`} aria-hidden="true" />
          Refresh
        </button>
      </div>
    )
  }

  const existingFolders = folders.filter(f => f.existing_project)
  const newFolders = folders.filter(f => !f.existing_project)
  const chosen = folders.filter(f => selectedPaths.has(f.path))
  const selectedChats = chosen.reduce((sum, f) => sum + f.chats.length, 0)
  const newProjCount = chosen.filter(f => !f.existing_project).length

  const renderGroup = (title: string, hint: string, items: MachineChatFolder[]) => {
    if (items.length === 0) return null
    return (
      <div className="space-y-1.5">
        <p className="text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">
          {title} <span className="font-normal normal-case tracking-normal">· {hint}</span>
        </p>
        {items.map(folder => {
          const checked = selectedPaths.has(folder.path)
          return (
            <label
              key={folder.path}
              className="flex cursor-pointer items-start gap-2.5 rounded-lg border border-border bg-background px-3 py-2 text-xs hover:bg-muted/40"
            >
              <input
                type="checkbox"
                checked={checked}
                disabled={importing}
                onChange={() => toggleFolder(folder.path)}
                className="mt-0.5 h-3.5 w-3.5 shrink-0 accent-primary"
              />
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center justify-between gap-1.5">
                  <span className="truncate font-medium text-foreground">{folder.name}</span>
                  <span
                    className={`shrink-0 rounded-full px-2 py-0.5 text-[10px] font-medium ${
                      folder.existing_project
                        ? 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300'
                        : 'bg-muted text-muted-foreground'
                    }`}
                  >
                    {folder.existing_project ? 'Existing project' : `New project on ${machineName}`}
                  </span>
                </div>
                <p className="mt-0.5 truncate text-[11px] text-muted-foreground">{folder.path}</p>
                <div className="mt-1.5 flex flex-wrap gap-1">
                  {folder.chats.map(chat => {
                    const age = relativeAge(chat.updated_at)
                    return (
                      <span
                        key={chat.id}
                        title={`${chat.title} (${providerLabel(chat.provider)})`}
                        className="inline-flex max-w-[240px] items-center gap-1 rounded bg-muted px-1.5 py-0.5 text-[11px] text-foreground"
                      >
                        <span className="truncate">{chat.title}</span>
                        {age && <span className="shrink-0 text-[10px] text-muted-foreground">{age}</span>}
                      </span>
                    )
                  })}
                </div>
              </div>
            </label>
          )
        })}
      </div>
    )
  }

  return (
    <div data-testid="machine-chats-import-panel" className="space-y-3">
      {renderGroup('Matching existing projects', 'Adds chats right into these projects', existingFolders)}
      {renderGroup(`New folders on ${machineName}`, `Active + last ${state.scan?.window_days || 14} days · creates a private project per folder`, newFolders)}
      <div className="flex flex-wrap items-center justify-between gap-2 pt-1 text-xs">
        <span className="text-muted-foreground">
          {selectedChats} {selectedChats === 1 ? 'chat' : 'chats'}
          {newProjCount > 0 ? ` · creates ${newProjCount} ${newProjCount === 1 ? 'project' : 'projects'}` : ''}
        </span>
        <div className="flex items-center gap-2">
          {mode === 'postconnect' && onSkip && (
            <button type="button" disabled={importing} onClick={onSkip} className="rounded-md border border-border bg-background px-2.5 py-1 text-xs hover:bg-muted disabled:opacity-50">
              Skip for now
            </button>
          )}
          <button
            type="button"
            disabled={selectedChats === 0 || importing}
            onClick={() => void runImport()}
            className="inline-flex items-center gap-1.5 rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
          >
            {importing && <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />}
            {importing ? 'Importing…' : `Import ${selectedChats} ${selectedChats === 1 ? 'chat' : 'chats'}`}
          </button>
        </div>
      </div>
    </div>
  )
}
