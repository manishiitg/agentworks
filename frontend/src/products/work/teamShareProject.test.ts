import { expect, it, vi } from 'vitest'
import { localShareSource, reviewTeamProject } from './teamShareProject'

it('keeps online access in place even when a server calls its own connection local', () => {
  expect(localShareSource(false, 'local')).toBe(false)
  expect(localShareSource(true, 'remote')).toBe(false)
  expect(localShareSource(true, 'local')).toBe(true)
  expect(localShareSource(true)).toBe(true)
})

it('never guesses between linked projects with the same name or falls back after an offline review', async () => {
  const projects = ['one', 'two'].map(id => ({ id, name: 'Reports' }))
  const load = vi.fn(async (_id: string): Promise<{data: { projects: typeof projects; blocked?: string[] }}> => { throw new Error('offline') })
  const select = vi.fn()
  const review = await reviewTeamProject('source', 'app', {projects}, load, select)
  expect(review.projects).toEqual(projects)
  expect(select).not.toHaveBeenCalled()
  expect(load).not.toHaveBeenCalled()
  await expect(reviewTeamProject('source', 'workflow', {projects, blocked:['one']}, load, select)).rejects.toThrow('offline')
  expect(load.mock.calls).toEqual([['two']])
})
