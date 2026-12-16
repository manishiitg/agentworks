// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { StartPage, type StartServer } from './StartPage'
import { TID } from '../../testids'
import { registerRemoteProject, unregisterRemoteProject } from '../../utils/remoteSessions'

const mocks = vi.hoisted(() => ({
  apiGet: vi.fn(),
  apiPost: vi.fn(),
  getLocation: vi.fn(),
  connections: [] as Array<{ id: string; name: string; server: string; kind?: string }>,
}))

vi.mock('../../stores/useConnectedWorkStore', () => ({
  useConnectedWorkStore: (select: (state: { connections: typeof mocks.connections }) => unknown) => select({ connections: mocks.connections }),
}))

vi.mock('../../services/api', () => ({
  default: { get: mocks.apiGet, post: mocks.apiPost },
  agentApi: {
    getAgentProfileChatModelState: vi.fn().mockResolvedValue({}),
    getProjectCreationLocation: mocks.getLocation,
  },
}))

vi.mock('./NewProjectModelChip', () => ({
  NewProjectModelChip: ({ connection, machineLabel }: { connection?: string; machineLabel?: string }) => (
    <div data-testid="mock-model-chip" data-connection={connection || 'local'} data-machine={machineLabel || 'local'} />
  ),
}))

vi.mock('./ConnectSSHModal', () => ({
  ConnectSSHModal: ({ onConnected, onClose }: { onConnected: (c: unknown) => void; onClose: () => void }) => (
    <div data-testid="connect-ssh-modal">
      <button type="button" data-testid="finish-ssh" onClick={() => onConnected({ id: 'aabbccdd11223344aabbccdd11223344', name: 'gpu-box', kind: 'ssh', ssh: { target: 'dev@gpu.example.com', remote_user: 'dev' } })}>
        Finish SSH
      </button>
      <button type="button" onClick={onClose}>Close SSH</button>
    </div>
  ),
}))

vi.mock('./RemoteFolderPickerModal', () => ({
  RemoteFolderPickerModal: ({ onSelect, onClose }: { onSelect: (path: string) => void; onClose: () => void }) => (
    <div data-testid="remote-folder-modal">
      <button type="button" data-testid="pick-remote-repo" onClick={() => onSelect('/home/dev/api-service')}>Pick Remote Repo</button>
      <button type="button" onClick={onClose}>Cancel</button>
    </div>
  ),
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

function findButtonByText(root: HTMLElement, text: string): HTMLButtonElement {
  const found = [...root.querySelectorAll('button')].find(btn => btn.textContent?.includes(text))
  if (!found) throw new Error(`Button containing ${text} not found`)
  return found
}

function setTextareaValue(el: HTMLTextAreaElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')?.set
  setter?.call(el, value)
  el.dispatchEvent(new Event('input', { bubbles: true }))
  el.dispatchEvent(new Event('change', { bubbles: true }))
}

describe('StartPage SSH machine flow', () => {
  beforeEach(() => {
    mocks.apiGet.mockImplementation((url: string) => {
      if (url === '/api/agent-profiles/work/local-project') return Promise.resolve({ data: { sessions: [] } })
      if (url === '/api/agent-profiles/work/folder-setup') return Promise.resolve({ data: { items: [] } })
      return Promise.resolve({ data: {} })
    })
    mocks.getLocation.mockResolvedValue({ folder: '/home/dev/.local/share/agentworks/workspace-docs/Crew/new', can_choose_folder: true })
  })

  afterEach(() => {
    vi.clearAllMocks()
  })

  it('can pick a key for an offline SSH machine that used the default login, not a relay (#8477)', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    const previous = window.electronAPI
    const pickSSHKeyFile = vi.fn().mockResolvedValue(null)
    Object.assign(window, { electronAPI: { pickSSHKeyFile } })
    try {
      const servers: StartServer[] = [
        { id: 'direct', kind: 'ssh', name: 'Box', sshTarget: 'dev@example.com', online: false },
        { id: 'relay', kind: 'ssh', name: 'Relay', online: false },
      ]
      await act(async () => {
        root.render(<StartPage mode="new" place="This Mac" canChooseFolder servers={servers} onSend={vi.fn()} />)
      })
      await act(async () => { host.querySelector<HTMLButtonElement>(`[data-testid="${TID.NEW_PROJECT_LOCATION}"]`)!.click() })
      const choices = [...host.querySelectorAll('details button')].filter(b => b.textContent?.includes('Choose key file'))
      expect(choices).toHaveLength(1)
      await act(async () => { (choices[0] as HTMLButtonElement).click() })
      expect(pickSSHKeyFile).toHaveBeenCalledOnce()
    } finally {
      await act(async () => root.unmount())
      Object.assign(window, { electronAPI: previous })
      host.remove()
    }
  })

  it('offers Add SSH machine even when no servers are connected yet', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<StartPage mode="new" place="This Mac" canChooseFolder servers={[]} onSend={vi.fn()} />)
      })

      const locBtn = host.querySelector(`[data-testid="${TID.NEW_PROJECT_LOCATION}"]`) as HTMLButtonElement
      await act(async () => { locBtn.click() })
      expect(host.textContent).toContain('Add SSH machine…')

      await act(async () => { findButtonByText(host, 'Add SSH machine…').click() })
      const finishBtn = document.body.querySelector('[data-testid="finish-ssh"]') as HTMLButtonElement
      expect(finishBtn).not.toBeNull()

      await act(async () => { finishBtn.click() })
      expect(host.textContent).toContain('gpu-box')
      expect(host.querySelector('[data-testid="mock-model-chip"]')?.getAttribute('data-connection')).toBe('aabbccdd11223344aabbccdd11223344')
      // Machine choices stay behind the selector (#7288, #7310) and reflect the connected machine when expanded.
      expect(host.querySelector(`[data-testid="${TID.AGENT_PLACE}"]`)).toBeNull()
      await act(async () => { (host.querySelector(`[data-testid="${TID.NEW_PROJECT_LOCATION}"]`) as HTMLButtonElement).click() })
      expect(host.querySelector(`[data-testid="${TID.AGENT_PLACE}"][aria-checked="true"]`)?.textContent).toContain('gpu-box')
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('routes a project selection to a thread on its machine, then resets to new project when changing place', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    const onSend = vi.fn()
    const onThread = vi.fn()
    const project = { id: 'x', name: 'Example', connection: 'lab', place: 'Lab' }
    try {
      await act(async () => {
        root.render(<StartPage mode="new" place="This Mac" canChooseFolder projects={[
          ...Array.from({ length: 5 }, (_, index) => ({ id: String(index), name: 'Sample', place: 'This Mac', folder: '/work/' + index })), project,
        ]}
          servers={[{ id: 'lab', name: 'Lab', kind: 'ssh', online: true }]} onSend={onSend} onThread={onThread} />)
      })
      const click = (id: string) => act(async () => { host.querySelector<HTMLButtonElement>(`[data-testid="${id}"]`)!.click() })
      await click(TID.NEW_PROJECT_FOLDER)
      expect(host.textContent).toContain('Projects · 6')
      expect(host.textContent).toContain('/work/4')
      expect(host.textContent).not.toContain('named from your first message')
      const search = host.querySelector<HTMLInputElement>('input[type="search"]')!
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(search, 'LAB')
        search.dispatchEvent(new Event('input', { bubbles: true }))
      })
      expect(host.textContent).not.toContain('/work/4')
      expect(host.querySelector('[role="menuitem"]')?.textContent).toContain('Example')
      await act(async () => { findButtonByText(host, 'Example').click() })
      expect(host.querySelector(`[data-testid="${TID.NEW_PROJECT_LOCATION}"]`)?.textContent).toContain('Lab')
      await act(async () => { setTextareaValue(host.querySelector('textarea')!, 'Review draft') })
      await click(TID.NEW_PROJECT_SEND)
      expect(onThread).toHaveBeenCalledWith('Review draft', project)
      expect(onSend).not.toHaveBeenCalled()
      await click(TID.NEW_PROJECT_LOCATION)
      await act(async () => { host.querySelector<HTMLButtonElement>('[data-id="mac"]')!.click() })
      await click(TID.NEW_PROJECT_SEND)
      expect(onSend).toHaveBeenCalledWith('Review draft', undefined, undefined, undefined, true)
      expect(onThread).toHaveBeenCalledTimes(1)
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('defaults to a new folder for instant Send on Mac and SSH, and also sends a chosen remote folder + server', async () => {
    const onSend = vi.fn()
    const servers: StartServer[] = [
      { id: '11112222333344441111222233334444', name: 'devbox', online: true, kind: 'ssh', sshTarget: 'dev@devbox', sshUser: 'dev', sshState: 'online' },
      { id: '55556666777788885555666677778888', name: 'Company Cloud', online: true, kind: 'server' },
    ]

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<StartPage mode="new" place="This Mac" canChooseFolder servers={servers} onSend={onSend} />)
      })

      // Machine choices are hidden until the selector opens (#7288, #7310), and Send works immediately with default new folder.
      expect(host.querySelector(`[data-testid="${TID.AGENT_PLACE}"]`)).toBeNull()
      const input = host.querySelector(`[data-testid="${TID.NEW_PROJECT_INPUT}"]`) as HTMLTextAreaElement
      await act(async () => { setTextareaValue(input, 'Fix the worker queue') })

      const sendBtn = host.querySelector(`[data-testid="${TID.NEW_PROJECT_SEND}"]`) as HTMLButtonElement
      expect(sendBtn.disabled).toBe(false)
      await act(async () => { sendBtn.click() })
      expect(onSend).toHaveBeenLastCalledWith('Fix the worker queue', undefined, undefined, undefined, true)

      // Switch to SSH machine via the machine selector -> Send stays enabled (new_folder: true), and choosing an existing remote folder sends it.
      await act(async () => { (host.querySelector(`[data-testid="${TID.NEW_PROJECT_LOCATION}"]`) as HTMLButtonElement).click() })
      await act(async () => { findButtonByText(host, 'devbox').click() })
      expect(sendBtn.disabled).toBe(false)
      await act(async () => { sendBtn.click() })
      expect(onSend).toHaveBeenLastCalledWith(
        'Fix the worker queue',
        undefined,
        expect.objectContaining({ id: '11112222333344441111222233334444', kind: 'ssh' }),
        undefined,
        true,
      )

      await act(async () => { (host.querySelector(`[data-testid="${TID.NEW_PROJECT_FOLDER}"]`) as HTMLButtonElement).click() })
      await act(async () => { findButtonByText(host, 'Choose a folder…').click() })
      const pickBtn = document.body.querySelector('[data-testid="pick-remote-repo"]') as HTMLButtonElement
      expect(pickBtn).not.toBeNull()

      await act(async () => { pickBtn.click() })
      expect(sendBtn.disabled).toBe(false)

      await act(async () => { sendBtn.click() })
      expect(onSend).toHaveBeenLastCalledWith(
        'Fix the worker queue',
        '/home/dev/api-service',
        expect.objectContaining({ id: '11112222333344441111222233334444', kind: 'ssh' }),
        undefined,
        undefined,
      )

      // Online server sends neither folder nor new_folder.
      await act(async () => { (host.querySelector(`[data-testid="${TID.NEW_PROJECT_LOCATION}"]`) as HTMLButtonElement).click() })
      await act(async () => { findButtonByText(host, 'Company Cloud').click() })
      await act(async () => { sendBtn.click() })
      expect(onSend).toHaveBeenLastCalledWith(
        'Fix the worker queue',
        undefined,
        expect.objectContaining({ id: '55556666777788885555666677778888', kind: 'server' }),
        undefined,
        undefined,
      )
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  // #6293: a project on an SSH machine picked "another folder" with this Mac's folder dialog, so the machine was asked
  // to scan a Mac path. It now browses the machine's own folders and scans the picked one there.
  it('brings setup in from another folder on the project\'s SSH machine', async () => {
    const machine = '11112222333344441111222233334444'
    registerRemoteProject('ssh-project-1', machine)
    mocks.connections = [{ id: 'local', name: 'Local', server: '' }, { id: machine, name: 'devbox', server: '', kind: 'ssh' }]
    const macPicker = vi.fn()
    Object.assign(window, { electronAPI: { pickWorkflowFolder: macPicker } })
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<StartPage mode="project" place="This Mac" projectId="ssh-project-1" projectFolder="app" canChooseFolder={false} onSend={vi.fn()} onBringInSetup={vi.fn()} />)
      })
      // One Bring in this folder step (#7241); its sheet chooses another folder.
      await act(async () => { findButtonByText(host, 'Bring in this folder').click() })
      await act(async () => { findButtonByText(document.body, 'Another folder…').click() })
      const pickBtn = document.body.querySelector('[data-testid="pick-remote-repo"]') as HTMLButtonElement
      expect(pickBtn).not.toBeNull()
      expect(macPicker).not.toHaveBeenCalled()
      await act(async () => { pickBtn.click() })
      expect(mocks.apiGet).toHaveBeenCalledWith('/api/agent-profiles/work/folder-setup', expect.objectContaining({ params: { project_id: 'ssh-project-1', from: '/home/dev/api-service' } }))
    } finally {
      await act(async () => root.unmount())
      host.remove()
      unregisterRemoteProject('ssh-project-1')
      mocks.connections = []
      Object.assign(window, { electronAPI: undefined })
    }
  })
})
