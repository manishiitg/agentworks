// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import api from '../../services/api'
import type { GitRepo } from '../../services/workspaceGit'
import { GitReview } from './GitReview'

vi.mock('../../services/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../services/api')>()
  return {
    ...actual,
    default: { post: vi.fn(), get: vi.fn() },
  }
})
vi.mock('./ChangesCommit', () => ({ ChangesCommit: () => null }))
vi.mock('./ReplyFileViewer', () => ({
  ReplyFileViewer: ({ headerStart }: { headerStart?: unknown }) => <div data-testid="mock-reply-viewer">{headerStart as never}</div>,
}))
vi.mock('./DiffReviewBatch', () => ({
  DiffReviewBatchTray: () => null,
  FileCommentCountBadge: () => null,
}))
vi.mock('../../stores/useChatStore', () => ({
  useChatStore: Object.assign(
    (selector: (s: { activeTabId: string | null; chatTabs: Record<string, unknown> }) => unknown) =>
      selector({ activeTabId: 'tab-1', chatTabs: {} }),
    { getState: () => ({ activeTabId: 'tab-1', chatTabs: {} }) },
  ),
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const mainRepo: GitRepo = {
  root: 'web-app',
  branch: 'main',
  ahead: 0,
  behind: 0,
  unpushed: 0,
  files: [],
}

const worktreeA: GitRepo = {
  root: 'wt-feature-a',
  branch: 'feat/a',
  repository: 'web-app',
  worktree: true,
  ahead: 0,
  behind: 0,
  unpushed: 0,
  files: [],
}

const worktreeB: GitRepo = {
  root: 'wt-feature-b',
  branch: 'feat/b',
  repository: 'web-app',
  worktree: true,
  ahead: 0,
  behind: 0,
  unpushed: 0,
  files: [],
}

describe('GitReview WorktreeScripts integration', () => {
  beforeEach(() => {
    vi.mocked(api.post).mockReset()
    vi.mocked(api.get).mockReset()
    window.localStorage.clear()
  })

  it('shows WorktreeScripts when viewing a worktree checkout and refreshes after Finish', async () => {
    const onRefresh = vi.fn()
    vi.mocked(api.post).mockImplementation(async (_path, body) => {
      const req = body as Record<string, unknown>
      if (req.op === 'worktree_status') {
        return {
          data: {
            read_from: 'main',
            commands: 'Setup:\n  npm ci\nActions:\n  dev: npm run dev',
            hash: 'h-wt',
            approval: 'approved 2026-11-29',
            has_setup: true,
            action_list: [{ name: 'dev', background: true }],
            jobs: [],
          },
        } as never
      }
      if (req.op === 'worktree_finish') {
        return { data: { status: 'removed' } } as never
      }
      throw new Error(`unexpected op ${String(req.op)}`)
    })

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <GitReview
            workspacePath="Crew/example"
            sessionId="sess-1"
            tabId="tab-1"
            repos={[mainRepo, worktreeA]}
            recentRepos={[]}
            initialRepoRoot="wt-feature-a"
            onRefresh={onRefresh}
            onBrowse={() => {}}
           
          />,
        )
      })
      const strip = host.querySelector('[data-testid="worktree-scripts"]')
      expect(strip).not.toBeNull()
      expect(strip?.textContent).toContain('Repo setup')
      expect(strip?.textContent).toContain('Set up')
      expect(strip?.textContent).toContain('dev')

      const finish = [...host.querySelectorAll('button')].find((b) => b.textContent === 'Finish') as HTMLButtonElement
      await act(async () => finish.click())
      const remove = [...host.querySelectorAll('button')].find((b) => b.textContent === 'Remove copy') as HTMLButtonElement
      await act(async () => remove.click())

      expect(vi.mocked(api.post)).toHaveBeenCalledWith(
        '/api/workspace-git',
        expect.objectContaining({ op: 'worktree_finish', repo: 'wt-feature-a' }),
      )
      expect(onRefresh).toHaveBeenCalled()
    } finally {
      act(() => root.unmount())
      host.remove()
    }
  })

  it('shows WorktreeScripts with copy label when All worktrees has one worktree alongside main', async () => {
    vi.mocked(api.post).mockResolvedValue({
      data: {
        read_from: 'main',
        commands: 'Actions:\n  checks: npm test',
        hash: 'h-1',
        approval: 'approved 2026-11-29',
        action_list: [{ name: 'checks', background: false }],
        jobs: [],
      },
    } as never)

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <GitReview
            workspacePath="Crew/example"
            sessionId="sess-1"
            tabId="tab-1"
            repos={[mainRepo, worktreeA]}
            recentRepos={[]}
            onRefresh={() => {}}
            onBrowse={() => {}}
           
          />,
        )
      })
      const strip = host.querySelector('[data-testid="worktree-scripts"]')
      expect(strip).not.toBeNull()
      expect(strip?.textContent).toContain('wt-feature-a')
    } finally {
      act(() => root.unmount())
      host.remove()
    }
  })

  it('shows Repo actions (without Set up or Finish) on a main checkout with commands, and stays quiet without them', async () => {
    vi.mocked(api.post).mockResolvedValueOnce({ data: { file: 'none', is_main: true, repository: 'web-app' } } as never)

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <GitReview
            workspacePath="Crew/example"
            sessionId="sess-1"
            tabId="tab-1"
            repos={[mainRepo]}
            recentRepos={[]}
            onRefresh={() => {}}
            onBrowse={() => {}}
           
          />,
        )
      })
      expect(host.querySelector('[data-testid="worktree-scripts"]')).toBeNull()
      expect(host.querySelector('[data-testid="worktree-hint"]')).toBeNull()

      // Main checkout with .agentworks/worktree.json shows Repo actions without Set up or Finish.
      vi.mocked(api.post).mockResolvedValueOnce({
        data: {
          is_main: true,
          read_from: 'main',
          commands: 'Actions:\n  dev (keeps running): npm run dev',
          hash: 'h-main',
          approval: 'approved 2026-11-29',
          has_setup: false,
          action_list: [{ name: 'dev', background: true }],
          jobs: [],
        },
      } as never)
      await act(async () => {
        root.render(
          <GitReview
            key="with-actions"
            workspacePath="Crew/example"
            sessionId="sess-1"
            tabId="tab-1"
            repos={[mainRepo]}
            recentRepos={[]}
            onRefresh={() => {}}
            onBrowse={() => {}}
           
          />,
        )
      })
      const strip = host.querySelector('[data-testid="worktree-scripts"]')
      expect(strip).not.toBeNull()
      expect(strip?.textContent).toContain('Repo actions')
      expect(strip?.textContent).toContain('dev')
      expect(strip?.textContent).not.toContain('Set up')
      expect(strip?.textContent).not.toContain('Finish')

      // Multiple ambiguous worktrees under All worktrees stays calm.
      vi.mocked(api.post).mockClear()
      await act(async () => {
        root.render(
          <GitReview
            workspacePath="Crew/example"
            sessionId="sess-1"
            tabId="tab-1"
            repos={[mainRepo, worktreeA, worktreeB]}
            recentRepos={[]}
            onRefresh={() => {}}
            onBrowse={() => {}}
           
          />,
        )
      })
      expect(host.querySelector('[data-testid="worktree-scripts"]')).toBeNull()
      expect(vi.mocked(api.post)).not.toHaveBeenCalled()
    } finally {
      act(() => root.unmount())
      host.remove()
    }
  })

  it('tags Not committed rows from this chat and from elsewhere (#5364)', async () => {
    vi.mocked(api.post).mockResolvedValue({ data: { file: 'none', is_main: true } } as never)
    vi.mocked(api.get).mockImplementation(async (_url, config) => {
      const params = (config as { params?: Record<string, unknown> })?.params ?? {}
      if (params.op === 'chat_checkouts') return { data: { checkouts: [{ root: 'web-app', name: 'web-app', branch: 'main', not_committed: 2, unpushed: 0, sync: 'up to date', files: ['src/prices.ts'], files_count: 1 }], outside: { count: 0, paths: [] }, replies: 1, pending: false } } as never
      return { data: {} } as never
    })
    const dirtyRepo: GitRepo = {
      ...mainRepo,
      files: [
        { path: 'src/prices.ts', status: 'modified', staged: false },
        { path: 'README.md', status: 'modified', staged: false },
      ],
    }
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<GitReview workspacePath="Crew/example" sessionId="sess-1" tabId="tab-1" repos={[dirtyRepo]} recentRepos={[]} onRefresh={() => {}} onBrowse={() => {}} />)
      })
      const rail = host.querySelector('[data-testid="changes-file-rail"]')!
      const rowFor = (name: string) => Array.from(rail.querySelectorAll('button')).find(button => button.textContent?.includes(name))!
      expect(rowFor('prices.ts').querySelector('[data-testid="row-source-chat"]')).not.toBeNull()
      expect(rowFor('README.md').querySelector('[data-testid="row-source-other"]')).not.toBeNull()
    } finally {
      act(() => root.unmount())
      host.remove()
    }
  })

  it('uses one compact toolbar without a duplicate Changes heading and toggles the side-by-side file rail', async () => {
    vi.mocked(api.post).mockResolvedValue({ data: { file: 'none', is_main: true } } as never)
    const dirtyRepo: GitRepo = {
      ...mainRepo,
      files: [
        { path: 'docs/DECISIONS.md', status: 'modified', staged: false },
        { path: 'frontend/src/App.tsx', status: 'added', staged: true },
      ],
    }
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <GitReview
            workspacePath="Crew/example"
            sessionId="sess-1"
            tabId="tab-1"
            repos={[dirtyRepo]}
            recentRepos={[]}
            onRefresh={() => {}}
            onBrowse={() => {}}
           
          />,
        )
      })
      // No redundant "Changes" title heading inside the Changes tab.
      expect(host.querySelector('h1, h2, h3')).toBeNull()
      expect(host.textContent).toContain('2 files')
      expect(host.querySelector('[data-testid="changes-file-rail"]')).not.toBeNull()
      expect(host.querySelector('[data-testid="changes-file-rail"]')?.textContent).toContain('DECISIONS.md')

      // Collapse and re-open the file rail from the merged diff header toggle.
      const toggle = host.querySelector('button[aria-label="Toggle file list"]') as HTMLButtonElement
      expect(toggle).not.toBeNull()
      await act(async () => toggle.click())
      expect(host.querySelector('[data-testid="changes-file-rail"]')).toBeNull()
      await act(async () => toggle.click())
      expect(host.querySelector('[data-testid="changes-file-rail"]')).not.toBeNull()
    } finally {
      act(() => root.unmount())
      host.remove()
    }
  })

  it('opens discoverable Setup & actions on main checkouts and multi-repo All worktrees via toolbar button', async () => {
    vi.mocked(api.post).mockResolvedValue({ data: { file: 'none', is_main: true, repository: 'web-app' } } as never)
    const secondMain: GitRepo = { root: 'docs-repo', branch: 'main', ahead: 0, behind: 0, unpushed: 0, files: [] }
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <GitReview
            workspacePath="Crew/example"
            sessionId="sess-1"
            tabId="tab-1"
            repos={[mainRepo, secondMain]}
            recentRepos={[]}
            onRefresh={() => {}}
            onBrowse={() => {}}
           
          />,
        )
      })
      // Calm at rest before clicking Setup & actions
      expect(host.querySelector('[data-testid="worktree-setup-empty"]')).toBeNull()

      const setupBtn = host.querySelector('[data-testid="changes-setup-actions-button"]') as HTMLButtonElement
      expect(setupBtn).not.toBeNull()
      await act(async () => setupBtn.click())

      expect(host.querySelector('[data-testid="worktree-setup-empty"]')).not.toBeNull()
      expect(host.querySelector('select[aria-label="Choose repo for setup"]')).not.toBeNull()
    } finally {
      act(() => root.unmount())
      host.remove()
    }
  })

  it('renders cleanly without crashing when repos is empty (#5774)', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <GitReview
            workspacePath="Crew/example"
            sessionId="sess-1"
            tabId="tab-1"
            repos={[]}
            recentRepos={[]}
            onRefresh={() => {}}
            onBrowse={() => {}}
          />,
        )
      })
      expect(host.querySelector('section[aria-label="Review changes"]')).not.toBeNull()
      expect(host.querySelector('[data-testid="changes-setup-actions-button"]')).toBeNull()
    } finally {
      act(() => root.unmount())
      host.remove()
    }
  })
})
