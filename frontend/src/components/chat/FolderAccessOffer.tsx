import { Check, Folder, Lock } from 'lucide-react'
import { useEffect, useState } from 'react'
import { workFolderApi } from '../../services/api'
import type { WorkFolderGrant } from '../../services/api-types'
import { chatSendMessageEvent } from '../../products/work/ChatContextItems'

/** What the server decided when a command in this chat was refused by the Mac's sandbox (#5608). */
export type FolderAccessOfferData = {
  kind: 'offer' | 'protected'
  blocked_path: string
  suggested_path: string
  repository_path?: string
  worktree_path?: string
  worktree?: boolean
  reason?: string
}

type Access = 'read_write' | 'read_only'

const shortPath = (path: string) => path.replace(/^\/Users\/[^/]+(?=\/|$)/, '~')
const accessLabel = (access: Access) => access === 'read_write' ? 'Read & write' : 'Read only'
const dismissKey = (sessionId: string, path: string) => `agentworks:folder-access-not-now:${sessionId}:${path}`
const covers = (grant: WorkFolderGrant, path: string) => path === grant.path || path.startsWith(grant.path.replace(/\/$/, '') + '/')

/** A folder alias from its name, e.g. "billing-api" → "BILLING_API". */
export function folderAlias(path: string, attempt = 0): string {
  const base = (path.split('/').filter(Boolean).pop() || 'FOLDER').replace(/[^A-Za-z0-9]+/g, '_').replace(/^_+|_+$/g, '').toUpperCase() || 'FOLDER'
  return attempt === 0 ? base : `${base}_${attempt + 1}`
}

async function addGrant(path: string, access: Access): Promise<WorkFolderGrant> {
  let lastError: unknown
  for (let attempt = 0; attempt < 5; attempt++) {
    try {
      const result = await workFolderApi.addWorkFolder({ path, alias: folderAlias(path, attempt), access, reason: 'Allowed from a chat after the Mac sandbox blocked it' })
      return result.folder
    } catch (cause) {
      lastError = cause
      if ((cause as { response?: { status?: number } })?.response?.status !== 409) break
    }
  }
  throw lastError
}

function errorText(cause: unknown): string {
  const data = (cause as { response?: { data?: unknown } })?.response?.data
  return typeof data === 'string' && data.trim() ? data.trim() : 'The folder could not be allowed. Try Settings → Folders.'
}

/**
 * Under a command the Mac's sandbox refused: allow the closed repository for your projects in one click, the same
 * grant Settings → Folders adds. It applies from the next message, when the coding app restarts with it; "Allow and
 * retry" sends that message. Folders AgentWorks keeps closed are explained, with no Allow.
 */
export function FolderAccessOffer({ offer, sessionId }: { offer: FolderAccessOfferData; sessionId: string }) {
  const repository = offer.suggested_path
  const worktree = offer.worktree && offer.worktree_path ? offer.worktree_path : ''
  const [scope, setScope] = useState<'repository' | 'worktree'>('repository')
  const [access, setAccess] = useState<Access>('read_write')
  const [granted, setGranted] = useState<WorkFolderGrant | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [dismissed, setDismissed] = useState(() => {
    try { return window.localStorage.getItem(dismissKey(sessionId, repository)) === '1' } catch { return false }
  })
  const target = scope === 'worktree' && worktree ? worktree : repository

  useEffect(() => {
    if (offer.kind !== 'offer') return
    let live = true
    workFolderApi.listWorkFolders().then(result => {
      if (!live) return
      const match = (result.folders || []).find(grant => covers(grant, offer.blocked_path) || covers(grant, repository))
      if (match) setGranted(match)
    }).catch(() => undefined)
    return () => { live = false }
  }, [offer.kind, offer.blocked_path, repository])

  if (offer.kind === 'protected') {
    const why = offer.reason === 'not_a_repository'
      ? 'Only a git repository can be allowed from the chat. To use another folder, add it in Settings → Folders.'
      : 'It holds AgentWorks\' own data. Agents change it only through their tools.'
    return <div role="note" data-testid="folder-access-offer" className="mt-2 max-w-xl rounded-lg border border-border bg-muted/50 px-3 py-2 text-sm">
      <p className="flex items-center gap-1.5 font-medium"><Lock className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />This folder can't be opened to agents</p>
      <p className="mt-0.5 text-xs text-muted-foreground"><code className="break-all">{shortPath(offer.blocked_path)}</code>: {why}</p>
    </div>
  }

  const allow = async (retry: boolean) => {
    setBusy(true)
    setError('')
    try {
      const grant = await addGrant(target, access)
      setGranted(grant)
      if (retry) window.dispatchEvent(new CustomEvent(chatSendMessageEvent, { detail: { sessionId, text: `Folder allowed (${accessLabel(access)}): ${target}. Try again.` } }))
    } catch (cause) {
      setError(errorText(cause))
    } finally {
      setBusy(false)
    }
  }
  const undo = async () => {
    if (!granted) return
    setBusy(true)
    setError('')
    try {
      await workFolderApi.deleteWorkFolder(granted.id)
      setGranted(null)
    } catch (cause) {
      setError(errorText(cause))
    } finally {
      setBusy(false)
    }
  }
  const notNow = (value: boolean) => {
    setDismissed(value)
    try {
      if (value) window.localStorage.setItem(dismissKey(sessionId, repository), '1')
      else window.localStorage.removeItem(dismissKey(sessionId, repository))
    } catch { /* storage unavailable: the choice lasts for this view */ }
  }

  if (granted) {
    return <div role="status" data-testid="folder-access-offer" className="mt-2 max-w-xl rounded-lg border border-emerald-600/50 bg-emerald-500/10 px-3 py-2 text-sm">
      <p className="flex flex-wrap items-center gap-1.5 font-medium"><Check className="h-3.5 w-3.5 shrink-0 text-emerald-600 dark:text-emerald-400" aria-hidden="true" />Allowed <code className="break-all font-normal">{shortPath(granted.path)}</code> · {accessLabel(granted.access)}</p>
      <p className="mt-0.5 text-xs text-muted-foreground">Applies from your next message, for all your projects. Listed in Settings → Folders, where you can remove it.</p>
      <div className="mt-1.5 flex gap-2">
        <button type="button" disabled={busy} className="rounded-md border border-border bg-card px-2.5 py-1 text-xs hover:bg-muted disabled:opacity-50"
          onClick={() => window.dispatchEvent(new CustomEvent(chatSendMessageEvent, { detail: { sessionId, text: `Folder allowed: ${granted.path}. Try again.` } }))}>Retry now</button>
        <button type="button" disabled={busy} className="rounded-md border border-border bg-card px-2.5 py-1 text-xs hover:bg-muted disabled:opacity-50" onClick={() => void undo()}>Undo</button>
      </div>
      {error && <p role="alert" className="mt-1 text-xs text-destructive">{error}</p>}
    </div>
  }

  if (dismissed) {
    return <div data-testid="folder-access-offer" className="mt-2 flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
      <Folder className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />Not allowed: <code className="break-all">{shortPath(offer.blocked_path)}</code>
      <button type="button" className="rounded px-1.5 text-primary hover:bg-muted" onClick={() => notNow(false)}>Allow…</button>
    </div>
  }

  const segment = (on: boolean) => `px-2 py-0.5 text-xs ${on ? 'bg-primary/10 font-medium text-primary' : 'bg-card text-muted-foreground hover:bg-muted'}`
  return <div role="group" aria-label="Allow a folder" data-testid="folder-access-offer" className="mt-2 max-w-xl rounded-lg border border-amber-500/60 bg-amber-500/10 px-3 py-2 text-sm">
    <p className="flex items-center gap-1.5 font-medium"><Lock className="h-3.5 w-3.5 shrink-0 text-amber-600 dark:text-amber-400" aria-hidden="true" />This chat can't use a folder outside the project</p>
    <p className="mt-0.5 text-xs text-muted-foreground">The Mac's sandbox blocked <code className="break-all">{shortPath(offer.blocked_path)}</code>. Allow it for your projects?</p>
    <div className="mt-2 flex flex-wrap items-center gap-1.5 text-xs">
      Allow
      {worktree ? <span role="radiogroup" aria-label="Which folder" className="inline-flex overflow-hidden rounded-md border border-border">
        <button type="button" role="radio" aria-checked={scope === 'repository'} className={segment(scope === 'repository')} title="Includes all its worktrees. Needed to commit from a worktree." onClick={() => setScope('repository')}>{shortPath(repository)} (whole repository)</button>
        <button type="button" role="radio" aria-checked={scope === 'worktree'} className={`${segment(scope === 'worktree')} border-l border-border`} onClick={() => setScope('worktree')}>{worktree.split('/').pop()} only</button>
      </span> : <code className="break-all">{shortPath(repository)}</code>}
      <span role="radiogroup" aria-label="Access" className="inline-flex overflow-hidden rounded-md border border-border">
        <button type="button" role="radio" aria-checked={access === 'read_write'} className={segment(access === 'read_write')} onClick={() => setAccess('read_write')}>Read &amp; write</button>
        <button type="button" role="radio" aria-checked={access === 'read_only'} className={`${segment(access === 'read_only')} border-l border-border`} onClick={() => setAccess('read_only')}>Read only</button>
      </span>
    </div>
    <div className="mt-2 flex flex-wrap items-center gap-2">
      <button type="button" disabled={busy} className="rounded-md bg-primary px-2.5 py-1 text-xs text-primary-foreground hover:opacity-90 disabled:opacity-50" onClick={() => void allow(true)}>Allow and retry</button>
      <button type="button" disabled={busy} className="rounded-md border border-border bg-card px-2.5 py-1 text-xs hover:bg-muted disabled:opacity-50" onClick={() => void allow(false)}>Allow</button>
      <button type="button" disabled={busy} className="rounded-md border border-border bg-card px-2.5 py-1 text-xs hover:bg-muted disabled:opacity-50" onClick={() => notNow(true)}>Not now</button>
      {worktree && <span className="text-xs text-muted-foreground">{scope === 'repository' ? 'Committing in a worktree also writes to the main repository.' : 'Git may still fail: the worktree\'s history lives in the main repository.'}</span>}
    </div>
    {error && <p role="alert" className="mt-1 text-xs text-destructive">{error}</p>}
  </div>
}
