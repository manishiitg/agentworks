import { useEffect, useState } from 'react'
import api from '../services/api'
import { shownFilePath } from './replyFileChanges'

/** Every file this chat changed, by its path in the project (the same list as
 * This chat), so Not committed and This branch can tag this chat's files and
 * Commit can take only those (#5364). null until loaded or when unavailable. */
export function useChatChangedPaths(workspacePath: string, sessionId: string, revision: number): Set<string> | null {
  const [paths, setPaths] = useState<Set<string> | null>(null)
  useEffect(() => {
    if (!sessionId) { setPaths(null); return }
    const controller = new AbortController()
    const load = () => {
      void Promise.resolve()
        .then(() => api.get<{ paths?: string[] }>('/api/workspace-snapshots', { params: { workspace_path: workspacePath, session_id: sessionId, op: 'snapshot_compare', baseline_snapshot_id: 'start', paths_only: true }, signal: controller.signal }))
        .then(response => { if (!controller.signal.aborted) setPaths(new Set((response.data.paths ?? []).map(shownFilePath))) })
        .catch(() => { if (!controller.signal.aborted) setPaths(null) })
    }
    load()
    window.addEventListener('chat-file-review-changed', load)
    return () => { controller.abort(); window.removeEventListener('chat-file-review-changed', load) }
  }, [workspacePath, sessionId, revision])
  return paths
}

/** The chat's files inside one checkout, relative to it ('' is the project folder). */
export function chatPathsInRepo(paths: Set<string> | null, repoRoot: string): Set<string> | null {
  if (!paths) return null
  if (!repoRoot) return paths
  const prefix = `${repoRoot.replace(/\/+$/, '')}/`
  const out = new Set<string>()
  for (const path of paths) if (path.startsWith(prefix)) out.add(path.slice(prefix.length))
  return out
}

/** Whether a Git status entry is one of the chat's files (a new-folder entry
 * ending in "/" holds the chat's files inside it). */
export function isChatPath(paths: Set<string>, path: string): boolean {
  if (!path.endsWith('/')) return paths.has(path)
  for (const item of paths) if (item.startsWith(path)) return true
  return false
}

/** Repo-relative files to commit for the chat: its files Git still lists. */
export function chatCommitFiles(paths: Set<string>, statusPaths: string[]): string[] {
  const out: string[] = []
  for (const path of statusPaths) {
    if (!path.endsWith('/')) { if (paths.has(path)) out.push(path); continue }
    for (const item of paths) if (item.startsWith(path)) out.push(item)
  }
  return [...new Set(out)]
}
