// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { afterEach, expect, it, vi } from 'vitest'
import { LimitsPanel } from './LimitsPanel'
import { closeLimitsPanel, openLimitsPanel } from '../../utils/chatLimitsPanel'
import { useChatStore } from '../../stores/useChatStore'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { registerRemoteProject, unregisterRemoteProject } from '../../utils/remoteSessions'
import { llmConfigService } from '../../services/llm-config-api'
import { agentApi } from '../../services/api'

const modelSourcesMock = vi.hoisted(() => ({
  calls: [] as Array<Record<string, unknown>>,
  accounts: [
    { id: 'acc-work', provider: 'claude-code', display_name: 'Claude Work', usable: true, configured: true },
    { id: 'acc-personal', provider: 'claude-code', display_name: 'Claude Personal', usable: true, configured: true },
    { id: 'global:codex-cli', provider: 'codex-cli', display_name: 'Admin-managed account', usable: true, configured: true },
    { id: 'global:muse-cli', provider: 'muse-cli', display_name: 'Admin-managed account', usable: true, configured: false },
  ] as Array<Record<string, unknown>>,
}))

vi.mock('../../products/work/useWorkModelChoices', () => ({
  ownDefaultConnectionId: () => undefined,
  useWorkModelSources: (params: Record<string, unknown>) => {
    modelSourcesMock.calls.push(params)
    return {
      options: [
        { id: 'claude-code', label: 'Claude Code', provider: 'claude-code', model_id: 'claude-sonnet-5-5' },
        { id: 'codex-cli', label: 'Codex', provider: 'codex-cli', model_id: 'gpt-6-astra' },
        { id: 'muse-cli', label: 'Muse', provider: 'muse-cli', model_id: 'muse-spark-1.3-contributor' },
      ],
      accounts: modelSourcesMock.accounts,
      providerManifest: [],
      refresh: vi.fn(),
    }
  },
}))

afterEach(() => {
  closeLimitsPanel('tab-limits')
  closeLimitsPanel('tab-limits-ssh')
  closeLimitsPanel('tab-limits-ssh-thread')
  modelSourcesMock.calls = []
  modelSourcesMock.accounts = [
    { id: 'acc-work', provider: 'claude-code', display_name: 'Claude Work', usable: true, configured: true },
    { id: 'acc-personal', provider: 'claude-code', display_name: 'Claude Personal', usable: true, configured: true },
    { id: 'global:codex-cli', provider: 'codex-cli', display_name: 'Admin-managed account', usable: true, configured: true },
    { id: 'global:muse-cli', provider: 'muse-cli', display_name: 'Admin-managed account', usable: true, configured: false },
  ]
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
    expect(host.textContent).toContain('Codex · Organization')
    expect(host.textContent).toContain('OpenRouter · Organization')
    // Unconfigured Muse account is hidden.
    expect(host.textContent).not.toContain('Muse · Organization')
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

// #6805: In an SSH project chat, /limits fetches limits from the SSH machine (and its linked
// company server for synced via_connection accounts) rather than the Mac.
it('queries SSH machine and nested company server limits on an SSH project chat', async () => {
  const sshId = '11112222333344441111222233334444'
  const remoteProjectId = 'proj-ssh'
  registerRemoteProject(remoteProjectId, sshId)
  useConnectedWorkStore.setState({
    connections: [{ id: sshId, name: 'devbox', server: '', kind: 'ssh' }],
  })
  modelSourcesMock.accounts = [
    { id: 'global:codex-cli', provider: 'codex-cli', display_name: 'Admin-managed account', usable: true, configured: true },
    { id: 'via-company-claude', provider: 'claude-code', display_name: 'Company · Claude Code (company)', via_connection: 'srv-company-1', usable: true, configured: true },
  ]
  const getLimits = vi.spyOn(llmConfigService, 'getAccountLimits').mockImplementation(async (connection?: string, nested?: string) => {
    if (connection === sshId && nested === 'srv-company-1') {
      return [{
        account_id: 'global:claude-code', provider: 'claude-code', name: 'Admin-managed account', owner: 'Shared server account', shared_server: true,
        status: 'Ready',
        snapshot: { checked_at: '2026-12-10T03:00:00Z', source: 'probe', windows: [{ label: 'five_hour', used_percent: 15 }] },
      }]
    }
    if (connection === sshId && !nested) {
      return [{
        account_id: 'global:codex-cli', provider: 'codex-cli', name: 'Admin-managed account', owner: 'Shared server account', shared_server: true,
        status: 'Ready',
        snapshot: { checked_at: '2026-12-10T03:00:00Z', source: 'probe', windows: [{ label: 'five_hour', used_percent: 42 }] },
      }]
    }
    return []
  })
  const setModel = vi.spyOn(agentApi, 'setAgentProfileChatModel').mockResolvedValue({} as never)

  useChatStore.setState(state => ({
    chatTabs: {
      ...state.chatTabs,
      'tab-limits-ssh': {
        tabId: 'tab-limits-ssh',
        sessionId: 'sess-limits-ssh',
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: remoteProjectId,
          agentProfileConversationKey: remoteProjectId,
          agentProfileEngine: 'codex-cli',
          agentProfileModelID: 'gpt-6-astra',
          agentProfileConnectionID: 'global:codex-cli',
          agentProfileCanOpenModels: true,
        },
      } as never,
    },
  }))

  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const host = document.createElement('div')
  const root = createRoot(host)
  try {
    openLimitsPanel('tab-limits-ssh')
    await act(async () => {
      root.render(<QueryClientProvider client={qc}><LimitsPanel tabId="tab-limits-ssh" /></QueryClientProvider>)
      for (let i = 0; i < 6; i++) await Promise.resolve()
    })

    expect(getLimits).toHaveBeenCalledWith(sshId)
    expect(getLimits).toHaveBeenCalledWith(sshId, 'srv-company-1')
    expect(host.textContent).toContain('Codex · devbox')
    expect(host.textContent).toContain('Company · Claude Code (company)')
    expect(host.textContent).toContain('5h 15%')
    expect(host.textContent).toContain('AI accounts on devbox')

    const switchBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes('Switch chat'))
    expect(switchBtn).toBeDefined()
    await act(async () => { switchBtn!.click(); await Promise.resolve() })
    expect(setModel).toHaveBeenCalledWith('work', remoteProjectId, expect.objectContaining({
      conversation_key: remoteProjectId,
      engine: 'claude-code',
      connection_id: 'via-company-claude',
    }), sshId)
  } finally {
    unregisterRemoteProject(remoteProjectId)
    await act(async () => root.unmount())
  }
})

// Single SSH machine chat thread inside an existing Mac project (#6730, #6805):
// agentProfileOnlineProject has kind='ssh' while agentProfileProjectId stays the Mac project.
// Also verifies mobile/phone behavior where saved connections are not loaded in useConnectedWorkStore.
it('recognizes a single SSH machine chat thread inside a Mac project even without saved connections', async () => {
  const sshId = '55556666777788885555666677778888'
  // Leave saved connections empty (matching phone/mobile PWA where Mac connections don't load).
  useConnectedWorkStore.setState({ connections: [] })
  modelSourcesMock.accounts = [
    { id: 'global:codex-cli', provider: 'codex-cli', display_name: 'Admin-managed account', usable: true, configured: true },
    { id: 'via-company-claude', provider: 'claude-code', display_name: 'Company · Claude Code (company)', via_connection: 'srv-company-1', usable: true, configured: true },
  ]
  const getLimits = vi.spyOn(llmConfigService, 'getAccountLimits').mockImplementation(async (connection?: string, nested?: string) => {
    if (connection === sshId && nested === 'srv-company-1') {
      return [{
        account_id: 'global:claude-code', provider: 'claude-code', name: 'Admin-managed account', owner: 'Shared server account', shared_server: true,
        status: 'Ready',
        snapshot: { checked_at: '2026-12-10T03:00:00Z', source: 'probe', windows: [{ label: 'five_hour', used_percent: 22 }] },
      }]
    }
    if (connection === sshId && !nested) {
      return [{
        account_id: 'global:codex-cli', provider: 'codex-cli', name: 'Admin-managed account', owner: 'Shared server account', shared_server: true,
        status: 'Ready',
        snapshot: { checked_at: '2026-12-10T03:00:00Z', source: 'probe', windows: [{ label: 'five_hour', used_percent: 10 }] },
      }]
    }
    return []
  })

  useChatStore.setState(state => ({
    chatTabs: {
      ...state.chatTabs,
      'tab-limits-ssh-thread': {
        tabId: 'tab-limits-ssh-thread',
        sessionId: 'sess-limits-ssh-thread',
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'mac-proj-1',
          agentProfileOnlineProject: {
            id: 'ssh-proj-1',
            name: 'repo on workbox',
            connection: sshId,
            kind: 'ssh',
            machineName: 'workbox',
            folder: '/home/dev/repo',
          },
          agentProfileConversationKey: 'ssh-proj-1:chat:abc12345',
          agentProfileEngine: 'codex-cli',
          agentProfileModelID: 'gpt-6-astra',
          agentProfileConnectionID: 'global:codex-cli',
          agentProfileCanOpenModels: true,
        },
      } as never,
    },
  }))

  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const host = document.createElement('div')
  const root = createRoot(host)
  try {
    openLimitsPanel('tab-limits-ssh-thread')
    await act(async () => {
      root.render(<QueryClientProvider client={qc}><LimitsPanel tabId="tab-limits-ssh-thread" /></QueryClientProvider>)
      for (let i = 0; i < 6; i++) await Promise.resolve()
    })

    expect(getLimits).toHaveBeenCalledWith(sshId)
    expect(getLimits).toHaveBeenCalledWith(sshId, 'srv-company-1')
    expect(host.textContent).toContain('Codex · workbox')
    expect(host.textContent).toContain('Company · Claude Code (company)')
    expect(host.textContent).toContain('5h 22%')
    expect(host.textContent).toContain('AI accounts on workbox')
  } finally {
    await act(async () => root.unmount())
  }
})
