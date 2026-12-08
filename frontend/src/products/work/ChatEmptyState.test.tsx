// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const mockYourComputerSummary = vi.fn()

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
  useProjectSetupImport: () => ({ hasOwn: false, own: null, canPickOther: false, pickOther: undefined, open: vi.fn(), sheet: null }),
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
})
