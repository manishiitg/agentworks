// @vitest-environment happy-dom
import {act} from 'react'
import {createRoot} from 'react-dom/client'
import {afterEach,expect,it,vi} from 'vitest'
import {TeamHowWeShip} from './TeamHowWeShip'
import {teamRequest, type TeamTabView} from './teamApi'
import {sendToOpenChat} from '../../utils/agentPurposeDraft'
const f=vi.hoisted(()=>({files:{} as Record<string,string>}))
vi.mock('./teamApi',()=>({teamRequest:vi.fn(async(_t:unknown,path:string)=>{
 if(path==='/files')return {files:Object.keys(f.files).map(name=>({path:name}))}
 const name=decodeURIComponent(path.split('path=')[1]||'')
 if(name in f.files)return f.files[name]
 throw new Error('missing')
})}))
vi.mock('../../utils/agentPurposeDraft',()=>({sendToOpenChat:vi.fn(()=>true),fillLastAgentDraft:vi.fn(()=>true)}))
vi.mock('../../components/ui/MarkdownRenderer',()=>({MarkdownRenderer:({content}:{content:string})=><div>{content}</div>}))
Object.assign(globalThis,{IS_REACT_ACT_ENVIRONMENT:true})
const host=document.createElement('div');document.body.append(host);const root=createRoot(host)
afterEach(async()=>{await act(async()=>root.render(null));f.files={};vi.clearAllMocks()})
const view={team:{on:true},agents:[],reachable:[{name:'Release agent',place:'server',online:true}]} as unknown as TeamTabView

// #6077: the tab shows the Team's own page from its shared folder; without one it asks the person's own agent to write
// it there, so the page is the one place both the screen and agents read.
it('shows the shared How we ship page, or asks my agent to write it into the shared folder',async()=>{
 f.files={'TEAM_INSTRUCTIONS.md':'# Rules'}
 await act(async()=>{root.render(<TeamHowWeShip target={{project:'crew'}} projectId="crew" folder="shared" view={view} refreshKey={0}/>)})
 expect(host.textContent).toContain('Nothing is written down yet')
 const write=[...host.querySelectorAll('button')].filter(b=>b.textContent==='Write with my agent')
 expect(write).toHaveLength(1)
 await act(async()=>write[0].click())
 expect(sendToOpenChat).toHaveBeenCalledWith('crew',expect.stringContaining('shared/how-we-ship.md'))
 f.files['shared/how-we-ship.md']='## Checks in place\n- Tests pass before a change goes in'
 await act(async()=>{root.render(<TeamHowWeShip key="page" target={{project:'crew'}} projectId="crew" folder="shared" view={view} refreshKey={1}/>)})
 expect(host.querySelector('[data-how-we-ship-page]')?.textContent).toContain('Tests pass before a change goes in')
 expect(host.textContent).toContain('Release agent ships it')
 expect(vi.mocked(teamRequest).mock.calls.every(call=>!call[2]||call[2]==='GET')).toBe(true)
})
