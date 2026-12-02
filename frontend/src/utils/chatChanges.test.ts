import { describe, expect, it } from 'vitest'
import type { GitRepo } from '../services/workspaceGit'
import { uncommittedChatFiles } from './chatChanges'

const repo = (root: string, files: string[]) => ({ root, branch: 'main', files: files.map(path => ({ path, status: 'modified' })) }) as unknown as GitRepo

describe('uncommittedChatFiles', () => {
  // The bar's "N not committed" counts only this chat's files, across repositories and untracked folders.
  it('counts chat files still dirty in any repository, including inside an untracked folder', () => {
    const repos = [repo('app', ['prices.py', 'other.md']), repo('', ['notes/']), repo('_files/site', ['index.html'])]
    const chat = ['app/prices.py', 'app/README.md', 'notes/todo.md', 'site/index.html', '_files/app/prices.py']
    expect(uncommittedChatFiles(chat, repos)).toBe(4)
    expect(uncommittedChatFiles([], repos)).toBe(0)
  })
})
