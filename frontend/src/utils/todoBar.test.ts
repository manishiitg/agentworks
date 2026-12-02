import { describe, expect, it } from 'vitest'
import type { PollingEvent } from '../services/api-types'
import { latestTodo, TODO_CONTINUE_MESSAGE } from './todoBar'

let seq = 0
const ev = (type: string, data: Record<string, unknown> = {}) => ({ id: `e${++seq}`, type, data, timestamp: '' }) as unknown as PollingEvent
const user = (content: string) => ev('user_message', { content })
const plan = (...statuses: string[]) => ev('coding_agent_plan', { plan_id: 'p1', provider: 'codex-cli', items: statuses.map((status, i) => ({ id: `s${i}`, text: `Step ${i}`, status })) })

describe('latestTodo', () => {
  it('shows the newest list with the step in progress', () => {
    const todo = latestTodo([user('fix it'), plan('completed', 'running', 'pending')])
    expect(todo?.done).toBe(1)
    expect(todo?.current?.text).toBe('Step 1')
    expect(todo?.stopped).toBe(false)
  })

  it('leaves once the person sends new work, but stays for Continue and automated nudges', () => {
    const base = [user('fix it'), plan('completed', 'pending')]
    expect(latestTodo([...base, user('something else')])).toBeUndefined()
    expect(latestTodo([...base, user('[AGENT_CONTINUE] Your plan still has steps')])).toBeDefined()
    expect(latestTodo([...base, user(TODO_CONTINUE_MESSAGE)])).toBeDefined()
  })

  // A Stop before Continue belongs to the turn already continued; only a Stop after the newest message counts.
  it('marks stopped only for a Stop after the newest message', () => {
    expect(latestTodo([user('fix it'), plan('completed', 'pending'), ev('context_cancelled')])?.stopped).toBe(true)
    expect(latestTodo([user('fix it'), plan('completed', 'pending'), ev('context_cancelled'), user(TODO_CONTINUE_MESSAGE)])?.stopped).toBe(false)
  })
})
