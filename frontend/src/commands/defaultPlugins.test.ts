import { expect, it, vi } from 'vitest'
import { pluginRemoved, refreshPlugins } from './defaultPlugins'
import { skillsApi } from '../api/skills'

vi.mock('../api/skills', () => ({ skillsApi: { defaultPlugins: vi.fn() } }))
vi.mock('../stores/useChatStore', () => ({ useChatStore: { getState: () => ({
  activeTabId: 'a', chatTabs: { a: { metadata: { agentProfileWorkspace: 'Crew/a/' } }, b: { metadata: { agentProfileWorkspace: 'Crew/b' } } },
}) } }))
it('applies project removals across tabs without affecting another project or command', async () => {
  const id = 'agentworks.review'
  vi.mocked(skillsApi.defaultPlugins).mockImplementation(async (_, change) => ({
    can_manage: true, plugins: [{ id, command: 'review', description: '', installed: change?.installed ?? true }],
  }))
  await refreshPlugins('Crew/a', { id, installed: false })
  expect(pluginRemoved('review')).toBe(true)
  expect(pluginRemoved('review', 'b')).toBe(false)
  expect(pluginRemoved('discuss')).toBe(false)
  await refreshPlugins('Crew/a', { id, installed: true })
  expect(pluginRemoved('review')).toBe(false)
})
