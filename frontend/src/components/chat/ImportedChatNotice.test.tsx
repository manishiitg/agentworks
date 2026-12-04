// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it } from 'vitest'

import { ImportedChatNotice } from './ImportedChatNotice'

;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const KEY = 'proj:chat:import-abc-recent'

function mount(sent: boolean) {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  act(() => root.render(<ImportedChatNotice conversationKey={KEY} sent={sent} />))
  return { host, rerender: (next: boolean) => act(() => root.render(<ImportedChatNotice conversationKey={KEY} sent={next} />)), unmount: () => act(() => root.unmount()) }
}

afterEach(() => { localStorage.clear(); document.body.innerHTML = '' })

// #5590: the notice stayed at the top of an imported chat forever.
describe('ImportedChatNotice', () => {
  it('hides for good once the person sends a message', () => {
    const view = mount(false)
    expect(view.host.querySelector('[data-testid="imported-chat-notice"]')).not.toBeNull()
    view.rerender(true)
    expect(view.host.querySelector('[data-testid="imported-chat-notice"]')).toBeNull()
    view.unmount()
    expect(mount(false).host.querySelector('[data-testid="imported-chat-notice"]')).toBeNull()
  })

  it('hides with the close button', () => {
    const view = mount(false)
    act(() => (view.host.querySelector('button[aria-label="Hide this notice"]') as HTMLButtonElement).click())
    expect(view.host.querySelector('[data-testid="imported-chat-notice"]')).toBeNull()
  })
})
