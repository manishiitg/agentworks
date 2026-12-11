// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ComposerByokInlinePicker, clearByokComposerCatalogCache } from './ComposerByokPicker'
import { llmConfigService, type ProviderConnection } from '../../services/llm-config-api'
import { BYOK_SERVICES } from '../../utils/byok'

afterEach(() => {
  document.body.innerHTML = ''
  clearByokComposerCatalogCache()
  vi.restoreAllMocks()
})

const nvidiaService = BYOK_SERVICES.find(service => service.id === 'nvidia')!
const account: ProviderConnection = {
  id: 'nim-1',
  provider: 'pi-cli',
  display_name: 'NVIDIA NIM key',
  scope: 'user',
  auth_method: 'api_key',
  underlying_provider: 'nvidia',
  allowed_models: ['nvidia/z-ai/glm-5.3-flash'],
  updated_at: '2026-12-11T10:00:00Z',
  relation: 'own',
  can_manage: true,
}

describe('ComposerByokInlinePicker', () => {
  it('searches pinned favorites + live catalog, triggers 1-click use on unpinned matches, and carries search into Browse modal', async () => {
    vi.spyOn(llmConfigService, 'byokModels').mockResolvedValue({
      models: [
        { model_id: 'nvidia/z-ai/glm-5.3-flash', model_name: 'z-ai/glm-5.3-flash', is_free: true, recommended: true },
        { model_id: 'nvidia/moonshotai/kimi-k3.1-pro', model_name: 'moonshotai/kimi-k3.1-pro', is_free: true, recommended: true },
        { model_id: 'nvidia/qwen/qwen3-coder-480b', model_name: 'qwen/qwen3-coder-480b', is_free: true, recommended: false },
      ],
      default_model: 'nvidia/z-ai/glm-5.3-flash',
    })

    const onSelectPinned = vi.fn()
    const onUseCatalogModel = vi.fn()
    const onTogglePin = vi.fn()
    const onOpenBrowse = vi.fn()

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)

    await act(async () => {
      root.render(
        <ComposerByokInlinePicker
          account={account}
          service={nvidiaService}
          pinnedModels={[{ id: 'nvidia/z-ai/glm-5.3-flash', label: 'z-ai/glm-5.3-flash', isFree: true }]}
          currentModel="nvidia/z-ai/glm-5.3-flash"
          onSelectPinned={onSelectPinned}
          onUseCatalogModel={onUseCatalogModel}
          onTogglePin={onTogglePin}
          onOpenBrowse={onOpenBrowse}
        />,
      )
    })

    // Catalog loads and shows count on Browse button
    expect(host.textContent).toContain('Browse all NVIDIA NIM models (3)…')

    // Typing "kimi" reveals unpinned catalog match under "More from NVIDIA NIM"
    const input = host.querySelector('input[aria-label="Search NVIDIA NIM models"]') as HTMLInputElement
    expect(input).toBeTruthy()
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
      setter?.call(input, 'kimi')
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })

    expect(host.textContent).toContain('More from NVIDIA NIM')
    const matchBtn = host.querySelector('button[data-id="nvidia/moonshotai/kimi-k3.1-pro"]') as HTMLButtonElement
    expect(matchBtn).toBeTruthy()
    await act(async () => { matchBtn.click() })
    expect(onUseCatalogModel).toHaveBeenCalledWith('nvidia/moonshotai/kimi-k3.1-pro')

    // Clicking Browse forwards current search text
    const browseBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes('Browse all NVIDIA NIM models'))
    expect(browseBtn).toBeTruthy()
    await act(async () => { browseBtn?.click() })
    expect(onOpenBrowse).toHaveBeenCalledWith('kimi')

    await act(async () => { root.unmount() })
  })
})
