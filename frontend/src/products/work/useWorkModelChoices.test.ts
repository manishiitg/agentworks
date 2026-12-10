import { describe, expect, it } from 'vitest'
import type { ProviderManifestEntry } from '../../services/llm-config-api'
import { isAccountListedProvider } from './useWorkModelChoices'

const manifestEntry = (id: string, capabilities: string[]): ProviderManifestEntry => ({
  id,
  display_name: id,
  description: '',
  kind: 'local_cli',
  integration_kind: 'coding_agent',
  model_selection_mode: 'fixed_tier',
  auth_description: '',
  install_available: false,
  auth_configured: true,
  usable: true,
  requires_api_key: false,
  supports_dynamic_models: false,
  default_model_id: '',
  models: [],
  capabilities,
})

describe('isAccountListedProvider', () => {
  it('recognizes built-in cursor-cli and agy-cli even before manifest loads', () => {
    expect(isAccountListedProvider('cursor-cli')).toBe(true)
    expect(isAccountListedProvider('agy-cli')).toBe(true)
    expect(isAccountListedProvider('muse-cli')).toBe(false)
  })

  it('recognizes any CLI advertising the account_models capability in providerManifest', () => {
    const manifest = [
      manifestEntry('muse-cli', ['text', 'account_models']),
      manifestEntry('codex-cli', ['text']),
    ]
    expect(isAccountListedProvider('muse-cli', manifest)).toBe(true)
    expect(isAccountListedProvider('codex-cli', manifest)).toBe(false)
  })
})
