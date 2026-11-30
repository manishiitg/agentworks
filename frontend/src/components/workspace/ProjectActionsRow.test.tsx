// @vitest-environment jsdom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ProjectActionsRow, parseWorktreeRepoActions } from './ProjectActionsRow'
import { OPEN_DEV_PREVIEW_EVENT, workspaceGitApi, type ProjectWorktreeJob, type WorktreeRepo } from '../../services/workspaceGit'

;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

vi.mock('./WorktreeScripts', () => ({
  draftInActiveChat: vi.fn().mockResolvedValue(undefined),
}))

describe('parseWorktreeRepoActions', () => {
  it('parses background and foreground actions from worktreeConfig.text() output', () => {
    const text = [
      'Setup:',
      '  npm install',
      'Actions:',
      '  build: npm run build',
      '  dev (keeps running): npm run dev -- --port 5173',
      '  test: npm test',
      'Teardown:',
      '  rm -rf .vite',
    ].join('\n')
    expect(parseWorktreeRepoActions(text)).toEqual([
      { name: 'build', background: false, command: 'npm run build' },
      { name: 'dev', background: true, command: 'npm run dev -- --port 5173' },
      { name: 'test', background: false, command: 'npm test' },
    ])
  })

  it('returns empty list when commands has no Actions section', () => {
    expect(parseWorktreeRepoActions('Setup:\n  npm install')).toEqual([])
    expect(parseWorktreeRepoActions('')).toEqual([])
  })
})

describe('ProjectActionsRow', () => {
  let host: HTMLDivElement

  beforeEach(() => {
    localStorage.clear()
    host = document.createElement('div')
    document.body.appendChild(host)
  })

  afterEach(() => {
    vi.restoreAllMocks()
    host.remove()
  })

  it('shows multi-repo actions, running Preview chip, Stop, Run, and unconfigured count', async () => {
    const repos: WorktreeRepo[] = [
      {
        root: 'web-app',
        name: 'web-app',
        has_file: true,
        commands: 'Actions:\n  dev (keeps running): npm run dev\n  build: npm run build',
        hash: 'hash-web',
        approval: 'approved',
        copies: 0,
      },
      {
        root: 'api-server',
        name: 'api-server',
        has_file: false,
        approval: 'none',
        copies: 0,
      },
    ]
    const jobs: ProjectWorktreeJob[] = [
      {
        id: 'job-dev',
        name: 'dev',
        state: 'running',
        background: true,
        port: 5173,
        ready: true,
        url: 'http://localhost:5173',
        repo: 'web-app',
        worktree_name: 'web-app',
        is_main: true,
      },
    ]

    vi.spyOn(workspaceGitApi, 'worktreeRepos').mockResolvedValue(repos)
    vi.spyOn(workspaceGitApi, 'worktreeJobs').mockResolvedValue(jobs)
    const runSpy = vi.spyOn(workspaceGitApi, 'worktree').mockResolvedValue({ id: 'job-build', state: 'done' })
    const previewEvents: unknown[] = []
    const onPreview = (e: Event) => previewEvents.push((e as CustomEvent).detail)
    window.addEventListener(OPEN_DEV_PREVIEW_EVENT, onPreview)

    const root = createRoot(host)
    await act(async () => {
      root.render(
        <ProjectActionsRow
          workspacePath="Crew/demo"
          storageKey="test.actions.multi"
          onOpenRepositories={() => {}}
        />,
      )
    })

    expect(host.textContent).toContain('Actions')
    expect(host.textContent).toContain('1 running')
    expect(host.textContent).toContain('web-app')
    expect(host.textContent).toContain('1 repo without actions')
    expect(host.querySelector('[data-testid="rm-action-preview-web-app-dev"]')?.textContent).toContain(':5173 · Preview')

    act(() => {
      host.querySelector<HTMLButtonElement>('[data-testid="rm-action-preview-web-app-dev"]')!.click()
    })
    expect(previewEvents).toEqual([{ repo: 'web-app', jobId: 'job-dev' }])

    await act(async () => {
      host.querySelector<HTMLButtonElement>('[data-testid="rm-action-run-web-app-build"]')!.click()
    })
    expect(runSpy).toHaveBeenCalledWith('Crew/demo', 'web-app', 'worktree_run', { name: 'build' })

    window.removeEventListener(OPEN_DEV_PREVIEW_EVENT, onPreview)
    act(() => root.unmount())
  })

  it('supports inline approval for unapproved repos', async () => {
    const repo: WorktreeRepo = {
      root: 'mobile-app',
      name: 'mobile-app',
      has_file: true,
      commands: 'Actions:\n  dev (keeps running): npx expo start',
      hash: 'hash-mobile',
      approval: 'not_approved',
      copies: 0,
    }
    vi.spyOn(workspaceGitApi, 'worktreeRepos').mockResolvedValue([repo])
    vi.spyOn(workspaceGitApi, 'worktreeJobs').mockResolvedValue([])
    const approveSpy = vi.spyOn(workspaceGitApi, 'worktreeRepoAction').mockResolvedValue({ ...repo, approval: 'approved' })

    const root = createRoot(host)
    await act(async () => {
      root.render(<ProjectActionsRow workspacePath="Crew/demo" storageKey="test.actions.approve" />)
    })

    expect(host.textContent).toContain('Needs approval')
    act(() => {
      host.querySelector<HTMLButtonElement>('[data-testid="rm-actions-approve-mobile-app"]')!.click()
    })
    expect(host.querySelector('[data-testid="rm-actions-approval-card-mobile-app"]')?.textContent).toContain('npx expo start')

    await act(async () => {
      host.querySelector<HTMLButtonElement>('[data-testid="rm-actions-confirm-approve-mobile-app"]')!.click()
    })
    expect(approveSpy).toHaveBeenCalledWith('Crew/demo', 'mobile-app', 'worktree_approve', 'hash-mobile')
    act(() => root.unmount())
  })

  it('stays closed by default with Off detail when no repo has worktree.json yet', async () => {
    vi.spyOn(workspaceGitApi, 'worktreeRepos').mockResolvedValue([
      { root: 'web-app', name: 'web-app', has_file: false, approval: 'none', copies: 0 },
    ])
    vi.spyOn(workspaceGitApi, 'worktreeJobs').mockResolvedValue([])

    const root = createRoot(host)
    await act(async () => {
      root.render(<ProjectActionsRow workspacePath="Crew/demo" storageKey="test.actions.empty" />)
    })

    expect(host.textContent).toContain('Off')
    expect(host.querySelector('[data-testid="rm-actions-empty"]')).toBeNull()

    act(() => {
      host.querySelector<HTMLButtonElement>('button')!.click()
    })
    expect(host.querySelector('[data-testid="rm-actions-empty"]')?.textContent).toContain('Ask agent to set up')
    act(() => root.unmount())
  })

  it('renders nothing quietly on managed non-linked folders (403 local folder only)', async () => {
    vi.spyOn(workspaceGitApi, 'worktreeRepos').mockRejectedValue({
      response: { status: 403, data: { error: 'Repo setup commands run only in a project that works in a folder on this computer.' } },
    })
    vi.spyOn(workspaceGitApi, 'worktreeJobs').mockResolvedValue([])

    const root = createRoot(host)
    await act(async () => {
      root.render(<ProjectActionsRow workspacePath="Crew/managed" storageKey="test.actions.managed" />)
    })

    expect(host.querySelector('[data-testid="rm-project-actions"]')).toBeNull()
    act(() => root.unmount())
  })
})
