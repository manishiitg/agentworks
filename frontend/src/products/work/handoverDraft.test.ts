import { describe, expect, it } from 'vitest'
import { handoverPeople, handoverPrompt } from './handoverDraft'

// #7449: the handover is addressed by the teammate's user ID (a stable identity); a name can change or be shared.
describe('handoverPrompt', () => {
  it('targets the teammate by user ID, not by name', () => {
    const people = handoverPeople({
      people: [
        { user_id: 'me', name: 'Sender', you: true, active: true, can_remove: false },
        { user_id: 'user-42', name: 'Dev', you: false, active: true, can_remove: false },
        { user_id: 'user-7', name: 'Invited', you: false, active: false, can_remove: true, note: 'invited' },
      ],
      agents: [],
    })
    expect(people.map(p => p.user_id)).toEqual(['user-42'])
    const prompt = handoverPrompt({ what: 'chat', person: people[0], ask: 'fix', when: 'today', note: '', tracker: true })
    expect(prompt).toContain('target="person:user-42"')
    expect(prompt).not.toContain('person:Dev')
  })
})
