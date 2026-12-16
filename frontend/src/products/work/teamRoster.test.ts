import { expect, it } from 'vitest'
import type { TeamTabView } from '../../generated/team'
import { teamRoster, inPeople, teamRowAction, isOnlineProjectBuilderRead } from './teamRoster'

it('keeps same-name siblings distinct and stops suppressing the linked row after unpairing (#8396)', () => {
  const mac = { id:'m', key:'m', name:'Support', shared:true, chat_invited:true, can_pair_write:true }
  const online = { ...mac, id:'o', key:'o', online_project:'p', watch_key:'p:chat:o', shared:false }
  const view = { agents:[mac, online, online], reachable:[{agent_id:'o'}, {agent_id:'m'}] } as unknown as TeamTabView
  const rows = teamRoster(view)
  expect(rows.paired.map(row => row.id)).toEqual(['m', 'o'])
  expect(rows.paired.filter(inPeople).map(row => row.id)).toEqual(['m'])
  expect([...rows.onlineKeys]).toEqual(['p:chat:o'])
  expect(teamRowAction(mac)).toBe('Open')
  const ask = { ...online, shared:true, chat_invited:false, can_pair_write:false, chat_private_line:'Private' }
  const changed = teamRoster({ ...view, agents:[view.agents[0], { ...view.agents[1], ...ask }] })
  expect(changed.onlineKeys.size).toBe(0)
  expect(inPeople(ask)).toBe(true)
  expect(teamRowAction(ask)).toBe('Ask')
})

// #8491: only actual owners and co-owners of a shared online project read each other's direct project chats without Pair.
it('admits only direct online project builder chats for owners and co-owners (#8491)', () => {
  const onlineBuilderView = {
    panel_kind: 'online_team',
    team: { on: false },
    people: [
      { user_id: 'owner-1', name: 'Alice', note: 'owner', you: false },
      { user_id: 'co-1', name: 'Bob', note: 'you', you: true },
      { user_id: 'co-2', name: 'Cara', note: 'co-owner', you: false },
      { user_id: 'member-1', name: 'Dan', note: 'Team', you: false },
    ],
  } as unknown as TeamTabView

  // Co-owner reading owner and another co-owner's direct online project chats (including main project key).
  expect(isOnlineProjectBuilderRead({ view: onlineBuilderView, projectId: 'proj', key: 'proj', ownerId: 'owner-1' })).toBe(true)
  expect(isOnlineProjectBuilderRead({ view: onlineBuilderView, projectId: 'proj', key: 'proj:chat:abc', ownerId: 'owner-1' })).toBe(true)
  expect(isOnlineProjectBuilderRead({ view: onlineBuilderView, projectId: 'proj', key: 'proj:chat:owner-123', ownerId: 'co-2', place: 'server' })).toBe(true)

  // Non-builder Member chat owner, or Member viewer (empty people).
  expect(isOnlineProjectBuilderRead({ view: onlineBuilderView, projectId: 'proj', key: 'proj:chat:dan', ownerId: 'member-1' })).toBe(false)
  expect(isOnlineProjectBuilderRead({ view: { ...onlineBuilderView, people: [] } as unknown as TeamTabView, projectId: 'proj', key: 'proj:chat:abc', ownerId: 'owner-1' })).toBe(false)

  // Mac Team, personal space, or Mac/SSH/remote-linked tabs are never treated as online builders.
  expect(isOnlineProjectBuilderRead({ view: { ...onlineBuilderView, panel_kind: 'mac_team', team: { on: true } } as unknown as TeamTabView, projectId: 'proj', key: 'proj:chat:abc', ownerId: 'owner-1' })).toBe(false)
  expect(isOnlineProjectBuilderRead({ view: { ...onlineBuilderView, panel_kind: 'own_space' } as unknown as TeamTabView, projectId: 'proj', key: 'proj:chat:abc', ownerId: 'owner-1' })).toBe(false)
  expect(isOnlineProjectBuilderRead({ view: onlineBuilderView, projectId: 'proj', key: 'proj:team:other:chat:abc', ownerId: 'owner-1' })).toBe(false)
  expect(isOnlineProjectBuilderRead({ view: onlineBuilderView, projectId: 'proj', key: 'proj:chat:abc', ownerId: 'owner-1', chatLocation: 'mac' })).toBe(false)
  expect(isOnlineProjectBuilderRead({ view: onlineBuilderView, projectId: 'proj', key: 'proj:chat:abc', ownerId: 'owner-1', place: 'ssh' })).toBe(false)
  expect(isOnlineProjectBuilderRead({ view: onlineBuilderView, projectId: 'proj', key: 'proj:chat:abc', ownerId: 'owner-1', onlineProject: { id: 'other' } })).toBe(false)
  expect(isOnlineProjectBuilderRead({ view: onlineBuilderView, projectId: 'proj', key: 'proj:chat:abc', ownerId: 'project:other/owner-1' })).toBe(false)
})
