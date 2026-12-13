// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const mocks = vi.hoisted(() => ({
  getProviderManifest: vi.fn(),
  listAll: vi.fn(),
  add: vi.fn(),
  updateAccount: vi.fn(),
  updateDesktopConnection: vi.fn(),
  refreshConnections: vi.fn(),
  remove: vi.fn(),
  signOut: vi.fn(),
  getStatus: vi.fn(),
  startInstall: vi.fn(),
  limitsAccounts: [] as Array<Record<string, unknown>>,
  limitsByPlace: {} as Record<string, Array<Record<string, unknown>>>,
  refreshAccountHealth: vi.fn(),
  signInProps: [] as Array<{ provider: string; accountId: string }>,
  sharedUsageProps: [] as Array<{ provider: string; serverConnection?: string; hostConnection?: string }>,
}))

vi.mock('../../components/providers/AccountHealth', () => ({
  nestedServerLimitsPlace: (hostId: string, serverConnId: string) => `nested:${hostId}:${serverConnId}`,
  useAccountLimits: (places: string[]) => new Map(places.map(place => [
    place,
    { accounts: mocks.limitsByPlace[place] ?? mocks.limitsAccounts },
  ])),
  refreshAccountHealth: () => mocks.refreshAccountHealth(),
  formatResetWhen: () => 'today 2:30 PM',
}))

vi.mock('../../components/providers/SharedTokenUsageNotice', () => ({
  SharedAccountUsageLine: (props: { provider: string; serverConnection?: string; hostConnection?: string }) => {
    mocks.sharedUsageProps.push(props)
    return <p data-testid={`mock-shared-usage-${props.provider}`}>Your use: 1.2M of 50M today · 4.5M of 200M this week</p>
  },
}))

vi.mock('../../services/llm-config-api', () => ({
  default: { getProviderManifest: (...args: unknown[]) => mocks.getProviderManifest(...args) },
  providerApiErrorText: (_err: unknown, fallback: string) => fallback,
}))

vi.mock('../../services/serverAccounts', () => ({
  serverAccounts: () => ({
    listAll: (...args: unknown[]) => mocks.listAll(...args),
    add: (...args: unknown[]) => mocks.add(...args),
    updateAccount: (...args: unknown[]) => mocks.updateAccount(...args),
    remove: (...args: unknown[]) => mocks.remove(...args),
    signOut: (...args: unknown[]) => mocks.signOut(...args),
    getStatus: (...args: unknown[]) => mocks.getStatus(...args),
    startInstall: (...args: unknown[]) => mocks.startInstall(...args),
    cancelSignIn: vi.fn(),
    signInStreamUrl: (id: string) => `ws://example.invalid/${id}`,
  }),
}))

vi.mock('../../services/desktopConnections', () => ({
  updateDesktopConnection: (...args: unknown[]) => mocks.updateDesktopConnection(...args),
}))

vi.mock('../../stores/useConnectedWorkStore', () => ({
  useConnectedWorkStore: Object.assign(
    (select: (s: { connections: Array<{ id: string; accent_color?: string }> }) => unknown) => select({ connections: [] }),
    { getState: () => ({ refresh: (...args: unknown[]) => mocks.refreshConnections(...args) }) },
  ),
}))

vi.mock('../../components/providers/ServerAccounts', () => ({
  ServerSignIn: ({ provider, accountId, onDone }: { provider: string; accountId: string; onDone: () => void }) => {
    mocks.signInProps.push({ provider, accountId })
    return (
      <div data-testid="mock-server-sign-in" data-provider={provider} data-account-id={accountId}>
        <button type="button" onClick={onDone}>Finish sign-in</button>
      </div>
    )
  },
}))

vi.mock('../../components/providers/UseMineButton', () => ({ AiPlaceToolAction: () => null, fetchAiPlaces: async () => [] }))

vi.mock('../../components/providers/GuidedProviderTerminal', () => ({
  default: () => <div data-testid="mock-terminal" />,
}))

import { MachineAITools, machineReady } from './MachineAITools'
import type { DesktopConnection } from '../../services/desktopConnections'

const devbox: DesktopConnection = {
  id: '11112222333344441111222233334444',
  name: 'devbox',
  server: '',
  kind: 'ssh',
}

const flush = async () => {
  await act(async () => { await Promise.resolve(); await Promise.resolve() })
}

let root: ReturnType<typeof createRoot> | undefined
afterEach(async () => {
  await act(async () => root?.unmount())
  root = undefined
  document.body.innerHTML = ''
})

beforeEach(() => {
  vi.clearAllMocks()
  mocks.signInProps = []
  mocks.sharedUsageProps = []
  mocks.limitsByPlace = {}
  mocks.limitsAccounts = [
    {
      account_id: 'global:codex-cli',
      provider: 'codex-cli',
      billing: 'subscription',
      snapshot: {
        checked_at: '2026-12-08T09:00:00Z',
        source: 'event',
        windows: [
          { label: 'five_hour', used_percent: 44, resets_at: '2026-12-08T14:00:00Z' },
          { label: 'seven_day', used_percent: 68, resets_at: '2026-12-10T14:00:00Z' },
        ],
      },
    },
    {
      account_id: 'global:agy-cli',
      provider: 'agy-cli',
      billing: 'api_key',
      spend: { today_usd: 0.04, week_usd: 0.12, own_share: false },
      snapshot: {
        checked_at: '2026-12-08T09:00:00Z',
        source: 'probe',
        windows: [{ label: 'Gemini · Weekly limit', used_percent: 28, resets_at: '2026-12-13T02:00:00Z' }],
      },
    },
  ]
  mocks.getStatus.mockResolvedValue({ state: 'signed_in', identity: 'dev@example.com' })
  mocks.getProviderManifest.mockResolvedValue({
    provider_order: ['codex-cli', 'agy-cli', 'pi-cli', 'claude-code'],
    providers: [
      { id: 'codex-cli', display_name: 'OpenAI Codex CLI', integration_kind: 'coding_agent', kind: 'local_cli', runtime_available: true, auth_configured: true, install_available: true, installed_version: '0.1.0' },
      { id: 'agy-cli', display_name: 'Antigravity CLI', integration_kind: 'coding_agent', kind: 'local_cli', runtime_available: true, auth_configured: true, install_available: false },
      { id: 'pi-cli', display_name: 'Pi CLI', integration_kind: 'coding_agent', kind: 'local_cli', runtime_available: true, auth_configured: false, install_available: false },
      { id: 'claude-code', display_name: 'Claude Code', integration_kind: 'coding_agent', kind: 'local_cli', runtime_available: false, auth_configured: false, install_available: true },
    ],
  })
  mocks.listAll.mockResolvedValue([
    { id: 'global:codex-cli', provider: 'codex-cli', display_name: 'Admin-managed account', scope: 'global', relation: 'server', configured: true, personal_accounts_allowed: true },
    { id: 'acc-work', provider: 'codex-cli', display_name: 'Work Codex', scope: 'user', relation: 'own', auth_method: 'cli_login', configured: true },
    { id: 'global:agy-cli', provider: 'agy-cli', display_name: 'Admin-managed account', scope: 'global', relation: 'server', configured: true, personal_accounts_allowed: true },
  ])
})

describe('MachineAITools', () => {
  it('shows only the SSH machine tools and accounts and hides unconfigured Pi', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
    await act(async () => { root!.render(<MachineAITools server={devbox} />) })
    await flush()

    expect(mocks.getProviderManifest).toHaveBeenCalledWith(devbox.id)
    expect(mocks.listAll).toHaveBeenCalledTimes(1)
    expect(host.querySelector('[data-testid="machine-tool-codex-cli"]')).not.toBeNull()
    expect(host.querySelector('[data-testid="machine-tool-agy-cli"]')).not.toBeNull()
    expect(host.querySelector('[data-testid="machine-tool-pi-cli"]')).toBeNull()
    expect(host.textContent).toContain('devbox default')
    expect(host.textContent).toContain('Work Codex')
    expect(host.textContent).toContain('Install another CLI on devbox:')
    expect(host.textContent).toContain('Claude Code')
    expect(host.textContent).toContain('5-hour')
    expect(host.textContent).toContain('44% used')
    expect(host.textContent).toContain('7-day')
    expect(host.textContent).toContain('68% used')
    expect(host.textContent).toContain('Gemini · Weekly limit')
    expect(host.textContent).toContain('28% used')
    expect(host.textContent).toContain('$0.04 today · $0.12 this week')
  })

  it('adds a browser-login account on the SSH machine and opens its sign-in terminal', async () => {
    const onChanged = vi.fn()
    mocks.add.mockResolvedValue({ id: 'acc-new', provider: 'codex-cli', display_name: 'Personal Codex', scope: 'user', relation: 'own', auth_method: 'cli_login', configured: false })
    const host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
    await act(async () => { root!.render(<MachineAITools server={devbox} onChanged={onChanged} />) })
    await flush()

    await act(async () => {
      (host.querySelector('[data-testid="machine-add-account-btn"]') as HTMLButtonElement).click()
    })
    const nameInput = host.querySelector('[data-testid="machine-add-account-name"]') as HTMLInputElement
    expect(nameInput).not.toBeNull()
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!
      setter.call(nameInput, 'Personal Codex')
      nameInput.dispatchEvent(new Event('input', { bubbles: true }))
    })

    // Return the newly created account on reload so ServerSignIn renders under it.
    mocks.listAll.mockResolvedValueOnce([
      { id: 'global:codex-cli', provider: 'codex-cli', display_name: 'Admin-managed account', scope: 'global', relation: 'server', configured: true, personal_accounts_allowed: true },
      { id: 'acc-work', provider: 'codex-cli', display_name: 'Work Codex', scope: 'user', relation: 'own', auth_method: 'cli_login', configured: true },
      { id: 'acc-new', provider: 'codex-cli', display_name: 'Personal Codex', scope: 'user', relation: 'own', auth_method: 'cli_login', configured: false },
      { id: 'global:agy-cli', provider: 'agy-cli', display_name: 'Admin-managed account', scope: 'global', relation: 'server', configured: true, personal_accounts_allowed: true },
    ])

    await act(async () => {
      (host.querySelector('[data-testid="machine-add-account-submit"]') as HTMLButtonElement).click()
    })
    await flush()

    expect(mocks.add).toHaveBeenCalledWith({
      provider: 'codex-cli',
      display_name: 'Personal Codex',
      auth_method: 'cli_login',
    })
    expect(onChanged).toHaveBeenCalled()
    expect(mocks.signInProps).toContainEqual({ provider: 'codex-cli', accountId: 'acc-new' })
  })

  it('opens the add form directly for initialAddProvider and saves an API key on the SSH machine', async () => {
    const onChanged = vi.fn()
    mocks.add.mockResolvedValue({ id: 'acc-key', provider: 'agy-cli', display_name: 'Gemini Key', scope: 'user', relation: 'own', auth_method: 'api_key', configured: true })
    const host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
    await act(async () => { root!.render(<MachineAITools server={devbox} initialAddProvider="agy-cli" onChanged={onChanged} />) })
    await flush()

    const select = host.querySelector('[data-testid="machine-add-account-provider"]') as HTMLSelectElement
    expect(select?.value).toBe('agy-cli')

    const pasteKeyBtn = Array.from(host.querySelectorAll('button')).find(btn => btn.textContent?.includes('Paste a key'))!
    await act(async () => { pasteKeyBtn.click() })

    const nameInput = host.querySelector('[data-testid="machine-add-account-name"]') as HTMLInputElement
    const credInput = host.querySelector('[data-testid="machine-add-account-credential"]') as HTMLInputElement
    const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!
    await act(async () => {
      setter.call(nameInput, 'Gemini Key')
      nameInput.dispatchEvent(new Event('input', { bubbles: true }))
      setter.call(credInput, 'sk-test-123')
      credInput.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await act(async () => {
      (host.querySelector('[data-testid="machine-add-account-submit"]') as HTMLButtonElement).click()
    })
    await flush()

    expect(mocks.add).toHaveBeenCalledWith({
      provider: 'agy-cli',
      display_name: 'Gemini Key',
      credential: 'sk-test-123',
    })
    expect(onChanged).toHaveBeenCalled()
  })

  it('removes an added account on the SSH machine after inline confirmation', async () => {
    const onChanged = vi.fn()
    mocks.remove.mockResolvedValue(undefined)
    const host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
    await act(async () => { root!.render(<MachineAITools server={devbox} onChanged={onChanged} />) })
    await flush()

    await act(async () => {
      (host.querySelector('[data-testid="machine-account-remove-acc-work"]') as HTMLButtonElement).click()
    })
    await act(async () => {
      (host.querySelector('[data-testid="machine-account-confirm-acc-work"]') as HTMLButtonElement).click()
    })
    await flush()

    expect(mocks.remove).toHaveBeenCalledWith('acc-work')
    expect(onChanged).toHaveBeenCalled()
  })

  it('renders synced company accounts read-only with company server limits and token usage (#6805)', async () => {
    mocks.listAll.mockResolvedValue([
      { id: 'global:codex-cli', provider: 'codex-cli', display_name: 'Admin-managed account', scope: 'global', relation: 'server', configured: true, personal_accounts_allowed: true },
      { id: 'acc-work', provider: 'codex-cli', display_name: 'Work Codex', scope: 'user', relation: 'own', auth_method: 'cli_login', configured: true },
      { id: 'via-company-codex', provider: 'codex-cli', display_name: 'Company · Codex (company)', scope: 'user', relation: 'own', auth_method: 'api_key', via_connection: 'srv-company-1', configured: true, allowed_models: ['gpt-6-astra'] },
    ])
    mocks.limitsByPlace[`nested:${devbox.id}:srv-company-1`] = [
      {
        account_id: 'global:codex-cli',
        provider: 'codex-cli',
        shared_server: true,
        billing: 'subscription',
        snapshot: {
          checked_at: '2026-12-10T03:00:00Z',
          source: 'probe',
          windows: [{ label: 'five_hour', used_percent: 33, resets_at: '2026-12-10T08:00:00Z' }],
        },
      },
    ]

    const host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
    await act(async () => { root!.render(<MachineAITools server={devbox} />) })
    await flush()

    const companyRow = host.querySelector('[data-testid="machine-company-account-via-company-codex"]')
    expect(companyRow).not.toBeNull()
    expect(companyRow?.textContent).toContain('Company · Codex (company)')
    expect(companyRow?.textContent).toContain('Organization')
    expect(companyRow?.textContent).not.toContain('API key')
    expect(companyRow?.textContent).toContain('33% used')
    expect(companyRow?.textContent).toContain('Your use: 1.2M of 50M today')
    // Read-only: no Remove button and no local placeholder status probe.
    expect(host.querySelector('[data-testid="machine-account-remove-via-company-codex"]')).toBeNull()
    expect(mocks.getStatus).not.toHaveBeenCalledWith('via-company-codex', false)
    expect(mocks.sharedUsageProps).toContainEqual({
      provider: 'codex-cli',
      serverConnection: 'srv-company-1',
      hostConnection: devbox.id,
    })
  })

  it('lets the user set accent colours on the SSH machine and on individual machine accounts (#7240)', async () => {
    mocks.updateDesktopConnection.mockResolvedValue({ ...devbox, accent_color: '#2563eb' })
    mocks.refreshConnections.mockResolvedValue(undefined)
    mocks.updateAccount.mockResolvedValue(undefined)
    mocks.listAll.mockResolvedValue([
      { id: 'global:codex-cli', provider: 'codex-cli', display_name: 'Admin-managed account', scope: 'global', relation: 'server', configured: true, personal_accounts_allowed: true },
      { id: 'acc-work', provider: 'codex-cli', display_name: 'Work Codex', scope: 'user', relation: 'own', auth_method: 'cli_login', configured: true },
    ])
    const onChanged = vi.fn()
    const host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
    await act(async () => { root!.render(<MachineAITools server={devbox} onChanged={onChanged} />) })
    await flush()

    // Set machine colour
    const machineSwatch = host.querySelector('[data-testid="machine-color-bar"] button[aria-label="Set devbox colour #2563eb"]') as HTMLButtonElement
    expect(machineSwatch).not.toBeNull()
    await act(async () => { machineSwatch.click() })
    await flush()
    expect(mocks.updateDesktopConnection).toHaveBeenCalledWith(devbox.id, { accent_color: '#2563eb' })
    expect(mocks.refreshConnections).toHaveBeenCalled()

    // Set individual account colour
    const accountColorBtn = host.querySelector('[data-testid="machine-account-color-btn-acc-work"]') as HTMLButtonElement
    expect(accountColorBtn).not.toBeNull()
    await act(async () => { accountColorBtn.click() })
    await flush()
    const acctSwatch = host.querySelector('[data-testid="machine-account-color-picker-acc-work"] button[aria-label="Set colour #7c5cd6"]') as HTMLButtonElement
    expect(acctSwatch).not.toBeNull()
    await act(async () => { acctSwatch.click() })
    await flush()
    expect(mocks.updateAccount).toHaveBeenCalledWith('acc-work', { accent_color: '#7c5cd6' })
  })

  it('marks a machine ready when an added account is configured even if the machine default is not', () => {
    expect(machineReady(
      [{ id: 'codex-cli', label: 'Codex', installed: true, signedIn: false, canSignIn: true, installAvailable: true }],
      [{ id: 'acc-1', provider: 'codex-cli', display_name: 'My Key', scope: 'user', relation: 'own', auth_method: 'api_key', configured: true, updated_at: '' }],
    )).toBe(true)
    expect(machineReady(
      [{ id: 'codex-cli', label: 'Codex', installed: true, signedIn: false, canSignIn: true, installAvailable: true }],
      [],
    )).toBe(false)
  })

  it('reloads with refresh=true after browser sign-in so the added account shows Signed in immediately (#7273)', async () => {
    const newRecord = {
      id: 'acc-fresh',
      provider: 'codex-cli',
      display_name: 'Fresh Codex',
      scope: 'user',
      relation: 'own',
      auth_method: 'cli_login',
      configured: false,
    }
    mocks.add.mockResolvedValue(newRecord)
    mocks.listAll.mockImplementation(async (refresh?: boolean) => {
      if (refresh) {
        return [
          { id: 'global:codex-cli', provider: 'codex-cli', display_name: 'Admin-managed account', scope: 'global', relation: 'server', configured: true, personal_accounts_allowed: true },
          { ...newRecord, configured: true },
        ]
      }
      return [
        { id: 'global:codex-cli', provider: 'codex-cli', display_name: 'Admin-managed account', scope: 'global', relation: 'server', configured: true, personal_accounts_allowed: true },
        newRecord,
      ]
    })

    const host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
    await act(async () => { root!.render(<MachineAITools server={devbox} />) })
    await flush()

    // Open Add account form and save a browser-login account.
    const addBtn = host.querySelector('[data-testid="machine-add-account-btn"]') as HTMLButtonElement
    await act(async () => { addBtn.click() })
    await flush()
    const submitBtn = host.querySelector('[data-testid="machine-add-account-submit"]') as HTMLButtonElement
    await act(async () => { submitBtn.click() })
    await flush()

    // Initially before sign-in finishes, the account row shows Not signed in and ServerSignIn is open.
    const row = host.querySelector('[data-testid="machine-account-acc-fresh"]') as HTMLElement
    expect(row).not.toBeNull()
    expect(row.textContent).toContain('Not signed in')

    // Finish sign-in -> must reload with refresh=true and show Signed in without manual refresh.
    const finishBtn = host.querySelector('[data-testid="mock-server-sign-in"] button') as HTMLButtonElement
    expect(finishBtn).not.toBeNull()
    await act(async () => { finishBtn.click() })
    await flush()

    expect(mocks.listAll).toHaveBeenCalledWith(true)
    expect(host.querySelector('[data-testid="machine-account-acc-fresh"]')?.textContent).toContain('Signed in')
    expect(host.querySelector('[data-testid="machine-account-acc-fresh"]')?.textContent).not.toContain('Not signed in')
  })
})
