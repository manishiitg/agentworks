// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'

vi.mock('../../stores/useWorkspaceStore', () => ({
  useWorkspaceStore: (select: (state: Record<string, unknown>) => unknown) => select({
    scrollToFile: vi.fn(),
    showFileContent: false,
    selectedFile: null,
  }),
}))

vi.mock('./FileGitContext', () => ({
  useFileGitStore: (select: (state: Record<string, unknown>) => unknown) => select({
    fileStatus: {},
    changedDirs: new Set<string>(),
    workspacePath: '',
  }),
}))

vi.mock('../../stores/useChatStore', () => ({
  useChatStore: (select: (state: Record<string, unknown>) => unknown) => select({
    addToast: vi.fn(),
  }),
}))

import PlannerFileList from './PlannerFileList'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
afterEach(() => { document.body.innerHTML = '' })

const baseProps = {
  files: [],
  loading: false,
  error: 'Folder does not exist',
  onFolderClick: vi.fn(),
  onFileClick: vi.fn(),
  onFileDelete: vi.fn(),
  onFolderDelete: vi.fn(),
  expandedFolders: new Set<string>(),
  chatFileContext: [],
  addFileToContext: vi.fn(),
}

it('#6913: renders errorAction alongside Retry when a scoped folder does not exist', () => {
  const onRetry = vi.fn()
  const onAllFiles = vi.fn()
  const host = document.createElement('div'); document.body.append(host)
  const root = createRoot(host)
  act(() => root.render(
    <PlannerFileList
      {...baseProps}
      onRetry={onRetry}
      errorAction={<button type="button" onClick={onAllFiles}>All files</button>}
    />,
  ))
  expect(host.textContent).toContain('Folder does not exist')
  const buttons = [...host.querySelectorAll('button')] as HTMLButtonElement[]
  expect(buttons.map(btn => btn.textContent)).toEqual(['All files', 'Retry'])
  act(() => buttons[0].click())
  expect(onAllFiles).toHaveBeenCalledTimes(1)
  act(() => buttons[1].click())
  expect(onRetry).toHaveBeenCalledTimes(1)
  act(() => root.unmount())
})

it('renders only Retry when no errorAction is provided', () => {
  const onRetry = vi.fn()
  const host = document.createElement('div'); document.body.append(host)
  const root = createRoot(host)
  act(() => root.render(<PlannerFileList {...baseProps} onRetry={onRetry} />))
  const buttons = [...host.querySelectorAll('button')] as HTMLButtonElement[]
  expect(buttons.map(btn => btn.textContent)).toEqual(['Retry'])
  act(() => buttons[0].click())
  expect(onRetry).toHaveBeenCalledTimes(1)
  act(() => root.unmount())
})
