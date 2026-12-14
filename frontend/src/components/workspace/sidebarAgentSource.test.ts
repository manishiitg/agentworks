import { expect, it } from 'vitest'
import { invalidateChatIdentity } from '../../utils/chatIdentity'
import { markSidebarTabsRestored, sidebarAgentSource, sidebarRows, sidebarTabScope, useRestoredSidebarTabs } from './sidebarAgentSource'

it('keeps both expanded worker trees until their own tabs reconcile, even across a failed read and retry', () => {
  const projects = ['first', 'second']
  const scope = (project: string, connection = 'remote') => sidebarTabScope(connection, 'owner', 'work', project)
  const rows = [
    { conversation_key: 'parent' },
    { conversation_key: 'worker', forked_from: 'parent' },
    { conversation_key: 'archived', pinned: false },
  ]
  const render = (project: string, here: boolean, tabs: string[], failed = false) => {
    const restored = useRestoredSidebarTabs.getState().get(scope(project))
    const source = sidebarAgentSource(false, here, false, false, true, !!restored)
    const pins = Object.fromEntries(tabs.map(key => [key, true]))
    return sidebarRows(rows, pins, source, failed, restored)
  }
  for (const project of projects) {
    expect(render(project, false, []).shown).toEqual(rows.slice(0, 2))
    expect(render(project, true, []).shown).toEqual(rows.slice(0, 2))
  }
  const keys = rows.map(row => row.conversation_key)
  markSidebarTabsRestored(scope('first'), keys)
  markSidebarTabsRestored(scope('second', 'local'), keys)
  // First project's worker was closed; second has only restored its parent.
  expect(render('first', true, ['parent']).closedAgents).toEqual([rows[1]])
  expect(render('second', true, ['parent'], true)).toMatchObject({
    shown: rows.slice(0, 2), hidden: [rows[2]], closedAgents: [], error: false,
  })
  markSidebarTabsRestored(scope('second'), keys)
  expect(render('second', true, ['parent', 'worker']).shown).toEqual(rows.slice(0, 2))
  expect(render('second', true, ['parent']).closedAgents).toEqual([rows[1]])
  // A second worker appears while the first project is inactive. The old
  // worker stays closed, but the new one has never had a tab here.
  const late = { conversation_key: 'late', forked_from: 'parent' }
  rows.push(late)
  expect(render('first', true, ['parent'])).toMatchObject({
    shown: [rows[0], late], closedAgents: [rows[1]],
  })
  markSidebarTabsRestored(scope('first'), ['parent', 'late'])
  expect(render('first', true, ['parent']).closedAgents).toEqual([late])
  expect(render('first', true, ['parent', 'late']).closedAgents).toEqual([])
  invalidateChatIdentity()
  expect(render('first', true, []).shown).toEqual([rows[0], rows[1], late])
})
