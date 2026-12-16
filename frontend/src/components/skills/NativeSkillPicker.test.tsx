// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import NativeSkillPicker, { useNativeSkillCatalog } from './NativeSkillPicker'
const fixture = vi.hoisted(() => ({ invocation: vi.fn() }))
vi.mock('../../api/skills', () => ({ skillsApi: fixture }))
vi.mock('../../stores/useAuthStore', () => ({ useAuthStore: (select: (value: unknown) => unknown) => select({ user: { id: 'owner' } }) }))
vi.mock('../../stores/useWorkspaceConnectionStore', () => ({ useWorkspaceConnectionStore: (select: (value: unknown) => unknown) => select({ activeWorkspaceId: 'server' }) }))
const host = document.createElement('div'); document.body.append(host)
const root = createRoot(host)
afterEach(() => { act(() => root.render(null)); fixture.invocation.mockReset() })

// PLAT-746-1008: a pending response from the old CLI/chat cannot replace the
// new CLI's verdict. Selecting a skill only returns its opaque ID, not a send.
it('chooses an explicit skill and discards a late catalog from another CLI', async () => {
  const skill = { id:'current-review',name:'review',description:'Review actual changes',source:'Prepared for this chat',provider:'codex-cli' }
  let finishOld: ((value: unknown) => void) | undefined
  fixture.invocation.mockImplementation((_workspace, _session, provider) => provider === 'claude-code' ? new Promise(resolve => { finishOld = resolve }) : Promise.resolve({skills:[skill],provider,prepared:true,supported:true,message:'Choose a skill'}))
  const choose = vi.fn()
  const Harness = ({provider}: {provider:string}) => {
    const state = useNativeSkillCatalog('Crew/example','current',provider,true)
    return <NativeSkillPicker {...state} refresh={state.refresh} choose={choose} close={() => {}} />
  }
  await act(async () => root.render(<Harness provider="claude-code" />))
  await act(async () => root.render(<Harness provider="codex-cli" />))
  await act(async () => finishOld?.({skills:[{...skill,id:'wrong-old-skill',name:'old-private'}],provider:'claude-code',prepared:true,supported:true,message:'Old'}))
  expect(document.body.textContent).toContain('Review actual changes')
  expect(document.body.textContent).not.toContain('old-private')
  await act(async () => [...document.querySelectorAll('button')].find(button => button.textContent?.includes('Review actual changes'))!.click())
  expect(choose).toHaveBeenCalledWith(skill)
  expect(fixture.invocation).toHaveBeenLastCalledWith('Crew/example','current','codex-cli')
})

it('reuses the current scope catalog immediately on reopen and merges shared_pending follow-up (#8661)', async () => {
  const localSkill = { id: 'project:local-one', name: 'local-one', description: 'Local skill', source: 'Project skill', provider: 'codex-cli' }
  const sharedSkill = { id: 'shared:team:guide', name: 'guide', description: 'Shared team guide', source: 'Shared plugin · team', provider: 'codex-cli' }
  let finishWaitShared: ((value: unknown) => void) | undefined
  let finishReopen: ((value: unknown) => void) | undefined
  let call = 0
  fixture.invocation.mockImplementation((_workspace, session, provider, options?: { waitShared?: boolean }) => {
    call++
    if (session === 'other') return new Promise(() => {})
    if (options?.waitShared) {
      return new Promise(resolve => { finishWaitShared = resolve })
    }
    if (call === 1) {
      return Promise.resolve({ skills: [localSkill], provider, prepared: true, supported: true, shared_pending: true, message: 'Choose a skill' })
    }
    return new Promise(resolve => { finishReopen = resolve })
  })
  const Harness = ({ enabled, session = 'current' }: { enabled: boolean; session?: string }) => {
    const state = useNativeSkillCatalog('Crew/example', session, 'codex-cli', enabled)
    return enabled ? <NativeSkillPicker {...state} refresh={state.refresh} choose={() => {}} close={() => {}} /> : null
  }

  // First open: local skill appears immediately while waitShared fills shared skill in background.
  await act(async () => root.render(<Harness enabled />))
  expect(document.body.textContent).toContain('Local skill')
  expect(document.body.textContent).not.toContain('Reading this chat’s skills')
  expect(fixture.invocation).toHaveBeenLastCalledWith('Crew/example', 'current', 'codex-cli', { waitShared: true })

  await act(async () => finishWaitShared?.({ skills: [localSkill, sharedSkill], provider: 'codex-cli', prepared: true, supported: true, message: 'Choose a skill' }))
  expect(document.body.textContent).toContain('Shared team guide')

  // Close and reopen same scope: both skills show immediately with no loading flash while revalidating.
  await act(async () => root.render(<Harness enabled={false} />))
  await act(async () => root.render(<Harness enabled />))
  expect(document.body.textContent).toContain('Local skill')
  expect(document.body.textContent).toContain('Shared team guide')
  expect(document.body.textContent).not.toContain("Reading this chat's skills")
  expect(finishReopen).toBeDefined()

  // Switching to another session discards the previous scope immediately.
  await act(async () => root.render(<Harness enabled session="other" />))
  expect(document.body.textContent).not.toContain('Local skill')
  expect(document.body.textContent).toContain("Reading this chat's skills")
})
