// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { BtwPanel } from './BtwPanel'
import { useBtwStore } from '../../utils/btwSideQuestion'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

// One Esc in the message box stopped the main chat's turn and left the /btw panel open: the panel must take it first.
it('Esc closes the /btw panel before the message box sees it', async () => {
  useBtwStore.setState({ byTab: { tab: { items: [{ id: 'q1', question: 'Side question', status: 'done', answer: 'Answer', at: Date.now() }], open: 'history' } } })
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => root.render(<><BtwPanel tabId="tab" onAddToChat={async () => true} /><textarea data-testid="composer" /></>))
  const composer = host.querySelector('[data-testid="composer"]') as HTMLTextAreaElement
  const composerEsc = vi.fn()
  composer.addEventListener('keydown', composerEsc)
  await act(async () => { composer.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })) })
  expect(composerEsc).not.toHaveBeenCalled()
  expect(useBtwStore.getState().byTab.tab.open).toBeNull()
  // The panel is closed, so the next Esc reaches the message box (and stops the turn there).
  await act(async () => { composer.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })) })
  expect(composerEsc).toHaveBeenCalledTimes(1)
  await act(async () => root.unmount())
  host.remove()
})
