import { expect, it } from 'vitest'
import { currentNextStepsEvent, stripNextSteps } from './nextSteps'
import type { PollingEvent } from '../services/api-types'

const reply = 'X is done.\n\n```next\n{"summary": "X moved; Substack is next.", "question": "Which project next?", "options": ["Substack", "hetzner-ssh"]}\n```\n'

it('hides the trailing ```next block (closed or still streaming) from displayed text', () => {
  expect(stripNextSteps(reply)).toBe('X is done.')
  expect(stripNextSteps('X is done.\n\n```next\n{"summary": "X mo')).toBe('X is done.')
  expect(stripNextSteps('Plain reply.')).toBe('Plain reply.')
})

it('strips multiple ```next blocks while keeping prose intact (#6053)', () => {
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
  expect(stripNextSteps(multi)).toBe('First pass answer.\n\nFollow-up check confirmed.')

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
})

it('currentNextStepsEvent preserves the person-turn card across intervening agent-message turns (#7512)', () => {
  const personMsg: PollingEvent = { id: 'u1', type: 'user_message', data: { data: { content: 'Check PR' } } }
  const cardReply: PollingEvent = { id: 'a1', type: 'unified_completion', data: { data: { final_result: reply } } }
  const agentMsg: PollingEvent = {
    id: 'u-agent',
    type: 'user_message',
    data: { data: { content: 'FYI from peer agent', metadata: { source: 'agent_message', message_id: 'm1' } } },
  }
  const agentReply: PollingEvent = {
    id: 'a-agent',
    type: 'unified_completion',
    reply_to_agent_message_id: 'm1',
    data: { data: { final_result: 'Acknowledged.' } },
  } as PollingEvent
  const pureBatchMsg: PollingEvent = {
    id: 'u-batch',
    type: 'user_message',
    data: { data: { content: 'Queued agent note', metadata: { source: 'queued_batch', combined_person_input: false } } },
  }
  const pureBatchReply: PollingEvent = {
    id: 'a-batch',
    type: 'unified_completion',
    data: { data: { final_result: 'Got it.' } },
  }

  expect(currentNextStepsEvent([personMsg, cardReply, agentMsg])?.id).toBe('a1')
  expect(currentNextStepsEvent([personMsg, cardReply, agentMsg, agentReply])?.id).toBe('a1')
  expect(currentNextStepsEvent([personMsg, cardReply, agentMsg, agentReply, pureBatchMsg, pureBatchReply])?.id).toBe('a1')

  // A normal person message or a mixed person+agent batch clears the old card.
  const nextPersonMsg: PollingEvent = { id: 'u2', type: 'user_message', data: { data: { content: 'Thanks' } } }
  const mixedBatchMsg: PollingEvent = {
    id: 'u-mixed',
    type: 'user_message',
    data: { data: { content: 'Person + agent', metadata: { source: 'queued_batch', combined_person_input: true } } },
  }
  expect(currentNextStepsEvent([personMsg, cardReply, agentMsg, agentReply, nextPersonMsg])).toBeUndefined()
  expect(currentNextStepsEvent([personMsg, cardReply, mixedBatchMsg])).toBeUndefined()
})
