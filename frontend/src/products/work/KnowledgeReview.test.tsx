// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { KnowledgeReview } from './KnowledgeReview'
import { teamRequest } from './teamApi'

vi.mock('./teamApi', () => ({teamRequest: vi.fn(), teamFailure: () => ({message:'Review unavailable'})}))
Object.assign(globalThis, {IS_REACT_ACT_ENVIRONMENT:true})

it('only requests setup on click and does not discard a failed review', async () => {
  const host = document.createElement('div')
  const root = createRoot(host)
  const request = vi.mocked(teamRequest)
  const setup = vi.fn(() => true)
  const target = { project:'example' }
  request.mockResolvedValueOnce({pending:[{id:'p',title:'Proposal',note:'Decision',link:'https://github.com/example/project/pull/1'}]})
  const click = (text:string) => act(async () => {
    const button = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes(text))
    expect(button).toBeDefined()
    button!.click()
  })
  try {
    await act(async () => root.render(<KnowledgeReview target={target} requestSetup={setup}/>))
    expect(request).toHaveBeenCalledTimes(1)
    expect(setup).not.toHaveBeenCalled()
    request.mockRejectedValueOnce(new Error('unavailable'))
    await click('Approve')
    expect(host.textContent).toContain('Review unavailable')
    expect(host.textContent).toContain('Decision')
    request.mockResolvedValueOnce({ok:true})
    await click('Dismiss')
    expect(request).toHaveBeenLastCalledWith(target,'/checklists','POST',{action:'knowledge_dismiss',source_id:'p'})
    expect(host.textContent).not.toContain('Decision')
    await click('watch a pull request')
    expect(setup).toHaveBeenCalledTimes(1)
    expect(host.textContent).toContain('Setup requested')
  } finally { await act(async () => root.unmount()) }
})
