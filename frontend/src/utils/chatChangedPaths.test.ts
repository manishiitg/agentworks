import { describe, expect, it } from 'vitest'
import { chatChangedPaths, chatCommitFiles, chatPathsInRepo, isChatPath } from './chatChangedPaths'

describe('chat changed paths (#5364)', () => {
  const paths = new Set(['app/prices.py', 'app/new/a.txt', 'notes.md'])
  it('maps the chat files into one checkout', () => {
    expect([...chatPathsInRepo(paths, 'app')!]).toEqual(['prices.py', 'new/a.txt'])
    expect(chatPathsInRepo(paths, '')).toBe(paths)
    expect(chatPathsInRepo(null, 'app')).toBeNull()
  })
  it('matches files and new-folder entries', () => {
    const inRepo = chatPathsInRepo(paths, 'app')!
    expect(isChatPath(inRepo, 'prices.py')).toBe(true)
    expect(isChatPath(inRepo, 'new/')).toBe(true)
    expect(isChatPath(inRepo, 'README.md')).toBe(false)
  })
  it('joins each checkout\'s files to its root', () => {
    const checkout = { name: '', branch: 'main', not_committed: 0, unpushed: 0, sync: '', files_count: 1, changed: [] }
    expect([...chatChangedPaths({ checkouts: [{ ...checkout, root: 'app', files: ['prices.py'] }, { ...checkout, root: '', files: ['notes.md'] }], outside: { count: 0, paths: [] }, replies: 2, pending: false, others: [] })!]).toEqual(['app/prices.py', 'notes.md'])
    expect(chatChangedPaths(null)).toBeNull()
  })
  it('commits only the chat files Git still lists', () => {
    const inRepo = chatPathsInRepo(paths, 'app')!
    expect(chatCommitFiles(inRepo, ['prices.py', 'README.md', 'new/'])).toEqual(['prices.py', 'new/a.txt'])
    expect(chatCommitFiles(inRepo, ['README.md'])).toEqual([])
  })
})
