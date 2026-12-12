// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { CodeChatConnectionStatus } from './CodeChatConnectionStatus'
import { useChatStore } from '../../stores/useChatStore'
import { useCapabilitiesStore } from '../../stores/useCapabilitiesStore'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'

const mocks = vi.hoisted(() => ({
  apiGet: vi.fn(),
  desktopRequest: vi.fn(),
  remoteProjectConnection: vi.fn(),
}))

vi.mock('../../services/api', async importOriginal => {
  const actual = await importOriginal<typeof import('../../services/api')>()
  return {
    ...actual,
    default: { ...actual.default, get: mocks.apiGet },
  }
})
vi.mock('../../services/desktopConnections', () => ({
  desktopRequest: mocks.desktopRequest,
}))
vi.mock('../../utils/remoteSessions', async importOriginal => ({
  ...await importOriginal<typeof import('../../utils/remoteSessions')>(),
  remoteProjectConnection: mocks.remoteProjectConnection,
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

function setupTab(projectId: string) {
  useChatStore.setState({
    chatTabs: {
      'tab-1': {
        tabId: 'tab-1',
        sessionId: 'sess-1',
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: projectId,
        },
      } as never,
    },
  })
}

afterEach(() => {
  useChatStore.setState({ chatTabs: {} })
  useCapabilitiesStore.setState({ capabilities: null, loading: false, error: null })
  useConnectedWorkStore.setState({ connections: [] })
  vi.clearAllMocks()
  document.body.innerHTML = ''
})

describe('CodeChatConnectionStatus', () => {
  it('uses the server host_label for the local desktop ("on this PC" on Windows, "on this computer" on Linux)', async () => {
    mocks.remoteProjectConnection.mockReturnValue('conn-1')
    mocks.desktopRequest.mockImplementation(async (path: string) => {
      if (path.endsWith('/this-mac')) {
        return { device_id: 'win-box-1234', host_label: 'this PC' }
      }
      return { linked: false }
    })
    mocks.apiGet.mockResolvedValue({
      data: {
        device_id: 'win-box-1234',
        folders: [{ path: 'C:\\Users\\alice\\Downloads' }],
      },
    })
    setupTab('proj-win')

    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<CodeChatConnectionStatus sessionId="sess-1" />)
      })
      expect(host.textContent).toBe('Using C:\\Users\\alice\\Downloads on this PC')
    } finally {
      await act(async () => {
        root.unmount()
      })
      host.remove()
    }
  })

  it('uses "on this computer" for Linux host_label and keeps remote device_id for another machine', async () => {
    mocks.remoteProjectConnection.mockReturnValue('conn-2')
    mocks.desktopRequest.mockImplementation(async (path: string) => {
      if (path.endsWith('/this-mac')) {
        return { device_id: 'linux-box-5678', host_label: 'this computer' }
      }
      return { linked: false }
    })
    mocks.apiGet.mockResolvedValue({
      data: {
        device_id: 'linux-box-5678',
        folders: [{ path: '/home/alice/Downloads' }],
      },
    })
    setupTab('proj-linux')

    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<CodeChatConnectionStatus sessionId="sess-1" />)
      })
      expect(host.textContent).toBe('Using /home/alice/Downloads on this computer')

      mocks.apiGet.mockResolvedValue({
        data: {
          device_id: 'other-laptop-9999',
          folders: [{ path: '/Users/alice/Downloads' }],
        },
      })
      await act(async () => {
        window.dispatchEvent(new Event('crew-laptop-settings-changed'))
      })
      expect(host.textContent).toBe('Using ~/Downloads on other-laptop-9999')
    } finally {
      await act(async () => {
        root.unmount()
      })
      host.remove()
    }
  })

  it('skips this-mac and laptop calls for SSH machine projects (#7412)', async () => {
    mocks.remoteProjectConnection.mockReturnValue('ssh-conn-1')
    useConnectedWorkStore.setState({
      connections: [{ id: 'ssh-conn-1', kind: 'ssh', name: 'devbox' } as never],
    })
    setupTab('proj-ssh')

    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<CodeChatConnectionStatus sessionId="sess-1" />)
      })
      expect(mocks.desktopRequest).not.toHaveBeenCalled()
      expect(mocks.apiGet).not.toHaveBeenCalled()
      expect(host.textContent).toBe('')
    } finally {
      await act(async () => {
        root.unmount()
      })
      host.remove()
    }
  })
})
