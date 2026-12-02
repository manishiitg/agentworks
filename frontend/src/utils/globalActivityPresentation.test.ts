import { describe, expect, it } from 'vitest'
import { crewActivityTitle, crewProjectLabel } from './globalActivityPresentation'
import type { ChatTab } from '../stores/useChatStore'

function tabWith(overrides: Partial<ChatTab>): ChatTab {
  return {
    tabId: 'tab-1',
    name: 'Chat',
    sessionId: 'sess-1',
    metadata: {},
    ...overrides,
  } as ChatTab
}

describe('crewActivityTitle and crewProjectLabel', () => {
  it('prefers the agent tab name over the project name', () => {
    const tab = tabWith({
      name: 'ui/ux',
      metadata: { agentProfileProjectTitle: 'example-project' },
    })
    expect(crewActivityTitle(tab, 'Agent chat')).toBe('ui/ux')
    expect(crewProjectLabel(tab)).toBe('example-project')
  })

  it('uses Main for the default agent tab named Chat', () => {
    const tab = tabWith({
      name: 'Chat',
      metadata: { agentProfileIsDefaultAgent: true, agentProfileProjectTitle: 'example-project' },
    })
    expect(crewActivityTitle(tab, 'Agent chat')).toBe('Main')
    expect(crewProjectLabel(tab)).toBe('example-project')
  })

  it('falls back to session title when tab is absent', () => {
    expect(crewActivityTitle(undefined, 'Issue lead')).toBe('Issue lead')
    expect(crewProjectLabel(undefined)).toBe('')
  })
})
