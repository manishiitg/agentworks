// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { agentApi } from '../../services/api'
import { useAuthStore } from '../../stores/useAuthStore'
import { useChatStore } from '../../stores/useChatStore'
import { openAgentTab } from '../../utils/openAgentTab'
import { sendWorkspacePaneMessageToChat } from '../../utils/workspacePaneChat'
import { AskButton } from './TeamTab'
import { openTeamSetupChat } from './teamSetupChat'

vi.mock('./teamApi', () => ({
  useTeamTab: () => ({
    target: { project: 'proj-1' },
    view: {
      team: { on: false, name: 'Acme', folder: { folders: [] } },
      people: [],
      agents: [],
      asks: {
        team: 'Look at this project Team and help me set it up.',
        shares: 'Show me what this project shares now.',
        mac: 'Check Remote Control for this project.',
      },
    },
  }),
}))
vi.mock('../../utils/openAgentTab', () => ({ openAgentTab: vi.fn() }))
vi.mock('../../utils/activateTab', () => ({ activateTab: vi.fn() }))
vi.mock('../../utils/workspacePaneChat', () => ({
  CHAT_FOCUS_COMPOSER_EVENT: 'chat-focus-composer',
  sendWorkspacePaneMessageToChat: vi.fn(() => Promise.resolve()),
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

describe('Team setup from chat (#7309)', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    vi.clearAllMocks()
    useChatStore.setState({ activeTabId: null, chatTabs: {}, tabEvents: {} })
    useAuthStore.setState({ user: null })
  })

  it('opens a fresh dedicated Team setup chat instead of reusing an active imported work conversation and logs IDs without content', async () => {
    useAuthStore.setState({ user: { id: 'owner-1', username: 'owner' } as never })
    const importedTabId = 'tab-imported-work'
    const importedSessionId = 'sess-imported-work'
    useChatStore.setState({
      activeTabId: importedTabId,
      chatTabs: {
        [importedTabId]: {
          tabId: importedTabId,
          name: 'Imported bugfix work',
          sessionId: importedSessionId,
          createdAt: 1,
          lastAccessedAt: 100,
          metadata: {
            mode: 'multi-agent',
            agentProfileId: 'work',
            agentProfileProjectId: 'proj-1',
            agentProfileWorkspace: 'Crew/proj-1',
            agentProfileFilesPath: 'Crew/proj-1/_files',
            agentProfileConversationKey: 'proj-1:chat:imported1',
            agentProfileConversationId: 'conv-imported-1',
            agentProfileTabOwnerID: 'owner-1',
            agentProfileTabCanWrite: true,
            agentProfileBuilder: false,
            agentProfileChatModelOverride: true,
          },
        } as never,
      },
      tabEvents: {
        [importedSessionId]: [{ id: 'ev-1', type: 'user_message', data: { content: 'Existing imported task' } } as never],
      },
    })

    const resolveSpy = vi.spyOn(agentApi, 'resolveAgentProfileConversation').mockImplementation(async (_profile, body) => ({
      conversation_key: body.conversation_key,
      conversation_id: 'conv-fresh-team-setup',
      session_id: 'sess-fresh-team-setup',
      can_write: true,
      tab_owner_id: 'owner-1',
      tab_owner_name: 'owner',
    }) as never)
    const infoSpy = vi.spyOn(console, 'info').mockImplementation(() => {})

    const result = await openTeamSetupChat('proj-1', 'Look at this project Team and help me set it up.', 'team_setup_ask')
    expect(result).not.toBeNull()
    expect(result!.tabId).not.toBe(importedTabId)
    expect(result!.sessionId).toBe('sess-fresh-team-setup')
    expect(result!.conversationKey).toMatch(/^proj-1:chat:/)
    expect(result!.conversationKey).not.toBe('proj-1:chat:imported1')

    // Server was asked for an explicitly named fresh chat (no trigger='new_agent' reuse, no opened_from).
    expect(resolveSpy).toHaveBeenCalledTimes(1)
    expect(resolveSpy).toHaveBeenCalledWith('work', {
      conversation_key: result!.conversationKey,
      name: 'Team setup',
    })

    // Setup prompt was sent ONLY to the new setup tab, never to the imported work tab.
    expect(sendWorkspacePaneMessageToChat).toHaveBeenCalledTimes(1)
    expect(sendWorkspacePaneMessageToChat).toHaveBeenCalledWith({
      tabId: result!.tabId,
      message: 'Look at this project Team and help me set it up.',
    })
    expect(openAgentTab).toHaveBeenCalledWith(result!.tabId)

    // Imported work conversation is preserved untouched.
    const state = useChatStore.getState()
    expect(state.chatTabs[importedTabId]?.sessionId).toBe(importedSessionId)
    expect(state.tabEvents[importedSessionId]).toHaveLength(1)
    expect(state.chatTabs[result!.tabId]?.name).toBe('Team setup')
    expect(state.chatTabs[result!.tabId]?.metadata?.agentProfileWorkspace).toBe('Crew/proj-1')

    // Routing log carries IDs and reason only — never chat or prompt content.
    const routeCall = infoSpy.mock.calls.find(call => call[0] === '[TEAM_SETUP_ROUTE]')
    expect(routeCall).toBeTruthy()
    const payload = routeCall![1] as Record<string, unknown>
    expect(payload).toMatchObject({
      event: 'fresh_chat_opened',
      project: 'proj-1',
      reason: 'team_setup_ask',
      previous_tab: importedTabId,
      tab: result!.tabId,
      session: 'sess-fresh-team-setup',
    })
    expect(JSON.stringify(payload)).not.toContain('Look at this project Team')
    expect(JSON.stringify(payload)).not.toContain('Existing imported task')
  })

  it('routes AskButton card="team" to a fresh setup chat while keeping other Ask cards on the open chat', async () => {
    useAuthStore.setState({ user: { id: 'owner-1', username: 'owner' } as never })
    const existingTabId = 'tab-existing-work'
    useChatStore.setState({
      activeTabId: existingTabId,
      chatTabs: {
        [existingTabId]: {
          tabId: existingTabId,
          name: 'Work chat',
          sessionId: 'sess-existing',
          createdAt: 1,
          lastAccessedAt: 100,
          metadata: {
            mode: 'multi-agent',
            agentProfileId: 'work',
            agentProfileProjectId: 'proj-1',
            agentProfileConversationKey: 'proj-1:chat:work1',
            agentProfileTabOwnerID: 'owner-1',
            agentProfileTabCanWrite: true,
            agentProfileBuilder: false,
          },
        } as never,
      },
    })
    const resolveSpy = vi.spyOn(agentApi, 'resolveAgentProfileConversation').mockResolvedValue({
      conversation_key: 'proj-1:chat:fresh1',
      conversation_id: 'conv-fresh1',
      session_id: 'sess-fresh1',
      can_write: true,
    } as never)

    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<>
          <AskButton projectId="proj-1" card="mac" label="Ask Mac" />
          <AskButton projectId="proj-1" card="team" label="Ask Team" />
        </>)
      })

      // Non-team Ask card still uses the open chat without creating a new conversation.
      const macBtn = [...host.querySelectorAll('button')].find(b => b.textContent === 'Ask Mac')!
      await act(async () => { macBtn.click(); await Promise.resolve() })
      expect(resolveSpy).not.toHaveBeenCalled()
      expect(sendWorkspacePaneMessageToChat).toHaveBeenLastCalledWith({
        tabId: existingTabId,
        message: 'Check Remote Control for this project.',
      })

      // Team Ask card opens a fresh setup chat instead of reusing the existing work tab.
      const teamBtn = [...host.querySelectorAll('button')].find(b => b.textContent === 'Ask Team')!
      await act(async () => { teamBtn.click(); await Promise.resolve(); await Promise.resolve() })
      expect(resolveSpy).toHaveBeenCalledTimes(1)
      const lastSend = vi.mocked(sendWorkspacePaneMessageToChat).mock.calls.at(-1)?.[0]
      expect(lastSend?.tabId).not.toBe(existingTabId)
      expect(lastSend?.message).toBe('Look at this project Team and help me set it up.')
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })
})
