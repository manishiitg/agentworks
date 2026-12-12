import { expect, it } from 'vitest'
import { stripNextSteps } from './nextSteps'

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
