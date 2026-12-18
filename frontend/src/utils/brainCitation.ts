import { createContext, useEffect, useState, useSyncExternalStore } from 'react'

/** Target parsed from an opt-in `#brain/<owner>/<repo>[/<path>]` chat citation link (#9031). */
export interface BrainCitationTarget {
  /** Canonical repository identifier (`owner/repo`). */
  repo: string
  /** Optional validated repository-relative file path (no leading slash, no traversal). */
  path?: string
}

export interface OpenBrainCitationDetail extends BrainCitationTarget {
  projectId: string
}

export const BRAIN_CITATION_PREFIX = '#brain/'
export const OPEN_BRAIN_CITATION_EVENT = 'agentworks:open-brain-citation'

/** Current project scope for chat citation links; absent outside a project's own chat area. */
export const BrainCitationProjectContext = createContext<string | undefined>(undefined)

const OWNER_RE = /^[A-Za-z0-9](?:[A-Za-z0-9._-]{0,98}[A-Za-z0-9])?$/
const REPO_RE = /^[A-Za-z0-9._-]{1,100}$/
const CONTROL_CHAR_RE = /[\u0000-\u001f\u007f]/
const MAX_PATH_LENGTH = 512

function decodeSegmentStrict(raw: string): string | null {
  try {
    return decodeURIComponent(raw)
  } catch {
    return null
  }
}

function isSafeRepoPart(owner: string, repo: string): boolean {
  if (!owner || !repo) return false
  if (owner === '.' || owner === '..' || owner.includes('..')) return false
  if (repo === '.' || repo === '..' || repo.includes('..')) return false
  return OWNER_RE.test(owner) && REPO_RE.test(repo)
}

function isSafePathSegment(segment: string): boolean {
  if (!segment || segment === '.' || segment === '..') return false
  if (segment.includes('/') || segment.includes('\\')) return false
  if (CONTROL_CHAR_RE.test(segment)) return false
  return true
}

/** Validates an explicit `{ repo, path? }` citation target; fails closed on invalid input. */
export function validateBrainCitationTarget(target?: BrainCitationTarget | null): BrainCitationTarget | null {
  if (!target || typeof target.repo !== 'string') return null
  const repoParts = target.repo.trim().split('/')
  if (repoParts.length !== 2) return null
  const [owner, repo] = repoParts
  if (!isSafeRepoPart(owner, repo)) return null

  if (target.path === undefined || target.path === '') {
    return { repo: `${owner}/${repo}` }
  }
  if (typeof target.path !== 'string') return null
  const rawPath = target.path
  if (rawPath.startsWith('/') || rawPath.endsWith('/') || rawPath.includes('\\') || rawPath.length > MAX_PATH_LENGTH) {
    return null
  }
  const segments = rawPath.split('/')
  for (const segment of segments) {
    if (!isSafePathSegment(segment)) return null
  }
  return { repo: `${owner}/${repo}`, path: segments.join('/') }
}

/**
 * Parses an opt-in markdown citation href:
 * - `#brain/<owner>/<repo>`
 * - `#brain/<owner>/<repo>/<relative/path>`
 *
 * Rejects normal URLs, credentials, query strings, extra fragments, empty segments,
 * backslashes, control characters, and raw or percent-encoded path traversal.
 */
export function parseBrainCitationHref(href?: string | null): BrainCitationTarget | null {
  if (typeof href !== 'string') return null
  const trimmed = href.trim()
  if (!trimmed.startsWith(BRAIN_CITATION_PREFIX)) return null
  if (trimmed.includes('?') || trimmed.indexOf('#', 1) >= 0 || /\s/.test(trimmed) || CONTROL_CHAR_RE.test(trimmed)) {
    return null
  }
  const rest = trimmed.slice(BRAIN_CITATION_PREFIX.length)
  if (!rest || rest.startsWith('/') || rest.endsWith('/') || rest.includes('//')) return null

  const rawParts = rest.split('/')
  if (rawParts.length < 2) return null

  const owner = decodeSegmentStrict(rawParts[0])
  const repo = decodeSegmentStrict(rawParts[1])
  if (!owner || !repo || !isSafeRepoPart(owner, repo)) return null

  if (rawParts.length === 2) {
    return { repo: `${owner}/${repo}` }
  }

  const decodedPathParts: string[] = []
  for (const rawSeg of rawParts.slice(2)) {
    const seg = decodeSegmentStrict(rawSeg)
    if (!seg || !isSafePathSegment(seg)) return null
    decodedPathParts.push(seg)
  }
  const path = decodedPathParts.join('/')
  if (path.length > MAX_PATH_LENGTH) return null
  return { repo: `${owner}/${repo}`, path }
}

/** Formats a validated citation target back into its canonical `#brain/...` href. */
export function formatBrainCitationHref(target: BrainCitationTarget): string | null {
  const valid = validateBrainCitationTarget(target)
  if (!valid) return null
  const [owner, repo] = valid.repo.split('/')
  if (!valid.path) return `${BRAIN_CITATION_PREFIX}${owner}/${repo}`
  const encodedPath = valid.path.split('/').map(encodeURIComponent).join('/')
  return `${BRAIN_CITATION_PREFIX}${owner}/${repo}/${encodedPath}`
}

// Active project citation openers (ref-counted by projectId) and per-project pending target for late mounts.
const openers = new Map<string, number>()
const openerListeners = new Set<() => void>()
const pendingByProject = new Map<string, BrainCitationTarget>()

function notifyOpenerListeners(): void {
  for (const listener of openerListeners) listener()
}

/** Registers the currently mounted project surface as able to open `mcp:brain` for citations. */
export function registerBrainCitationOpener(projectId: string): () => void {
  const clean = projectId.trim()
  if (!clean) return () => {}
  const prev = openers.get(clean) ?? 0
  openers.set(clean, prev + 1)
  if (prev === 0) notifyOpenerListeners()
  return () => {
    const next = (openers.get(clean) ?? 0) - 1
    if (next <= 0) {
      openers.delete(clean)
      pendingByProject.delete(clean)
      notifyOpenerListeners()
    } else {
      openers.set(clean, next)
    }
  }
}

export function hasBrainCitationOpener(projectId?: string): boolean {
  const clean = (projectId || '').trim()
  return Boolean(clean && (openers.get(clean) ?? 0) > 0)
}

/** Reactive check for whether `projectId` currently has an active Brain citation opener. */
export function useHasBrainCitationOpener(projectId?: string): boolean {
  const clean = (projectId || '').trim()
  return useSyncExternalStore(
    listener => {
      openerListeners.add(listener)
      return () => { openerListeners.delete(listener) }
    },
    () => Boolean(clean && (openers.get(clean) ?? 0) > 0),
    () => false,
  )
}

/** Clears a held pending citation target (for a specific project, or all projects when omitted). */
export function clearBrainCitation(projectId?: string): void {
  if (projectId === undefined) {
    pendingByProject.clear()
    return
  }
  const clean = projectId.trim()
  if (clean) pendingByProject.delete(clean)
}

/**
 * Records the citation target for late-mounting panels in `projectId` and notifies listeners
 * to open that project's right Brain panel. Never switches projects or touches network/files.
 */
export function requestOpenBrainCitation(projectId: string | undefined, target: BrainCitationTarget): boolean {
  const cleanProject = (projectId || '').trim()
  const valid = validateBrainCitationTarget(target)
  if (!cleanProject || !valid) return false
  pendingByProject.set(cleanProject, valid)
  if (typeof window !== 'undefined') {
    window.dispatchEvent(
      new CustomEvent<OpenBrainCitationDetail>(OPEN_BRAIN_CITATION_EVENT, {
        detail: { projectId: cleanProject, ...valid },
      }),
    )
  }
  return true
}

type CitationSubscriber = (target: BrainCitationTarget) => void

const citationSubscribersByProject = new Map<string, Set<CitationSubscriber>>()
let citationWindowListenerAttached = false

function onWindowBrainCitation(event: Event) {
  const detail = (event as CustomEvent<OpenBrainCitationDetail>).detail
  const projectId = detail?.projectId?.trim()
  if (!projectId) return
  const listeners = citationSubscribersByProject.get(projectId)
  if (!listeners || listeners.size === 0) return
  const valid = validateBrainCitationTarget({ repo: detail.repo, path: detail.path })
  if (!valid) return
  for (const notify of listeners) notify({ ...valid })
}

function subscribeBrainCitation(projectId: string, notify: CitationSubscriber): () => void {
  let set = citationSubscribersByProject.get(projectId)
  if (!set) {
    set = new Set()
    citationSubscribersByProject.set(projectId, set)
  }
  set.add(notify)
  if (!citationWindowListenerAttached && typeof window !== 'undefined') {
    window.addEventListener(OPEN_BRAIN_CITATION_EVENT, onWindowBrainCitation)
    citationWindowListenerAttached = true
  }
  return () => {
    const current = citationSubscribersByProject.get(projectId)
    if (current) {
      current.delete(notify)
      if (current.size === 0) citationSubscribersByProject.delete(projectId)
    }
    if (citationWindowListenerAttached && citationSubscribersByProject.size === 0 && typeof window !== 'undefined') {
      window.removeEventListener(OPEN_BRAIN_CITATION_EVENT, onWindowBrainCitation)
      citationWindowListenerAttached = false
    }
  }
}

/**
 * Project-scoped Brain citation hook for `ProjectKnowledgebasePanel` (#9031).
 * Returns the latest `{ repo, path? }` citation clicked inside `projectId` (including any
 * pending click held before mount), and ignores citations from other projects.
 */
export function useBrainCitation(projectId: string | undefined): BrainCitationTarget | undefined {
  const cleanProject = (projectId || '').trim()
  const [target, setTarget] = useState<BrainCitationTarget | undefined>(() => {
    if (!cleanProject) return undefined
    const pending = pendingByProject.get(cleanProject)
    return pending ? { ...pending } : undefined
  })

  useEffect(() => {
    if (!cleanProject) {
      setTarget(undefined)
      return
    }
    const pending = pendingByProject.get(cleanProject)
    setTarget(pending ? { ...pending } : undefined)
    return subscribeBrainCitation(cleanProject, next => setTarget(next))
  }, [cleanProject])

  return target
}
