// @vitest-environment happy-dom
import { afterEach, expect, it, vi } from 'vitest'
import { teamAgentMail } from './TeamAgentAsk'

afterEach(()=>vi.unstubAllGlobals())

// The Mac's own 502 carries a plain string; the Ask box used to hide it behind "Could not reach this agent."
it('shows why the server could not be reached', async()=>{
  vi.stubGlobal('fetch',vi.fn(async()=>new Response('{"error":"Cannot reach this server. Your other connections are still available."}',{status:502})))
  await expect(teamAgentMail({connection:'c1'} as Parameters<typeof teamAgentMail>[0],{action:'ask'})).rejects.toThrow('Cannot reach this server.')
})
