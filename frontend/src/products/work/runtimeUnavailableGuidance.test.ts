// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from 'vitest'
import { runtimeUnavailableMessage } from './useWorkModelChoices'
import type { ProviderManifestEntry } from '../../services/llm-config-api'

const originalElectronAPI = window.electronAPI

afterEach(() => {
  window.electronAPI = originalElectronAPI
})

function manifest(overrides: Partial<ProviderManifestEntry>): ProviderManifestEntry {
  return {
    id: 'muse-cli',
    display_name: 'Muse',
    runtime_available: false,
    install_available: false,
    ...overrides,
  } as ProviderManifestEntry
}

describe('runtimeUnavailableMessage', () => {
  it('returns empty string when runtime is available', () => {
    expect(runtimeUnavailableMessage(manifest({ runtime_available: true }), 'Muse', true)).toBe('')
  })

  it('shows PowerShell install command on Windows when in-app install is unavailable', () => {
    window.electronAPI = { platform: 'win32' }
    const msg = runtimeUnavailableMessage(
      manifest({ install_available: false, install_command: 'irm https://dev.meta.ai/install.ps1 | iex' }),
      'Muse',
      true,
    )
    expect(msg).toContain('Muse is not installed on this PC')
    expect(msg).toContain('irm https://dev.meta.ai/install.ps1 | iex')
    expect(msg).toContain('PowerShell')
  })

  it('states honestly when a provider has no native Windows installer', () => {
    window.electronAPI = { platform: 'win32' }
    const msg = runtimeUnavailableMessage(
      manifest({ id: 'agy-cli', display_name: 'Antigravity', install_available: false, install_command: '' }),
      'Antigravity',
      true,
    )
    expect(msg).toContain('not available locally on this PC')
    expect(msg).toContain('online/server project')
  })

  it('points to Settings → AI accounts when in-app install is available on macOS', () => {
    window.electronAPI = { platform: 'darwin' }
    const msg = runtimeUnavailableMessage(
      manifest({ install_available: true, install_command: 'curl ... | bash' }),
      'Muse',
      true,
    )
    expect(msg).toBe('Muse is not installed on this Mac. Install it in Settings → AI accounts.')
  })

  it('reports server-side missing CLI for remote/server contexts', () => {
    const msg = runtimeUnavailableMessage(manifest({}), 'Muse', false)
    expect(msg).toBe('Muse is not installed on this server.')
  })
})
