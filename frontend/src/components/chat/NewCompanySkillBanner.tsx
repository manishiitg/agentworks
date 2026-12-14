import { hasPluginDraft, rememberPluginDraft } from '../../utils/pluginDraftNotice'
import { useEffect, useRef, useState } from 'react'
import { AlertTriangle, RefreshCw, Plug, X } from 'lucide-react'
import {
  companySkillsApi,
  formatCompanySkillVersion,
  type CompanySkillSummary, type PluginNotice,
} from '../../api/companySkills'
import { skillsApi } from '../../api/skills'
import { teamUpdateMatchesProject } from '../../products/work/teamApi'

type CompanySkillSourceMarker = {
  slug?: string
  folder?: string
  version?: string
  /** A copy of the person's own skill, not a Company skill. */
  mine?: string
}

type InstalledSkillNotice =
  | {
      kind: 'update'
      slug: string
      folderName: string
      name: string
      remote: CompanySkillSummary
      edited: boolean
    }
  | {
      kind: 'removed'
      slug: string
      folderName: string
      name: string
    }

const ignoredUpdatesKey = (workspacePath: string) =>
  `agentworks:ignored-company-skill-updates:${workspacePath}`

function readIgnoredUpdates(workspacePath: string): Record<string, string> {
  try {
    const raw = window.localStorage.getItem(ignoredUpdatesKey(workspacePath))
    const parsed = raw ? JSON.parse(raw) : {}
    return parsed && typeof parsed === 'object' && !Array.isArray(parsed)
      ? (parsed as Record<string, string>)
      : {}
  } catch {
    return {}
  }
}

function writeIgnoredUpdates(workspacePath: string, map: Record<string, string>) {
  try {
    window.localStorage.setItem(ignoredUpdatesKey(workspacePath), JSON.stringify(map))
  } catch {
    // Ignore storage quota / private mode failures.
  }
}

function parseSourceMarker(raw?: string): CompanySkillSourceMarker | null {
  if (!raw) return null
  try {
    const parsed = JSON.parse(raw) as CompanySkillSourceMarker
    return parsed && typeof parsed === 'object' && !parsed.mine ? parsed : null
  } catch {
    return null
  }
}

function resolveMarkerSlug(marker: CompanySkillSourceMarker, folderName: string): string {
  const explicit = (marker.slug ?? '').trim()
  if (explicit) return explicit
  const folder = (marker.folder ?? '').trim()
  if (folder) {
    const parts = folder.split('/').filter(Boolean)
    if (parts.length > 0) return parts[parts.length - 1]
  }
  return folderName
}

/**
 * Inline composer banner (#6644, #6697): scoped strictly to Company Skills
 * already installed in the open project. Prompts only when an installed skill
 * has a newer version available or was removed/revoked from Company Skills.
 */
export function NewCompanySkillBanner({
  workspacePath,
  project, draftRequest,
  onChanged,
}: {
  workspacePath: string
  project?: string
  draftRequest?: RequestDraft
  onChanged?: (message: string) => void
}) {
  const [notices, setNotices] = useState<InstalledSkillNotice[]>([])
  const [busyKey, setBusyKey] = useState<string | null>(null)
  const [error, setError] = useState('')

  useEffect(() => {
    if (!workspacePath) {
      setNotices([])
      return
    }
    let cancelled = false
    void skillsApi.listSkills(workspacePath)
      .then(async (installedResp) => {
        if (cancelled) return
        const tracked = (installedResp.skills || []).filter(sk => Boolean(parseSourceMarker(sk.brain_source)))
        if (tracked.length === 0) {
          setNotices([])
          return
        }
        const companyResp = await companySkillsApi.list(undefined, workspacePath)
        if (cancelled) return
        if (companyResp.available === false) {
          setNotices([])
          return
        }
        const bySlug = new Map<string, CompanySkillSummary>()
        for (const item of companyResp.skills || []) {
          bySlug.set(item.slug, item)
        }
        const ignoredUpdates = readIgnoredUpdates(workspacePath)
        const next: InstalledSkillNotice[] = []

        for (const sk of tracked) {
          const marker = parseSourceMarker(sk.brain_source)
          if (!marker) continue
          const slug = resolveMarkerSlug(marker, sk.folder_name)
          const remote = bySlug.get(slug)
          if (!remote) {
            next.push({
              kind: 'removed',
              slug,
              folderName: sk.folder_name,
              name: sk.frontmatter?.name || slug,
            })
            continue
          }
          if (remote.version && marker.version && remote.version !== marker.version) {
            if (ignoredUpdates[slug] === remote.version) continue
            next.push({
              kind: 'update',
              slug,
              folderName: sk.folder_name,
              name: remote.name || sk.frontmatter?.name || slug,
              remote,
              edited: Boolean(sk.brain_edited),
            })
          }
        }
        setNotices(next)
      })
      .catch(() => {
        if (!cancelled) setNotices([])
      })
    return () => {
      cancelled = true
    }
  }, [workspacePath])

  const current = notices[0]
  if (!current) return project && draftRequest
    ? <SharedPluginNotice workspace={workspacePath} project={project} draft={draftRequest} />
    : null

  const extraCount = notices.length - 1
  const currentKey = `${current.kind}:${current.folderName}`
  const busy = busyKey === currentKey

  const dropCurrent = () => {
    setError('')
    setNotices(prev => prev.filter(n => `${n.kind}:${n.folderName}` !== currentKey))
  }

  const ignoreUpdate = () => {
    if (current.kind !== 'update') return
    const ignored = readIgnoredUpdates(workspacePath)
    ignored[current.slug] = current.remote.version
    writeIgnoredUpdates(workspacePath, ignored)
    dropCurrent()
  }

  const applyUpdate = () => {
    if (current.kind !== 'update') return
    if (draftRequest?.('company:' + current.slug, current.remote.version, true)) dropCurrent()
    else setError('Open your own chat to update this skill.')
  }

  const removeInstalled = async () => {
    if (current.kind !== 'removed') return
    setBusyKey(currentKey)
    setError('')
    try {
      await skillsApi.deleteSkill(current.folderName, workspacePath)
      dropCurrent()
      onChanged?.(`Removed ${current.name} from this project.`)
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : `Could not remove ${current.name}.`)
    } finally {
      setBusyKey(null)
    }
  }

  const keepLocalCopy = async () => {
    if (current.kind !== 'removed') return
    setBusyKey(currentKey)
    setError('')
    try {
      await companySkillsApi.detachFromWorkspace(current.folderName, workspacePath)
      dropCurrent()
      onChanged?.(`Kept ${current.name} as a local project skill.`)
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : `Could not detach ${current.name}.`)
    } finally {
      setBusyKey(null)
    }
  }

  if (current.kind === 'removed') {
    return (
      <div
        role="region"
        aria-label="Installed organization skill removed"
        className="mx-3 mb-1.5 flex flex-wrap items-center gap-2 rounded-lg border border-amber-500/30 bg-card px-3 py-2 text-xs"
      >
        <AlertTriangle aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-amber-600 dark:text-amber-400" />
        <div className="min-w-0 flex-1">
          <span className="font-medium text-foreground">
            {current.name} was removed from Organization Skills
          </span>
          {extraCount > 0 && <span className="text-muted-foreground"> (+{extraCount} more)</span>}
          <p className="truncate text-[11px] text-muted-foreground">
            Remove it from this project, or keep it as a standalone local skill.
          </p>
          {error && <p className="mt-0.5 text-[11px] text-destructive">{error}</p>}
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          <button
            type="button"
            disabled={busy}
            onClick={() => void removeInstalled()}
            className="rounded-md bg-destructive px-2.5 py-1 text-[11px] font-medium text-destructive-foreground hover:opacity-90 disabled:opacity-50"
          >
            {busy ? 'Working…' : 'Remove from project'}
          </button>
          <button
            type="button"
            disabled={busy}
            onClick={() => void keepLocalCopy()}
            className="rounded-md border border-border px-2.5 py-1 text-[11px] font-medium text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
          >
            Keep local copy
          </button>
        </div>
      </div>
    )
  }

  const publisher =
    current.remote.published_by_name ||
    current.remote.updated_by_name ||
    current.remote.published_by ||
    current.remote.updated_by
  const versionLabel = formatCompanySkillVersion(current.remote)

  return (
    <div
      role="region"
      aria-label="Organization skill update available"
      className="mx-3 mb-1.5 flex flex-wrap items-center gap-2 rounded-lg border border-border bg-card px-3 py-2 text-xs"
    >
      <RefreshCw aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-primary" />
      <div className="min-w-0 flex-1">
        <span className="font-medium text-foreground">
          Skill update: {current.name} {versionLabel}
        </span>
        {publisher && <span className="text-muted-foreground"> · by {publisher}</span>}
        {extraCount > 0 && <span className="text-muted-foreground"> (+{extraCount} more)</span>}
        <p className="truncate text-[11px] text-muted-foreground">
          {current.edited
            ? 'Locally edited — updating will overwrite your local edits.'
            : current.remote.description || 'A newer organization version is available.'}
        </p>
        {error && <p className="mt-0.5 text-[11px] text-destructive">{error}</p>}
      </div>
      <div className="flex shrink-0 items-center gap-1.5">
        <button
          type="button"
          disabled={busy}
          onClick={() => void applyUpdate()}
          className="rounded-md bg-primary px-2.5 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
        >
          Update in chat
        </button>
        <button
          type="button"
          disabled={busy}
          onClick={ignoreUpdate}
          className="rounded-md border border-border px-2.5 py-1 text-[11px] font-medium text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
        >
          Ignore
        </button>
      </div>
    </div>
  )
}

type RequestDraft = (id: string, digest: string, update: boolean) => boolean
type Notice = PluginNotice & { update: boolean }

function SharedPluginNotice({ workspace, project, draft }: { workspace: string; project: string; draft: RequestDraft }) {
  const [rows, setRows] = useState<Notice[]>([])
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const busyRef = useRef(false)
  const inflightRef = useRef(false)
  const generation = useRef(0)
  const refreshRef = useRef<() => void>(() => {})
  useEffect(() => {
    const refreshDrafts = () => setRows(current => [...current])
    window.addEventListener('agentworks:plugin-drafted', refreshDrafts)
    return () => window.removeEventListener('agentworks:plugin-drafted', refreshDrafts)
  }, [])
  const [selected, setSelected] = useState('')
  const [expanded, setExpanded] = useState(false)
  const [query, setQuery] = useState('')
  const visible = rows.filter(item => !hasPluginDraft(project, item.id, item.digest))
  const active = visible.find(item => item.notice === selected) ?? visible[0]
  const matches = expanded ? visible.filter(item =>
    [item.name, item.description, item.publisher].some(value => value?.toLowerCase().includes(query.trim().toLowerCase()))
  ) : []

  async function load(dismiss?: string) {
    const notices = await companySkillsApi.notices(workspace, project, dismiss)
    if (!notices.length) return []
    const result = await skillsApi.packages(workspace, { action: 'resolve' })
    const resolved = new Map(result.plugins?.map(p => [p.id, p] as const))
    return notices.flatMap(item => {
      const match = resolved.get(item.id)
      if (!match || match.digest !== item.digest || !['available', 'different_version', 'partial'].includes(match.state)) return []
      return [{ ...item, update: match.state !== 'available' }]
    }).sort((a, b) => Number(b.audience === 'Team') - Number(a.audience === 'Team'))
  }

  // Single event-driven trigger (#7919): load once per (workspace, project) and
  // recheck only on matching team-updated events or explicit Retry (no 60s/focus/visibility loops).
  useEffect(() => {
    const refresh = (force = false) => {
      if (!force && (document.hidden || busyRef.current || inflightRef.current)) return
      const seq = ++generation.current
      inflightRef.current = true
      void load().then(next => {
        if (generation.current === seq) setRows(next)
      }).catch(() => {
        if (generation.current === seq) setRows([])
      }).finally(() => {
        if (generation.current === seq) inflightRef.current = false
      })
    }
    refreshRef.current = () => refresh(true)
    refresh()
    const onTeamUpdated = (event: Event) => {
      if (!teamUpdateMatchesProject(event, project)) return
      refresh()
    }
    window.addEventListener('agentworks:team-updated', onTeamUpdated)
    return () => {
      ++generation.current
      inflightRef.current = false
      window.removeEventListener('agentworks:team-updated', onTeamUpdated)
    }
  }, [workspace, project]) // eslint-disable-line react-hooks/exhaustive-deps

  const act = async (dismiss: boolean) => {
    if (!active || busyRef.current) return
    busyRef.current = true
    setBusy(true)
    setError('')
    try {
      const seq = ++generation.current
      inflightRef.current = false
      const next = await load(dismiss ? active.notice : undefined)
      if (generation.current === seq) setRows(next)
      if (dismiss) {
        window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { project } }))
        return
      }
      const fresh = next.find(item => item.notice === active.notice && item.id === active.id && item.digest === active.digest)
      if (!fresh) setError('This share changed. Check available plugins before continuing.')
      else if (!draft(fresh.id, fresh.digest, fresh.update)) setError('Open your own project chat to continue.')
      else rememberPluginDraft(project, fresh.id, fresh.digest)
    } catch {
      setRows([])
      setError('Could not check shared plugins. Reconnect and try again.')
    } finally {
      busyRef.current = false
      setBusy(false)
    }
  }

  if (!active && !error) return null
  return <div role="region" aria-label="Shared plugin" className="mx-3 mb-1.5 flex flex-wrap items-center gap-2 rounded-lg border border-border bg-card px-3 py-2 text-xs">
    {active && <>
      <Plug className="h-4 w-4 shrink-0 text-primary" aria-hidden />
      <div className="min-w-[min(100%,140px)] flex-1 [overflow-wrap:anywhere]">
        <strong>{active.name}</strong>
        <span className="text-muted-foreground"> · {active.audience}{active.publisher && ' · by ' + active.publisher}</span>
        {active.description && <p className="line-clamp-2 text-[11px] text-muted-foreground">{active.description}</p>}
        {visible.length > 1 && <button type="button" className="text-primary" disabled={busy} aria-expanded={expanded} onClick={() => { setExpanded(!expanded); setQuery('') }}>{expanded ? 'Show less' : '+' + (visible.length - 1) + ' more'}</button>}
      </div>
      <div className="flex items-center gap-2">
        <button type="button" disabled={busy} className="rounded-md bg-primary px-2.5 py-1 font-medium text-primary-foreground" onClick={() => void act(false)}>{active.update ? 'Update in chat' : 'Install in chat'}</button>
        <button type="button" disabled={busy} aria-label="Dismiss plugin notice" onClick={() => void act(true)}><X className="h-4 w-4" /></button>
      </div>
      {expanded && visible.length > 1 && <div className="w-full min-w-0">
        <input type="search" aria-label="Find a plugin" placeholder="Find a plugin" value={query}
          className="mb-1 w-full rounded border border-border bg-background px-2 py-1"
          onChange={e => setQuery(e.target.value)} onKeyDown={e => { e.stopPropagation(); if (e.key === 'Escape') setExpanded(false) }} />
        <div className="max-h-36 overflow-y-auto">
          {matches.map(item => <button type="button" key={item.notice} aria-pressed={active.notice === item.notice}
            className="flex w-full items-center justify-between gap-2 rounded px-2 py-1.5 text-left hover:bg-muted aria-pressed:bg-muted"
            disabled={busy} onClick={() => { setSelected(item.notice); setExpanded(false); setError('') }}>
            <span className="min-w-0 [overflow-wrap:anywhere]">{item.name}</span>
            <span className="text-muted-foreground">{item.audience}</span>
          </button>)}
          {!matches.length && <p className="text-muted-foreground">No matching plugins</p>}
        </div>
      </div>}
    </>}
    {error && <p role="alert" className="w-full text-muted-foreground">{error} <button type="button" className="text-primary" onClick={() => { setError(''); refreshRef.current() }}>Retry</button></p>}
  </div>
}
