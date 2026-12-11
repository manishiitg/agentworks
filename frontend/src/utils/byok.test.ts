// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { useCommandDialogStore } from '../stores/useCommandDialogStore'
import { freeModelErrorHint, initialByokPicks, openChatModelPickerEvent, openModelPicker } from './byok'

afterEach(() => {
  vi.restoreAllMocks()
})

describe('byok helpers', () => {
  it('pre-stars up to 4 live free tool-capable OpenRouter models including the free router', () => {
    const picks = initialByokPicks('openrouter', [
      { model_id: 'openrouter/nvidia/nemotron-3.5-super-vl:free', model_name: 'Nemotron 3.5', is_free: true, recommended: true },
      { model_id: 'openrouter/nvidia/nemotron-3-ultra-550b-a55b:free', model_name: 'Nemotron 3 Ultra', is_free: true, recommended: true },
      { model_id: 'openrouter/google/gemma-4-31b-it:free', model_name: 'Gemma 4', is_free: true, recommended: true },
      { model_id: 'openrouter/baidu/ernie-5.5-flash-preview:free', model_name: 'ERNIE 5.5', is_free: true, recommended: true },
      { model_id: 'openrouter/openrouter/free', model_name: 'Free Models Router', is_free: true, recommended: true },
      { model_id: 'openrouter/vendor/chat-only:free', model_name: 'Chat Only', is_free: true, recommended: false },
      { model_id: 'openrouter/vendor/paid-agent', model_name: 'Paid Agent', is_free: false, recommended: true },
    ], 'openrouter/nvidia/nemotron-3.5-super-vl:free')

    expect(picks).toEqual([
      'openrouter/nvidia/nemotron-3.5-super-vl:free',
      'openrouter/nvidia/nemotron-3-ultra-550b-a55b:free',
      'openrouter/google/gemma-4-31b-it:free',
      'openrouter/openrouter/free',
    ])
  })

  it('pre-stars up to 4 live free recommended NVIDIA NIM models', () => {
    const picks = initialByokPicks('nvidia', [
      { model_id: 'nvidia/z-ai/glm-5.3-flash', model_name: 'z-ai/glm-5.3-flash', is_free: true, recommended: true },
      { model_id: 'nvidia/nvidia/nemotron-3.5-lightning-30b-a3b', model_name: 'nvidia/nemotron-3.5-lightning-30b-a3b', is_free: true, recommended: true },
      { model_id: 'nvidia/nvidia/nemotron-3.5-super-vl-120b-a12b', model_name: 'nvidia/nemotron-3.5-super-vl-120b-a12b', is_free: true, recommended: true },
      { model_id: 'nvidia/nvidia/nemotron-3-ultra-550b-a55b', model_name: 'nvidia/nemotron-3-ultra-550b-a55b', is_free: true, recommended: true },
      { model_id: 'nvidia/moonshotai/kimi-k3.1-pro', model_name: 'moonshotai/kimi-k3.1-pro', is_free: true, recommended: true },
    ], 'nvidia/z-ai/glm-5.3-flash')

    expect(picks).toEqual([
      'nvidia/z-ai/glm-5.3-flash',
      'nvidia/nvidia/nemotron-3.5-lightning-30b-a3b',
      'nvidia/nvidia/nemotron-3.5-super-vl-120b-a12b',
      'nvidia/nvidia/nemotron-3-ultra-550b-a55b',
    ])
  })

  it('keeps single default pick for non-free-catalog services', () => {
    expect(initialByokPicks('groq', [
      { model_id: 'groq/openai/gpt-oss-120b', model_name: 'GPT-OSS 120B', is_free: false, recommended: true },
      { model_id: 'groq/qwen/qwen3-32b', model_name: 'Qwen 3 32B', is_free: false, recommended: true },
    ], 'groq/openai/gpt-oss-120b')).toEqual(['groq/openai/gpt-oss-120b'])
  })

  it('opens the active chat model picker when handled, and falls back to global dialog otherwise', () => {
    const openDialog = vi.fn()
    vi.spyOn(useCommandDialogStore, 'getState').mockReturnValue({ openDialog } as never)

    const handler = (event: Event) => { event.preventDefault() }
    window.addEventListener(openChatModelPickerEvent, handler)
    openModelPicker()
    window.removeEventListener(openChatModelPickerEvent, handler)
    expect(openDialog).not.toHaveBeenCalled()

    openModelPicker()
    expect(openDialog).toHaveBeenCalledWith('models')
  })

  it('flags rate-limited or missing free models with a recovery hint', () => {
    expect(freeModelErrorHint('HTTP 429 Too Many Requests')).toContain('Pick another model')
    expect(freeModelErrorHint('All good')).toBeNull()
  })
})
