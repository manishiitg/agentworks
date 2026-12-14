// @vitest-environment happy-dom
import { expect, it } from 'vitest'
import { useChatStore, type ChatTab } from '../../stores/useChatStore'
import { matchesWorkConversation } from '../../utils/workConversationKey'
import { takeTabPinCost, workTabPins } from '../../stores/workTabPins'

it('matches both projects in one pass, skips draft edits and still sees pin changes and closure', () => {
  const previous = useChatStore.getState().chatTabs
  let visits = 0
  const tab = (project: string, pinned?: boolean, view = false) => ({
    config: {},
    metadata: {
      get agentProfileProjectId() { visits++; return project },
      agentProfileId: 'work', agentProfileConversationKey: 'key', agentProfileTabPinned: pinned, isViewOnly: view,
    },
  } as unknown as ChatTab)
  const select = (project: string) => workTabPins(useChatStore.getState().chatTabs, project, 1)
  try {
    useChatStore.setState({ chatTabs: {
      view: tab('a', false, true), first: tab('a'), duplicate: tab('a', false), second: tab('b', false),
    } })
    visits = 0
    const first = select('a')
    expect(Object.hasOwn(first, 'key')).toBe(true)
    expect(first.key).toBeUndefined()
    expect(select('b')).toEqual({ key: false })
    expect(visits).toBeLessThanOrEqual(4)
    for (let i = 0; i < 20; i++) {
      useChatStore.getState().setTabConfig('first', { inputText: String(i) })
      const before = visits
      select('a')
      select('b')
      expect(visits).toBe(before)
    }
    expect(takeTabPinCost()).toMatch(/^finds_before=42,passes=1,ms=\d+$/)
    useChatStore.getState().setTabMetadata('first', { agentProfileTabPinned: true })
    expect(select('a')).toEqual({ key: true })
    useChatStore.setState({ chatTabs: {} })
    expect(select('a')).toEqual({})
  } finally {
    useChatStore.setState({ chatTabs: previous })
  }
})

it('visits fewer tabs than the old per-row find for the same projected pins', () => {
  const projects = Array.from({ length: 12 }, (_, i) => 'p' + i)
  const keys = Array.from({ length: 20 }, (_, i) => 'key' + i)
  let visits = 0
  const tabs: Record<string, ChatTab> = {}
  for (const project of projects) for (const key of keys) {
    tabs[project + key] = { metadata: {
      get agentProfileProjectId() { visits++; return project },
      agentProfileId: 'work', agentProfileConversationKey: key, agentProfileTabPinned: key === keys[0],
    } } as unknown as ChatTab
  }
  const measure = (select: (project: string) => (boolean | undefined)[]) => {
    visits = 0
    const start = performance.now()
    const pins = projects.map(select)
    return { pins, visits, ms: performance.now() - start }
  }
  const before = measure(project => {
    const all = Object.values(tabs)
    return keys.map(key => all.find(tab => matchesWorkConversation(tab, 'work', project, key))?.metadata?.agentProfileTabPinned)
  })
  const after = measure(project => {
    const pins = workTabPins(tabs, project, keys.length)
    return keys.map(key => pins[key])
  })
  takeTabPinCost()
  expect(after.pins).toEqual(before.pins)
  expect(after.visits).toBe(Object.keys(tabs).length)
  expect(after.visits).toBeLessThan(before.visits)
  if (process.env.CI) console.info('sidebar_tabs', {
    visits_before: before.visits, visits_after: after.visits, ms_before: before.ms, ms_after: after.ms,
  })
})
