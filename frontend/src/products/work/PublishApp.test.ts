import { expect, it } from 'vitest'
import { oneStepDefaults } from './PublishApp'

// #8041: Move online starts with everything the app's saved links name. A linked agent gets a new agent online for
// the app; a message schedule moves only when it has someone to deliver to, so the one-step button is never blocked.
it('chooses every saved link and leaves only undeliverable message schedules on the Mac', () => {
  const links = { linked_agents: ['helper'], linked_functions: [], tables: ['orders'], workflows: ['refresh'], timers: ['daily', 'nightly', 'ping'], assets: [] }
  const out = oneStepDefaults({
    local_agents: [{ id: 'helper', name: 'Orders helper' }],
    timer_workflows: { daily: 'refresh' },
    timer_agents: { nightly: 'helper', ping: 'someone-else' },
  }, links, 'Orders board')
  expect(out.routes.helper).toBe('new:helper')
  expect(out.roles.helper).toContain('Orders board')
  expect(out.selected.timers).toEqual(['daily', 'nightly'])
  expect(out.selected.tables).toEqual(['orders'])
})
