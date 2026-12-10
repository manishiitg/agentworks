// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import type { ProjectTask } from './useCrewPanel'
import { HeldDraft } from './HeldDraft'

const api = vi.hoisted(() => ({ approveDraft: vi.fn(), dismissDraft: vi.fn() }))
vi.mock('../../api/conditionTriggers', () => ({ conditionTriggersApi: api }))
vi.mock('../../stores/useChatStore', () => ({ useChatStore: { getState: () => ({ addToast: vi.fn() }) } }))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const task = {
  id: 't7', title: 'Send reply to #releases', needs_you: 'Send this reply?', choices: ['Send', 'Edit', "Don't send"],
  draft: 'Build is ready.', draft_target: { draft_id: 'draft-1', source: 'slack', tool: 'slack_post', target_id: 'C1', label: '#releases' },
} as unknown as ProjectTask
const styles = { btn: '', primary: '', text: '' }

let host: HTMLDivElement
afterEach(() => { host?.remove(); vi.clearAllMocks() })

function render() {
  host = document.createElement('div')
  document.body.appendChild(host)
  act(() => { createRoot(host).render(<HeldDraft projectId="project-1" task={task} styles={styles}/>) })
  return (label: string) => [...host.querySelectorAll('button')].find(b => b.textContent === label)!
}

// A held reply on an Autopilot task is sent or skipped by the server directly (#6961), not by messaging an agent.
it('sends the edited held reply via approve_draft and skips via dismiss_draft', async () => {
  api.approveDraft.mockResolvedValue({})
  api.dismissDraft.mockResolvedValue({})
  const button = render()
  act(() => { button('Edit').click() })
  const box = host.querySelector('textarea')!
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(box, 'Build is ready to test.')
    box.dispatchEvent(new Event('input', { bubbles: true }))
  })
  await act(async () => { button('Send edited').click() })
  expect(api.approveDraft).toHaveBeenCalledWith('project-1', 'draft-1', 'Build is ready to test.')
  await act(async () => { button("Don't send").click() })
  expect(api.dismissDraft).toHaveBeenCalledWith('project-1', 'draft-1')
})
