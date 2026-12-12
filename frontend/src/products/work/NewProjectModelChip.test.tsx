// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { TID } from '../../testids'
import { NewProjectModelChip } from './NewProjectModelChip'

vi.mock('./useWorkModelChoices', async original => ({
  ...await original<typeof import('./useWorkModelChoices')>(),
  useWorkModelSources: () => ({
    options: [{ id: 'first', provider: 'first', label: 'Example CLI', default: true }],
    accounts: [{ id: 'global:first', provider: 'first', display_name: 'Local', scope: 'global' }],
    providerManifest: [],
  }),
  useWorkModelChoices: () => ({
    defaultForOption: () => ({ modelId: 'fast' }),
    levelsForModel: () => [{ id: 'low', label: 'Low' }, { id: 'high', label: 'High' }],
    effortForModel: (_id: string, requested?: string) => requested || 'high',
    workProviderIds: ['first'], accountModels: [],
    selectableModels: [{ model_id: 'fast', model_name: 'Fast' }],
  }),
}))

it('uses the chat setup rows and a separate effort chip for a new project', async () => {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  const change = vi.fn()
  const byId = (id: string) => document.querySelector<HTMLButtonElement>(`[data-testid="${id}"]`)!
  try {
    await act(async () => { root.render(<NewProjectModelChip onChange={change} />) })
    expect(byId(TID.COMPOSER_MODEL_CHIP).textContent).toContain('Fast')
    expect(byId(TID.COMPOSER_EFFORT_CHIP).textContent).toContain('High')
    await act(async () => { byId(TID.COMPOSER_MODEL_CHIP).click() })
    expect(byId(TID.MODEL_SETUP_MODEL).textContent).toContain('Fast')
    expect(byId(TID.MODEL_SETUP_CLI).textContent).toContain('Example CLI')
    expect(byId(TID.MODEL_SETUP_ACCOUNT).textContent).toContain('Account')
    expect(byId(TID.MODEL_SETUP_MENU).textContent).not.toContain('Login')
    expect(change).toHaveBeenLastCalledWith({ provider: 'first', modelId: 'fast', reasoningEffort: 'high', connectionId: 'global:first' })
  } finally {
    await act(async () => root.unmount())
    host.remove()
  }
})
