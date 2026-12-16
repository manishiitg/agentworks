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

// #8491: only the server's explicit co_owner_read_ids (Team-on or Team-off) or side-chat co_owner_read admits direct online project builder chats without Pair.
it('admits only direct online project builder chats via explicit server signal for both team.on true and false (#8491)', () => {
  const teamOffView = {
    panel_kind: 'online_team',
    team: { on: false },
    co_owner_read_ids: ['owner-1', 'co-2'],
    people: [],
  } as unknown as TeamTabView
  const teamOnView = {
    panel_kind: 'online_team',
    team: { on: true },
    co_owner_read_ids: ['owner-1', 'co-2'],
    // Team-on people rows carry blank notes for co-owners — must not depend on person.note.
    people: [{ user_id: 'co-2', name: 'Cara', note: '', you: false }],
  } as unknown as TeamTabView

  // Both team.on false and team.on true admit listed builders on direct project keys.
  for (const view of [teamOffView, teamOnView]) {
    expect(isOnlineProjectBuilderRead({ view, projectId: 'proj', key: 'proj', ownerId: 'owner-1' })).toBe(true)
    expect(isOnlineProjectBuilderRead({ view, projectId: 'proj', key: 'proj:chat:abc', ownerId: 'owner-1' })).toBe(true)
    expect(isOnlineProjectBuilderRead({ view, projectId: 'proj', key: 'proj:chat:owner-123', ownerId: 'co-2', place: 'server' })).toBe(true)
    expect(isOnlineProjectBuilderRead({ view, projectId: 'proj', key: 'proj:chat:dan', ownerId: 'member-1' })).toBe(false)
  }

  // Before Team tab loads, side-chat co_owner_read admits direct rows; once loaded, Team tab revocation wins.
  expect(isOnlineProjectBuilderRead({ projectId: 'proj', key: 'proj:chat:abc', ownerId: 'owner-1', rowCoOwnerRead: true })).toBe(true)
  expect(isOnlineProjectBuilderRead({ projectId: 'proj', key: 'proj:chat:abc', ownerId: 'owner-1', rowCoOwnerRead: false })).toBe(false)
  expect(isOnlineProjectBuilderRead({ view: { panel_kind: 'online_team', team: { on: true } } as unknown as TeamTabView, projectId: 'proj', key: 'proj:chat:abc', ownerId: 'owner-1', rowCoOwnerRead: true })).toBe(false)

  // Mac/SSH/remote-linked tabs are never treated as online builders even if a flag is present.
  expect(isOnlineProjectBuilderRead({ view: teamOnView, projectId: 'proj', key: 'proj:team:other:chat:abc', ownerId: 'owner-1', rowCoOwnerRead: true })).toBe(false)
  expect(isOnlineProjectBuilderRead({ view: teamOnView, projectId: 'proj', key: 'proj:chat:abc', ownerId: 'owner-1', chatLocation: 'mac', rowCoOwnerRead: true })).toBe(false)
  expect(isOnlineProjectBuilderRead({ view: teamOnView, projectId: 'proj', key: 'proj:chat:abc', ownerId: 'owner-1', place: 'ssh', rowCoOwnerRead: true })).toBe(false)
  expect(isOnlineProjectBuilderRead({ view: teamOnView, projectId: 'proj', key: 'proj:chat:abc', ownerId: 'owner-1', onlineProject: { id: 'other' }, rowCoOwnerRead: true })).toBe(false)
  expect(isOnlineProjectBuilderRead({ view: teamOnView, projectId: 'proj', key: 'proj:chat:abc', ownerId: 'project:other/owner-1', rowCoOwnerRead: true })).toBe(false)
})
