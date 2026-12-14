// @vitest-environment happy-dom
import { expect, it } from 'vitest'
import { useChatStore, type ChatTab } from '../../stores/useChatStore'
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
