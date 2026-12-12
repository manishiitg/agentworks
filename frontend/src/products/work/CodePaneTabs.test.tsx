// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import { CodePaneTabs, codePaneTab, fileSearchShortcut } from './CodePaneTabs'
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
afterEach(() => { document.body.innerHTML = '' })

it('maps existing pane views to one tab', () => {
  expect(codePaneTab('shell', { kind: 'browse' })).toBe('terminal')
  expect(codePaneTab('files', { kind: 'browse' })).toBe('files')
  expect(codePaneTab('files', { kind: 'folder', repoRoot: 'app' })).toBe('files')
  expect(codePaneTab('files', { kind: 'changes' })).toBe('changes')
  expect(codePaneTab('files', { kind: 'pr', repository: 'o/r', number: 1 })).toBe('changes')
  expect(codePaneTab('files', { kind: 'dev_preview' })).toBe('preview')
  expect(codePaneTab('dashboard', { kind: 'browse' })).toBeNull()
})

it('selects another tab, hides Terminal without a shell, and shows Preview on demand', () => {
  const onSelect = vi.fn()
  const host = document.createElement('div'); document.body.append(host)
  const root = createRoot(host)
  act(() => root.render(<CodePaneTabs active="changes" showTerminal onSelect={onSelect} />))
  const tabs = () => [...host.querySelectorAll('[role="tab"]')] as HTMLButtonElement[]
  expect(tabs().map(tab => tab.textContent)).toEqual(['Changes', 'Files', 'Terminal'])
  expect(tabs()[0].getAttribute('aria-selected')).toBe('true')
  act(() => tabs()[2].click())
  expect(onSelect).toHaveBeenCalledWith('terminal')
  act(() => tabs()[0].click())
  expect(onSelect).toHaveBeenCalledTimes(1)
  act(() => root.render(<CodePaneTabs active="changes" showTerminal showPreview previewStatus="running" onSelect={onSelect} />))
  expect(tabs().map(tab => tab.textContent)).toEqual(['Changes', 'Files', 'Terminal', 'Preview'])
  act(() => tabs()[3].click())
  expect(onSelect).toHaveBeenCalledWith('preview')
  act(() => root.render(<CodePaneTabs active="files" showTerminal={false} onSelect={onSelect} />))
  expect(tabs().map(tab => tab.textContent)).toEqual(['Changes', 'Files'])
  act(() => root.unmount())
})

it('Ctrl+` is the terminal shortcut, nothing else', async () => {
  const { isTerminalShortcut } = await import('./CodePaneTabs')
  const key = { ctrlKey: true, metaKey: false, altKey: false, shiftKey: false, code: 'Backquote' }
  expect(isTerminalShortcut(key)).toBe(true)
  expect(isTerminalShortcut({ ...key, metaKey: true })).toBe(false)
  expect(isTerminalShortcut({ ...key, ctrlKey: false })).toBe(false)
  expect(isTerminalShortcut({ ...key, code: 'Digit1' })).toBe(false)
})

it('maps the file search shortcuts on Mac and other computers', () => {
  const key = (code: string, extra: Partial<KeyboardEvent> = {}) => ({ ctrlKey: false, metaKey: false, altKey: false, shiftKey: false, code, ...extra })
  expect(fileSearchShortcut(key('KeyP', { metaKey: true }))).toBe('name')
  expect(fileSearchShortcut(key('KeyP', { ctrlKey: true }))).toBe('name')
  expect(fileSearchShortcut(key('KeyF', { metaKey: true, shiftKey: true }))).toBe('text')
  expect(fileSearchShortcut(key('KeyF', { metaKey: true }))).toBeNull()
  expect(fileSearchShortcut(key('KeyP'))).toBeNull()
})

it('places the back button on the left before tabs and keeps expand/menu controls on the right', () => {
  const onToggleExpand = vi.fn()
  const onClose = vi.fn()
  const host = document.createElement('div'); document.body.append(host)
  const root = createRoot(host)
  act(() => root.render(<CodePaneTabs active="changes" showTerminal expanded={false} onToggleExpand={onToggleExpand} onSelect={() => {}} onClose={onClose} />))
  const backBtn = host.querySelector('button[aria-label="Back to the project menu"]') as HTMLButtonElement
  const tablist = host.querySelector('[role="tablist"]') as HTMLElement
  expect(backBtn).toBeTruthy()
  expect(backBtn.compareDocumentPosition(tablist) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  expect(host.querySelector('button[aria-label="Close"]')).toBeNull()
  act(() => backBtn.click())
  expect(onClose).toHaveBeenCalledTimes(1)
  const expandBtn = host.querySelector('button[aria-label="Expand code pane"]') as HTMLButtonElement
  expect(expandBtn).toBeTruthy()
  expect(expandBtn.getAttribute('aria-pressed')).toBe('false')
  act(() => expandBtn.click())
  expect(onToggleExpand).toHaveBeenCalledTimes(1)
  act(() => root.render(<CodePaneTabs active="changes" showTerminal expanded onToggleExpand={onToggleExpand} onSelect={() => {}} onClose={onClose} />))
  const restoreBtn = host.querySelector('button[aria-label="Restore code pane width"]') as HTMLButtonElement
  expect(restoreBtn).toBeTruthy()
  expect(restoreBtn.getAttribute('aria-pressed')).toBe('true')
  act(() => root.unmount())
})

it('#5146: project mode sits behind the ⋯ menu, not in the tab bar', async () => {
  const changed: string[] = []
  const host = document.createElement('div'); document.body.append(host)
  const root = createRoot(host)
  act(() => root.render(
    <CodePaneTabs
      active="changes"
      showTerminal={false}
      projectMode={{ active: false, onChange: async mode => { changed.push(mode) } }}
      onSelect={() => {}}
      onClose={() => {}}
    />,
  ))
  expect(host.querySelector('[data-testid="code-pane-project-mode"]')).toBeNull()
  act(() => host.querySelector<HTMLButtonElement>('[data-testid="code-pane-more"]')!.click())
  expect(host.querySelector('[data-testid="code-pane-mode-standard"]')?.getAttribute('aria-checked')).toBe('true')
  await act(async () => {
    host.querySelector<HTMLButtonElement>('[data-testid="code-pane-mode-developer"]')!.click()
  })
  expect(changed).toEqual(['on'])
  expect(host.querySelector('[data-testid="code-pane-project-mode"]')).toBeNull()
  act(() => root.unmount())
})

it('#6913: clicking the active Files tab resets back to All files when canResetActive is true', () => {
  const onSelect = vi.fn()
  const host = document.createElement('div'); document.body.append(host)
  const root = createRoot(host)
  act(() => root.render(<CodePaneTabs active="files" showTerminal={false} canResetActive onSelect={onSelect} />))
  const filesTab = [...host.querySelectorAll('[role="tab"]')][1] as HTMLButtonElement
  expect(filesTab.textContent).toBe('Files')
  expect(filesTab.getAttribute('aria-selected')).toBe('true')
  act(() => filesTab.click())
  expect(onSelect).toHaveBeenCalledWith('files')
  act(() => root.unmount())
})

it('#6607: Standard mode leads with Files and renames Changes to History', () => {
  const host = document.createElement('div'); document.body.append(host)
  const root = createRoot(host)
  act(() => root.render(
    <CodePaneTabs
      active="files"
      showTerminal
      showPreview
      projectMode={{ active: false, onChange: async () => {} }}
      onSelect={() => {}}
    />,
  ))
  const tabs = [...host.querySelectorAll('[role="tab"]')] as HTMLButtonElement[]
  expect(tabs.map(tab => tab.textContent)).toEqual(['Files', 'History'])
  act(() => root.unmount())
})
