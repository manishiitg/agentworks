// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AccountColorSwatches, canEditAccountColor, saveAccountAccentColor } from './AccountColorPicker'
import { llmConfigService, type ProviderConnection } from '../../services/llm-config-api'
import { serverAccounts } from '../../services/serverAccounts'

vi.mock('../../services/serverAccounts', () => ({
  serverAccounts: vi.fn(),
}))

describe('AccountColorPicker', () => {
  let host: HTMLDivElement
  let root: Root

  beforeEach(() => {
    host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
  })

  afterEach(() => {
    act(() => { root.unmount() })
    host.remove()
    vi.restoreAllMocks()
  })

  it('renders 6 swatches plus Auto/None and calls onSelect on 1 click', () => {
    const onSelect = vi.fn()
    act(() => {
      root.render(<AccountColorSwatches pickedHex="" autoHex="#2f5d46" onSelect={onSelect} testId="swatches" />)
    })

    const blue = host.querySelector('button[aria-label="Set colour Blue (#2563eb)"]') as HTMLButtonElement
    expect(blue).not.toBeNull()
    expect(blue.getAttribute('aria-pressed')).toBe('false')
    act(() => { blue.click() })
    expect(onSelect).toHaveBeenCalledWith('#2563eb')

    const autoBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent === 'Auto')
    expect(autoBtn).toBeDefined()
    expect(autoBtn?.getAttribute('aria-pressed')).toBe('true')
    act(() => { autoBtn?.click() })
    expect(onSelect).toHaveBeenCalledWith('')
  })

  it('toggles a picked swatch off when clicked again and shows None when no auto colour applies', () => {
    const onSelect = vi.fn()
    act(() => {
      root.render(<AccountColorSwatches pickedHex="#7c5cd6" onSelect={onSelect} />)
    })

    const violet = host.querySelector('button[aria-label="Set colour Violet (#7c5cd6)"]') as HTMLButtonElement
    expect(violet.getAttribute('aria-pressed')).toBe('true')
    act(() => { violet.click() })
    expect(onSelect).toHaveBeenCalledWith('')

    const noneBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent === 'None')
    expect(noneBtn).toBeDefined()
  })

  it('routes saveAccountAccentColor to the right endpoint and dispatches provider-connections-changed', async () => {
    const updateServer = vi.spyOn(llmConfigService, 'updateServerAccount').mockResolvedValue()
    const updatePersonal = vi.spyOn(llmConfigService, 'updateProviderConnection').mockResolvedValue()
    const remoteUpdate = vi.fn().mockResolvedValue(undefined)
    vi.mocked(serverAccounts).mockReturnValue({ updateAccount: remoteUpdate } as unknown as ReturnType<typeof serverAccounts>)

    const events: Event[] = []
    const listener = (e: Event) => events.push(e)
    window.addEventListener('provider-connections-changed', listener)

    const serverAcct = { id: 'global:claude-code', provider: 'claude-code', display_name: 'Claude Code', scope: 'global', relation: 'server', auth_method: 'server', updated_at: '', can_manage: true } as ProviderConnection
    const ownAcct = { id: 'acc-work', provider: 'claude-code', display_name: 'Work', scope: 'user', relation: 'own', auth_method: 'cli_login', updated_at: '', can_manage: true } as ProviderConnection
    const sharedAcct = { id: 'acc-shared', provider: 'claude-code', display_name: 'Shared', scope: 'user', relation: 'shared_with_you', auth_method: 'cli_login', updated_at: '', can_manage: false } as ProviderConnection

    expect(canEditAccountColor(serverAcct)).toBe(true)
    expect(canEditAccountColor(ownAcct)).toBe(true)
    expect(canEditAccountColor(sharedAcct)).toBe(false)

    await saveAccountAccentColor(serverAcct, '#2563eb')
    expect(updateServer).toHaveBeenCalledWith('claude-code', { accent_color: '#2563eb' })

    await saveAccountAccentColor(ownAcct, '#7c5cd6')
    expect(updatePersonal).toHaveBeenCalledWith('acc-work', { accent_color: '#7c5cd6' })

    await saveAccountAccentColor(ownAcct, '#0f766e', 'ssh-box-1')
    expect(serverAccounts).toHaveBeenCalledWith('ssh-box-1')
    expect(remoteUpdate).toHaveBeenCalledWith('acc-work', { accent_color: '#0f766e' })
    expect(events).toHaveLength(3)

    window.removeEventListener('provider-connections-changed', listener)
  })
})
