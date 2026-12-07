// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it } from 'vitest'
import { CapacityHandoffNotice } from './CapacityHandoffNotice'
import { useQueuedMessageControlsStore } from '../../stores/useQueuedMessageControlsStore'
import { normalizeProductChatFailure } from '../../platform/chat/productChatFailure'
import type { UsageLimitRecoveryStatus } from '../../../shared/session/types'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
const base = { messages: {}, canEdit: true, editable: false, busyMessageId: null, act: () => {} }
afterEach(() => useQueuedMessageControlsStore.getState().set('cap', undefined))

async function render(choices: UsageLimitRecoveryStatus, switched: string[] = []) {
  const host = document.createElement('div'), root = createRoot(host)
  await act(async () => {
    useQueuedMessageControlsStore.getState().set('cap', {
      ...base,
      loadCapacityChoices: async () => choices,
      switchAndContinue: async (account, reason) => { switched.push(`${account.connection_id}/${account.model_id}/${reason}`) },
    })
    root.render(<CapacityHandoffNotice sessionId="cap" eventId="ev-cap" />)
  })
  return { host, root }
}

// #6125: a model-at-capacity refusal from any coding app becomes the capacity card, not a usage limit or throttle.
it('maps each app capacity refusal to model_capacity and keeps rate limits separate', () => {
  for (const raw of [
    'codex-cli model at capacity: Selected model is at capacity. Please try a different model.',
    'claude run reported an error result: API Error: 529 overloaded_error',
    'agy-cli turn failed: The model is overloaded. Please try again later.',
  ]) {
    const failure = normalizeProductChatFailure(raw)
    expect(failure.code).toBe('model_capacity')
    expect(failure.retryable).toBe(true)
  }
  expect(normalizeProductChatFailure('x', { code: 'model_capacity', providerMessage: 'The selected model is at capacity right now.', provider: 'codex-cli' }).code).toBe('model_capacity')
  expect(normalizeProductChatFailure('rate limit exceeded; overloaded').code).toBe('rate_limited')
})

// #6125: the person picks; the switch is sent with the capacity reason and the chat stays on the new model.
it('offers server choices, switches on click and says the chat now runs on it', async () => {
  const switched: string[] = []
  const { host, root } = await render({
    state: 'not_scheduled', can_cancel: false, can_switch: true,
    fallback_accounts: [
      { engine: 'codex', provider: 'codex-cli', connection_id: 'work', model_id: 'gpt-b', display_name: 'Codex · GPT B · same account', same_provider: true },
      { engine: 'codex', provider: 'codex-cli', connection_id: 'personal', model_id: 'gpt-a', display_name: 'Codex Personal', same_provider: true },
    ],
  }, switched)
  const primary = host.querySelector<HTMLButtonElement>('[data-testid="capacity-handoff-continue"]')
  expect(primary?.textContent).toContain('Continue on Codex · GPT B · same account')
  expect(host.querySelector('[data-testid="capacity-handoff-other"]')).not.toBeNull()
  await act(async () => primary!.click())
  expect(switched).toEqual(['work/gpt-b/model_capacity'])
  expect(host.textContent).toContain('Chat now runs on Codex · GPT B · same account')
  await act(async () => root.unmount())
})

// #6125: Wait just closes the choices; no choice and not-owner each say what to do instead.
it('closes on Wait and explains no-choice and not-owner cases', async () => {
  const ready = await render({ state: 'not_scheduled', can_cancel: false, can_switch: true, fallback_accounts: [{ engine: 'codex', provider: 'codex-cli', connection_id: 'p', display_name: 'Codex Personal' }] })
  await act(async () => ready.host.querySelector<HTMLButtonElement>('[data-testid="capacity-handoff-wait"]')!.click())
  expect(ready.host.textContent).toBe('')
  await act(async () => ready.root.unmount())

  const none = await render({ state: 'not_scheduled', can_cancel: false, can_switch: true, fallback_accounts: [] })
  expect(none.host.textContent).toContain('No other ready model or account')
  await act(async () => none.root.unmount())

  const other = await render({ state: 'not_scheduled', can_cancel: false, can_switch: false })
  expect(other.host.textContent).toContain("Only this chat's owner can move it")
  expect(other.host.querySelector('[data-testid="capacity-handoff-continue"]')).toBeNull()
  await act(async () => other.root.unmount())
})
