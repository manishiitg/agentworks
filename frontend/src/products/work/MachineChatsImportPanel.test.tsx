// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MachineChatsImportPanel } from './MachineChatsImportPanel'
import { SidebarClaudeSessions } from '../../components/workspace/SidebarClaudeSessions'

const mockApi = vi.hoisted(() => ({
  get: vi.fn(),
  post: vi.fn(),
}))

const mockRefresh = vi.hoisted(() => vi.fn().mockResolvedValue(undefined))

vi.mock('../../services/api', () => ({
  default: mockApi,
  agentApi: { createProductProject: vi.fn() },
}))

vi.mock('../../stores/useConnectedWorkStore', () => ({
  useConnectedWorkStore: { getState: () => ({ refresh: mockRefresh }) },
}))

afterEach(() => {
  cleanup()
  mockApi.get.mockReset()
  mockApi.post.mockReset()
  mockRefresh.mockClear()
})

describe('MachineChatsImportPanel (#8767)', () => {
  it('lists existing and new folders and imports selected folders in one click', async () => {
    mockApi.get.mockResolvedValueOnce({
      data: {
        window_days: 14,
        total_chats: 3,
        already_imported: 1,
        folders: [
          {
            path: '/home/dev/work/api-service',
            name: 'api-service',
            existing_project: true,
            project_id: 'proj-api',
            already_imported: 1,
            chats: [
              { id: 'c1', provider: 'claude-code', account: 'Local', title: 'Fix billing retry race', updated_at: new Date().toISOString() },
            ],
          },
          {
            path: '/home/dev/work/ml-trainer',
            name: 'ml-trainer',
            existing_project: false,
            already_imported: 0,
            chats: [
              { id: 'c2', provider: 'claude-code', account: 'Local', title: 'Eval batch OOM debug', updated_at: new Date().toISOString() },
              { id: 'c3', provider: 'codex-cli', account: 'Local', title: 'Dataset sharding', updated_at: new Date().toISOString() },
            ],
          },
        ],
      },
    })
    mockApi.post.mockResolvedValueOnce({
      data: {
        created_projects: 1,
        imported_chats: 3,
        skipped_duplicates: 0,
        project_ids: ['proj-api', 'proj-ml'],
        errors: [],
      },
    })

    render(<MachineChatsImportPanel connectionId="ssh-gpu" machineName="gpu-box" online />)

    await waitFor(() => expect(screen.getByText('api-service')).toBeTruthy())
    expect(screen.getByText('Existing project')).toBeTruthy()
    expect(screen.getByText('New project on gpu-box')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Import 3 chats' })).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'Import 3 chats' }))

    await waitFor(() => expect(screen.getByTestId('machine-chats-synced')).toBeTruthy())
    expect(mockApi.post).toHaveBeenCalledWith(
      '/api/agent-profiles/work/machine-chats',
      expect.objectContaining({
        include_new_projects: true,
        folders: [
          { path: '/home/dev/work/api-service', project_id: 'proj-api', chat_ids: ['c1'] },
          { path: '/home/dev/work/ml-trainer', chat_ids: ['c2', 'c3'] },
        ],
      }),
      { connection: 'ssh-gpu' },
    )
    expect(mockRefresh).toHaveBeenCalledWith(true)
  })

  it('shows offline banner with reconnect action when machine is unreachable', () => {
    const onReconnect = vi.fn()
    render(<MachineChatsImportPanel connectionId="ssh-gpu" machineName="gpu-box" online={false} onReconnect={onReconnect} />)
    expect(screen.getByTestId('machine-chats-offline')).toBeTruthy()
    expect(screen.getByText('gpu-box is offline')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Reconnect' }))
    expect(onReconnect).toHaveBeenCalled()
  })

  it('shows empty state when no unimported chats exist', async () => {
    mockApi.get.mockResolvedValueOnce({
      data: { window_days: 14, total_chats: 0, already_imported: 2, folders: [] },
    })
    render(<MachineChatsImportPanel connectionId="ssh-gpu" machineName="gpu-box" online />)
    await waitFor(() => expect(screen.getByTestId('machine-chats-empty')).toBeTruthy())
    expect(screen.getByText('No unimported chats found on gpu-box')).toBeTruthy()
  })
})

describe('SidebarClaudeSessions with SSH machine projects (#8767)', () => {
  it('lists both Mac and SSH machine projects with machine labels and sends connection_id on placement', async () => {
    mockApi.get.mockResolvedValueOnce({
      data: {
        sessions: [
          {
            session_id: 'cse_live_1',
            title: 'Fix billing retry race',
            state: 'working',
            updated_at: new Date().toISOString(),
            project_id: 'from_claude_code',
            host_name: 'gpu-box',
            folder: '/home/dev/work/api-service',
            folder_here: false,
            url: 'https://claude.ai/code/session_live_1',
          },
        ],
        archived: 0,
      },
    })
    mockApi.post.mockResolvedValueOnce({ data: { sessions: [], archived: 0 } })

    render(
      <SidebarClaudeSessions
        projects={[
          { id: 'proj-mac', name: 'ai-work', group: 'pinned', machineName: 'This Mac', isSSH: false },
          { id: 'proj-ssh-api', name: 'api-service', group: 'all', connectionId: 'ssh-gpu', machineName: 'gpu-box', isSSH: true },
        ]}
      />,
    )

    await waitFor(() => expect(screen.getByText('Fix billing retry race')).toBeTruthy())
    expect(screen.getByText('On gpu-box')).toBeTruthy()

    fireEvent.click(screen.getByText('Fix billing retry race'))
    const search = screen.getByLabelText('Search projects')
    fireEvent.change(search, { target: { value: 'gpu-box' } })

    const sshOption = screen.getByRole('button', { name: /api-service/ })
    expect(sshOption.textContent).toContain('gpu-box')
    fireEvent.click(sshOption)

    await waitFor(() => {
      expect(mockApi.post).toHaveBeenCalledWith(
        '/api/agent-profiles/work/claude-sessions',
        { session_id: 'cse_live_1', project_id: 'proj-ssh-api', connection_id: 'ssh-gpu' },
        { connection: 'local' },
      )
    })
  })
})
