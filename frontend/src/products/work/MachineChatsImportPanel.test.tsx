// @vitest-environment happy-dom
import { act, type ReactElement } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { MachineChatsImportPanel } from './MachineChatsImportPanel'
import { SidebarClaudeSessions } from '../../components/workspace/SidebarClaudeSessions'

const mockApi = vi.hoisted(() => ({
  get: vi.fn(),
  post: vi.fn(),
}))

const mockRefresh = vi.hoisted(() => vi.fn().mockResolvedValue(undefined))
const mockCreateProject = vi.hoisted(() => vi.fn().mockResolvedValue({ id: 'proj-created-1' }))
const mockConnections = vi.hoisted(() => ({
  current: [] as Array<{ id: string; name: string; kind?: string; ssh_state?: string }>,
}))

vi.mock('../../services/api', () => ({
  default: mockApi,
  agentApi: { createProductProject: mockCreateProject },
}))

vi.mock('../../stores/useConnectedWorkStore', () => ({
  useConnectedWorkStore: Object.assign(
    (selector: (state: { connections: typeof mockConnections.current }) => unknown) => selector({ connections: mockConnections.current }),
    { getState: () => ({ connections: mockConnections.current, refresh: mockRefresh }) },
  ),
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

let root: Root | null = null
let host: HTMLDivElement | null = null

async function renderInto(element: ReactElement) {
  host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)
  await act(async () => {
    root!.render(element)
  })
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
  })
  return host
}

afterEach(async () => {
  if (root) {
    await act(async () => { root?.unmount() })
    root = null
  }
  if (host) {
    host.remove()
    host = null
  }
  mockApi.get.mockReset()
  mockApi.post.mockReset()
  mockRefresh.mockClear()
  mockCreateProject.mockClear()
  mockConnections.current = []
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

    const el = await renderInto(<MachineChatsImportPanel connectionId="ssh-gpu" machineName="gpu-box" online />)
    expect(el.textContent).toContain('api-service')
    expect(el.textContent).toContain('Existing project')
    expect(el.textContent).toContain('New project on gpu-box')

    const importBtn = Array.from(el.querySelectorAll('button')).find(b => b.textContent?.includes('Import 3 chats'))
    expect(importBtn).toBeTruthy()

    await act(async () => {
      importBtn!.click()
      await Promise.resolve()
      await Promise.resolve()
    })

    expect(el.querySelector('[data-testid="machine-chats-synced"]')).toBeTruthy()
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

  it('shows offline banner with reconnect action when machine is unreachable', async () => {
    const onReconnect = vi.fn()
    const el = await renderInto(<MachineChatsImportPanel connectionId="ssh-gpu" machineName="gpu-box" online={false} onReconnect={onReconnect} />)
    expect(el.querySelector('[data-testid="machine-chats-offline"]')).toBeTruthy()
    expect(el.textContent).toContain('gpu-box is offline')
    const btn = Array.from(el.querySelectorAll('button')).find(b => b.textContent === 'Reconnect')
    expect(btn).toBeTruthy()
    await act(async () => { btn!.click() })
    expect(onReconnect).toHaveBeenCalled()
  })

  it('shows empty state when no unimported chats exist', async () => {
    mockApi.get.mockResolvedValueOnce({
      data: { window_days: 14, total_chats: 0, already_imported: 2, folders: [] },
    })
    const el = await renderInto(<MachineChatsImportPanel connectionId="ssh-gpu" machineName="gpu-box" online />)
    expect(el.querySelector('[data-testid="machine-chats-empty"]')).toBeTruthy()
    expect(el.textContent).toContain('No unimported chats found on gpu-box')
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

    const el = await renderInto(
      <SidebarClaudeSessions
        projects={[
          { id: 'proj-mac', name: 'ai-work', group: 'pinned', machineName: 'This Mac', isSSH: false },
          { id: 'proj-ssh-api', name: 'api-service', group: 'all', connectionId: 'ssh-gpu', machineName: 'gpu-box', isSSH: true },
        ]}
      />,
    )

    expect(el.textContent).toContain('Fix billing retry race')
    expect(el.textContent).toContain('On gpu-box')

    const sessionBtn = Array.from(el.querySelectorAll('button')).find(b => b.textContent?.includes('Fix billing retry race'))
    expect(sessionBtn).toBeTruthy()
    await act(async () => { sessionBtn!.click() })

    const sshOption = Array.from(el.querySelectorAll('button')).find(b => b.textContent?.includes('api-service'))
    expect(sshOption).toBeTruthy()
    expect(sshOption!.textContent).toContain('gpu-box')

    await act(async () => {
      sshOption!.click()
      await Promise.resolve()
      await Promise.resolve()
    })

    expect(mockApi.post).toHaveBeenCalledWith(
      '/api/agent-profiles/work/claude-sessions',
      { session_id: 'cse_live_1', project_id: 'proj-ssh-api', connection_id: 'ssh-gpu' },
      { connection: 'local' },
    )
  })

  it('shows a 1-click Import button in From Claude Code that opens machine import and imports live sessions', async () => {
    mockConnections.current = [{ id: 'ssh-gpu', name: 'gpu-box', kind: 'ssh', ssh_state: 'online' }]
    mockApi.get.mockImplementation((url: string) => {
      if (url === '/api/agent-profiles/work/claude-sessions') {
        return Promise.resolve({
          data: {
            sessions: [
              {
                session_id: 'cse_live_ssh',
                title: 'Eval batch OOM debug',
                state: 'working',
                updated_at: new Date().toISOString(),
                project_id: 'from_claude_code',
                host_name: 'gpu-box',
                host_connection_id: 'ssh-gpu',
                folder: '/home/dev/work/ml-trainer',
                folder_here: false,
                url: 'https://claude.ai/code/session_live_ssh',
              },
            ],
            archived: 0,
          },
        })
      }
      return Promise.resolve({
        data: { window_days: 14, total_chats: 0, already_imported: 0, folders: [] },
      })
    })
    mockApi.post.mockResolvedValueOnce({ data: { sessions: [], archived: 0 } })

    const el = await renderInto(<SidebarClaudeSessions projects={[]} />)
    const importBtn = el.querySelector('[data-testid="sidebar-claude-import-btn"]') as HTMLButtonElement | null
    expect(importBtn).toBeTruthy()

    await act(async () => {
      importBtn!.click()
      await Promise.resolve()
      await Promise.resolve()
    })

    const modal = document.body.querySelector('[data-testid="sidebar-claude-import-modal"]')
    expect(modal).toBeTruthy()
    expect(modal!.textContent).toContain('gpu-box')
    expect(modal!.textContent).toContain('This Mac')

    const importLiveBtn = Array.from(modal!.querySelectorAll('button')).find(b => b.textContent?.includes('Import 1 live'))
    expect(importLiveBtn).toBeTruthy()
    await act(async () => {
      importLiveBtn!.click()
      await Promise.resolve()
      await Promise.resolve()
    })

    expect(mockCreateProject).toHaveBeenCalledWith(
      'work',
      { name: '', purpose: '', root_path: '/home/dev/work/ml-trainer' },
      'ssh-gpu',
    )
    expect(mockApi.post).toHaveBeenCalledWith(
      '/api/agent-profiles/work/claude-sessions',
      { session_id: 'cse_live_ssh', project_id: 'proj-created-1', connection_id: 'ssh-gpu' },
      { connection: 'local' },
    )
  })

  it('shows Cloud, Terminal, VS Code, and SSH origin badges cleanly (#8825)', async () => {
    mockApi.get.mockResolvedValueOnce({
      data: {
        archived: 0,
        sessions: [
          {
            session_id: 'cse_cloud',
            title: 'Cloud PR review',
            state: 'idle',
            updated_at: '2026-12-17T10:00:00Z',
            project_id: 'from_claude_code',
            environment_kind: 'anthropic_cloud',
            origin: 'web_claude_ai',
            surface: 'cloud',
            folder_here: false,
            url: 'https://claude.ai/code/session_cloud',
          },
          {
            session_id: 'cse_vscode',
            title: 'VS Code refactor',
            state: 'working',
            updated_at: '2026-12-17T10:01:00Z',
            project_id: 'from_claude_code',
            environment_kind: 'bridge',
            origin: 'claude_code_vscode',
            surface: 'vscode',
            folder_here: false,
            url: 'https://claude.ai/code/session_vscode',
          },
          {
            session_id: 'cse_term',
            title: 'Local terminal debug',
            state: 'idle',
            updated_at: '2026-12-17T10:02:00Z',
            project_id: 'from_claude_code',
            environment_kind: 'bridge',
            origin: 'claude_code_cli',
            surface: 'terminal',
            folder_here: false,
            url: 'https://claude.ai/code/session_term',
          },
          {
            session_id: 'cse_ssh',
            title: 'GPU training run',
            state: 'working',
            updated_at: '2026-12-17T10:03:00Z',
            project_id: 'from_claude_code',
            environment_kind: 'bridge',
            origin: 'claude_code_cli',
            surface: 'terminal',
            host_name: 'gpu-box',
            host_connection_id: 'ssh-gpu',
            folder: '/home/dev/ml',
            folder_here: false,
            url: 'https://claude.ai/code/session_ssh',
          },
        ],
      },
    })

    const el = await renderInto(<SidebarClaudeSessions projects={[]} />)
    const cloudBadge = el.querySelector('[data-testid="claude-session-badge-cse_cloud"]')
    const vscodeBadge = el.querySelector('[data-testid="claude-session-badge-cse_vscode"]')
    const termBadge = el.querySelector('[data-testid="claude-session-badge-cse_term"]')
    const sshBadge = el.querySelector('[data-testid="claude-session-badge-cse_ssh"]')

    expect(cloudBadge?.getAttribute('data-origin-kind')).toBe('cloud')
    expect(cloudBadge?.textContent).toContain('Cloud')
    expect(vscodeBadge?.getAttribute('data-origin-kind')).toBe('vscode')
    expect(vscodeBadge?.textContent).toContain('VS Code')
    expect(termBadge?.getAttribute('data-origin-kind')).toBe('terminal')
    expect(termBadge?.textContent).toContain('Terminal')
    expect(sshBadge?.getAttribute('data-origin-kind')).toBe('ssh')
    expect(sshBadge?.textContent).toContain('SSH · gpu-box')
    expect(el.textContent).toContain('On gpu-box · Terminal')
  })
})
