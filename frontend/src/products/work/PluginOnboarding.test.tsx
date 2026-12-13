// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import api from '../../services/api'
import { PluginOnboarding } from './PluginOnboarding'

vi.mock('../../services/api', () => ({ default: { get: vi.fn(), post: vi.fn() } }))

it('keeps discovery separate from import and never submits a conflict or installed package', async () => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  const data = {
    checked: { 'codex-cli': true },
    plugins: ['installed', 'ready', 'conflict', 'unsupported'].map(status => ({
      name: status, id: status, status, source: 'Codex', skills: ['one', 'two'], scope: 'personal',
    })),
    imported: 0,
  }
  vi.mocked(api.get).mockResolvedValueOnce({ data })
  vi.mocked(api.post).mockResolvedValueOnce({ data: { ...data, imported: 1 } })
  const close = vi.fn()
  await act(async () => root.render(<PluginOnboarding workspace="Crew/example" close={close} />))
  expect(host.querySelectorAll('input')).toHaveLength(1)
  expect(host.querySelector('input')?.checked).toBe(false)
  expect(api.post).not.toHaveBeenCalled()
  await act(async () => { host.querySelector('input')!.click() })
  await act(async () => { host.querySelectorAll('button')[1].click() })
  expect(api.post).toHaveBeenCalledWith('/api/skills/discover', { ids: ['ready'] }, { params: { workspace_path: 'Crew/example', provider: 'plugins' } })
  expect(host.textContent).toContain('Imported 1')
  await act(async () => { host.querySelector('button')!.click() })
  expect(close).toHaveBeenCalledOnce()
  await act(async () => root.unmount())
  host.remove()
})
