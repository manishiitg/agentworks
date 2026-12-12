// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import api from '../../services/api'
import { useChatStore } from '../../stores/useChatStore'
import { TID } from '../../testids'
import { openDiscussSetup, useDiscussStore } from '../../utils/chatDiscuss'
import { DiscussPanel } from './DiscussPanel'

vi.mock('../../products/work/useWorkModelChoices', () => {
  const sources = { options: [], accounts: null, providerManifest: [] }
  return { useWorkModelSources: () => sources }
})

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

it('opens a chat with no stored discussion and renders its first /discuss setup', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue({ data: { items: [] } })
  const tabId = await useChatStore.getState().createChatTab(
    'Project chat',
    { agentProfileId: 'work', agentProfileConversationKey: 'discussion-chat' },
    'discussion-session',
    { activate: false },
  )
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  const panel = () => host.querySelector(`[data-testid="${TID.DISCUSS_PANEL}"]`)

  try {
    expect(useDiscussStore.getState().byTab[tabId]).toBeUndefined()
    await act(async () => {
      root.render(<DiscussPanel tabId={tabId} workspacePath="" onAddToChat={async () => true} />)
    })
    expect(panel()).toBeNull()

    await act(async () => openDiscussSetup(tabId))
    expect(panel()?.getAttribute('data-state')).toBe('setup')
    expect(host.querySelector(`[data-testid="${TID.DISCUSS_QUESTION}"]`)).toBeNull()
    expect(panel()?.textContent).not.toContain('Est. $')

    await act(async () => openDiscussSetup(tabId, 'Review this draft'))
    expect(panel()?.getAttribute('data-state')).toBe('setup')
    const focusInput = host.querySelector(`[data-testid="${TID.DISCUSS_QUESTION}"]`) as HTMLInputElement | null
    expect(focusInput?.value).toBe('Review this draft')
  } finally {
    await act(async () => root.unmount())
    host.remove()
    useDiscussStore.setState({ byTab: {} })
    useChatStore.setState({ chatTabs: {} })
    get.mockRestore()
  }
})
