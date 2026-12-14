// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { skillsApi, type PackageRelease } from '../../api/skills'
import { PluginPackagesPanel } from './PluginPackagesPanel'

vi.mock('../../api/skills', () => ({ skillsApi: { packages: vi.fn() } }))
it('shows an inspect step, sends only the chosen skills and retains the selection on update', async () => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
  const host = document.createElement('div')
  const root = createRoot(host)
  const changed = vi.fn()
  const preview: PackageRelease = {
    unavailable: ['hooks'],
    adapters: [{ provider: 'codex-cli', version: '1.0', transport: 'app-server', host: 'local-darwin', native_if_prepared: true, reason: 'requires_matching_release' }],
    id: 'demo', version: '1', source: 'example/demo', choice: '', name: 'demo', digest: 'preview',
    skills: ['one', 'two'].map(name => ({ name, description: 'skill', files: 2, scripts: ['scripts/check.sh'], hash: name, alias: name })),
  }
  const current = { ...preview, digest: 'installed', skills: preview.skills.slice(0, 1) }
  const api = vi.mocked(skillsApi.packages)
  api.mockResolvedValueOnce({ installed: [] })
    .mockResolvedValueOnce({ installed: [], preview })
    .mockResolvedValueOnce({ installed: [{ current }], inventory: { demo: { scope: 'project', digest: current.digest, guides: { one: 'local_override' } } } })
    .mockResolvedValueOnce({ installed: [{ current }], preview: { ...preview, version: '2', digest: 'update' } })
    .mockRejectedValueOnce(new Error('package changed'))
  const click = async (text: string) => {
    const btn = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.trim() === text)
    expect(btn, text).toBeTruthy()
    await act(async () => { btn!.click() })
  }
  await act(async () => root.render(<PluginPackagesPanel workspacePath="Crew/example" onChanged={changed} />))
  const target = host.querySelector('select')!
  expect(target.value).toBe('')
  expect(host.querySelector<HTMLInputElement>('input[type="file"]')!.disabled).toBe(true)
  await act(async () => {
    target.value = 'project'
    target.dispatchEvent(new Event('change', { bubbles: true }))
  })
  await act(async () => { host.querySelector('form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })) })
  expect(host.textContent).toContain('scripts/check.sh')
  expect(host.textContent).toContain('local-darwin')
  expect(host.textContent).toContain('hooks')
  expect(changed).not.toHaveBeenCalled()
  await act(async () => host.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')[1].click())
  await click('Install 1 skill')
  expect(api).toHaveBeenLastCalledWith('Crew/example', expect.objectContaining({ action: 'install', scope: 'project', selected: ['one'], digest: 'preview' }))
  expect(host.textContent).toContain('This project only')
  expect(host.textContent).toContain('A local skill takes this name.')
  await click('Check for updates')
  await click('Update 1 skill')
  expect(api).toHaveBeenLastCalledWith('Crew/example', expect.objectContaining({ scope: 'project', base: 'installed', digest: 'update', selected: ['one'] }))
  expect(host.textContent).toContain('package changed')
  expect(changed).toHaveBeenCalledTimes(1)
  await act(async () => root.unmount())
})

it('reviews an independent personal copy and warns before revealing it', async () => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
  const host = document.createElement('div')
  const root = createRoot(host)
  const current: PackageRelease = {
    id: 'sample', version: '1', source: 'example/sample', choice: '', name: 'sample', digest: 'pin',
    skills: [{ name: 'one', description: 'sample', files: 1, hash: 'one', alias: 'one' }],
  }
  const project = { personal_available: true, installed: [{ current }] }
  const api = vi.mocked(skillsApi.packages)
  api.mockResolvedValueOnce(project)
    .mockResolvedValueOnce({ ...project, preview: { ...current, digest: 'preview' } })
    .mockResolvedValueOnce({ ...project, personal: [{ current: { ...current, digest: 'personal' } }] })
  const click = async (text: string) => {
    const btn = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.trim() === text)
    expect(btn, text).toBeTruthy()
    await act(async () => { btn!.click() })
  }
  await act(async () => root.render(<PluginPackagesPanel workspacePath="Crew/example" onChanged={vi.fn()} />))
  await click('Also install for me')
  expect(host.textContent).toContain('project version stays active')
  await click('Install 1 skill')
  expect(api).toHaveBeenLastCalledWith('Crew/example', expect.objectContaining({ scope: 'personal', action: 'install', digest: 'preview', base: undefined }))
  await click('Remove…')
  expect(host.textContent).toContain('Your personal release')
  expect(host.querySelectorAll('button').length).toBeGreaterThan(2)
  await act(async () => root.unmount())
})

it('hides a personal plugin just in this project, then offers to show it again', async () => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
  const host = document.createElement('div')
  const root = createRoot(host)
  const current: PackageRelease = { id: 'sample', version: '1', source: 'example/sample', choice: '', name: 'sample', digest: 'personal', skills: [] }
  const api = vi.mocked(skillsApi.packages)
  const result = { personal_available: true, installed: [], personal: [{ current }] }
  api.mockResolvedValueOnce(result).mockResolvedValueOnce({ ...result, personal: [{ current, hidden: true }] }).mockResolvedValueOnce(result)
  await act(async () => root.render(<PluginPackagesPanel workspacePath="Crew/example" onChanged={vi.fn()} />))
  for (const action of ['hide', 'show']) {
    const button = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.trim().toLowerCase() === action + ' in this project')
    expect(button).toBeTruthy()
    await act(async () => { button!.click() })
    expect(api).toHaveBeenLastCalledWith('Crew/example', expect.objectContaining({ action, scope: 'personal', id: 'sample', base: 'personal' }))
  }
  await act(async () => root.unmount())
})

it('defaults new installs to personal but confirms existing project pins in place', async () => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  const current: PackageRelease = {
    id: 'sample', version: '1', source: 'example/sample', choice: '', name: 'sample', digest: 'pin',
    skills: [{ name: 'one', description: 'sample', files: 1, hash: 'one', alias: 'one' }],
  }
  const api = vi.mocked(skillsApi.packages)
  for (const scope of ['personal', 'project'] as const) {
    const list = { personal_available: true, installed: scope === 'project' ? [{ current }] : [] }
    api.mockResolvedValueOnce(list)
      .mockResolvedValueOnce({ ...list, resolved_scope: scope, preview: { ...current, digest: 'preview' } })
      .mockResolvedValueOnce(list)
    await act(async () => root.render(<PluginPackagesPanel key={scope} workspacePath="Crew/example" onChanged={vi.fn()} />))
    expect(host.querySelector('select')!.selectedOptions[0].textContent).toContain('For me')
    const source = host.querySelector<HTMLInputElement>('input[placeholder="owner/repository"]')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(source, current.source)
      source.dispatchEvent(new Event('input', { bubbles: true }))
    })
    const inspect = host.querySelector('form button') as HTMLButtonElement
    expect(inspect.disabled).toBe(false)
    await act(async () => inspect.click())
    expect(api).toHaveBeenLastCalledWith('Crew/example', expect.objectContaining({ action: 'inspect', source: current.source, scope: undefined }))
    const confirm = Array.from(host.querySelectorAll('button')).find(button => button.textContent?.includes('1 skill'))
    await act(async () => confirm!.click())
    expect(api).toHaveBeenLastCalledWith('Crew/example', expect.objectContaining({ action: 'install', scope, base: scope === 'project' ? 'pin' : undefined }))
  }
  await act(async () => root.unmount())
  host.remove()
})

it('keeps a withdrawn release only after confirmation and hides update and restore controls', async () => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
  const host = document.createElement('div')
  const root = createRoot(host)
  const current = { id: 'kit', name: 'Kit', version: '1', source: 'company-plugin:kit', digest: 'installed', skills: [], choice: '' }
  const api = vi.mocked(skillsApi.packages)
  api.mockClear()
  api.mockResolvedValueOnce({ installed: [{ current, previous: current, share_state: 'withdrawn', can_keep: true }] })
    .mockResolvedValueOnce({ installed: [{ current, archived: true }] })
  await act(async () => root.render(<PluginPackagesPanel workspacePath="Crew/example" onChanged={vi.fn()} />))
  const click = async (text: string) => act(async () => {
    Array.from(host.querySelectorAll('button')).find(b => b.textContent === text)!.click()
  })
  expect(host.textContent).toContain('No longer shared')
  expect(host.textContent).not.toMatch(/Check for updates|Roll back/)
  await click('Keep local copy')
  expect(api).toHaveBeenCalledTimes(1)
  await click('Keep local copy')
  expect(api).toHaveBeenLastCalledWith('Crew/example', expect.objectContaining({ action: 'keep', base: current.digest, source: current.source }))
  expect(host.textContent).toContain('Local copy saved')
  expect(host.textContent).not.toMatch(/Check for updates|Roll back|Keep local copy/)
  await act(async () => root.unmount())
})

it('confirms the exact shared rollback selected by the owner', async () => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
  const host = document.createElement('div')
  const root = createRoot(host)
  const current = { id: 'kit', name: 'Kit', version: '2', source: 'company-plugin:kit', digest: 'installed', skills: [{ name: 'new', alias: 'new', hash: 'a', files: 1, description: '' }], choice: '' }
  const previous = { ...current, version: '1', digest: 'prior', skills: [{ ...current.skills[0], name: 'old', alias: 'old' }] }
  const api = vi.mocked(skillsApi.packages)
  api.mockClear()
  api.mockResolvedValueOnce({ installed: [{ current, previous, share_state: 'active', can_rollback: true }] })
    .mockResolvedValueOnce({ installed: [{ current: previous, share_state: 'active' }] })
  await act(async () => root.render(<PluginPackagesPanel workspacePath="Crew/example" onChanged={vi.fn()} />))
  const click = async (text: string) => act(async () => {
    Array.from(host.querySelectorAll('button')).find(b => b.textContent === text)!.click()
  })
  await click('Roll back')
  expect(host.textContent).toContain('Restore /old')
  expect(host.textContent).toContain('Remove /new')
  expect(api).toHaveBeenCalledTimes(1)
  await click('Confirm')
  expect(api).toHaveBeenLastCalledWith('Crew/example', expect.objectContaining({ action: 'rollback', scope: 'project', base: current.digest, digest: previous.digest }))
  await act(async () => root.unmount())
})

it('shows outstanding cleanup when reopened even with no installed packages', async () => {
  const host = document.createElement('div')
  const root = createRoot(host)
  vi.mocked(skillsApi.packages).mockResolvedValueOnce({ installed: [], cleanup_incomplete: true })
    .mockResolvedValueOnce({ installed: [] })
  await act(async () => root.render(<PluginPackagesPanel workspacePath="Crew/example" onChanged={vi.fn()} />))
  expect(host.querySelector('[role="alert"]')?.textContent).toMatch(/old plugin files/)
  await act(async () => Array.from(host.querySelectorAll('button')).find(b => b.textContent === 'Refresh')!.click())
  expect(host.querySelector('[role="alert"]')).toBeNull()
  await act(async () => root.unmount())
})
