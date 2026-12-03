// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'

const { posted } = vi.hoisted(() => ({ posted: [] as Record<string, string>[] }))
vi.mock('../../services/api', () => ({ default: { get: async (_url: string, config?: { params?: Record<string, string> }) => {
  if (config?.params?.op === 'chat_checkouts') return { data: { checkouts: [{ root: 'site', name: 'site', branch: 'main', not_committed: 12, unpushed: 1, sync: '1 not pushed', files: ['a.ts'], files_count: 1 }], outside: { count: 0, paths: [] }, replies: 1, pending: false, others: [{ root: 'app', chat: 'Docs helper' }] } }
  return { data: {} }
}, post: async (_url: string, body: unknown, config?: { params?: Record<string, string> }) => {
  if (config?.params) {
    const { op, folder } = config.params
    posted.push(folder ? { op, folder } : { op })
    return { data: { report: { over: false, files: 9200, limit: 10000, checkouts: 3, folders: [], checked_at: '', can_fix: true }, moved_to: 'demo-moved/tmp' } }
  }
  const req = (body ?? {}) as Record<string, string>
  posted.push({ op: req.op })
  return { data: { ok: true } }
} } }))
import { ChatChangesRow, changedLabel, gitAgo, gitStaleDays, sortGitRows } from './ChatChangesRow'
import type { CrewPanelSection } from '../../products/work/useCrewPanel'

const section = { id: 'changes', title: 'Git', detail: '2 repositories', rows: [
  { id: 'a', label: 'app', detail: 'main', count: 'up to date', path: 'app' },
  { id: 'b', label: 'site', detail: 'main', count: '3 behind', path: 'site', changed: true },
] } as unknown as CrewPanelSection

it('the Git title shows or hides the repositories; a repository opens its edits, or its folder when clean', () => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  localStorage.clear()
  const opened: string[] = []
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  act(() => root.render(<ChatChangesRow section={section} storageKey="test.git-row" onOpen={(repo, changed) => opened.push(`${repo}:${changed}`)} onTerminal={() => opened.push('terminal')} />))
  expect(host.textContent).toContain('site')
  const title = [...host.querySelectorAll('button')].find(b => b.textContent?.includes('Git'))!
  act(() => title.click())
  expect(opened).toEqual([])
  expect(host.textContent).not.toContain('site')
  act(() => title.click())
  const repo = host.querySelector<HTMLButtonElement>('[aria-label="Review the edits not committed yet in site"]')!
  act(() => repo.click())
  expect(opened).toEqual(['site:true'])
  const app = host.querySelector<HTMLButtonElement>('[aria-label="Open the folder app"]')!
  act(() => app.click())
  expect(opened).toEqual(['site:true', 'app:false'])
  // The terminal opens from the Git line itself, without folding the list.
  act(() => host.querySelector<HTMLButtonElement>('[aria-label="Open terminal"]')!.click())
  expect(opened).toEqual(['site:true', 'app:false', 'terminal'])
  expect(host.textContent).toContain('site')
  act(() => root.unmount())
})

it('one status per checkout; the last commit and an old remote check move to the hover and the ⋯ menu', () => {
  const now = Math.floor(Date.now() / 1000)
  const glance = { ...section, rows: [
    { id: 'a', label: 'app', detail: 'main', count: 'up to date', path: 'app', commit_at: now - 2 * 3600, commit: 'Fix login redirect', fetched_at: now - 600 },
    { id: 'b', label: 'site', detail: 'main', count: '144 behind', path: 'site', commit_at: now - 35 * 86400, commit: 'Update pricing', fetched_at: now - 31 * 86400 },
  ] } as unknown as CrewPanelSection
  localStorage.clear()
  const host = document.createElement('div')
  const root = createRoot(host)
  act(() => root.render(<ChatChangesRow section={glance} storageKey="test.git-glance" onOpen={() => {}} />))
  const [app, site] = [...host.querySelectorAll<HTMLButtonElement>('[aria-label^="Open the folder"]')]
  expect(app.textContent).toBe('appmain · 2h ago')
  expect(app.title).toContain('Fix login redirect')
  expect(app.title).not.toContain('checked')
  expect(site.textContent).toBe('sitemain · 5w ago')
  expect(site.title).toContain('checked 31d ago')
  const statuses = [...host.querySelectorAll('[data-testid="git-row-status"]')]
  expect(statuses[0].querySelector('[aria-label="Up to date"]')).not.toBeNull()
  expect(statuses[1].textContent).toBe('144 behind')
  act(() => host.querySelectorAll<HTMLButtonElement>('[data-testid="git-row-more"]')[1].click())
  const menu = host.querySelector('[data-testid="git-row-menu"]')!
  expect(menu.textContent).toContain('Update pricing')
  expect(menu.textContent).toContain('checked 31d ago')
  act(() => root.unmount())
})

it('formats ages', () => {
  expect(gitAgo(1000, 1030)).toBe('now')
  expect(gitAgo(0, 3 * 86400)).toBe('3d ago')
  expect(gitAgo(0, 90 * 86400)).toBe('3mo ago')
  expect(gitStaleDays(undefined, 1e9)).toBe(0)
  expect(gitStaleDays(1e9 - 3600, 1e9)).toBe(0)
  expect(gitStaleDays(1e9 - 2 * 86400, 1e9)).toBe(2)
})

it('shows files not committed yet on the Git line and on each repository; a checkout with commits to push pushes on click', async () => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  localStorage.clear()
  const counted = { ...section, detail: '2 repositories · 2 worktrees', changed: 12, rows: [
    { id: 'a', label: 'app', detail: 'main', count: 'up to date', path: 'app' },
    { id: 'b', label: 'site', detail: 'main', count: '1 not pushed', path: 'site', changed: true, changed_files: 12 },
    { id: 'c', label: 'docs', detail: 'main', count: '2 not pushed', path: 'docs' },
  ] } as unknown as CrewPanelSection
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  const opened: string[] = []
  act(() => root.render(<ChatChangesRow section={counted} storageKey="test.git-count" workspacePath="Crew/example" onOpen={(repo, changed) => opened.push(`${repo}:${changed}`)} />))
  // The Git line names the repositories and the worktrees, short; the full words on hover.
  expect(host.querySelector('[title="2 repositories · 2 worktrees"]')!.textContent).toBe('2 repos · 2 wt')
  // Without a chat the count is the project's: its own button, one review, and the list stays open.
  const count = host.querySelector<HTMLButtonElement>('[data-testid="git-head-count"]')!
  expect(count.getAttribute('aria-label')).toBe('12 changed files in this project: review them')
  expect(count.textContent).toBe('±12')
  act(() => count.click())
  expect(opened).toEqual(['undefined:true'])
  const statuses = [...host.querySelectorAll('[data-testid="git-row-status"]')].map(el => el.textContent)
  expect(statuses).toEqual(['12 changed', '', '2 to push'])
  // The to-push count hidden behind "12 changed" is in the row's menu.
  act(() => host.querySelector<HTMLButtonElement>('[data-testid="git-row-more"]')!.click())
  expect(host.querySelector('[data-testid="git-row-menu"]')!.textContent).toContain('1 to push')
  posted.length = 0
  await act(async () => [...host.querySelectorAll<HTMLButtonElement>('[data-testid="git-row-status"]')][2].click())
  expect(posted).toEqual([{ op: 'push' }])
  act(() => root.render(<ChatChangesRow section={{ ...counted, changed: 0 }} storageKey="test.git-count" onOpen={() => {}} />))
  expect(host.querySelector('[aria-label$="review them"]')).toBeNull()
  expect(changedLabel(1, 'changed files')).toBe('1 changed file')
  expect(changedLabel(0, 'changed')).toBe('')
  act(() => root.unmount())
})

it('sorts repositories with edits first, then by latest commit, keeping worktrees together', () => {
  const rows = [
    { id: 'a', label: 'old', commit_at: 100 },
    { id: 'b', label: 'dev', group: 'app', commit_at: 50 },
    { id: 'c', label: 'fix', group: 'app', commit_at: 40 },
    { id: 'd', label: 'new', commit_at: 900 },
    { id: 'e', label: 'edited', commit_at: 10, changed: true, changed_files: 2 },
  ] as unknown as CrewPanelSection['rows']
  expect(sortGitRows(rows).map(r => r.label)).toEqual(['edited', 'new', 'old', 'dev', 'fix'])
  // A worktree with edits brings its whole repository up, main checkout still first.
  rows[2] = { ...rows[2], changed: true }
  expect(sortGitRows(rows).map(r => r.label)).toEqual(['dev', 'fix', 'edited', 'new', 'old'])
})

it('#3878: over the file limit the Git row says so; Move out and What is this? ask the agent in chat, Check again asks the server; teammates get no buttons', async () => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  localStorage.clear()
  const limit = { over: true, files: 14200, limit: 10000, checkouts: 3, folders: [{ path: 'tmp', files: 5000 }, { path: 'downloads', files: 1400 }, { path: 'scratch', files: 80 }], checked_at: '', can_fix: true }
  posted.length = 0
  const asked: string[] = []
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  act(() => root.render(<ChatChangesRow section={{ ...section, changed: 4, file_limit: limit }} workspacePath="Crew/demo" onAskAgent={async message => { asked.push(message) }} storageKey="test.git-limit" onOpen={() => {}} />))
  expect(host.textContent).toContain('14k files')
  expect(host.textContent).not.toContain('±4')
  expect(host.textContent).toContain('14,200 files')
  // Compact by default until Fix / warning badge is clicked.
  expect([...host.querySelectorAll('button')].some(b => b.textContent === 'Move out')).toBe(false)
  act(() => { host.querySelector<HTMLButtonElement>('[data-testid="file-limit-toggle"]')!.click() })
  // Top 2 biggest folders shown first; 3rd behind Show 1 more.
  expect(host.textContent).toContain('tmp')
  expect(host.textContent).toContain('downloads')
  expect(host.textContent).not.toContain('scratch')
  act(() => { host.querySelector<HTMLButtonElement>('[data-testid="file-limit-show-more"]')!.click() })
  expect(host.textContent).toContain('scratch')
  const move = [...host.querySelectorAll('button')].find(b => b.textContent === 'Move out')!
  await act(async () => { move.click() })
  // Nothing moves from the click: the person and the agent decide in chat.
  expect(posted).toEqual([])
  expect(asked).toHaveLength(1)
  expect(asked[0]).toContain('"tmp"')
  expect(asked[0]).toContain("Don't move or delete anything until I say so")
  // What is this? only asks; the agent explains the folder and changes nothing.
  await act(async () => { host.querySelector<HTMLButtonElement>('[data-testid="file-limit-what"]')!.click() })
  expect(posted).toEqual([])
  expect(asked[1]).toContain('What is the folder "tmp"')
  expect(asked[1]).toContain("Don't change anything")
  const check = [...host.querySelectorAll('button')].find(b => b.textContent === 'Check again')!
  await act(async () => { check.click() })
  expect(posted).toEqual([{ op: 'file_limit_check' }])
  expect(host.textContent).toContain('Checked: all changes are tracked again.')
  act(() => root.render(<ChatChangesRow section={{ ...section, file_limit: { ...limit, can_fix: false } }} workspacePath="Crew/demo" onAskAgent={async () => {}} storageKey="test.git-limit-2" onOpen={() => {}} />))
  expect([...host.querySelectorAll('button')].some(b => b.textContent === 'Move out')).toBe(false)
  expect(host.textContent).toContain('Only the project owner can move or ignore folders')
  expect([...host.querySelectorAll('button')].some(b => b.textContent === 'Ignore')).toBe(false)
  // Teammates can still ask what a folder is.
  expect(host.querySelector('[data-testid="file-limit-what"]')).not.toBeNull()
  act(() => root.unmount())
})

it('#3979: expanded Git row shows active GitHub account strip without speculative org warnings and opens GitHub settings', () => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  localStorage.clear()
  const gitSection = { ...section, rows: [
    { id: 'a', label: 'platform', detail: 'dev', count: 'up to date', path: 'platform', github_repo: 'acme-core/platform' },
    { id: 'b', label: 'portal-web', detail: 'main', count: 'up to date', path: 'portal-web', github_repo: 'partner-org/portal-web' },
  ] } as unknown as CrewPanelSection
  let openedGitHub = 0
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  act(() => root.render(<ChatChangesRow section={gitSection} storageKey="test.git-gh" onOpen={() => {}} github={{ connected: true, login: 'alex-dev', orgs: ['acme-core'], onOpen: () => { openedGitHub++ } }} />))
  expect(host.textContent).toContain('GitHub: @alex-dev')
  expect(host.textContent).not.toContain('needs another account')
  expect(host.textContent).not.toContain('Not in @alex-dev’s organizations')
  const switchBtn = [...host.querySelectorAll('button')].find(b => b.textContent === 'Switch')!
  act(() => switchBtn.click())
  expect(openedGitHub).toBe(1)

  act(() => root.render(<ChatChangesRow section={gitSection} storageKey="test.git-gh" onOpen={() => {}} github={{ connected: false, onOpen: () => { openedGitHub++ } }} />))
  expect(host.textContent).toContain('GitHub: Not connected')
  const connectBtn = [...host.querySelectorAll('button')].find(b => b.textContent === 'Connect')!
  act(() => connectBtn.click())
  expect(openedGitHub).toBe(2)
  act(() => root.unmount())
})

it('#3878: Ignore adds the folder to the project .gitignore on the server and counts again', async () => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  localStorage.clear()
  posted.length = 0
  const limit = { over: true, files: 14200, limit: 10000, checkouts: 3, folders: [{ path: 'reviews', files: 5000 }], checked_at: '', can_fix: true }
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  act(() => root.render(<ChatChangesRow section={{ ...section, file_limit: limit }} workspacePath="Crew/demo" onAskAgent={async () => {}} storageKey="test.git-ignore" onOpen={() => {}} />))
  act(() => { host.querySelector<HTMLButtonElement>('[data-testid="file-limit-toggle"]')!.click() })
  const ignore = [...host.querySelectorAll('button')].find(b => b.textContent === 'Ignore')!
  await act(async () => { ignore.click() })
  expect(posted).toEqual([{ op: 'file_limit_ignore', folder: 'reviews' }])
  expect(host.textContent).toContain(".gitignore")
  act(() => root.unmount())
})

it('#4941: renders Version history in the right menu for non-git and simple-mode projects', async () => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  localStorage.clear()
  posted.length = 0
  const openedTabs: string[] = []
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)

  // 1. Off state on a non-git folder: shows Turn on card and Files shortcut.
  const offSection = {
    id: 'changes',
    title: 'Uncommitted',
    rows: [],
    version_history: {
      state: 'off',
      folder_name: 'Q4-Launch',
      auto_save: false,
      version_count: 0,
      unsaved_count: 0,
      github_connected: false,
      can_write: true,
    },
  } as unknown as CrewPanelSection
  act(() => root.render(
    <ChatChangesRow
      section={offSection}
      workspacePath="Crew/q4"
      storageKey="test.vh-off"
      onOpen={() => {}}
      onOpenFiles={() => openedTabs.push('files')}
      onOpenVersionHistory={tab => openedTabs.push(tab || 'unsaved')}
    />,
  ))
  expect(host.textContent).toContain('Backup & history')
  expect(host.textContent).toContain('Off')
  // Closed by default until clicked.
  expect(host.querySelector('[data-testid="rm-vh-optin"]')).toBeNull()
  const toggleOff = [...host.querySelectorAll('button')].find(b => b.textContent?.includes('Backup & history'))!
  act(() => toggleOff.click())
  expect(host.querySelector('[data-testid="rm-vh-optin"]')).not.toBeNull()
  await act(async () => {
    host.querySelector<HTMLButtonElement>('[data-testid="rm-vh-turn-on"]')!.click()
  })
  expect(posted).toEqual([{ op: 'version_history_init' }])

  // 2. Active simple mode with unsaved changes + Private backup pending.
  posted.length = 0
  const activeSection = {
    id: 'changes',
    title: 'Uncommitted',
    rows: [],
    version_history: {
      state: 'simple',
      folder_name: 'Q4-Launch',
      auto_save: true,
      version_count: 3,
      unsaved_count: 2,
      latest_title: 'Before client review',
      latest_at: Math.floor(Date.now() / 1000) - 300,
      backup_repo: 'alex/q4-launch',
      backup_pending: 1,
      github_connected: true,
      github_login: 'alex',
      can_write: true,
      has_history_config: true,
    },
  } as unknown as CrewPanelSection
  act(() => root.render(
    <ChatChangesRow
      section={activeSection}
      workspacePath="Crew/q4"
      storageKey="test.vh-active"
      onOpen={() => {}}
      onOpenFiles={() => openedTabs.push('files')}
      onOpenVersionHistory={tab => openedTabs.push(tab || 'unsaved')}
    />,
  ))
  expect(host.textContent).toContain('Q4-Launch')
  expect(host.textContent).toContain('2 unsaved')
  expect(host.textContent).toContain('Backup: Private')
  const backupLink = host.querySelector<HTMLAnchorElement>('[data-testid="rm-vh-backup-link"]')
  expect(backupLink?.getAttribute('href')).toBe('https://github.com/alex/q4-launch')
  expect(backupLink?.textContent).toContain('alex/q4-launch')
  await act(async () => {
    host.querySelector<HTMLButtonElement>('[data-testid="rm-vh-save-now"]')!.click()
  })
  expect(posted).toEqual([{ op: 'version_history_save' }])
  await act(async () => {
    host.querySelector<HTMLButtonElement>('[data-testid="rm-vh-backup-action"]')!.click()
  })
  expect(posted).toEqual([{ op: 'version_history_save' }, { op: 'version_history_backup_sync' }])

  // 3. Blocked folder (Desktop) shows safety explanation without Turn on button.
  const blockedSection = {
    id: 'changes',
    title: 'Uncommitted',
    rows: [],
    version_history: {
      state: 'blocked',
      blocked_reason: 'Version history cannot be turned on for your Desktop folder.',
      folder_name: 'Desktop',
      auto_save: false,
      version_count: 0,
      unsaved_count: 0,
      github_connected: false,
      can_write: true,
    },
  } as unknown as CrewPanelSection
  // A fresh row: the open state above belongs to another project's row.
  act(() => root.render(<ChatChangesRow key="blocked" section={blockedSection} workspacePath="Crew/desktop" storageKey="test.vh-blocked" onOpen={() => {}} />))
  expect(host.querySelector('[data-testid="rm-vh-blocked"]')).toBeNull()
  const toggleBlocked = [...host.querySelectorAll('button')].find(b => b.textContent?.includes('Backup & history'))!
  act(() => toggleBlocked.click())
  expect(host.querySelector('[data-testid="rm-vh-blocked"]')?.textContent).toContain('Desktop folder')
  expect(host.querySelector('[data-testid="rm-vh-turn-on"]')).toBeNull()

  act(() => root.unmount())
})

it('#5146: keeps Standard / Developer mode toggle out of Backup & history and Git drawers (moved to CodePaneTabs)', async () => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  localStorage.clear()
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)

  const offSection = {
    id: 'changes',
    title: 'Uncommitted',
    rows: [],
    version_history: {
      state: 'off',
      folder_name: 'Docs',
      auto_save: false,
      version_count: 0,
      unsaved_count: 0,
      github_connected: false,
      can_write: true,
    },
  } as unknown as CrewPanelSection

  act(() => root.render(
    <ChatChangesRow
      section={offSection}
      workspacePath="Crew/docs"
      storageKey="test.mode-vh"
      onOpen={() => {}}
      projectMode={{ active: false, onChange: async () => {} }}
    />,
  ))
  const toggle = [...host.querySelectorAll('button')].find(b => b.textContent?.includes('Backup & history'))!
  act(() => toggle.click())
  expect(host.querySelector('[data-testid="rm-project-mode"]')).toBeNull()

  act(() => root.render(
    <ChatChangesRow
      section={section}
      storageKey="test.mode-git"
      onOpen={() => {}}
      projectMode={{ active: true, onChange: async () => {} }}
    />,
  ))
  expect(host.querySelector('[data-testid="rm-project-mode"]')).toBeNull()
  act(() => root.unmount())
})

it('#5134: cleans Backup & history copy and switches Developer mode into full Git view', async () => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  localStorage.clear()
  posted.length = 0
  const modeCalls: string[] = []
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)

  const simpleRepoSection = {
    id: 'changes',
    title: 'Uncommitted',
    detail: '1 repository',
    rows: [
      { id: '', label: 'new-project-75db2abc', detail: 'main', path: '', commit: 'Version history turned on', destination: 'files' },
    ],
    version_history: {
      state: 'simple',
      folder_name: 'new-project-75db2abc',
      auto_save: true,
      version_count: 1,
      unsaved_count: 0,
      latest_title: 'Version history turned on',
      github_connected: true,
      github_login: 'alex',
      can_write: true,
      has_history_config: true,
    },
  } as unknown as CrewPanelSection

  // 1. Standard mode: uses friendly projectDisplayName, backup status ("Not backed up"), and normalized title.
  act(() => root.render(
    <ChatChangesRow
      section={simpleRepoSection}
      workspacePath="Crew/new-project-75db2abc"
      projectDisplayName="New project"
      storageKey="test.clean-vh"
      onOpen={() => {}}
      projectMode={{ active: false, onChange: async mode => { modeCalls.push(mode) } }}
    />,
  ))
  expect(host.textContent).toContain('Backup & history')
  expect(host.textContent).toContain('Not backed up')
  expect(host.textContent).not.toContain('1 saved')
  expect(host.textContent).not.toContain('Local only')
  expect(host.textContent).toContain('New project')
  expect(host.textContent).not.toContain('new-project-75db2abc')
  expect(host.textContent).toContain('Backup & history turned on')

  // 2. Developer mode on the same simple-mode repo renders the full Git drawer (not Backup & history).
  posted.length = 0
  act(() => root.render(
    <ChatChangesRow
      section={simpleRepoSection}
      workspacePath="Crew/new-project-75db2abc"
      projectDisplayName="New project"
      storageKey="test.dev-git"
      onOpen={() => {}}
      github={{ connected: true, login: 'alex' }}
      projectMode={{ active: true, onChange: async mode => { modeCalls.push(mode) } }}
    />,
  ))
  expect(host.querySelector('[data-testid="right-menu-version-history"]')).toBeNull()
  expect(host.textContent).toContain('Git')
  expect(host.textContent).toContain('1 repo')
  expect(host.textContent).toContain('New project')
  // The last commit message is on the row's hover (and its ⋯ menu), with the old wording renamed.
  expect(host.querySelector('[aria-label^="Open the folder"]')!.getAttribute('title')).toContain('Backup & history turned on')
  expect(host.querySelector('[data-testid="rm-vh-simple-view"]')).not.toBeNull()

  // 3. Developer mode on a folder with no .git yet renders Git ("No repo") with Initialize Git.
  const noRepoSection = {
    id: 'changes',
    title: 'Uncommitted',
    rows: [],
    version_history: {
      state: 'off',
      folder_name: 'scratch-1234abcd',
      auto_save: false,
      version_count: 0,
      unsaved_count: 0,
      github_connected: false,
      can_write: true,
    },
  } as unknown as CrewPanelSection
  act(() => root.render(
    <ChatChangesRow
      section={noRepoSection}
      workspacePath="Crew/scratch-1234abcd"
      projectDisplayName="Scratch"
      storageKey="test.dev-no-repo"
      onOpen={() => {}}
      projectMode={{ active: true, onChange: async mode => { modeCalls.push(mode) } }}
    />,
  ))
  expect(host.querySelector('[data-testid="right-menu-version-history"]')).toBeNull()
  expect(host.textContent).toContain('Git')
  expect(host.textContent).toContain('No repo')
  expect(host.querySelector('[data-testid="rm-git-empty"]')).not.toBeNull()
  await act(async () => {
    host.querySelector<HTMLButtonElement>('[data-testid="rm-git-init"]')!.click()
  })
  expect(posted).toEqual([{ op: 'version_history_init' }, { op: 'version_history_settings' }])

  act(() => root.unmount())
})

it('#5100: renders gitActions only while the Git drawer is expanded', () => {
  localStorage.clear()
  const host = document.createElement('div')
  const root = createRoot(host)
  act(() => root.render(
    <ChatChangesRow
      section={section}
      storageKey="test.git-actions-drawer"
      onOpen={() => {}}
      gitActions={<div data-testid="nested-actions">Actions inside Git</div>}
    />,
  ))
  expect(host.querySelector('[data-testid="nested-actions"]')).not.toBeNull()
  const gitToggle = [...host.querySelectorAll('button')].find(b => b.textContent?.includes('Git'))!
  act(() => gitToggle.click())
  expect(host.querySelector('[data-testid="nested-actions"]')).toBeNull()
  act(() => root.unmount())
})

it('lists the chat\'s checkouts first under This chat with their count on the Git line; other checkouts fold', async () => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  localStorage.clear()
  const counted = { ...section, changed: 12, rows: [
    { id: 'a', label: 'app', detail: 'main', count: 'up to date', path: 'app' },
    { id: 'b', label: 'site', detail: 'main', count: '1 not pushed', path: 'site', changed: true, changed_files: 12 },
  ] } as unknown as CrewPanelSection
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => root.render(<ChatChangesRow section={counted} storageKey="test.git-chat" workspacePath="Crew/example" chatSessionId="sess-1" onOpen={() => {}} />))
  const text = host.textContent ?? ''
  expect(host.querySelector('[data-testid="git-group-this-chat"]')).not.toBeNull()
  expect(text.indexOf('This chat')).toBeLessThan(text.indexOf('site'))
  expect(text.indexOf('site')).toBeLessThan(text.indexOf('Other checkouts (1)'))
  expect(host.querySelector('[data-testid="git-head-count"]')!.getAttribute('aria-label')).toBe("12 changed files in this chat's checkouts: review them")
  // Other checkouts start folded; opening them is remembered.
  expect(host.querySelector('[aria-label="Open the folder app"]')).toBeNull()
  act(() => host.querySelector<HTMLButtonElement>('[data-testid="git-group-other"]')!.click())
  expect(host.querySelector('[aria-label="Open the folder app"]')).not.toBeNull()
  expect(localStorage.getItem('test.git-chat:others')).toContain('open')
  // #5378: another chat's worktree says which chat made it.
  expect(host.textContent).toContain('made by Docs helper')
  act(() => root.unmount())
})
