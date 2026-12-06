import { expect, it } from 'vitest'
import { normalizeProductChatFailure } from './productChatFailure'

it('explains a rejected Pi Gemini key without asking for a CLI login (PLAT-872)', () => {
  const failure = normalizeProductChatFailure('pi-cli/google/gemini [auth]: API key not valid. API_KEY_INVALID', { provider: 'pi-cli' })
  expect(failure.code).toBe('authentication_failed')
  expect(failure.message).toContain('API key')
  expect(failure.title).not.toContain('not signed in')
  expect(failure.retryable).toBe(false)
})

it('reports a CLI stuck on its login screen as not signed in, not a connection problem (#252)', () => {
  const failure = normalizeProductChatFailure(
    'llm error: selected LLM failed: claude-code/claude-sonnet-5-5 [auth]: failed to clear stale Claude Code prompt draft "1. Claude account with subscription · Pro, Max, Team, or Enterprise": timed out waiting for Claude Code prompt draft to clear',
    { provider: 'claude-code' },
  )
  expect(failure.code).toBe('authentication_failed')
  expect(failure.title).toContain('not signed in')
  expect(failure.message).toContain('the model menu in the message box')
  expect(failure.retryable).toBe(false)
})

it('makes empty provider answers calm and retryable even when stamped internal_error retryable=false (#5838)', () => {
  const failure = normalizeProductChatFailure(
    'llm error: selected LLM failed: agy-cli/gemini-4-neon-high [unknown]: Antigravity returned no answer (stop reason: end_turn)',
    {
      code: 'internal_error',
      providerMessage: 'The response could not be completed.',
      nextStep: 'Open technical details and share them with your admin.',
      retryable: false,
    },
  )
  expect(failure.code).toBe('internal_error')
  expect(failure.title).toBe('No reply came back')
  expect(failure.message).toBe('Try sending it again.')
  expect(failure.retryable).toBe(true)
  expect(failure.technicalDetails).toContain('returned no answer')
})

it('deduplicates generic internal_error copy, drops admin prompt, and allows Retry (#5838)', () => {
  const failure = normalizeProductChatFailure('llm error: unexpected EOF from stream', {
    code: 'internal_error',
    providerMessage: 'The response could not be completed.',
    nextStep: 'Open technical details and share them with your admin.',
    retryable: false,
  })
  expect(failure.title).toBe('Couldn’t finish this reply')
  expect(failure.message).toBe('Try again, or open details if it keeps happening.')
  expect(failure.message).not.toContain('admin')
  expect(failure.retryable).toBe(true)
})
