import { useEffect, useState } from 'react'
import { AlertTriangle, RefreshCw } from 'lucide-react'
import {
  companySkillsApi,
  formatCompanySkillVersion,
  type CompanySkillSummary,
} from '../../api/companySkills'
import { skillsApi } from '../../api/skills'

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
  onInstalled,
  onChanged,
}: {
  workspacePath: string
  onInstalled?: (skill: CompanySkillSummary) => void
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
  if (!current) return null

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

  const applyUpdate = async () => {
    if (current.kind !== 'update') return
    setBusyKey(currentKey)
    setError('')
    try {
      await companySkillsApi.installIntoWorkspace(current.slug, workspacePath, current.edited)
      dropCurrent()
      onInstalled?.(current.remote)
      onChanged?.(`Updated ${current.name} to ${formatCompanySkillVersion(current.remote)}.`)
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : `Could not update ${current.name}.`)
    } finally {
      setBusyKey(null)
    }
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
          {busy ? 'Updating…' : 'Update'}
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
