import { afterEach, describe, expect, it, vi } from 'vitest'
import { llmConfigService, type ProviderManifestEntry } from '../../services/llm-config-api'
import { clearAccountModelClientCache, fetchAccountModelsCached, isAccountListedProvider, peekAccountModelsCache } from './useWorkModelChoices'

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

describe('fetchAccountModelsCached', () => {
  afterEach(() => {
    clearAccountModelClientCache()
    vi.restoreAllMocks()
  })

  it('deduplicates concurrent requests and caches non-empty account lists for instant hydration', async () => {
    const spy = vi.spyOn(llmConfigService, 'getProviderModels').mockResolvedValue({
      provider: 'agy-cli',
      model_selection_mode: 'dynamic',
      models: [{ model_id: 'gemini-4-neon-high', model_name: 'Gemini 4 Neon (High)' }],
      source: 'cli_account',
    })
    const params = { connection_id: 'acct-1', workspace_path: '', product: 'work' }
    const [first, second] = await Promise.all([
      fetchAccountModelsCached('agy-cli', params),
      fetchAccountModelsCached('agy-cli', params),
    ])
    expect(spy).toHaveBeenCalledTimes(1)
    expect(first.models).toHaveLength(1)
    expect(second.models).toHaveLength(1)
    expect(peekAccountModelsCache('agy-cli', params)?.models[0]?.model_id).toBe('gemini-4-neon-high')
  })
})
