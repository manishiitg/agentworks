import { expect, it, vi } from 'vitest'

const sizes: Record<string, number> = { 'project/app/server.go': 600_000, 'project/logs/run.log': 600_000, 'project/logs/huge.log': 50_000_000, 'project/app/report.go': 600_000, 'project/app/main.go': 600_000 }
const smallFiles: Record<string, string> = {}
vi.mock('../components/files/readPreviewPage', () => ({
  isPagedTextFile: () => true,
  readPreviewPage: vi.fn(async (path: string, offset = 0) => path in smallFiles
    ? { text: smallFiles[path], offset: 0, next: smallFiles[path].length, total: smallFiles[path].length }
    : { text: `page at ${offset}`, offset, next: offset + 10, total: sizes[path] }),
  readLineOffset: vi.fn(async () => 4_000_000),
}))
vi.mock('../services/api', () => ({
  agentApi: { getPlannerFileContent: vi.fn(async () => ({ success: true, data: { content: 'whole file' } })) },
  workspaceApi: {},
}))

import { openWorkspaceFile, reloadOpenFile } from './openWorkspaceFile'
import { useWorkspaceStore } from '../stores/useWorkspaceStore'

const state = () => useWorkspaceStore.getState()

// Real failures: a 650 KB Go file opened blank (the code editor got the empty
// paged text), and opening a huge file at a line must never read it whole.
it('loads large source whole, pages large logs, and pages a huge file from the line', async () => {
  await openWorkspaceFile('project/app/server.go')
  expect(state().fileContent).toBe('whole file')
  expect(state().selectedFile?.previewPage).toBeUndefined()

  await openWorkspaceFile('project/logs/run.log')
  expect(state().selectedFile?.previewPage?.offset).toBe(0)

  state().setFileContent('')
  await openWorkspaceFile('project/logs/huge.log', 90_000)
  expect(state().fileContent).toBe('')
  expect(state().selectedFile?.previewPage).toMatchObject({ offset: 4_000_000, startLine: 90_000 })
})

// #5223: view mode kept the text it opened with after an agent edited the file, while Edit showed the new text.
it('shows an agent edit to the open file when its turn ends', async () => {
  smallFiles['project/notes.md'] = 'old text'
  await openWorkspaceFile('project/notes.md')
  expect(state().fileContent).toBe('old text')

  smallFiles['project/notes.md'] = 'agent edit'
  await reloadOpenFile('turn_end')
  expect(state().fileContent).toBe('agent edit')
})

// Real bug: a slow whole-file read finishing after the person opened another file replaced that file's text, and the
// viewer rewrote stored text (\n, \t turned into real breaks, JSON reformatted) before showing and downloading it.
it('keeps the newest file open over a slow earlier read, and shows text exactly as stored', async () => {
  const { agentApi } = await import('../services/api')
  const read = vi.mocked(agentApi.getPlannerFileContent)
  let finishSlow: (value: unknown) => void = () => undefined
  read.mockImplementationOnce(() => new Promise(resolve => { finishSlow = resolve }) as never)
  read.mockImplementationOnce(async () => ({ success: true, data: { content: 'const s = "a\\nb"\n{"k": 1}' } }) as never)
  const slow = openWorkspaceFile('project/app/report.go')
  await new Promise(resolve => setTimeout(resolve, 0)) // the slow read is now waiting on the server
  await openWorkspaceFile('project/app/main.go')
  finishSlow({ success: true, data: { content: 'slow report' } })
  await slow
  expect(state().selectedFile?.path).toBe('project/app/main.go')
  expect(state().fileContent).toBe('const s = "a\\nb"\n{"k": 1}')
  expect(state().loadingFileContent).toBe(false)
})
