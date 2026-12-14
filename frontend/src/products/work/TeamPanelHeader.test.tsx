// @vitest-environment happy-dom
import React,{act} from 'react'
import {createRoot} from 'react-dom/client'
import {expect,it,vi} from 'vitest'
import {TeamPanelHeader} from './TeamPanelHeader'

it('keeps a many-person Team header bounded to three avatars and counts, with full names on hover',async()=>{
 const host=document.createElement('div'),root=createRoot(host)
 Object.assign(globalThis,{IS_REACT_ACT_ENVIRONMENT:true})
 const select=vi.fn()
 const people=Array.from({length:7},(_,i)=>({user_id:`person-${i}`,name:`Teammate ${i}`,you:false,active:true,can_remove:false,presence:{online:i===0,line:i===0?'Mac online':'Mac offline',tone:(i===0?'on':'away') as 'on'|'away'}}))
 const view={team:{on:true,name:'Design workspace'},people:[{user_id:'viewer',name:'My own face',you:true,active:true,can_remove:false},{user_id:'invited',name:'Pending invitation',you:false,note:'invited' as const,active:false,can_remove:false},...people],reachable:[{activity:'running',kind:'terminal'},{activity:'waiting',kind:'terminal'}]}
 try {
  await act(async()=>root.render(<TeamPanelHeader expanded={false} view={view} onPersonSelect={select}/>))
  expect(host.textContent).toContain('Design workspace')
  expect(host.querySelector('[aria-label="Show My own face\'s agents"]')).toBeNull()
  expect(host.querySelector('[title]')?.getAttribute('title')).not.toContain('My own face')
  expect(host.textContent).toContain('+4');expect(host.textContent).not.toContain('2 working');expect(host.textContent).not.toContain('7 people')
  const stack=host.querySelector('[role="group"][aria-label="Team people"]')!
  expect(stack.children).toHaveLength(4) // Three avatars and one overflow count, never seven names.
  expect(stack.querySelectorAll('button')).toHaveLength(4)
  const avatar=stack.querySelector<HTMLButtonElement>('button')!
  expect(avatar.style.width).toBe('20px');expect(avatar.style.height).toBe('20px')
  expect(avatar.style.minWidth).toBe('20px');expect(avatar.style.padding).toBe('0px')
  expect(stack.querySelectorAll('[aria-label="Mac online"]')).toHaveLength(1)
  await act(async()=>stack.querySelector('button')!.click());expect(select).toHaveBeenLastCalledWith('person-0')
  await act(async()=>stack.querySelector<HTMLButtonElement>('[aria-label="More Team people"]')!.click())
  await act(async()=>host.querySelector<HTMLButtonElement>('[aria-label="Show Teammate 6\'s agents"]')!.click());expect(select).toHaveBeenLastCalledWith('person-6')
  expect(host.querySelector('[title]')?.getAttribute('title')).toContain('Teammate 6')
  expect(host.textContent).not.toContain('Teammate')
  // Owner, 2026-11-17: the Team name opens the Team tab; the count still folds the section.
  // Open, the panel itself lists the people, so the header shows no photos (owner, 11 Dec).
  const name=vi.fn(),toggle=vi.fn()
  await act(async()=>root.render(<TeamPanelHeader view={view} onName={name} onToggle={toggle}/>))
  await act(async()=>host.querySelector<HTMLButtonElement>('[title="Open Design workspace"]')!.click());expect(host.querySelector('[aria-label="Team people"]')).toBeNull();expect(name).toHaveBeenCalledOnce();expect(toggle).not.toHaveBeenCalled()
  await act(async()=>host.querySelector<HTMLButtonElement>('[aria-label="Collapse Team"]')!.click());expect(toggle).toHaveBeenCalledOnce()
  // #4929: online project globe icons in the header select the project's agents like a teammate avatar.
  const onlineView={...view,online_projects:[{id:'project:proj-1',project_id:'proj-1',name:'Server Ops',line:'Online 24/7 on the server'}]}
  await act(async()=>root.render(<TeamPanelHeader expanded={false} view={onlineView} selectedPerson="project:proj-1" onPersonSelect={select}/>))
  const globe=host.querySelector<HTMLButtonElement>('[aria-label="Show always-on agents in Server Ops"]')!
  expect(globe.getAttribute('aria-pressed')).toBe('true')
  await act(async()=>globe.click());expect(select).toHaveBeenLastCalledWith(undefined)
  await act(async()=>root.render(<TeamPanelHeader expanded={false} view={onlineView} onPersonSelect={select}/>))
  await act(async()=>host.querySelector<HTMLButtonElement>('[aria-label="Show always-on agents in Server Ops"]')!.click());expect(select).toHaveBeenLastCalledWith('project:proj-1')
  // Catch up has a visible label and opens the Catch up window.
  const catchUpClick=vi.fn()
  await act(async()=>root.render(<TeamPanelHeader view={view} onCatchUp={catchUpClick}/>))
  const catchUpBtn=[...host.querySelectorAll<HTMLButtonElement>('button')].find(button=>button.textContent==='Catch up')!
  await act(async()=>catchUpBtn.click());expect(catchUpClick).toHaveBeenCalledOnce()
  // #8127: where the hosting server has company Teams on it sends the project as the header: "<project> · N online".
  await act(async()=>root.render(<TeamPanelHeader view={{...view,team_panel:{online:2}}}/>))
  expect(host.textContent).toContain('Team · Design workspace')
  await act(async()=>root.render(<TeamPanelHeader view={{...view,team_panel:{online:2,header:'Example project'}}}/>))
  expect(host.textContent).toContain('Example project· 2 online');expect(host.textContent).not.toContain('Team ·')
  await act(async()=>root.render(<TeamPanelHeader fallback="Team off"/>))
  expect(host.textContent).toBe('Team off');expect(host.querySelector('[role="img"]')).toBeNull()
 } finally {await act(async()=>root.unmount())}
})
