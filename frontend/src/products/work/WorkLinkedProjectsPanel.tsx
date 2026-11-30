import { useCallback, useEffect, useMemo, useState } from 'react'
import { Check, Link2, Loader2, Plus, Search, Trash2 } from 'lucide-react'
import api from '../../services/api'
import { SettingsCard } from '../../components/ui/SettingsCard'
import { Button } from '../../components/ui/Button'
import { Input } from '../../components/ui/Input'
import { StatusBanner } from '../../components/workflow/bots/StatusBanner'
import { EntityIdentityIcon } from '../../components/ui/EntityIdentityIcon'
import { AgentWorksIcon, agentWorksFirst } from '../../components/ui/AgentWorksIdentity'
import { normalizeWorkspacePath } from '../../utils/workspacePathUtils'

export interface CrewLinkedProjectItem {
  id: string
  name: string
  workspace_path: string
  owner: string
  access: string
  shared?: boolean
  icon?: string
  agent_works?: boolean
}

export interface CrewLinkedProjectsResponse {
  project_id: string
  workspace_path: string
  can_edit: boolean
  linked_projects: CrewLinkedProjectItem[]
  available_projects: CrewLinkedProjectItem[]
}

export const LINKED_PROJECTS_CHANGED_EVENT = 'agentworks:linked-projects-changed'

type LinkedSummary = { canEdit: boolean; linkedPaths: Set<string> }
const linkedSummaryCache = new Map<string, LinkedSummary>()

export function notifyLinkedProjectsChanged(projectId: string, data?: CrewLinkedProjectsResponse) {
  if (data) {
    linkedSummaryCache.set(projectId, { canEdit: data.can_edit !== false, linkedPaths: linkedPathsFromResponse(data) })
  } else {
    linkedSummaryCache.delete(projectId)
  }
  window.dispatchEvent(new CustomEvent(LINKED_PROJECTS_CHANGED_EVENT, { detail: { projectId, data } }))
}

function linkedPathsFromResponse(resp: CrewLinkedProjectsResponse): Set<string> {
  return new Set((resp.linked_projects || []).map(item => normalizeWorkspacePath(item.workspace_path)))
}

export function ComposerProjectLinkButton({ projectId, targetWorkspacePath, targetLabel, onLinked }: {
  projectId: string
  targetWorkspacePath: string
  targetLabel: string
  onLinked?: (label: string) => void
}) {
  const targetNormalized = normalizeWorkspacePath(targetWorkspacePath)
  const [summary, setSummary] = useState<LinkedSummary | null>(() => linkedSummaryCache.get(projectId) ?? null)
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    let cancelled = false
    const load = async () => {
      try {
        const { data } = await api.get<CrewLinkedProjectsResponse>(
          `/api/crews/${encodeURIComponent(projectId)}/linked-projects`,
          { skipSessionContext: true },
        )
        if (cancelled) return
        const next: LinkedSummary = { canEdit: data.can_edit !== false, linkedPaths: linkedPathsFromResponse(data) }
        linkedSummaryCache.set(projectId, next)
        setSummary(next)
      } catch {
        // Quiet fallback: hide shortcut if linked-projects cannot be checked.
      }
    }
    if (!linkedSummaryCache.has(projectId)) void load()
    else setSummary(linkedSummaryCache.get(projectId) ?? null)
    const onChanged = (event: Event) => {
      const detail = (event as CustomEvent<{ projectId?: string; data?: CrewLinkedProjectsResponse }>).detail
      if (detail?.projectId && detail.projectId !== projectId) return
      if (detail?.data) {
        const next: LinkedSummary = { canEdit: detail.data.can_edit !== false, linkedPaths: linkedPathsFromResponse(detail.data) }
        linkedSummaryCache.set(projectId, next)
        setSummary(next)
        return
      }
      void load()
    }
    window.addEventListener(LINKED_PROJECTS_CHANGED_EVENT, onChanged)
    return () => {
      cancelled = true
      window.removeEventListener(LINKED_PROJECTS_CHANGED_EVENT, onChanged)
    }
  }, [projectId])

  if (!summary?.canEdit) return null
  const isLinked = summary.linkedPaths.has(targetNormalized)
  if (isLinked) {
    return (
      <span
        className="inline-flex items-center gap-0.5 rounded px-1 text-[11px] text-primary"
        title="Saved link: agents here can reach this project's agents without # next time"
      >
        <Check aria-hidden="true" className="h-2.5 w-2.5" />
        Linked
      </span>
    )
  }

  const save = async () => {
    if (saving) return
    setSaving(true)
    try {
      const { data } = await api.post<CrewLinkedProjectsResponse>(
        `/api/crews/${encodeURIComponent(projectId)}/linked-projects`,
        { workspace_path: targetWorkspacePath },
        { skipSessionContext: true },
      )
      notifyLinkedProjectsChanged(projectId, data)
      onLinked?.(targetLabel)
    } catch {
      // Quiet failure; user can manage from Linked projects panel.
    } finally {
      setSaving(false)
    }
  }

  return (
    <button
      type="button"
      disabled={saving}
      onClick={() => void save()}
      className="inline-flex items-center gap-0.5 rounded px-1 py-0.5 text-[11px] text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-50"
      title="Save link so agents here can reach this project's agents without # next time"
    >
      {saving ? <Loader2 className="h-2.5 w-2.5 animate-spin" /> : <Link2 aria-hidden="true" className="h-2.5 w-2.5" />}
      Link
    </button>
  )
}

function errorMessage(cause: unknown, fallback: string): string {
  const err = cause as { response?: { data?: { message?: string; error?: string } }; message?: string }
  return err?.response?.data?.message || err?.response?.data?.error || err?.message || fallback
}

export function WorkLinkedProjectsPanel({ projectId, canEdit = false }: {
  projectId: string
  canEdit?: boolean
}) {
  const [data, setData] = useState<CrewLinkedProjectsResponse | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [busyPath, setBusyPath] = useState<string | null>(null)
  const [query, setQuery] = useState('')

  const load = useCallback(async () => {
    if (!projectId) return
    setLoading(true)
    setError(null)
    try {
      const { data: resp } = await api.get<CrewLinkedProjectsResponse>(
        `/api/crews/${encodeURIComponent(projectId)}/linked-projects`,
        { skipSessionContext: true },
      )
      setData(resp)
    } catch (cause) {
      setError(errorMessage(cause, 'Could not load linked projects.'))
    } finally {
      setLoading(false)
    }
  }, [projectId])

  useEffect(() => {
    void load()
  }, [load])

  useEffect(() => {
    const onChanged = (event: Event) => {
      const detail = (event as CustomEvent<{ projectId?: string; data?: CrewLinkedProjectsResponse }>).detail
      if (detail?.projectId && detail.projectId !== projectId) return
      if (detail?.data) {
        setData(detail.data)
        return
      }
      void load()
    }
    window.addEventListener(LINKED_PROJECTS_CHANGED_EVENT, onChanged)
    return () => window.removeEventListener(LINKED_PROJECTS_CHANGED_EVENT, onChanged)
  }, [projectId, load])

  const effectiveCanEdit = canEdit && data?.can_edit !== false
  const linked = useMemo(
    () => agentWorksFirst(data?.linked_projects || [], item => Boolean(item.agent_works)),
    [data?.linked_projects],
  )
  const available = useMemo(() => {
    const sorted = agentWorksFirst(data?.available_projects || [], item => Boolean(item.agent_works))
    const q = query.trim().toLowerCase()
    if (!q) return sorted
    return sorted.filter(item =>
      item.name.toLowerCase().includes(q) ||
      item.workspace_path.toLowerCase().includes(q) ||
      item.owner.toLowerCase().includes(q),
    )
  }, [data?.available_projects, query])

  const linkProject = async (item: CrewLinkedProjectItem) => {
    if (!effectiveCanEdit || busyPath) return
    setBusyPath(item.workspace_path)
    setError(null)
    try {
      const { data: resp } = await api.post<CrewLinkedProjectsResponse>(
        `/api/crews/${encodeURIComponent(projectId)}/linked-projects`,
        { workspace_path: item.workspace_path },
        { skipSessionContext: true },
      )
      setData(resp)
      notifyLinkedProjectsChanged(projectId, resp)
    } catch (cause) {
      setError(errorMessage(cause, `Could not link ${item.name}.`))
    } finally {
      setBusyPath(null)
    }
  }

  const unlinkProject = async (item: CrewLinkedProjectItem) => {
    if (!effectiveCanEdit || busyPath) return
    setBusyPath(item.workspace_path)
    setError(null)
    try {
      const { data: resp } = await api.delete<CrewLinkedProjectsResponse>(
        `/api/crews/${encodeURIComponent(projectId)}/linked-projects`,
        { params: { workspace_path: item.workspace_path }, skipSessionContext: true },
      )
      setData(resp)
      notifyLinkedProjectsChanged(projectId, resp)
    } catch (cause) {
      setError(errorMessage(cause, `Could not remove ${item.name}.`))
    } finally {
      setBusyPath(null)
    }
  }

  return (
    <div className="space-y-4">
      {error && <StatusBanner tone="error">{error}</StatusBanner>}

      <SettingsCard
        icon={<Link2 aria-hidden="true" className="h-4 w-4 text-primary" />}
        title="Linked projects"
        count={loading ? undefined : `${linked.length} linked`}
        description="Agents in this project can discover, message, and call functions in linked projects on every turn without typing #. Links are one-way; project files and databases stay separate."
      >
        {loading ? (
          <div className="flex items-center gap-2 py-2 text-sm text-muted-foreground">
            <Loader2 className="h-4 w-4 animate-spin" />
            <span>Loading linked projects…</span>
          </div>
        ) : linked.length === 0 ? (
          <p className="py-1 text-sm text-muted-foreground">
            No linked projects yet. Link one below, or click Link on any #project tag in chat.
          </p>
        ) : (
          <div className="divide-y divide-border">
            {linked.map(item => (
              <div key={item.workspace_path} className="flex items-center gap-2.5 py-2">
                {item.agent_works ? <AgentWorksIcon /> : <EntityIdentityIcon icon={item.icon} label={item.name} />}
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-2">
                    <span className="truncate text-sm font-medium text-foreground">{item.name}</span>
                    {item.shared && <span className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">Shared</span>}
                  </div>
                  <p className="truncate text-xs text-muted-foreground">
                    Agents here can reach {item.name}&apos;s agents
                  </p>
                </div>
                {effectiveCanEdit && (
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    disabled={busyPath !== null}
                    onClick={() => void unlinkProject(item)}
                    aria-label={`Remove ${item.name}`}
                  >
                    {busyPath === item.workspace_path
                      ? <Loader2 className="h-3.5 w-3.5 animate-spin" />
                      : <><Trash2 className="mr-1 h-3.5 w-3.5" />Remove</>}
                  </Button>
                )}
              </div>
            ))}
          </div>
        )}
      </SettingsCard>

      {effectiveCanEdit && !loading && (
        <SettingsCard
          icon={<Plus aria-hidden="true" className="h-4 w-4 text-primary" />}
          title="Add a project"
          description="Choose a project on this workspace to link."
        >
          {(data?.available_projects?.length ?? 0) === 0 ? (
            <p className="py-1 text-sm text-muted-foreground">
              All accessible projects are already linked.
            </p>
          ) : (
            <div className="space-y-2.5">
              {(data?.available_projects?.length ?? 0) > 4 && (
                <div className="relative">
                  <Search aria-hidden="true" className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
                  <Input
                    value={query}
                    onChange={event => setQuery(event.target.value)}
                    placeholder="Search projects…"
                    className="pl-8"
                  />
                </div>
              )}
              {available.length === 0 ? (
                <p className="py-1 text-sm text-muted-foreground">No matching projects.</p>
              ) : (
                <div className="divide-y divide-border">
                  {available.map(item => (
                    <div key={item.workspace_path} className="flex items-center gap-2.5 py-2">
                      {item.agent_works ? <AgentWorksIcon /> : <EntityIdentityIcon icon={item.icon} label={item.name} />}
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-2">
                          <span className="truncate text-sm font-medium text-foreground">{item.name}</span>
                          {item.shared && <span className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">Shared</span>}
                        </div>
                        {item.shared && item.owner && (
                          <p className="truncate text-xs text-muted-foreground">Owner: {item.owner}</p>
                        )}
                      </div>
                      <Button
                        type="button"
                        variant="outline"
                        size="sm"
                        disabled={busyPath !== null}
                        onClick={() => void linkProject(item)}
                      >
                        {busyPath === item.workspace_path
                          ? <Loader2 className="h-3.5 w-3.5 animate-spin" />
                          : 'Link'}
                      </Button>
                    </div>
                  ))}
                </div>
              )}
            </div>
          )}
        </SettingsCard>
      )}
    </div>
  )
}
