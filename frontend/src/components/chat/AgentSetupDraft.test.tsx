// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { AgentSetupDraft, parseAgentDraft } from './AgentSetupDraft'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
it.each([true, false])(
  'preview never submits; confirmation only requests agent sharing when selected (%s)',
  (share) => {
    const host = document.createElement('div')
    const root = createRoot(host)
    const send = vi.fn()
    const draft = parseAgentDraft(
      '```agent-setup\n{"purpose":"Team chat access","features":"Sharing","responsibilities":"Manage sharing","examples":["Who can view?","Who can pair?","How to invite?"]}\n```',
    )!
    act(() => root.render(<AgentSetupDraft draft={draft} share={share} send={send} />))
    const click = (label: string) =>
      act(() =>
        Array.from(host.querySelectorAll('button'))
          .find((button) => button.textContent === label)!
          .click(),
      )
    click('Confirm & continue')
    click('Questions only')
    click('Preview card')
    expect(send).not.toHaveBeenCalled()
    click(share ? 'Share agent only' : 'Save changes')
    const card = JSON.parse(send.mock.calls[0][0].split('\n').at(-1))
    expect(card.share).toBe(share ? 'team' : undefined)
    expect(card.chat_share).toBeUndefined()
    expect(card.keep_chat_private).toBeUndefined()
    act(() => root.unmount())
  },
)
