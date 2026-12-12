// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { BtwPanel } from './BtwPanel'
import { useChatStore } from '../../stores/useChatStore'
import { useBtwStore } from '../../utils/btwSideQuestion'
import api from '../../services/api'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

function setReadyTab(tabId = 'tab') {
  useChatStore.setState({
    activeTabId: tabId,
    chatTabs: {
      [tabId]: {
        tabId,
        sessionId: 'sess-1',
        metadata: {
          agentProfileId: 'work',
          agentProfileConversationKey: 'conv-key-1',
          agentProfileTabCanWrite: true,
        },
      } as never,
    },
  })
}

beforeEach(() => {
  vi.spyOn(api, 'get').mockResolvedValue({ data: { items: [] } } as never)
  useBtwStore.setState({ byTab: {} })
  useChatStore.setState({ activeTabId: null, chatTabs: {} })
})

afterEach(() => {
  vi.restoreAllMocks()
})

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

it('Cmd+; opens quick input, focuses it without touching the main composer draft, submits via /btw fork, and toggles closed', async () => {
  setReadyTab('tab')
  const postSpy = vi.spyOn(api, 'post').mockResolvedValue({
    data: { conversation_key: 'conv-key-1::btw-1', session_id: 'btw-sess-1', name: 'btw: quick check' },
  } as never)

  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => root.render(<><BtwPanel tabId="tab" onAddToChat={async () => true} /><textarea data-testid="composer" defaultValue="unsent main draft" /></>))

  const composer = host.querySelector('[data-testid="composer"]') as HTMLTextAreaElement
  composer.focus()

  // Cmd+; opens quick input and focuses it without altering main composer draft.
  await act(async () => {
    composer.dispatchEvent(new KeyboardEvent('keydown', { key: ';', metaKey: true, bubbles: true }))
  })
  const input = host.querySelector('[data-testid="btw-input"]') as HTMLInputElement
  expect(input).not.toBeNull()
  expect(document.activeElement).toBe(input)
  expect(composer.value).toBe('unsent main draft')

  // Pressing Cmd+; while focused toggles it closed.
  await act(async () => {
    input.dispatchEvent(new KeyboardEvent('keydown', { key: ';', metaKey: true, bubbles: true }))
  })
  expect(host.querySelector('[data-testid="btw-compose"]')).toBeNull()

  // Reopen with Ctrl+;, submit a question, and verify fork API is called while main draft stays untouched.
  await act(async () => {
    window.dispatchEvent(new KeyboardEvent('keydown', { key: ';', ctrlKey: true, bubbles: true }))
  })
  const inputAgain = host.querySelector('[data-testid="btw-input"]') as HTMLInputElement
  expect(inputAgain).not.toBeNull()
  const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
  await act(async () => {
    setter?.call(inputAgain, 'is this safe?')
    inputAgain.dispatchEvent(new Event('input', { bubbles: true }))
  })
  const form = inputAgain.closest('form') as HTMLFormElement
  await act(async () => {
    form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
  })
  expect(postSpy).toHaveBeenCalledWith('/api/agent-profiles/work/conversation/fork', {
    conversation_key: 'conv-key-1',
    side_question: 'is this safe?',
  })
  expect(composer.value).toBe('unsent main draft')

  await act(async () => root.unmount())
  host.remove()
})

it('ignores Cmd+; inside dialogs and supports Ask another from an answered side question', async () => {
  setReadyTab('tab')
  useBtwStore.setState({
    byTab: {
      tab: {
        items: [{ id: 'q1', question: 'First?', status: 'done', answer: 'Yes.', at: Date.now() }],
        open: 'q1',
      },
    },
  })

  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => root.render(
    <>
      <BtwPanel tabId="tab" onAddToChat={async () => true} />
      <div role="dialog"><input data-testid="dialog-input" /></div>
    </>,
  ))

  const dialogInput = host.querySelector('[data-testid="dialog-input"]') as HTMLInputElement
  await act(async () => {
    dialogInput.dispatchEvent(new KeyboardEvent('keydown', { key: ';', metaKey: true, bubbles: true }))
  })
  expect(host.querySelector('[data-testid="btw-compose"]')).toBeNull()
  expect(host.querySelector('[data-testid="btw-panel"]')).not.toBeNull()

  const askAnother = Array.from(host.querySelectorAll('button')).find(btn => btn.textContent === 'Ask another')
  expect(askAnother).not.toBeUndefined()
  await act(async () => { askAnother?.click() })
  expect(host.querySelector('[data-testid="btw-compose"]')).not.toBeNull()
  expect(host.textContent).toContain('First?')

  await act(async () => root.unmount())
  host.remove()
})

// #7215: teammate side-check (/btw) shows who asked and clarifies that only this exchange is visible, not their private chat.
it('shows teammate requester header and privacy note for teammate side threads', async () => {
  setReadyTab('tab')
  useBtwStore.setState({
    byTab: {
      tab: {
        items: [{
          id: 'q-team',
          question: 'Did PR #42 merge?',
          status: 'done',
          answer: 'Yes, merged at 10:15.',
          at: Date.now(),
          askedBy: 'u-priya',
          askedByName: 'Priya',
        }],
        open: 'q-team',
      },
    },
  })
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => root.render(<BtwPanel tabId="tab" onAddToChat={async () => true} />))

  expect(host.textContent).toContain('Side thread · Priya')
  expect(host.textContent).not.toContain('read-only')
  expect(host.querySelector('[data-testid="btw-teammate-privacy-note"]')?.textContent).toContain("Only this exchange is visible here, not Priya's private chat.")

  // Without a display name, fall back to "a teammate" — never expose a raw user ID.
  await act(async () => {
    useBtwStore.setState({
      byTab: {
        tab: {
          items: [{ id: 'q-raw', question: 'Status?', status: 'done', answer: 'Good.', at: Date.now(), askedBy: 'user-raw-id-99' }],
          open: 'q-raw',
        },
      },
    })
  })
  expect(host.textContent).toContain('Side thread · a teammate')
  expect(host.textContent).not.toContain('user-raw-id-99')
  expect(host.querySelector('[data-testid="btw-teammate-privacy-note"]')?.textContent).toContain('Only this exchange is visible here, not their private chat.')

  await act(async () => root.unmount())
  host.remove()
})
