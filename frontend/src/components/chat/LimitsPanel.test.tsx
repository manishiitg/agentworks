// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { afterEach, expect, it, vi } from 'vitest'
import { LimitsPanel } from './LimitsPanel'
import { closeLimitsPanel, openLimitsPanel } from '../../utils/chatLimitsPanel'
import { useChatStore } from '../../stores/useChatStore'
import { llmConfigService } from '../../services/llm-config-api'
import { agentApi } from '../../services/api'

vi.mock('../../products/work/useWorkModelChoices', () => ({
  ownDefaultConnectionId: () => undefined,
  useWorkModelSources: () => ({
    options: [
      { id: 'claude-code', label: 'Claude Code', provider: 'claude-code', model_id: 'claude-sonnet-4-6' },
      { id: 'codex-cli', label: 'Codex', provider: 'codex-cli', model_id: 'gpt-5.4' },
    ],
    accounts: [
      { id: 'acc-work', provider: 'claude-code', display_name: 'Claude Work', usable: true, configured: true },
      { id: 'acc-personal', provider: 'claude-code', display_name: 'Claude Personal', usable: true, configured: true },
    ],
    providerManifest: [],
  }),
}))

afterEach(() => {
  closeLimitsPanel('tab-limits')
  vi.restoreAllMocks()
})

// #4859: /limits opens the zero-token panel, displays current + other accounts, switches chat on click, and closes on Esc.
it('shows account limits, switches this chat to a ready account, and closes on Escape', async () => {
  vi.spyOn(llmConfigService, 'getAccountLimits').mockResolvedValue([
    {
      account_id: 'acc-work', provider: 'claude-code', name: 'Claude Work', owner: 'owner', shared_server: false,
      accent_color: '#7c3aed', status: 'Limit reached',
      snapshot: { checked_at: '2026-11-30T00:00:00Z', source: 'probe', windows: [{ label: '5h', used_percent: 100 }] },
    },
    {
      account_id: 'acc-personal', provider: 'claude-code', name: 'Claude Personal', owner: 'owner', shared_server: false,
      accent_color: '#059669', status: 'Ready',
      snapshot: { checked_at: '2026-11-30T00:00:00Z', source: 'probe', windows: [{ label: '5h', used_percent: 18 }] },
    },
  ])
  const setModel = vi.spyOn(agentApi, 'setAgentProfileChatModel').mockResolvedValue({} as never)

  useChatStore.setState(state => ({
    chatTabs: {
      ...state.chatTabs,
      'tab-limits': {
        tabId: 'tab-limits',
        sessionId: 'sess-limits',
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'proj-1',
          agentProfileConversationKey: 'proj-1',
          agentProfileEngine: 'claude-code',
          agentProfileModelID: 'claude-sonnet-4-6',
          agentProfileConnectionID: 'acc-work',
          agentProfileCanOpenModels: true,
        },
      } as never,
    },
  }))

  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const host = document.createElement('div')
  const root = createRoot(host)
  try {
    openLimitsPanel('tab-limits')
    await act(async () => {
      root.render(<QueryClientProvider client={qc}><LimitsPanel tabId="tab-limits" /></QueryClientProvider>)
      for (let i = 0; i < 6; i++) await Promise.resolve()
    })
    expect(host.querySelector('[data-testid="limits-panel"]')).not.toBeNull()
    expect(host.textContent).toContain('Claude Work')
    expect(host.textContent).toContain('Claude Personal')
    expect(host.textContent).toContain('18%')

    const switchBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes('Switch chat'))
    expect(switchBtn).toBeDefined()
    await act(async () => { switchBtn!.click(); await Promise.resolve() })
    expect(setModel).toHaveBeenCalledWith('work', 'proj-1', expect.objectContaining({
      conversation_key: 'proj-1',
      engine: 'claude-code',
      connection_id: 'acc-personal',
    }))

    await act(async () => {
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    })
    expect(host.querySelector('[data-testid="limits-panel"]')).toBeNull()
  } finally {
    await act(async () => root.unmount())
  }
})
