import { expect, it } from 'vitest'
import type { PollingEvent } from '../services/api-types'
import { currentNextStepsEvent, nextStepsOf, parseNextSteps, stripNextSteps } from './nextSteps'

const reply = 'X is done.\n\n```next\n{"summary": "X moved; Substack is next.", "question": "Which project next?", "options": ["Substack", "hetzner-ssh"]}\n```\n'

it('reads the card from the end of a reply and hides the block from its text', () => {
  expect(parseNextSteps(reply)).toEqual({ summary: 'X moved; Substack is next.', question: 'Which project next?', options: [{ text: 'Substack' }, { text: 'hetzner-ssh' }] })
  expect(stripNextSteps(reply)).toBe('X is done.')
  // Still streaming: the open block is hidden too.
  expect(stripNextSteps('X is done.\n\n```next\n{"summary": "X mo')).toBe('X is done.')
  expect(stripNextSteps('Plain reply.')).toBe('Plain reply.')
  expect(parseNextSteps('```next\nnot json\n```')).toBeUndefined()
  expect(parseNextSteps('```next\n{"question": "Which?", "options": []}\n```')).toBeUndefined()
})

it('shows the card only for the last reply after the person last wrote', () => {
  const completion = (id: string, content: string) => ({ id, type: 'unified_completion', data: { data: { content } } }) as unknown as PollingEvent
  const user = { id: 'u2', type: 'user_message', data: {} } as unknown as PollingEvent
  expect(currentNextStepsEvent([completion('c1', reply)])?.id).toBe('c1')
  expect(nextStepsOf(completion('c1', reply))?.options).toEqual([{ text: 'Substack' }, { text: 'hetzner-ssh' }])
  expect(currentNextStepsEvent([completion('c1', reply), user])).toBeUndefined()
  expect(currentNextStepsEvent([completion('c1', reply), user, completion('c2', 'Done, nothing waiting.')])).toBeUndefined()
})

it('an answer can start a goal or a plan, with a plain label for apps without them', () => {
  const text = '```next\n{"question": "How?", "options": [{"goal": "All workspace tests pass", "label": "Fix and rerun until green"}, {"plan": "Move history to the database"}, "Leave it", {"other": 1}]}\n```'
  expect(parseNextSteps(text)?.options).toEqual([
    { text: 'Fix and rerun until green', goal: 'All workspace tests pass' },
    { text: 'Move history to the database', plan: 'Move history to the database' },
    { text: 'Leave it' },
  ])
})

it('hides an earlier reply card when a provisional user message sits before a late completion (#5326)', () => {
  const durableUser = (id: string, sequence: number) => ({
    id,
    type: 'user_message',
    sequence,
    data: { type: 'user_message', data: { content: 'earlier prompt' } },
  }) as unknown as PollingEvent
  const provisionalUser = {
    id: 'user:sub-stuck',
    type: 'user_message',
    data: { type: 'user_message', data: { content: 'newer prompt', metadata: { provisional: true, client_message_id: 'sub-stuck', confirmation: 'confirmed' } } },
  } as unknown as PollingEvent
  const lateCompletion = (id: string, content: string) => ({
    id,
    type: 'unified_completion',
    sequence: 20,
    reply_blocks_complete: true,
    data: { type: 'unified_completion', data: { content } },
  }) as unknown as PollingEvent

  // Late completion from turn 1 arriving after turn 2's provisional user bubble must not render below turn 2.
  expect(currentNextStepsEvent([durableUser('u1', 10), provisionalUser, lateCompletion('c1', reply)])).toBeUndefined()
  // Once the stranded provisional bubble is removed, the previous reply's card can show again.
  expect(currentNextStepsEvent([durableUser('u1', 10), lateCompletion('c1', reply)])?.id).toBe('c1')
  // A newer durable turn after an older provisional still shows the newer reply's card.
  expect(currentNextStepsEvent([provisionalUser, durableUser('u2', 25), lateCompletion('c2', reply)])?.id).toBe('c2')
})

it('parses the final ```next block and keeps prose intact when a reply contains two blocks (#6053)', () => {
  const multi = [
    'First pass answer.',
    '',
    '```next',
    '{"summary":"Pass 1 summary.","question":"Old question?","options":["Old A","Old B"]}',
    '```',
    '',
    'Follow-up check confirmed.',
    '',
    '```next',
    '{"summary":"Pass 2 summary.","question":"Ready to run?","options":["Yes, run it","Wait"]}',
    '```',
  ].join('\n')

  expect(parseNextSteps(multi)).toEqual({
    summary: 'Pass 2 summary.',
    question: 'Ready to run?',
    options: [{ text: 'Yes, run it' }, { text: 'Wait' }],
  })
  expect(stripNextSteps(multi)).toBe('First pass answer.\n\nFollow-up check confirmed.')

  // Closed first block plus a still-streaming second block hides both while keeping prose.
  const streamingSecond = [
    'First pass answer.',
    '',
    '```next',
    '{"summary":"Pass 1","question":"Old?","options":["A"]}',
    '```',
    '',
    'Follow-up check confirmed.',
    '',
    '```next',
    '{"summary":"Still writ',
  ].join('\n')
  expect(stripNextSteps(streamingSecond)).toBe('First pass answer.\n\nFollow-up check confirmed.')
  expect(parseNextSteps(streamingSecond)).toBeUndefined()
})
