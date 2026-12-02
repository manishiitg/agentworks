import type { GitRepo } from '../services/workspaceGit'
import { shownFilePath } from './replyFileChanges'

/** Which list the chat's changes sheet shows (#5364): every file this chat
 * changed, what the branch adds (the pull request), or what is not committed. */
export type ChatChangesScope = 'chat' | 'branch' | 'uncommitted'

export const chatChangesOpenEvent = 'agentworks:open-chat-changes'

/** Opens the changes sheet above the message box of the chat with this
 * session. False when no such bar is showing (another chat is open, or the
 * chat has no message box here), so the caller can fall back. */
export function openChatChanges(sessionId: string, scope: ChatChangesScope = 'chat'): boolean {
  return !window.dispatchEvent(new CustomEvent(chatChangesOpenEvent, { detail: { sessionId, scope }, cancelable: true }))
}

/** How many of the chat's changed files (paths relative to the project folder)
 * are still not committed in the project's repositories. A folder Git reports
 * as untracked ("dir/") counts the chat files inside it. */
export function uncommittedChatFiles(paths: string[], repos: GitRepo[]): number {
  const dirty = new Set<string>()
  const dirtyFolders: string[] = []
  for (const repo of repos) {
    const root = repo.root ? `${repo.root.replace(/\/+$/, '')}/` : ''
    for (const file of repo.files) {
      const path = shownFilePath(root + file.path)
      if (path.endsWith('/')) dirtyFolders.push(path)
      else dirty.add(path)
    }
  }
  // Saved chat paths and Git roots may both carry the project's _files/ prefix; compare as shown.
  return paths.map(shownFilePath).filter(path => dirty.has(path) || dirtyFolders.some(folder => path.startsWith(folder))).length
}
