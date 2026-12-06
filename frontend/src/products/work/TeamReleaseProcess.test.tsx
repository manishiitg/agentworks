// @vitest-environment happy-dom
import {act} from 'react'
import {createRoot} from 'react-dom/client'
import {afterEach,expect,it,vi} from 'vitest'
import {TeamReleaseProcess} from './TeamReleaseProcess'
import {teamRequest, type TeamTabView} from './teamApi'
import {sendToOpenChat} from '../../utils/agentPurposeDraft'
const f=vi.hoisted(()=>({files:{} as Record<string,{text:string;author?:string}>}))
vi.mock('./teamApi',()=>({teamRequest:vi.fn(async(_t:unknown,path:string)=>{
 if(path==='/files')return {files:Object.entries(f.files).map(([name,file])=>({path:name,author:file.author,modified_at:'2026-12-06T10:00:00Z'}))}
 const name=decodeURIComponent(path.split('path=')[1]||'')
 if(name in f.files)return f.files[name].text
 throw new Error('missing')
})}))
vi.mock('../../utils/agentPurposeDraft',()=>({sendToOpenChat:vi.fn(()=>true),fillLastAgentDraft:vi.fn(()=>true)}))
Object.assign(globalThis,{IS_REACT_ACT_ENVIRONMENT:true})
const host=document.createElement('div');document.body.append(host);const root=createRoot(host)
afterEach(async()=>{await act(async()=>root.render(null));f.files={};vi.clearAllMocks()})
const view={team:{on:true,name:'Example team'},agents:[],reachable:[]} as unknown as TeamTabView
const render=async(key:string)=>{await act(async()=>{root.render(<TeamReleaseProcess key={key} target={{project:'crew'}} projectId="crew" folder="shared" view={view} refreshKey={0}/>)});await act(async()=>{})}

// #6084: the tab shows the Team's own release process from its shared folder, with who changed it from the folder's own
// record and each server's status from the deploy agent's file; without a page it asks the person's own agent to write
// it there. It only reads Team files.
it('shows the shared release process with server status, or asks my agent to write it into the shared folder',async()=>{
 f.files={'TEAM_INSTRUCTIONS.md':{text:'# Rules'}}
 await render('empty')
 expect(host.textContent).toContain('Not set up')
 const publish=[...host.querySelectorAll('button')].find(b=>b.textContent==='Write with my agent')!
 await act(async()=>publish.click())
 expect(sendToOpenChat).toHaveBeenCalledWith('crew',expect.stringContaining('shared/release-process.json'))
 f.files['shared/release-process.json']={author:'Owner',text:JSON.stringify({version:3,stages:[{name:'Request',mode:'you'},{name:'Client servers',mode:'approval'}],checks:[{text:'Tests pass',enforced_by:'Build host'},{text:'Full check for security changes',required:false,when:'These changes'}],servers:[{id:'test',name:'Test server',deploy:'auto'},{id:'client',name:'Client server',deploy:'approval'}]})}
 f.files['shared/releases/test.json']={text:JSON.stringify({server:'test',release:'abc1234',healthy:true,by:'Deploy agent'})}
 await render('page')
 expect(host.textContent).toContain('updated')
 expect(host.textContent).toContain('by Owner')
 expect(host.querySelector('[aria-label="Pipeline"]')?.textContent).toContain('Needs approval')
 expect(host.textContent).toContain('REQUIRED')
 expect(host.querySelector('[aria-label="Test server"]')?.textContent).toContain('abc1234')
 expect(host.querySelector('[aria-label="Client server"]')?.textContent).toContain('No deploy reported yet')
 expect(vi.mocked(teamRequest).mock.calls.every(call=>!call[2]||call[2]==='GET')).toBe(true)
})
