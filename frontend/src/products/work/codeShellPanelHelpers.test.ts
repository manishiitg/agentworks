import { expect, it } from 'vitest'
import { addShellTab, closeShellPane, closeShellTab, readShellTabs, resizeShellPanes, shellStreamUrl, splitShellDown } from './codeShellPanelHelpers'

// #2831: new URL('/api/...', savedBase) silently connected to the local
// backend instead of the selected server, which reported a disconnected shell.
it('keeps the selected desktop connection in the project Terminal WebSocket URL', () => {
  for (const [base, path] of [
    ['http://127.0.0.1:18743/api/connections/saved', '/api/connections/saved'],
    ['https://example.com/', ''],
  ]) {
    const url = new URL(shellStreamUrl('project', 80, 24, base, 'local-test-token', 2, 'work', { kind: 'mac_app', version: '1.2.3' }))
    expect(url.pathname).toBe(`${path}/api/agent-profiles/work/projects/project/shell/stream`)
    expect(url.protocol).toBe(base.startsWith('https') ? 'wss:' : 'ws:')
    expect(url.searchParams.get('token')).toBe('local-test-token')
    expect(url.searchParams.get('tab')).toBe('2')
    expect(url.searchParams.get('client_version')).toBe('1.2.3')
  }
})

// #5419: stacked terminals. Each shell number is used once across tabs, a split lands under the terminal in use, and closing
// one terminal hands the keyboard to the one above it without touching the others' shells.
it('splits terminals down and closes them one at a time', () => {
  let state = splitShellDown({ tabs: [[1]], active: 1 })
  expect(state).toMatchObject({ tabs: [[1, 2]], active: 2 })
  state = addShellTab(state)
  expect(state).toMatchObject({ tabs: [[1, 2], [3]], active: 3 })
  state = splitShellDown({ ...state, active: 1 })
  expect(state).toMatchObject({ tabs: [[1, 4, 2], [3]], active: 4 })
  expect(closeShellPane(state, 4)).toMatchObject({ tabs: [[1, 2], [3]], active: 1 })
  expect(closeShellPane(closeShellPane(state, 3), 1).tabs).toEqual([[4, 2]])
  expect(closeShellTab(state, 0)).toMatchObject({ tabs: [[3]], active: 3 })
  expect(closeShellPane({ tabs: [[1]], active: 1 }, 1)).toEqual({ tabs: [[1]], active: 1 })
  // A remembered layout with a repeated or bad shell number keeps each shell once.
  const stored = { getItem: () => JSON.stringify({ tabs: [[1, 2], [2, 'x', 5], []], active: 9 }) }
  expect(readShellTabs('p', stored)).toMatchObject({ tabs: [[1, 2], [5]], active: 1 })
  // Dragging never makes a terminal shorter than the minimum height.
  const [top, bottom] = resizeShellPanes([1, 1], [200, 200], -500)
  expect(top / (top + bottom) * 400).toBeCloseTo(72)
})
