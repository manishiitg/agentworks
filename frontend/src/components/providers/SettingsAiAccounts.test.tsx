// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import SettingsAiAccounts from './SettingsAiAccounts'

const f = vi.hoisted(() => ({ manifest: vi.fn(), accounts: vi.fn(), status: vi.fn(), update: vi.fn(), startSetup: vi.fn(), connections: [] as { id: string; name: string }[] }))
vi.mock('../../services/llm-config-api', async importOriginal => ({
  ...await importOriginal<typeof import('../../services/llm-config-api')>(),
  llmConfigService: {
    getProviderManifest: f.manifest,
    getProviderConnections: f.accounts,
    getProviderAccountStatus: f.status,
    updateProviderConnection: f.update,
    startProviderSetup: f.startSetup,
    getProviderModels: async () => ({ models: [] }),
  },
}))
vi.mock('../../stores/useConnectedWorkStore', () => ({
  hasDesktopConnections: () => false,
  locationApiBase: () => '',
  useConnectedWorkStore: Object.assign(
    (select: (s: unknown) => unknown) => select({ connections: f.connections }),
    { getState: () => ({ refresh: vi.fn().mockResolvedValue(undefined) }) },
  ),
}))
vi.mock('./CodingProvidersPanel', () => ({
  default: ({ initialProviderId, accountSetup }: { initialProviderId: string; accountSetup?: boolean }) => (
    <div data-provider={initialProviderId} data-setup={accountSetup}>Existing account setup</div>
  ),
}))

const host = document.createElement('div'); document.body.append(host)
const root = createRoot(host)
afterEach(() => {
  act(() => root.render(null))
  delete (window as { electronAPI?: unknown }).electronAPI
  f.connections = []
  vi.restoreAllMocks()
  f.accounts.mockReset()
  f.manifest.mockReset()
  f.status.mockReset()
  f.update.mockReset()
  f.startSetup.mockReset()
})

// PLAT-746 & #4846: share one inventory, hide untouched server placeholders,
// retain pending personal accounts, open Manage drawer with Pause/color, and
// launch provider setup from Add account.
it('shares one inventory, hides unconfigured placeholders, opens Manage drawer and opens chosen provider setup', async () => {
  vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify({ accounts: [] }), { status: 200 }))
  vi.spyOn(HTMLDialogElement.prototype, 'showModal').mockImplementation(function (this: HTMLDialogElement) { this.open = true })
  f.manifest.mockResolvedValue({
    provider_order: ['claude-code', 'codex-cli', 'cursor-cli'],
    providers: ['claude-code', 'codex-cli', 'cursor-cli'].map(id => ({ id, display_name: id, integration_kind: 'coding_agent', runtime_available: true })),
  })
  f.accounts.mockResolvedValue([
    { id: 'global:claude-code', provider: 'claude-code', scope: 'global', relation: 'server', configured: true, can_manage: false, identity: 'example@example.com' },
    { id: 'global:codex-cli', provider: 'codex-cli', scope: 'global', relation: 'server', configured: false, can_manage: false },
    { id: 'pending-codex', provider: 'codex-cli', display_name: 'Pending personal login', relation: 'own', configured: false, auth_method: 'cli_login', can_manage: true },
    { id: 'global:cursor-cli', provider: 'cursor-cli', scope: 'global', relation: 'server', configured: false, can_manage: false },
  ])
  f.status.mockResolvedValue({ state: 'signed_out' })
  f.update.mockResolvedValue(undefined)

  await act(async () => root.render(<SettingsAiAccounts />))

  expect(f.accounts).toHaveBeenCalledTimes(1)
  expect(host.querySelectorAll('li')).toHaveLength(2)
  expect(host.textContent).toContain('Pending personal login')
  expect(host.textContent).not.toContain('Cursor')

  // Open Manage drawer on the personal account and toggle Pause
  const manageBtn = [...host.querySelectorAll('button')].find(button => button.textContent === 'Manage')!
  await act(async () => manageBtn.click())
  const drawer = document.querySelector('aside[role="dialog"]')!
  expect(drawer).toBeTruthy()
  expect(drawer.textContent).toContain('Pending personal login')
  const pauseSwitch = drawer.querySelector('button[role="switch"]') as HTMLButtonElement
  await act(async () => pauseSwitch.click())
  const saveBtn = [...drawer.querySelectorAll('button')].find(button => button.textContent === 'Save')!
  await act(async () => saveBtn.click())
  expect(f.update).toHaveBeenCalledWith('pending-codex', expect.objectContaining({ paused: true }))

  const closeBtn = drawer.querySelector('button[aria-label="Close account panel"]') as HTMLButtonElement
  await act(async () => closeBtn.click())

  // Open Add account picker and launch Cursor setup
  const add = [...host.querySelectorAll('button')].find(button => button.textContent === 'Add account')!
  await act(async () => add.click())
  const picker = document.querySelector('dialog[aria-label="Add an AI account"]')!
  const cursor = [...picker.querySelectorAll('button')].find(button => button.textContent?.includes('Cursor'))!
  expect(cursor).toBeTruthy()
  await act(async () => cursor.click())
  expect(host.querySelector('[data-provider="cursor-cli"][data-setup="true"]')).toBeTruthy()
})

// #6169: On Windows local desktop, company-lent accounts whose local CLI is missing must
// not report "All accounts ready" or "Ready", must expose install guidance/actions, and
// local server-scoped accounts must use "This PC" rather than hardcoded "This Mac".
it('flags missing local CLIs on Windows desktop and replaces This Mac with This PC', async () => {
  ;(window as { electronAPI?: unknown }).electronAPI = {
    platform: 'win32',
    getDesktopConnection: () => 'local',
  }
  f.connections = [{ id: 'srv-1', name: 'Company Server' }]
  vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify({ accounts: [] }), { status: 200 }))
  f.manifest.mockResolvedValue({
    provider_order: ['claude-code', 'codex-cli', 'muse-cli', 'pi-cli'],
    providers: [
      { id: 'claude-code', display_name: 'Claude Code', integration_kind: 'coding_agent', runtime_available: true, install_available: true },
      { id: 'codex-cli', display_name: 'Codex', integration_kind: 'coding_agent', runtime_available: false, install_available: true, install_command: 'npm install -g @openai/codex' },
      { id: 'muse-cli', display_name: 'Muse', integration_kind: 'coding_agent', runtime_available: false, install_available: false, install_command: 'irm https://example.com/install.ps1 | iex' },
      { id: 'pi-cli', display_name: 'Pi', integration_kind: 'coding_agent', runtime_available: true, install_available: true },
    ],
  })
  f.accounts.mockResolvedValue([
    { id: 'via:srv-1:claude-code', provider: 'claude-code', display_name: 'Company Server · Claude Code (company)', scope: 'global', relation: 'server', configured: true, via_connection: 'srv-1', can_manage: false },
    { id: 'via:srv-1:codex-cli', provider: 'codex-cli', display_name: 'Company Server · Codex (company)', scope: 'global', relation: 'server', configured: true, via_connection: 'srv-1', can_manage: false },
    { id: 'via:srv-1:muse-cli', provider: 'muse-cli', display_name: 'Company Server · Muse (company)', scope: 'global', relation: 'server', configured: true, via_connection: 'srv-1', can_manage: false },
    { id: 'global:pi-cli', provider: 'pi-cli', scope: 'global', relation: 'server', configured: true, can_manage: true },
  ])
  f.status.mockResolvedValue({ state: 'signed_in' })

  await act(async () => root.render(<SettingsAiAccounts />))

  // Banner must flag the two missing local CLIs instead of claiming All accounts ready
  expect(host.textContent).not.toContain('All accounts ready')
  expect(host.textContent).toContain('Needs attention (2)')
  expect(host.textContent).toContain('Install now')
  expect(host.textContent).toContain('View install steps')

  // Local Pi account must say "This PC", never "This Mac"
  expect(host.textContent).toContain('Pi (This PC)')
  expect(host.textContent).not.toContain('This Mac')
  expect(host.textContent).not.toContain('this Mac')

  // Row statuses reflect backend runtime_available honestly
  const claudeRow = host.querySelector('[data-id="via:srv-1:claude-code"]')!
  const museRow = host.querySelector('[data-id="via:srv-1:muse-cli"]')!
  expect(claudeRow.getAttribute('data-status')).toBe('ready')
  expect(museRow.getAttribute('data-status')).toBe('cli-missing')
  expect(museRow.textContent).toContain('Online only')
  expect(museRow.textContent).toContain('Install CLI for this PC')

  // Clicking View install steps opens Muse setup; opening Muse drawer shows the PowerShell command
  const museViewBtn = [...museRow.querySelectorAll('button')].find(button => button.textContent === 'View')!
  await act(async () => museViewBtn.click())
  const drawer = document.querySelector('aside[role="dialog"]')!
  expect(drawer).toBeTruthy()
  expect(drawer.textContent).toContain('Muse is not installed on this PC')
  expect(drawer.textContent).toContain('PowerShell')
  expect(drawer.textContent).toContain('irm https://example.com/install.ps1 | iex')
  expect(drawer.textContent).not.toContain('this Mac')
})
