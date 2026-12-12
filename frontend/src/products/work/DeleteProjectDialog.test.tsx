// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import DeleteProjectDialog, { type DeleteProjectInfo } from './DeleteProjectDialog'
import { agentApi } from '../../services/api'
import type { WorkSession } from './workSessions'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const baseProject: WorkSession = {
  schemaVersion: 1,
  product: 'work',
  id: 'q3-launch',
  title: 'Q3-Launch',
  description: '',
  workspacePath: 'Crew/q3-launch',
  filesPath: 'Crew/q3-launch/_files',
  sessionId: 'sess-q3',
  createdAt: '2026-12-12T00:00:00Z',
  updatedAt: '2026-12-12T00:00:00Z',
  selectedServers: [],
  selectedSkills: [],
  selectedGlobalSecrets: [],
  workflowContextPaths: [],
  selectionConfigInitialized: true,
  runtimeConfigInitialized: true,
}

let host: HTMLDivElement
let root: Root

beforeEach(() => {
  host = document.createElement('div')
  document.body.append(host)
  root = createRoot(host)
})

afterEach(async () => {
  await act(async () => root.unmount())
  host.remove()
  vi.restoreAllMocks()
})

function setInputValue(input: HTMLInputElement, value: string) {
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
}

describe('DeleteProjectDialog', () => {
  it('defaults to keeping local files, shows typo mismatch feedback, and submits keep-files mode', async () => {
    const info: DeleteProjectInfo = {
      folder_backed: true,
      folder_path: '~/AgentWorks/Q3-Launch',
      can_delete_folder: true,
      trash_supported: true,
      file_count: 24,
    }
    vi.spyOn(agentApi, 'getAgentProfileProjectDeleteInfo').mockResolvedValue(info)
    const onConfirm = vi.fn()

    await act(async () => {
      root.render(
        <DeleteProjectDialog
          project={baseProject}
          noun="Project"
          hasIdentity
          placeLabel="This Mac"
          placeKind="mac"
          isDeleting={false}
          error={null}
          onClearError={vi.fn()}
          onClose={vi.fn()}
          onConfirm={onConfirm}
        />,
      )
    })

    expect(document.querySelector('[data-testid="delete-project-folder-path"]')?.textContent).toContain('~/AgentWorks/Q3-Launch')
    const confirmBtn = document.querySelector<HTMLButtonElement>('[data-testid="delete-project-confirm-btn"]')!
    expect(confirmBtn.disabled).toBe(true)
    expect(confirmBtn.textContent).toContain('Remove project')

    const input = document.querySelector<HTMLInputElement>('[data-testid="delete-project-confirm-input"]')!
    await act(async () => setInputValue(input, 'Q3-Luanch'))
    expect(document.querySelector('[data-testid="delete-project-confirm-hint"]')?.textContent).toContain('Doesn’t match')
    expect(confirmBtn.disabled).toBe(true)

    await act(async () => setInputValue(input, 'Q3-Launch'))
    expect(confirmBtn.disabled).toBe(false)
    await act(async () => confirmBtn.click())

    expect(onConfirm).toHaveBeenCalledWith({ deleteFolder: false, info })
  })

  it('shows git warning and passes deleteFolder=true when moving local folder to Trash', async () => {
    const info: DeleteProjectInfo = {
      folder_backed: true,
      folder_path: '~/code/billing-api',
      can_delete_folder: true,
      trash_supported: true,
      file_count: 186,
      is_git_repo: true,
      uncommitted_count: 3,
    }
    vi.spyOn(agentApi, 'getAgentProfileProjectDeleteInfo').mockResolvedValue(info)
    const onConfirm = vi.fn()

    await act(async () => {
      root.render(
        <DeleteProjectDialog
          project={{ ...baseProject, title: 'billing-api' }}
          noun="Project"
          hasIdentity
          placeLabel="This Mac"
          placeKind="mac"
          isDeleting={false}
          error={null}
          onClearError={vi.fn()}
          onClose={vi.fn()}
          onConfirm={onConfirm}
        />,
      )
    })

    const deleteRadio = document.querySelector<HTMLInputElement>('input[name="delete-project-files"][value="delete"]')!
    await act(async () => { deleteRadio.click() })

    expect(document.querySelector('[data-testid="delete-project-git-warning"]')?.textContent).toContain('3 uncommitted changes')
    const confirmBtn = document.querySelector<HTMLButtonElement>('[data-testid="delete-project-confirm-btn"]')!
    expect(confirmBtn.textContent).toContain('Delete project & trash folder')

    const input = document.querySelector<HTMLInputElement>('[data-testid="delete-project-confirm-input"]')!
    await act(async () => setInputValue(input, 'billing-api'))
    await act(async () => confirmBtn.click())

    expect(onConfirm).toHaveBeenCalledWith({ deleteFolder: true, info })
  })

  it('disables folder deletion for protected folders and shows managed warning for online projects', async () => {
    vi.spyOn(agentApi, 'getAgentProfileProjectDeleteInfo').mockResolvedValueOnce({
      folder_backed: true,
      folder_path: '~/Desktop',
      can_delete_folder: false,
      trash_supported: true,
      protected_reason: '~/Desktop is a protected folder. AgentWorks can only disconnect it and keep your files.',
    })

    await act(async () => {
      root.render(
        <DeleteProjectDialog
          project={{ ...baseProject, title: 'Desktop-Notes' }}
          noun="Project"
          hasIdentity
          placeLabel="This Mac"
          placeKind="mac"
          isDeleting={false}
          error={null}
          onClearError={vi.fn()}
          onClose={vi.fn()}
          onConfirm={vi.fn()}
        />,
      )
    })

    const deleteRadio = document.querySelector<HTMLInputElement>('input[name="delete-project-files"][value="delete"]')!
    expect(deleteRadio.disabled).toBe(true)
    expect(document.body.textContent).toContain('~/Desktop is a protected folder')

    vi.spyOn(agentApi, 'getAgentProfileProjectDeleteInfo').mockResolvedValueOnce({
      folder_backed: false,
      can_delete_folder: false,
      trash_supported: false,
    })

    await act(async () => {
      root.render(
        <DeleteProjectDialog
          project={{ ...baseProject, id: 'support-ops', title: 'Support Ops', filesPath: 'Crew/support-ops', workspacePath: 'Crew/support-ops' }}
          noun="Project"
          hasIdentity
          placeLabel="Online server"
          placeKind="online"
          isDeleting={false}
          error={null}
          onClearError={vi.fn()}
          onClose={vi.fn()}
          onConfirm={vi.fn()}
        />,
      )
    })

    expect(document.querySelector('[data-testid="delete-project-managed-warning"]')?.textContent).toContain('Project files will be permanently deleted')
    expect(document.querySelector('input[name="delete-project-files"]')).toBeNull()
  })

  it('blocks deletion when a workflow or active turn holds the project and allows stopping the turn', async () => {
    const getInfo = vi.spyOn(agentApi, 'getAgentProfileProjectDeleteInfo')
      .mockResolvedValueOnce({
        folder_backed: true,
        folder_path: '~/AgentWorks/Q3-Launch',
        can_delete_folder: true,
        trash_supported: true,
        active_turn: true,
      })
      .mockResolvedValueOnce({
        folder_backed: true,
        folder_path: '~/AgentWorks/Q3-Launch',
        can_delete_folder: true,
        trash_supported: true,
        active_turn: false,
      })
    const stopTurn = vi.fn(async () => {})

    await act(async () => {
      root.render(
        <DeleteProjectDialog
          project={baseProject}
          noun="Project"
          hasIdentity
          placeLabel="This Mac"
          placeKind="mac"
          isDeleting={false}
          error={null}
          onClearError={vi.fn()}
          onClose={vi.fn()}
          onConfirm={vi.fn()}
          onStopActiveTurn={stopTurn}
        />,
      )
    })

    expect(document.querySelector('[data-testid="delete-project-blocked-turn"]')).not.toBeNull()
    expect(document.querySelector('[data-testid="delete-project-confirm-btn"]')).toBeNull()

    const stopBtn = Array.from(document.querySelectorAll('button')).find(btn => btn.textContent?.includes('Stop active turn'))!
    await act(async () => stopBtn.click())

    expect(stopTurn).toHaveBeenCalledTimes(1)
    expect(getInfo).toHaveBeenCalledTimes(2)
    expect(document.querySelector('[data-testid="delete-project-confirm-btn"]')).not.toBeNull()
  })
})
