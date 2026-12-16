import { expect, it } from 'vitest'
import { supportsNativeGoal, visibleNativeGoalCommands } from './nativeGoalCapability'
it('offers goal only when the selected chat program has server-reported support (PLAT-746)', () => {
  const programs = { first: true, second: false }
  const commands = [{ command: 'autopilot-goal' }, { command: 'compact' }]
  expect(visibleNativeGoalCommands(commands, supportsNativeGoal(programs, 'first'))).toEqual(commands)
  for (const provider of ['second', 'unknown', null]) expect(visibleNativeGoalCommands(commands, supportsNativeGoal(programs, provider))).toEqual([{ command: 'compact' }])
  expect(supportsNativeGoal(undefined, 'first')).toBe(false)
  // Adding native support is a server change, not a frontend program-name list.
  expect(supportsNativeGoal({ ...programs, second: true }, 'second')).toBe(true)
})
// #5584: /plan is listed only where the chat's program has plan mode.
it('offers plan only when the chat program supports plan mode', () => {
  const commands = [{ command: 'plan' }, { command: 'compact' }]
  expect(visibleNativeGoalCommands(commands, false, true)).toEqual(commands)
  expect(visibleNativeGoalCommands(commands, true, false)).toEqual([{ command: 'compact' }])
})
