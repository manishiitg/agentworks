import { useEffect, useState } from 'react'
import { Puzzle } from 'lucide-react'
import { companySkillsApi, type CompanySkillSummary } from '../../api/companySkills'
import { skillsApi } from '../../api/skills'
import { isLocalDeployment } from '../../products/productSurfaceConfig'

const storageKey = (workspacePath: string) => `agentworks:ignored-company-skills:${workspacePath}`

function readIgnored(workspacePath: string): Set<string> {
  try {
    const raw = window.localStorage.getItem(storageKey(workspacePath))
    const parsed = raw ? JSON.parse(raw) : []
    return new Set(Array.isArray(parsed) ? parsed.filter((x): x is string => typeof x === 'string') : [])
  } catch {
    return new Set()
  }
}

function writeIgnored(workspacePath: string, slugs: Set<string>) {
  try {
    window.localStorage.setItem(storageKey(workspacePath), JSON.stringify([...slugs]))
  } catch {
    // Ignore storage quota / private mode failures.
  }
}

/**
 * Inline composer banner (#6644): when a newly shared Company Skill is available
 * for the open project (not yet installed and not ignored), offers 1-click Install or Ignore.
 */
export function NewCompanySkillBanner({
  workspacePath,
  onInstalled,
}: {
  workspacePath: string
  onInstalled?: (skill: CompanySkillSummary) => void
}) {
  const [pending, setPending] = useState<CompanySkillSummary[]>([])
  const [busySlug, setBusySlug] = useState<string | null>(null)
  const [error, setError] = useState('')

  useEffect(() => {
    if (isLocalDeployment() || !workspacePath) {
      setPending([])
      return
    }
    let cancelled = false
    void Promise.all([companySkillsApi.list(), skillsApi.listSkills(workspacePath)])
      .then(([companyResp, installedResp]) => {
        if (cancelled) return
        const installed = new Set((installedResp.skills || []).map(sk => sk.folder_name))
        const ignored = readIgnored(workspacePath)
        const candidates = (companyResp.skills || [])
          .filter(s => !installed.has(s.slug) && !ignored.has(s.slug))
          .sort((a, b) => Date.parse(b.updated_at || '') - Date.parse(a.updated_at || ''))
        setPending(candidates)
      })
      .catch(() => {
        if (!cancelled) setPending([])
      })
    return () => {
      cancelled = true
    }
  }, [workspacePath])

  const current = pending[0]
  if (!current) return null

  const publisher = current.published_by_name || current.updated_by_name || current.published_by || current.updated_by
  const extraCount = pending.length - 1
  const busy = busySlug === current.slug

  const ignoreCurrent = () => {
    const ignored = readIgnored(workspacePath)
    ignored.add(current.slug)
    writeIgnored(workspacePath, ignored)
    setError('')
    setPending(prev => prev.filter(s => s.slug !== current.slug))
  }

  const installCurrent = async () => {
    setBusySlug(current.slug)
    setError('')
    try {
      await companySkillsApi.installIntoWorkspace(current.slug, workspacePath, false)
      setPending(prev => prev.filter(s => s.slug !== current.slug))
      onInstalled?.(current)
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : `Could not install ${current.name}.`)
    } finally {
      setBusySlug(null)
    }
  }

  return (
    <div
      role="region"
      aria-label="New company skill available"
      className="mx-3 mb-1.5 flex flex-wrap items-center gap-2 rounded-lg border border-border bg-card px-3 py-2 text-xs"
    >
      <Puzzle aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-primary" />
      <div className="min-w-0 flex-1">
        <span className="font-medium text-foreground">New skill: {current.name}</span>
        {publisher && <span className="text-muted-foreground"> · by {publisher}</span>}
        {extraCount > 0 && <span className="text-muted-foreground"> (+{extraCount} more)</span>}
        {current.description && <p className="truncate text-[11px] text-muted-foreground">{current.description}</p>}
        {error && <p className="mt-0.5 text-[11px] text-destructive">{error}</p>}
      </div>
      <div className="flex shrink-0 items-center gap-1.5">
        <button
          type="button"
          disabled={busy}
          onClick={() => void installCurrent()}
          className="rounded-md bg-primary px-2.5 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
        >
          {busy ? 'Installing…' : 'Install'}
        </button>
        <button
          type="button"
          disabled={busy}
          onClick={ignoreCurrent}
          className="rounded-md border border-border px-2.5 py-1 text-[11px] font-medium text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
        >
          Ignore
        </button>
      </div>
    </div>
  )
}
