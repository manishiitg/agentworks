// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { HandOffCard } from './ContinueOnline'

const mockTeamRequest = vi.fn()

vi.mock('../../products/work/teamApi', () => ({
  teamRequest: (...args: unknown[]) => mockTeamRequest(...args),
  teamFailure: (cause: unknown) => ({ message: String(cause) }),
}))

vi.mock('../../products/work/openOwnOnlineAgent', () => ({
  openOwnOnlineAgent: () => false,
}))

vi.mock('../../utils/openProjectInPlace', () => ({
  openProjectInPlace: () => undefined,
}))

vi.mock('../../utils/agentPurposeDraft', () => ({
  sendToTab: () => undefined,
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

describe('HandOffCard (#6900)', () => {
  beforeEach(() => {
    mockTeamRequest.mockReset()
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('uses items_only=1 for background checks and requests full preview only when compose opens', async () => {
    mockTeamRequest.mockImplementation((_target: unknown, path: string) => {
      if (path.includes('items_only=1')) {
        return Promise.resolve({ ready: false, repos: [], items: [] })
      }
      return Promise.resolve({
        ready: true,
        server: 'example.com',
        online_project_name: 'Online',
        repos: [{ name: 'app', remote: 'org/app', default_branch: 'main', dirty_count: 0, unpushed: 0, fetch: 'ok' }],
        items: [],
      })
    })

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<HandOffCard project="proj-1" chatKey="chat-1" streaming={false} />)
      })

      expect(mockTeamRequest).toHaveBeenCalledTimes(1)
      expect(mockTeamRequest).toHaveBeenLastCalledWith({ project: 'proj-1' }, '/hand-offs?key=chat-1&items_only=1')

      // Opening the Hand-off compose UI triggers the full preview (without items_only=1).
      await act(async () => {
        window.dispatchEvent(new CustomEvent('agentworks:hand-off-open', { detail: { project: 'proj-1', chatKey: 'chat-1' } }))
      })

      expect(mockTeamRequest).toHaveBeenCalledTimes(2)
      expect(mockTeamRequest).toHaveBeenLastCalledWith({ project: 'proj-1' }, '/hand-offs?key=chat-1')
    } finally {
      await act(async () => root.unmount())
    }
  })
})
