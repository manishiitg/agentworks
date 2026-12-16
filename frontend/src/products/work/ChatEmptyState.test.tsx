// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const mockYourComputerSummary = vi.fn()
const setupProject = vi.fn()
const pickOther = vi.fn()
const get = vi.fn()

vi.mock('../../services/api', async importOriginal => ({ ...await importOriginal<object>(), default: { get: (...args: unknown[]) => get(...args) } }))

vi.mock('../../stores/useAuthStore', () => ({
  useAuthStore: (selector: (s: { user?: { id?: string } }) => unknown) => selector({ user: { id: 'user-1' } }),
}))

const mockChatTabs: Record<string, unknown> = {}
vi.mock('../../stores/useChatStore', () => ({
  useChatStore: (selector: (s: { chatTabs: Record<string, unknown> }) => unknown) => selector({ chatTabs: mockChatTabs }),
}))

vi.mock('./teamApi', () => ({
  teamAgentFor: () => undefined,
  teamAgentForTab: () => undefined,
  useTeamTab: () => ({ view: null, error: null }),
}))

vi.mock('./ProjectWelcome', () => ({
  ProjectWelcome: () => null,
  useProjectWelcome: () => null,
}))

vi.mock('./FolderSetup', () => ({
  useProjectSetupImport: (projectId?: string, _label?: string, chats?: { connection?: string }) => { setupProject(projectId, chats?.connection); return ({ hasOwn: false, own: null, canPickOther: true, pickOther, open: vi.fn(), sheet: null }) },
}))

vi.mock('./YourComputerPanel', () => ({
  useYourComputerSummary: (...args: unknown[]) => mockYourComputerSummary(...args),
}))

import { ChatEmptyState } from './ChatEmptyState'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

describe('ChatEmptyState when Mac is offline', () => {
  let host: HTMLDivElement

  beforeEach(() => {
    host = document.createElement('div')
    document.body.appendChild(host)
    for (const key of Object.keys(mockChatTabs)) delete mockChatTabs[key]
    mockYourComputerSummary.mockReset()
  })

  afterEach(() => {
    host.remove()
  })

  it('shows a quiet Mac-offline state instead of the new-agent starter when mac_off', async () => {
    mockChatTabs['tab-mac'] = {
      tabId: 'tab-mac',
      name: 'Mobile & Remote Control',
      metadata: {
        agentProfileProjectId: 'proj-1',
        agentProfileChatLocation: 'mac',
        agentProfileIsDefaultAgent: false,
        agentProfileTabCanWrite: true,
      },
    }
    mockYourComputerSummary.mockReturnValue('mac_off')

    const root = createRoot(host)
    try {
      await act(async () => { root.render(<ChatEmptyState tabId="tab-mac" />) })
      expect(host.querySelector('[data-testid="mac-chat-offline-empty"]')).not.toBeNull()
      expect(host.textContent).toContain('Mobile & Remote Control')
      expect(host.textContent).toContain('Your Mac is offline')
      expect(host.textContent).not.toContain('What should this agent do?')
      expect(host.textContent).not.toContain('Give it a name')
    } finally {
      await act(async () => { root.unmount() })
    }
  })

  it('keeps the new-agent starter when the Mac is online', async () => {
    mockChatTabs['tab-mac'] = {
      tabId: 'tab-mac',
      name: 'New chat',
      metadata: {
        agentProfileProjectId: 'proj-1',
        agentProfileChatLocation: 'mac',
        agentProfileIsDefaultAgent: false,
        agentProfileTabCanWrite: true,
      },
    }
    mockYourComputerSummary.mockReturnValue('mac')

    const root = createRoot(host)
    try {
      await act(async () => { root.render(<ChatEmptyState tabId="tab-mac" />) })
      expect(host.querySelector('[data-testid="mac-chat-offline-empty"]')).toBeNull()
      expect(host.textContent).toContain('What should this agent do?')
      expect(host.textContent).toContain('Give it a name')
    } finally {
      await act(async () => { root.unmount() })
    }
  })

  // #6764: a machine chat's start options read and import the machine project's folder, over the machine (#7241).
  it('starts a machine chat from its own project there, not the Mac project', async () => {
    const place = { id: 'machine-proj', name: 'ai-work', connection: 'conn-1', kind: 'ssh', machineName: 'devbox' }
    mockChatTabs['tab-ssh'] = { tabId: 'tab-ssh', name: 'New chat', metadata: { agentProfileProjectId: 'proj-1', agentProfileTabCanWrite: true, agentProfileOnlineProject: place } }
    get.mockResolvedValue({ data: { can_import_local_chats: false, can_import_other_chats: true } })
    const root = createRoot(host)
    try {
      await act(async () => { root.render(<ChatEmptyState tabId="tab-ssh" canImportChat={false} />) })
      expect(setupProject).toHaveBeenLastCalledWith('machine-proj', 'conn-1')
      expect(get.mock.calls[0][1].params.project_id).toBe('machine-proj')
      // No chats in its own folder: Bring in a folder picks another folder on the machine.
      const button = [...host.querySelectorAll('button')].find(item => item.textContent?.includes('Bring in a folder'))
      await act(async () => { button!.click() })
      expect(pickOther).toHaveBeenCalled()
    } finally {
      await act(async () => { root.unmount() })
    }
  })

  it('shows No messages yet instead of Send a message to start on read-only peer tabs (#8602)', async () => {
    mockChatTabs['tab-peer'] = {
      tabId: 'tab-peer',
      name: 'Peer agent',
      metadata: {
        agentProfileProjectId: 'proj-1',
        agentProfileIsDefaultAgent: false,
        agentProfileTabCanWrite: false,
      },
    }
    const root = createRoot(host)
    try {
      await act(async () => { root.render(<ChatEmptyState tabId="tab-peer" />) })
      expect(host.textContent).toContain('Peer agent')
      expect(host.textContent).toContain('No messages yet.')
      expect(host.textContent).not.toContain('Send a message to start.')
    } finally {
      await act(async () => { root.unmount() })
    }
  })
})
