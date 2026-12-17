// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { initialSharePlace, type CrewSharePlace } from './sharePlaces'
import { changedPeople } from './useCatchUpActivity'
import { InlineTeamCatchUp } from './InlineTeamCatchUp'
import { teamAgentMail } from './TeamAgentAsk'
import type { TeamTabView } from './teamApi'
import { TeamRoutes } from './TeamRoutes'
import type { TeamPanelAgent } from './TeamPanel'

vi.mock('./TeamAgentAsk', () => ({teamAgentMail:vi.fn()}))
Object.assign(globalThis, {IS_REACT_ACT_ENVIRONMENT:true})

it('remembers explicit choices and falls back in display order, excluding MCP readiness', () => {
  const places = ['mcp','github','gmail','slack'].map(id => ({id, enabled:true}) as CrewSharePlace)
  expect(initialSharePlace(places, 'github')).toBe('github')
  expect(initialSharePlace(places, 'team')).toBe('team')
  expect(initialSharePlace(places, 'missing')).toBe('slack')
  expect(initialSharePlace(places.slice(0,3))).toBe('gmail')
  expect(initialSharePlace(places.slice(0,1))).toBe('team')
})

it('does not confuse Pairing with sharing an agent', async () => {
  const host = document.createElement('div')
  const root = createRoot(host)
  const base = {name:'Release check', person:'Reviewer', can_message:true, address:'agent:review', chat_readable:true}
  const paired = {...base, id:'one', chat_invited:true} as TeamPanelAgent
  const rows = [paired, {...base,id:'two',name:'Guide',address:'agent:guide',shared:true},
    {...paired,id:'three',name:'Planner',address:'agent:planner',shared:true,can_pair_write:true}] as TeamPanelAgent[]
  const render = (agents: TeamPanelAgent[]) => act(async () =>
    root.render(<TeamRoutes agents={agents} scope="here" target={{project:'here'}} openOwn={vi.fn()}/>))
  try {
    await render(rows)
    const toggle = host.querySelector<HTMLButtonElement>('button[aria-label="Team Agents (2)"]')!
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
    expect(host.querySelector('[aria-label="Ask Guide"]')).toBeNull()
    await act(async () => toggle.click())
    expect(toggle.getAttribute('aria-expanded')).toBe('true')
    expect(host.querySelector('[aria-label="Paired chats"]')).toBeNull()
    expect(host.textContent).not.toContain('Release check')
    expect(host.querySelector('[aria-label="Ask Guide"]')).toBeTruthy()
    expect(host.querySelectorAll('[aria-label="Ask Planner"]')).toHaveLength(1)
    await act(async () => toggle.click())
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
    expect(host.querySelector('[aria-label="Ask Planner"]')).toBeNull()
    await render([paired])
    expect(host.childElementCount).toBe(0)
    // An individually admitted question does not need whole-Team sharing.
    const direct: TeamPanelAgent = {...base, id:'direct', shared:false, chat_readable:false,
      chat_private_line:'Ask only', mine:false, online:true, place:'server'}
    await render([direct, paired, {...direct,id:'denied',can_message:false}])
    await act(async () => host.querySelector<HTMLButtonElement>('button[aria-label="Team Agents (1)"]')!.click())
    expect(host.querySelectorAll('[aria-label="Ask Release check"]')).toHaveLength(1)
    await render([{...direct,can_message:false}])
    expect(host.childElementCount).toBe(0)
  } finally { await act(async () => root.unmount()) }
})

it('lists my shared agents with Open, keeps private agents out, and pins a profile without opening a chat', async () => {
  const host = document.body.appendChild(document.createElement('div'))
  const root = createRoot(host)
  const openOwn = vi.fn()
  const mine = {id:'own', name:'Reviewer', person:'Owner', mine:true, shared:true, can_message:false, purpose:'Release reviews'} as TeamPanelAgent
  const rows = [mine, {...mine,id:'hidden',name:'Private helper',shared:false}]
  try {
    await act(async () => root.render(<TeamRoutes scope="team" agents={rows} target={{project:'team'}} openOwn={openOwn}/>))
    const click = (name: string) => act(async () => host.querySelector<HTMLButtonElement>('button[aria-label="' + name + '"]')!.click())
    await click('Team Agents (1)')
    expect(host.textContent).toContain('You')
    expect(host.textContent).not.toContain('Private helper')
    expect(host.querySelector('[aria-label="Ask Reviewer"]')).toBeNull()
    await click('View profile for Reviewer')
    expect(document.querySelector('[role="tooltip"]')?.textContent).toContain('Release reviews')
    expect(openOwn).not.toHaveBeenCalled()
    await click('Open Reviewer')
    expect(openOwn).toHaveBeenCalledWith(mine)
    expect(document.querySelector('[role="tooltip"]')).toBeNull()
  } finally {
    await act(async () => root.unmount())
    host.remove()
  }
})

it('shows only profile details on Team Agent hover or focus, without sending an ask', async () => {
  const host = document.body.appendChild(document.createElement('div'))
  const root = createRoot(host)
  const agent = { id:'one', name:'Release helper', person:'Maintainer', purpose:'Checks releases',
    examples:['What needs review?'], when_others_ask:'Read only', last_message:'private text',
    shared:true, can_message:true, address:'agent:release' } as TeamPanelAgent
  const card = () => document.querySelector('[role="tooltip"] [data-testid="agent-card"]')
  const mail = vi.mocked(teamAgentMail)
  mail.mockClear()
  vi.useFakeTimers()
  try {
    await act(async () => root.render(<TeamRoutes scope="team" agents={[agent]} target={{project:'team'}} openOwn={vi.fn()}/>))
    const toggle = host.querySelector<HTMLButtonElement>('button[aria-label="Team Agents (1)"]')!
    await act(async () => toggle.click())
    const ask = host.querySelector<HTMLButtonElement>('[aria-label="Ask Release helper"]')!
    await act(async () => {
      ask.dispatchEvent(new MouseEvent('mouseover', { bubbles:true }))
      vi.advanceTimersByTime(200)
    })
    expect(card()?.textContent).toContain('Maintainer')
    expect(card()?.textContent).toContain('Checks releases')
    expect(card()?.textContent).toContain('Read only')
    expect(card()?.querySelector('li')?.textContent).toBe('What needs review?')
    expect(card()?.textContent).not.toContain('private text')
    await act(async () => { document.dispatchEvent(new KeyboardEvent('keydown', {key:'Escape'})) })
    expect(card()).toBeNull()
    await act(async () => { ask.focus(); vi.advanceTimersByTime(200) })
    expect(card()).toBeTruthy()
    await act(async () => toggle.click())
    expect(card()).toBeNull()
    expect(mail).not.toHaveBeenCalled()
  } finally {
    await act(async () => root.unmount())
    host.remove()
    vi.useRealTimers()
  }
})

it('groups only strictly newer readable activity, asks once on click and acknowledges the captured cutoff', async () => {
  const base = {agent_id:'agent',person_id:'person',person:'Teammate',chat_readable:true,last_message:'do not display',last_message_at:new Date(5000).toISOString()}
  const view = {reachable:[base,{...base,agent_id:'two'}, {...base,person_id:'self'}, {...base,person_id:'denied',chat_readable:false},
    {...base, person_id:'private', chat_share:'private'}, {...base,person_id:'old',last_message_at:new Date(4000).toISOString()}],
    agents:[{mine:true,address:'agent:own',audience:'only_me',online:true,in_team:true}]} as unknown as TeamTabView
  const people = changedPeople(view,'self',() => 4000)
  expect(people).toHaveLength(1)
  expect(people[0].agents).toEqual(['agent','two'])
  const markSeen = vi.fn()
  const host = document.createElement('div')
  const root = createRoot(host)
  const activity = {key:'here',viewer:'self',people,markSeen,fresh:true}
  const mail = vi.mocked(teamAgentMail)
  try {
    await act(async () => root.render(<InlineTeamCatchUp view={view} target={{project:'here'}} activity={activity}/>))
    expect(mail).not.toHaveBeenCalled()
    expect(host.textContent).not.toContain('do not display')
    mail.mockRejectedValueOnce(new Error('offline'))
    await act(async () => host.querySelector('button')!.click())
    expect(markSeen).not.toHaveBeenCalled()
    mail.mockResolvedValueOnce({message_id:'m',inbox_id:'i'}).mockResolvedValueOnce({messages:[{message_id:'r',message:'Decision: start tomorrow'}]})
    await act(async () => host.querySelector('button')!.click())
    expect(host.textContent).toContain('Decision: start tomorrow')
    expect(JSON.stringify(mail.mock.calls)).not.toContain('do not display')
    expect(markSeen).toHaveBeenCalledWith(people)
    await act(async () => root.render(<InlineTeamCatchUp view={{...view,reachable:[]}} target={{project:'here'}} activity={{...activity, people:[],fresh:false}}/>))
    expect(host.textContent).not.toContain('Decision:')
    expect(host.textContent).toContain('All caught up')
  } finally { await act(async () => root.unmount()) }
})
