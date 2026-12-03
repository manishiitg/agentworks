// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workspaceGitApi, type GitRepo } from '../../services/workspaceGit'
import { ChangesCommit } from './ChangesCommit'

const draftCommit = vi.fn()
vi.mock('./GitDeliveryControls', () => ({
  useGitDelivery: () => ({ capability: { can_draft: true, can_push: false }, busy: false, draftCommit, preparePR: vi.fn(), prResult: null, chooser: null }),
}))
vi.mock('../../services/workspaceGit', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../services/workspaceGit')>()
  return { ...actual, workspaceGitApi: { ...actual.workspaceGitApi, act: vi.fn() } }
})

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const repo: GitRepo = {
  root: 'app', branch: 'feat/x', ahead: 0, behind: 0, unpushed: 0,
  files: [
    { path: 'prices.py', status: 'modified', staged: false },
    { path: 'README.md', status: 'modified', staged: false },
    { path: 'new/', status: 'untracked', staged: false },
  ],
}

describe('ChangesCommit with this chat\'s files (#5364)', () => {
  beforeEach(() => { draftCommit.mockReset(); vi.mocked(workspaceGitApi.act).mockReset().mockResolvedValue(null) })

  it('commits only this chat\'s files by default and can switch to all', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    const onDone = vi.fn()
    try {
      await act(async () => {
        root.render(<ChangesCommit workspacePath="Crew/example" repo={repo} onDone={onDone} chatPaths={new Set(['prices.py', 'new/a.txt'])} />)
      })
      const commit = Array.from(host.querySelectorAll('button')).find(button => button.textContent === 'Commit')!
      await act(async () => commit.click())
      expect(host.textContent).toContain("This chat's 2 files")
      expect(host.textContent).toContain('All 3 files')
      expect(draftCommit).toHaveBeenLastCalledWith(true, ['prices.py', 'new/a.txt'])
      const message = host.querySelector('textarea')!
      await act(async () => {
        const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!
        setter.call(message, 'Cheapest price')
        message.dispatchEvent(new Event('input', { bubbles: true }))
      })
      const confirm = Array.from(host.querySelectorAll('button')).filter(button => button.textContent === 'Commit').pop()!
      await act(async () => confirm.click())
      expect(workspaceGitApi.act).toHaveBeenCalledWith('Crew/example', 'app', { op: 'commit', message: 'Cheapest price', files: ['prices.py', 'new/a.txt'] })
    } finally {
      act(() => root.unmount())
      host.remove()
    }
  })

  it('shows no choice when every change is this chat\'s', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<ChangesCommit workspacePath="Crew/example" repo={{ ...repo, files: [repo.files[0]] }} onDone={() => {}} chatPaths={new Set(['prices.py'])} />)
      })
      const commit = Array.from(host.querySelectorAll('button')).find(button => button.textContent === 'Commit')!
      await act(async () => commit.click())
      expect(host.querySelector('[role="radiogroup"]')).toBeNull()
    } finally {
      act(() => root.unmount())
      host.remove()
    }
  })

  // Owner, 2 Dec: Pull was offered on a local-only repository with nothing to pull from.
  it('greys out Pull when the branch has no remote branch', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    const pull = () => Array.from(host.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')).find(button => button.textContent?.startsWith('Pull'))!
    try {
      await act(async () => { root.render(<ChangesCommit workspacePath="Crew/example" repo={repo} onDone={() => {}} onAsk={() => {}} />) })
      await act(async () => host.querySelector<HTMLButtonElement>('[aria-label="More commit actions"]')!.click())
      expect(pull().disabled).toBe(true)
      expect(pull().textContent).toContain('no remote branch')
      await act(async () => { root.render(<ChangesCommit workspacePath="Crew/example" repo={{ ...repo, upstream: 'origin/feat/x' }} onDone={() => {}} onAsk={() => {}} />) })
      expect(pull().disabled).toBe(false)
    } finally {
      act(() => root.unmount())
      host.remove()
    }
  })
})
