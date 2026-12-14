import { useCallback, useEffect, useMemo, useState } from 'react'
import { Link2, Plus, Unlink } from 'lucide-react'
import api from '../../services/api'
import { clearCrewReferenceCache } from '../../components/CrewReferencePicker'

interface LinkedProjectRow {
  id: string
  name: string
  workspace_path: string
  machine_name?: string
  device_id?: string
  agent_count?: number
}

interface LinkedProjectsApiResponse {
  can_edit: boolean
  linked_projects: LinkedProjectRow[]
  available_projects: LinkedProjectRow[]
}

export function TeamLinkedProjectsSection({
  projectId,
  connection,
}: {
  projectId: string
  connection?: string
}) {
  const [data, setData] = useState<LinkedProjectsApiResponse | null>(null)
  const [loading, setLoading] = useState(false)
  const [pickerOpen, setPickerOpen] = useState(false)
  const [search, setSearch] = useState('')
  const [busyPath, setBusyPath] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)

  const connOpt = useMemo(
    () => (connection ? { workspaceConnectionId: connection } : {}),
    [connection],
  )

  const load = useCallback(async () => {
    const trimmed = projectId.trim()
    if (!trimmed) return
    setLoading(true)
    setError(null)
    try {
      const res = await api.get<LinkedProjectsApiResponse>(
        `/api/crews/${encodeURIComponent(trimmed)}/linked-projects`,
        { skipSessionContext: true, ...connOpt },
      )
      setData(res.data || { can_edit: false, linked_projects: [], available_projects: [] })
    } catch {
      setError('Could not load linked projects.')
    } finally {
      setLoading(false)
    }
  }, [projectId, connOpt])

  useEffect(() => {
    void load()
  }, [load])

  useEffect(() => {
    const trimmed = projectId.trim()
    if (!trimmed) return
    const handler = (event: Event) => {
      const detail = (event as CustomEvent<{ projectId?: string }>).detail
      if (detail?.projectId && detail.projectId !== trimmed) return
      setPickerOpen(true)
      window.setTimeout(() => {
        document.getElementById(`team-linked-projects-${trimmed}`)?.scrollIntoView({ block: 'center', behavior: 'smooth' })
      }, 50)
    }
    window.addEventListener('agentworks:open-team-linked-projects', handler)
    return () => window.removeEventListener('agentworks:open-team-linked-projects', handler)
  }, [projectId])

  const handleLink = async (item: LinkedProjectRow) => {
    const trimmed = projectId.trim()
    if (!trimmed || busyPath) return
    setBusyPath(item.workspace_path)
    setError(null)
    try {
      const res = await api.post<LinkedProjectsApiResponse>(
        `/api/crews/${encodeURIComponent(trimmed)}/linked-projects`,
        { workspace_path: item.workspace_path },
        { skipSessionContext: true, ...connOpt },
      )
      setData(res.data || null)
      setPickerOpen(false)
      setSearch('')
      clearCrewReferenceCache()
    } catch {
      setError(`Could not link ${item.name}.`)
    } finally {
      setBusyPath(null)
    }
  }

  const handleUnlink = async (item: LinkedProjectRow) => {
    const trimmed = projectId.trim()
    if (!trimmed || busyPath) return
    setBusyPath(item.workspace_path)
    setError(null)
    try {
      const res = await api.delete<LinkedProjectsApiResponse>(
        `/api/crews/${encodeURIComponent(trimmed)}/linked-projects`,
        {
          skipSessionContext: true,
          params: { workspace_path: item.workspace_path },
          ...connOpt,
        },
      )
      setData(res.data || null)
      clearCrewReferenceCache()
    } catch {
      setError(`Could not unlink ${item.name}.`)
    } finally {
      setBusyPath(null)
    }
  }

  const linked = data?.linked_projects || []
  const available = data?.available_projects || []
  const canEdit = Boolean(data?.can_edit)

  const filteredAvailable = useMemo(() => {
    const q = search.trim().toLowerCase()
    if (!q) return available
    return available.filter(item =>
      [item.name, item.machine_name, item.id].filter(Boolean).join(' ').toLowerCase().includes(q),
    )
  }, [available, search])

  if (!data && loading) return null
  if (!canEdit && linked.length === 0) return null

  return (
    <section id={`team-linked-projects-${projectId.trim()}`} aria-label="Linked projects" className="space-y-1.5 border-t border-border/60 pt-2">
      <div className="flex items-center justify-between gap-2 px-1">
        <span className="inline-flex items-center gap-1.5 text-[11px] font-medium text-muted-foreground">
          <Link2 aria-hidden="true" className="h-3 w-3" />
          <span>Linked projects{linked.length > 0 ? ` (${linked.length})` : ''}</span>
        </span>
        {canEdit && (
          <button
            type="button"
            onClick={() => setPickerOpen(v => !v)}
            className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] font-medium text-primary hover:bg-primary/10"
          >
            <Plus aria-hidden="true" className="h-3 w-3" />
            <span>Link project</span>
          </button>
        )}
      </div>

      {error && (
        <p role="alert" className="px-1 text-[11px] text-destructive">
          {error}
        </p>
      )}

      {linked.length > 0 && (
        <div className="space-y-1">
          {linked.map(item => (
            <div
              key={item.workspace_path}
              className="flex items-center justify-between gap-2 rounded-md border border-border/60 px-2 py-1 text-xs"
            >
              <div className="min-w-0 flex-1">
                <div className="truncate font-medium text-foreground">
                  {item.name}
                  {item.machine_name ? (
                    <span className="ml-1.5 text-[10px] font-normal text-muted-foreground">
                      {item.machine_name}
                    </span>
                  ) : null}
                </div>
                <div className="truncate text-[10px] text-muted-foreground">
                  Agents appear in # (agents only)
                </div>
              </div>
              {canEdit && (
                <button
                  type="button"
                  disabled={busyPath !== null}
                  onClick={() => void handleUnlink(item)}
                  aria-label={`Unlink ${item.name}`}
                  className="inline-flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[10.5px] text-muted-foreground hover:bg-muted hover:text-destructive disabled:opacity-50"
                >
                  <Unlink aria-hidden="true" className="h-3 w-3" />
                  <span>Unlink</span>
                </button>
              )}
            </div>
          ))}
        </div>
      )}

      {canEdit && pickerOpen && (
        <div className="space-y-1.5 rounded-lg border border-primary/30 bg-muted/40 p-2">
          <input
            type="search"
            aria-label="Search projects to link"
            placeholder="Search projects to link…"
            value={search}
            onChange={e => setSearch(e.target.value)}
            className="w-full rounded border border-border bg-background px-2 py-1 text-xs"
          />
          {filteredAvailable.length === 0 ? (
            <p className="px-1 py-1 text-[11px] text-muted-foreground">
              No eligible projects to link.
            </p>
          ) : (
            <div className="max-h-40 space-y-1 overflow-y-auto">
              {filteredAvailable.map(item => (
                <div
                  key={item.workspace_path}
                  className="flex items-center justify-between gap-2 rounded border border-border/60 bg-background px-2 py-1 text-xs"
                >
                  <div className="min-w-0 flex-1">
                    <div className="truncate font-medium text-foreground">{item.name}</div>
                    {item.machine_name && (
                      <div className="truncate text-[10px] text-muted-foreground">
                        {item.machine_name}
                      </div>
                    )}
                  </div>
                  <button
                    type="button"
                    disabled={busyPath !== null}
                    onClick={() => void handleLink(item)}
                    className="shrink-0 rounded bg-primary px-2 py-0.5 text-[11px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                  >
                    Link
                  </button>
                </div>
              ))}
            </div>
          )}
        </div>
      )}
    </section>
  )
}
