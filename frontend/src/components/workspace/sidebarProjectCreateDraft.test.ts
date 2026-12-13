// @vitest-environment happy-dom
import { beforeEach, describe, expect, it, vi } from 'vitest'

const mocks = vi.hoisted(() => ({
  closeTerminal: vi.fn(),
  closeToolTab: vi.fn(),
  setCompanyOpen: vi.fn(),
  closeWorkflow: vi.fn(),
  closeDashboard: vi.fn(),
  fillOpenChatDraft: vi.fn(),
  requestSidebarProjectAction: vi.fn(),
  openProjectInPlace: vi.fn(),
  activeWorkspaceId: 'local',
  selectedWorkProjectId: 'proj-a' as string | null,
}))

vi.mock('../../products/work/terminalConversationSelection', () => ({
  closeTerminalConversation: () => mocks.closeTerminal(),
}))
vi.mock('../../products/work/sidebarToolTabs', () => ({
  closeSidebarToolTab: () => mocks.closeToolTab(),
}))
vi.mock('../../products/work/company/companyPageStore', () => ({
  useCompanyPageStore: { getState: () => ({ setOpen: mocks.setCompanyOpen }) },
}))
vi.mock('../../products/work/projectWorkflowOpen', () => ({
  useProjectWorkflowPage: { getState: () => ({ close: mocks.closeWorkflow }) },
}))
vi.mock('../../products/work/projectDashboardOpen', () => ({
  useProjectDashboardPage: { getState: () => ({ close: mocks.closeDashboard }) },
}))
vi.mock('../../stores/useProductSurfaceStore', () => ({
  useProductSurfaceStore: { getState: () => ({ selectedWorkProjectId: mocks.selectedWorkProjectId }) },
}))
vi.mock('../../utils/desktopConnection', () => ({
  getRawActiveWorkspaceId: () => mocks.activeWorkspaceId,
}))
vi.mock('../../utils/agentPurposeDraft', () => ({
  fillOpenChatDraft: (...args: unknown[]) => mocks.fillOpenChatDraft(...args),
}))
vi.mock('../../products/work/sidebarProjectActions', async importOriginal => {
  const actual = await importOriginal<typeof import('../../products/work/sidebarProjectActions')>()
  return {
    ...actual,
    requestSidebarProjectAction: (projectId: string, action: string, open: () => void) => {
      mocks.requestSidebarProjectAction(projectId, action)
      open()
    },
  }
})
vi.mock('../../utils/openProjectInPlace', () => ({
  openProjectInPlace: (...args: unknown[]) => mocks.openProjectInPlace(...args),
}))

import {
  NEW_APP_DRAFT_PROMPT,
  NEW_WORKFLOW_DRAFT_PROMPT,
} from '../../products/work/sidebarProjectActions'
import { startSidebarProjectCreateDraft } from './sidebarProjectCreateDraft'

beforeEach(() => {
  vi.clearAllMocks()
  mocks.activeWorkspaceId = 'local'
  mocks.selectedWorkProjectId = 'proj-a'
})

describe('startSidebarProjectCreateDraft (#7663)', () => {
  it('drafts directly in the current project open chat and closes full-width overlays', () => {
    mocks.fillOpenChatDraft.mockReturnValue(true)

    startSidebarProjectCreateDraft('proj-a', 'workflow')

    expect(mocks.closeTerminal).toHaveBeenCalledTimes(1)
    expect(mocks.closeToolTab).toHaveBeenCalledTimes(1)
    expect(mocks.setCompanyOpen).toHaveBeenCalledWith(false)
    expect(mocks.closeWorkflow).toHaveBeenCalledTimes(1)
    expect(mocks.closeDashboard).toHaveBeenCalledTimes(1)
    expect(mocks.fillOpenChatDraft).toHaveBeenCalledWith('proj-a', NEW_WORKFLOW_DRAFT_PROMPT)
    expect(mocks.requestSidebarProjectAction).not.toHaveBeenCalled()
    expect(mocks.openProjectInPlace).not.toHaveBeenCalled()
  })

  it('opens another project in place and queues the new-app action instead of drafting in a background tab', () => {
    mocks.fillOpenChatDraft.mockReturnValue(true)

    startSidebarProjectCreateDraft('proj-b', 'app', 'remote-1')

    expect(mocks.fillOpenChatDraft).not.toHaveBeenCalled()
    expect(mocks.requestSidebarProjectAction).toHaveBeenCalledWith('proj-b', 'new-app')
    expect(mocks.openProjectInPlace).toHaveBeenCalledWith('remote-1', { surface: 'work', id: 'proj-b' }, 'left_menu_new_app')
  })

  it('falls back to sidebarProjectAction when the current project has no open writable chat yet', () => {
    mocks.fillOpenChatDraft.mockReturnValue(false)

    startSidebarProjectCreateDraft('proj-a', 'app')

    expect(mocks.fillOpenChatDraft).toHaveBeenCalledWith('proj-a', NEW_APP_DRAFT_PROMPT)
    expect(mocks.requestSidebarProjectAction).toHaveBeenCalledWith('proj-a', 'new-app')
    expect(mocks.openProjectInPlace).toHaveBeenCalledWith('local', { surface: 'work', id: 'proj-a' }, 'left_menu_new_app')
  })
})
