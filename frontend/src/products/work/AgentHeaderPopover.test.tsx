// @vitest-environment happy-dom
import React, { act, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import { ShareAgentCard, ShareCrew } from './ShareCrew'
import { AgentHoverCard } from '../../components/chat/AgentCard'
import { ForkToTeammate } from '../../components/chat/ForkToTeammate'
import { fillOwnTabDraft, sendAgentSetup } from '../../utils/agentPurposeDraft'
import { crewSharePage, teamRequest } from './teamApi'
import { openTeammateAgent } from './openTeammateAgent'

vi.mock('../../utils/agentPurposeDraft',()=>({fillLastAgentDraft:vi.fn(),fillOwnTabDraft:vi.fn(()=>true),sendAgentSetup:vi.fn(()=>true)}))
vi.mock('./AgentSharingRow',()=>({teamAgentChatTab:()=>({tabId:'exact-own-agent'})}))
const fixture = vi.hoisted(() => ({ row: { key: 'agent-1', mine: true, audience: 'whole_team', chosen_people: [], when_others_ask: 'Answer theme questions.', uses: [{ name: 'Project files', kind: 'files' }], can_edit_rule: true } }))
vi.mock('./teamApi', () => ({ useTeamTab: () => ({ target: { project: 'crew' }, view: { team:{on:true}, agents: [fixture.row], people: [] } }), teamRequest: vi.fn(async () => ({})), teamChanged: vi.fn(), teamFailure: (e: Error) => ({ message: e.message }), crewSharePage: vi.fn() }))
vi.mock('./TeamTab', () => ({ Saving: ({ children }: any) => children, AgentDetails: () => <div>Project files</div>, TeamTab: ({agents}:any) => <div>{agents}</div>, LeaveTeam: () => null, teamSettlingServer: () => '' }))
vi.mock('./TeamAgentAsk', () => ({ AgentAskThread: () => <div>Online conversation</div> }))
vi.mock('./openTeammateAgent', () => ({ openTeammateAgent: vi.fn() }))
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
afterEach(() => vi.clearAllMocks())

const agent: any = { key: 'agent-1', name: 'Reviewer', ask: { on: true, can_change: true, can_edit: true, title: 'Share with the team', summary:'SERVER CURRENT CHOICES', setup_ask:'Explain these saved choices, and offer changes.', uses_line:'Example app (1 connection)', chat_share: 'agent', share: 'team', chat_private: true, private_line: 'Teammates can ask it, not read it.', share_options: [{ value: 'only_me', label: 'Only me', line: 'Nobody else.' }, { value: 'team', label: 'Team', line: 'Ask it.' }, { value: 'chat_together', label: 'Chat together', line: 'Write in it too.' }], line: 'Only you', purpose: 'Reviews layouts.', limits: 'Answer theme questions.', needs_setup: false, change_ask: 'CHANGE IN CHAT' } }

it('uses the same admitted agent-rule payloads in the header and right panel', async () => {
 const host = document.createElement('div'); document.body.append(host); const root = createRoot(host)
 const openSharing = () => [...host.querySelectorAll<HTMLButtonElement>('button[aria-expanded]')].find(button => button.textContent?.startsWith('Sharing'))!
 try {
  for (const compact of [true, false]) {
   await act(async () => root.render(<ShareAgentCard key={String(compact)} agent={agent} target={{project:'crew'}} projectId="crew" compact={compact} />))
   // #3084: on the Team page the agent is one line; its settings open from the row.
   if(!compact) await act(async()=>host.querySelector<HTMLButtonElement>('#team-agent-card-agent-1 > div > button[aria-expanded]')!.click())
   expect(host.querySelector('[role="note"]')?.textContent).toBe('SERVER CURRENT CHOICES')
   if (compact) {
    expect(host.querySelector('[role="note"]')?.closest('[hidden]')).toBeNull()
    expect(host.querySelector('[role="radiogroup"][aria-label="Share with the team"]')?.closest('[hidden]')).not.toBeNull()
    await act(async()=>openSharing().click())
    expect(host.querySelector('[role="radiogroup"][aria-label="Share with the team"]')?.closest('[hidden]')).toBeNull()
   }
   expect(host.textContent).toContain('Example app (1 connection)')
   // #2792: each setting owns its label, control and optional example; no grid holes.
   for(const [section,label] of [['Asking audience','Who can ask']]) {
    const setting=host.querySelector(`section[aria-label="${section}"]`)!
    expect(setting).toBeTruthy()
    expect(setting.querySelector('[role="radiogroup"]')).toBeNull()
    await act(async()=>setting.querySelector<HTMLButtonElement>('button[aria-expanded]')!.click())
    expect(setting.querySelector(`[role="radiogroup"][aria-label="${label}"]`)).toBeTruthy()
   }
   expect(host.querySelector('section[aria-label="Limits when teammates ask"]')?.textContent).toContain('Answer theme questions.')
   await act(async()=>[...host.querySelectorAll('button')].find(button=>button.textContent==='✦ Ask AI to explain')!.click())
   expect(fillOwnTabDraft).toHaveBeenLastCalledWith('exact-own-agent','Explain these saved choices, and offer changes.')
   await act(async () => host.querySelector<HTMLButtonElement>('[role="radiogroup"][aria-label="Who can ask"] [role="radio"]:last-child')!.click())
   expect(teamRequest).toHaveBeenLastCalledWith({project:'crew',connection:undefined},'/agent-rule','POST',{agent_key:'agent-1',audience:'chosen',chosen_people:[]})
   // Two switches (owner, 1 Dec): Keep my chat private sends only that; the server maps it.
   await act(async () => host.querySelector<HTMLInputElement>('input[type="checkbox"]')!.click())
   expect(teamRequest).toHaveBeenLastCalledWith({project:'crew',connection:undefined},'/agent-rule','POST',{agent_key:'agent-1',keep_chat_private:false})
   await act(async () => host.querySelector<HTMLButtonElement>('[role="radiogroup"][aria-label="Share with the team"] [role="radio"]:last-child')!.click())
   expect(teamRequest).toHaveBeenLastCalledWith({project:'crew',connection:undefined},'/agent-rule','POST',{agent_key:'agent-1',share:'chat_together'})
   // #4715: purpose and limits are changed in the agent's own chat, never typed on the card.
   expect(host.querySelector('textarea')).toBeNull()
   await act(async () => [...host.querySelectorAll('button')].find(button => button.textContent === 'Change in chat')!.click())
   expect(sendAgentSetup).toHaveBeenLastCalledWith('exact-own-agent', 'CHANGE IN CHAT')
  }
  // #4715: with no purpose or limits, choosing a share sends nothing to the server; Set up in chat sends the server's
  // request for that choice to the agent's own chat.
  const bare = {...agent,ask:{...agent.ask,on:false,share:'only_me',purpose:'',limits:'',needs_setup:true,share_options:agent.ask.share_options.map((option:any)=>option.value==='only_me'?option:{...option,setup_ask:'SET UP AS '+option.value})}}
  await act(async () => root.render(<ShareAgentCard key="needs-setup" agent={bare} target={{project:'crew'}} projectId="crew" compact bare />))
  vi.mocked(teamRequest).mockClear()
  await act(async () => host.querySelector<HTMLButtonElement>('[role="radiogroup"][aria-label="Share with the team"] [role="radio"]:nth-child(3)')!.click())
  expect(teamRequest).not.toHaveBeenCalled()
  expect(host.textContent).toContain("First, tell teammates what it's for")
  await act(async () => [...host.querySelectorAll('button')].find(button => button.textContent === 'Set up in chat' && button.closest('[aria-label="Set up before sharing"]'))!.click())
  expect(sendAgentSetup).toHaveBeenLastCalledWith('exact-own-agent', 'SET UP AS team')
  expect(host.textContent).not.toContain("First, tell teammates what it's for")
  await act(async () => root.render(<ShareAgentCard agent={{...agent,ask:{...agent.ask,can_change:false,fixed:'Keep one shared'}}} target={{project:'crew'}} projectId="crew" compact />))
  for(const button of host.querySelectorAll<HTMLButtonElement>('[role="radiogroup"][aria-label="Share with the team"] [role="radio"]')) expect(button.disabled).toBe(true)
  expect(host.querySelector('[role="note"]')?.textContent).toBe('SERVER CURRENT CHOICES')
  await act(async () => root.render(<ShareAgentCard key="off" agent={{...agent,ask:{...agent.ask,on:false}}} target={{project:'crew'}} projectId="crew" compact />))
  await act(async () => openSharing().click())
  await act(async () => host.querySelector<HTMLButtonElement>('section[aria-label="Asking audience"] button[aria-expanded]')!.click())
  for(const button of host.querySelectorAll<HTMLButtonElement>('section[aria-label="Asking audience"] [role="radio"]')) expect(button.disabled).toBe(true)
  // Only me still lets the person pick Team or Chat together.
  expect(host.querySelector<HTMLButtonElement>('[role="radiogroup"][aria-label="Share with the team"] [role="radio"]:last-child')!.disabled).toBe(false)

  // Mac agents keep their connections locally: hide the misleading empty Uses row.
  await act(async () => root.render(<ShareAgentCard key="mac-empty" agent={{...agent,row:{...fixture.row,place:'mac',uses:[],uses_note:''},ask:{...agent.ask,uses_line:'No connections selected'}}} target={{project:'crew'}} projectId="crew" compact bare />))
  expect(host.textContent).not.toContain('No connections selected')
  expect(host.textContent).not.toContain('See all')
 } finally { await act(async () => root.unmount());host.remove() }
})

it('shows compact metadata and opens automation details without sending a turn', async () => {
 const host=document.createElement('div');document.body.append(host);const root=createRoot(host)
 const add=vi.fn()
 try {
  await act(async () => root.render(<AgentHoverCard clickToOpen info={{name:'Reviewer',purpose:'Checks the UI.',examples:['Review a layout','Check keyboard access','Find a regression'],onAddAutomation:add,setup:{reach:'',starts_on_own:true,when_offline:{line:"When your Mac is off, teammates' agents read this chat's copy (synced 2 min ago)."},next_automation:'Morning check in 1 h',automations:[{name:'Morning check',kind:'Schedule',line:'next in 1 h',on:true}]}}}><button>Agent details</button></AgentHoverCard>))
  await act(async () => host.querySelector('button')!.click())
  const dialog=document.querySelector('[role="dialog"]')!
  expect(dialog.textContent).not.toMatch(/Coding agent|Not available yet/)
  // Purpose and its examples are set in the Team sharing menu, not in an own agent's Setup (owner, 28 Nov).
  expect(dialog.textContent).not.toContain('Ask me to:')
  expect(dialog.textContent).toContain("When your Mac is off, teammates' agents read this chat's copy")
  expect(dialog.textContent).not.toMatch(/Publish|Run online/)
  const controls = [...dialog.querySelectorAll('button[aria-controls]')]
  const setup = controls.find(button => button.textContent?.startsWith('Setup'))!
  const automation = controls.find(button => button.textContent?.startsWith('Automations'))!
  expect(setup.getAttribute('aria-expanded')).toBe('false')
  expect(automation.getAttribute('aria-expanded')).toBe('false')
  expect(dialog.querySelectorAll('[hidden]')).toHaveLength(2)
  await act(async () => (automation as HTMLButtonElement).click())
  // Grouped by kind (owner, 28 Nov): the schedule sits under Schedules.
  expect(dialog.querySelector('section[aria-label="Schedules"]')?.textContent).toContain('Morning check')
  expect(add).not.toHaveBeenCalled()
 } finally { await act(async () => root.unmount());host.remove() }
})

// #2792: teammate discovery stays above the potentially long own sharing-card list.
it('lists teammates before own agents in the actual sharing page',async()=>{
 const host=document.createElement('div'),root=createRoot(host)
 vi.mocked(crewSharePage).mockResolvedValue({options:[{key:'team',title:'Team',on:true}],actions_group:{hidden:true,rows:[]},agents:[agent],shared_with_you:[{name:'Colleague',items:[{name:'Shared helper',key:'peer',owner_id:'colleague',line:'Shared',purpose:'Reviews pull requests',can:'Answers'}]}],who_can_use:'Team members'} as any)
 try {
  await act(async()=>{root.render(<ShareCrew projectId="crew"/>);await Promise.resolve();await Promise.resolve()})
  expect(host.textContent).toContain("Teammates' agents")
  expect(host.textContent!.indexOf("Teammates' agents")).toBeLessThan(host.textContent!.indexOf('Your agents'))
  // #4730: each teammate's agent shows its purpose, and its row opens that agent's chat.
  expect(host.textContent).toContain('Reviews pull requests')
  await act(async()=>host.querySelector<HTMLButtonElement>('button[title="Open Colleague\'s Shared helper"]')!.click())
  expect(openTeammateAgent).toHaveBeenCalledWith('crew','peer','colleague')
 } finally {await act(async()=>root.unmount())}
})

// #2925: opening the copy entry never sends; explicit confirmation uses the existing local copy path.
it('opens an owned agent copy confirmation and sends only to the selected teammate',async()=>{
 const host=document.createElement('div');document.body.append(host);const root=createRoot(host)
 const state:any={target:{project:'server-crew',localProject:'local-crew'},view:{people:[{user_id:'self',name:'Owner',you:true},{user_id:'peer',name:'Teammate'},{user_id:'pending',name:'Invited',note:'invited'}]}}
 function Harness(){
  const [copy,setCopy]=useState(false)
  return <><AgentHoverCard clickToOpen info={{name:'Helper',purpose:'Checks the project.'}} actions={{forkTo:()=>setCopy(true)}}><button>Agent details</button></AgentHoverCard>
   {copy&&<ForkToTeammate state={state} agentId="own-agent" name="Helper" close={()=>setCopy(false)}/>}</>
 }
 try {
  await act(async()=>root.render(<Harness/>))
  await act(async()=>host.querySelector('button')!.click())
  const popover=document.querySelector('[role="dialog"]')!
  await act(async()=>[...popover.querySelectorAll('button')].find(button=>button.textContent==='Send a copy to a teammate…')!.click())
  const dialog=document.querySelector('[role="dialog"]')!
  expect(dialog.textContent).toContain('Send a copy of Helper')
  expect(teamRequest).not.toHaveBeenCalled()
  const select=dialog.querySelector('select')!
  expect([...select.options].map(option=>option.value)).toEqual(['','peer'])
  expect([...dialog.querySelectorAll('button')].find(button=>button.textContent==='Send copy')!.disabled).toBe(true)
  await act(async()=>{select.value='peer';select.dispatchEvent(new Event('change',{bubbles:true}))})
  await act(async()=>[...dialog.querySelectorAll('button')].find(button=>button.textContent==='Send copy')!.click())
  expect(teamRequest).toHaveBeenCalledOnce()
  expect(teamRequest).toHaveBeenCalledWith({project:'local-crew'},'/agent-fork-local','POST',{operation:'send',agent_id:'own-agent',recipient_id:'peer'})
  expect(dialog.textContent).toContain('Your agent keeps running unchanged.')
  await act(async()=>[...dialog.querySelectorAll('button')].find(button=>button.textContent==='Done')!.click())
  expect(document.querySelector('[role="dialog"]')).toBeNull()
 } finally {await act(async()=>root.unmount());host.remove()}
})
