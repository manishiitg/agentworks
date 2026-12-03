// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const { mockApi } = vi.hoisted(() => ({
  mockApi: {
    diff: vi.fn(),
    log: vi.fn(),
    commit: vi.fn(),
    branchDiff: vi.fn(),
    act: vi.fn(),
    versionHistorySave: vi.fn(),
    versionHistoryRestore: vi.fn(),
    versionHistorySettings: vi.fn(),
    versionHistoryBackupEnable: vi.fn(),
    versionHistoryBackupSync: vi.fn(),
  },
}))

vi.mock('../../services/workspaceGit', () => ({
  workspaceGitApi: mockApi,
  gitActionError: (e: unknown) => (e instanceof Error ? e.message : 'Git error'),
}))

vi.mock('./ReplyFileViewer', () => ({
  ReplyFileViewer: ({ selection }: { selection: { change: { path: string } } }) => (
    <div data-testid="mock-diff-viewer">{selection.change.path}</div>
  ),
}))

import { VersionHistoryPanel } from './VersionHistoryPanel'
import type { GitRepo, VersionHistoryStatus } from '../../services/workspaceGit'

const baseRepo: GitRepo = {
  root: '',
  branch: 'main',
  ahead: 0,
  behind: 0,
  unpushed: 0,
  files: [
    { path: 'Q4-proposal.md', status: 'modified', worktree_status: 'modified' },
  ],
}

const baseStatus: VersionHistoryStatus = {
  state: 'simple',
  folder_name: 'Q4-Launch',
  auto_save: true,
  version_count: 2,
  unsaved_count: 1,
  latest_title: 'Before client review',
  latest_at: Math.floor(Date.now() / 1000) - 600,
  github_connected: true,
  github_login: 'alex-owner',
  can_write: true,
  has_history_config: true,
}

async function flush() {
  await act(async () => { await Promise.resolve() })
  await act(async () => { await Promise.resolve() })
}

describe('VersionHistoryPanel', () => {
  beforeEach(() => {
    ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
    vi.clearAllMocks()
    mockApi.log.mockResolvedValue([
      { hash: '1111111111111111111111111111111111111111', author: 'alex', date: new Date().toISOString(), subject: 'Before client review', refs: [] },
      { hash: '0000000000000000000000000000000000000000', author: 'alex', date: new Date().toISOString(), subject: 'Version history turned on', refs: [] },
    ])
    mockApi.commit.mockResolvedValue({
      hash: '1111111111111111111111111111111111111111',
      parent: '0000000000000000000000000000000000000000',
      author: 'alex',
      date: new Date().toISOString(),
      subject: 'Before client review',
      files: [{ path: 'Q4-proposal.md', status: 'modified', added: 2, removed: 1 }],
    })
    mockApi.versionHistorySave.mockResolvedValue({ ok: true, version_history: { ...baseStatus, unsaved_count: 0, version_count: 3 } })
    mockApi.versionHistoryRestore.mockResolvedValue({ ok: true, version_history: { ...baseStatus, version_count: 4 } })
    mockApi.versionHistorySettings.mockResolvedValue({ ok: true, version_history: { ...baseStatus, state: 'git' } })
    mockApi.versionHistoryBackupEnable.mockResolvedValue({
      ok: true,
      backup_synced: true,
      version_history: { ...baseStatus, backup_repo: 'alex-owner/q4-launch', backup_pending: 0 },
    })
  })

  it('saves a labeled version from the Unsaved tab', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    const onStatusChange = vi.fn()

    await act(async () => {
      root.render(
        <VersionHistoryPanel
          workspacePath="Crew/q4"
          sessionId="s1"
          tabId="t1"
          repo={baseRepo}
          status={baseStatus}
          onStatusChange={onStatusChange}
          onRefresh={vi.fn()}
          onBrowse={vi.fn()}
          renderChat={() => <div>chat</div>}
        />,
      )
    })

    expect(host.textContent).toContain('Unsaved (1)')
    expect(host.querySelector('[data-testid="mock-diff-viewer"]')?.textContent).toBe('Q4-proposal.md')

    await act(async () => {
      host.querySelector<HTMLButtonElement>('[data-testid="vh-save-version-button"]')!.click()
    })
    const input = host.querySelector<HTMLInputElement>('input[aria-label="Version note"]')!
    expect(input).not.toBeNull()
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!
      setter.call(input, 'Ready for finance')
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    const saveNow = [...host.querySelectorAll('button')].find(b => b.textContent === 'Save now')!
    await act(async () => { saveNow.click() })
    await flush()

    expect(mockApi.versionHistorySave).toHaveBeenCalledWith('Crew/q4', { message: 'Ready for finance', sync: false })
    expect(onStatusChange).toHaveBeenCalled()
    act(() => root.unmount())
  })

  it('shows undoable restore confirmation in History and enables Private online backup', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)

    await act(async () => {
      root.render(
        <VersionHistoryPanel
          workspacePath="Crew/q4"
          sessionId="s1"
          tabId="t1"
          repo={baseRepo}
          status={baseStatus}
          initialTab="history"
          onStatusChange={vi.fn()}
          onRefresh={vi.fn()}
          onBrowse={vi.fn()}
          renderChat={() => <div>chat</div>}
        />,
      )
    })
    await flush()

    expect(host.textContent).toContain('Before client review')
    await act(async () => {
      host.querySelector<HTMLButtonElement>('[data-testid="vh-restore-version-button"]')!.click()
    })
    expect(host.querySelector('[data-testid="vh-restore-confirm"]')?.textContent).toContain('save your current files as a new restore point first')
    await act(async () => {
      host.querySelector<HTMLButtonElement>('[data-testid="vh-confirm-restore-button"]')!.click()
    })
    await flush()
    expect(mockApi.versionHistoryRestore).toHaveBeenCalledWith('Crew/q4', '1111111111111111111111111111111111111111', undefined)

    // Open Online backup tab and turn on private backup.
    await act(async () => {
      host.querySelector<HTMLButtonElement>('[data-testid="vh-backup-tab-button"]')!.click()
    })
    expect(host.textContent).toContain('Online backup (Private)')
    await act(async () => {
      host.querySelector<HTMLButtonElement>('[data-testid="vh-backup-enable-button"]')!.click()
    })
    await flush()
    expect(mockApi.versionHistoryBackupEnable).toHaveBeenCalledWith('Crew/q4')

    // Settings drawer allows switching to full Git view.
    await act(async () => {
      host.querySelector<HTMLButtonElement>('[data-testid="vh-settings-button"]')!.click()
    })
    await act(async () => {
      host.querySelector<HTMLButtonElement>('[data-testid="vh-switch-git-button"]')!.click()
    })
    await flush()
    expect(mockApi.versionHistorySettings).toHaveBeenCalledWith('Crew/q4', { mode: 'git' })

    act(() => root.unmount())
  })
})
