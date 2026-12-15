import { expect, it } from 'vitest'
import type { TeamTabView } from '../../generated/team'
import { teamRoster, inPeople, teamRowAction } from './teamRoster'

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
