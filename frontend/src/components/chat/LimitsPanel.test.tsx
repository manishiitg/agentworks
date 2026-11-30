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
      { id: 'claude-code', label: 'Claude Code', provider: 'claude-code', model_id: 'claude-sonnet-5-5' },
      { id: 'codex-cli', label: 'Codex', provider: 'codex-cli', model_id: 'gpt-6-astra' },
      { id: 'muse-cli', label: 'Muse', provider: 'muse-cli', model_id: 'muse-spark-1.3-contributor' },
    ],
    accounts: [
      { id: 'acc-work', provider: 'claude-code', display_name: 'Claude Work', usable: true, configured: true },
      { id: 'acc-personal', provider: 'claude-code', display_name: 'Claude Personal', usable: true, configured: true },
      { id: 'global:codex-cli', provider: 'codex-cli', display_name: 'Admin-managed account', usable: true, configured: true },
      { id: 'global:muse-cli', provider: 'muse-cli', display_name: 'Admin-managed account', usable: true, configured: false },
    ],
    providerManifest: [],
  }),
}))

afterEach(() => {
  closeLimitsPanel('tab-limits')
  vi.restoreAllMocks()
})

// #4859: /limits shows provider names instead of bare "Admin-managed account", humanizes window labels,
// plots the tightest window on the bar, labels API keys cleanly, hides unconfigured accounts, switches chat, and closes on Esc.
it('renders readable provider names, humanized limits, tightest bar, switches chat, and closes on Escape', async () => {
  vi.spyOn(llmConfigService, 'getAccountLimits').mockResolvedValue([
    {
      account_id: 'acc-work', provider: 'claude-code', name: 'Claude Work', owner: 'owner', shared_server: false,
      accent_color: '#7c3aed', status: 'Limit reached',
      snapshot: { checked_at: '2026-11-30T00:00:00Z', source: 'probe', windows: [{ label: 'five_hour', used_percent: 100 }] },
    },
    {
      account_id: 'acc-personal', provider: 'claude-code', name: 'Claude Personal', owner: 'owner', shared_server: false,
      accent_color: '#059669', status: 'Ready',
      snapshot: { checked_at: '2026-11-30T00:00:00Z', source: 'probe', windows: [{ label: 'five_hour', used_percent: 18 }] },
    },
    {
      account_id: 'global:codex-cli', provider: 'codex-cli', name: 'Admin-managed account', owner: 'Shared server account', shared_server: true,
      status: 'Limit reached',
      snapshot: { checked_at: '2026-11-30T00:00:00Z', source: 'probe', windows: [{ label: 'five_hour', used_percent: 0 }, { label: 'seven_day', used_percent: 100 }] },
    },
    {
      account_id: 'global:openrouter', provider: 'openrouter', name: 'Admin-managed account', owner: 'Shared server account', shared_server: true,
      status: 'Not checked yet', billing: 'api_key', spend: { today_usd: 1.5, week_usd: 4.25, own_share: false },
    },
    {
      account_id: 'global:muse-cli', provider: 'muse-cli', name: 'Admin-managed account', owner: 'Shared server account', shared_server: true,
      status: 'Not checked yet',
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
          agentProfileModelID: 'claude-sonnet-5-5',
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
    // Bare "Admin-managed account" must never appear; providers are named explicitly.
    expect(host.textContent).not.toContain('Admin-managed account')
    expect(host.textContent).toContain('Codex · Company')
    expect(host.textContent).toContain('OpenRouter · Company')
    // Unconfigured Muse account is hidden.
    expect(host.textContent).not.toContain('Muse · Company')
    // Raw internal window names are humanized and the tightest window (100%) drives the bar width.
    expect(host.textContent).not.toContain('five_hour')
    expect(host.textContent).not.toContain('seven_day')
    expect(host.textContent).toContain('5h 0% · 7d 100%')
    expect(host.querySelector<HTMLElement>('[data-testid="limits-bar-global:codex-cli"]')?.style.width).toBe('100%')
    // API key account shows API key badge instead of "Not checked yet".
    expect(host.textContent).toContain('API key')
    expect(host.textContent).not.toContain('Not checked yet')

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
