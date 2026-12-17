// @vitest-environment happy-dom
import { expect, it } from 'vitest'
import { registerLocalSession, registerRemoteProject, registerRemoteSession, remoteRequestConnection, remoteSessionConnection, setPlaceProjects, setRemoteActivePaneProject, setRemoteOpenProjectLookup, setRemoteSessionProjectLookup, setSavedConnections, setServerProjectList } from './remoteSessions'

// A server project opened in place (#3383) sends only its own requests to its server; everything that does not name
// it, its chats or (while it is open) its folders stays on this Mac. A Mac copy can share the folder name.
it('routes only requests that name a server project, its chats or its open folders', () => {
  let open: string | null = 'remote-crew'
  setRemoteOpenProjectLookup(() => open)
  setRemoteSessionProjectLookup(session => session === 'remote-chat' ? 'remote-crew' : session === 'mac-chat' ? 'mac-crew' : undefined)
  registerRemoteProject('remote-crew', 'srv', 'Crew/shared-name', 'Files/shared-name')
  registerRemoteSession('teammate-chat', 'srv')
  const route = (request: Parameters<typeof remoteRequestConnection>[0]) => remoteRequestConnection(request)
  expect(route({ url: '/api/sessions/teammate-chat/events' })).toBe('srv')
  expect(route({ url: '/api/chat-history/sessions/teammate-chat' })).toBe('srv')
  expect(route({ url: '/api/query', headers: { 'X-Session-ID': 'teammate-chat' } })).toBe('srv')
  expect(route({ url: '/api/stop', data: JSON.stringify({ session_id: 'teammate-chat' }) })).toBe('srv')
  // Stop, Stop-and-close and Clear on a server chat opened in place went to this computer's backend and got 404.
  for (const url of ['/api/session/cancel-turn', '/api/session/cancel-turn?force=true', '/api/session/stop', '/api/session/clear']) {
    expect(route({ url, headers: { 'X-Session-ID': 'teammate-chat' } })).toBe('srv')
  }
  expect(remoteSessionConnection('teammate-chat')).toBe('srv')
  // Message cards in a server chat showed "Person · Agent": this Mac, which doesn't hold that message, was asked for the name.
  expect(route({ url: '/api/agent-message-identity', params: { inbox_id: 'inbox-1' }, headers: { 'X-Session-ID': 'teammate-chat' } })).toBe('srv')
  // #4121: typing into your own online agent's tab sends the agent-profile query to its server.
  expect(route({ url: '/api/agent-profiles/work/query', headers: { 'X-Session-ID': 'teammate-chat' } })).toBe('srv')

  expect(route({ url: '/api/agent-profiles/work/side-chats', params: { project_id: 'remote-crew' } })).toBe('srv')
  expect(route({ url: '/api/agent-profiles/work/projects/remote-crew/shell/stream' })).toBe('srv')
  expect(route({ url: '/api/crew-teams/remote-crew/tab' })).toBe('srv')
  expect(route({ url: '/api/crews/remote-crew/panel' })).toBe('srv')
  expect(route({ url: '/api/crew-executables', params: { crew_id: 'remote-crew' } })).toBe('srv')
  expect(route({ url: '/api/chat-history/sessions/remote-chat' })).toBe('srv')
  expect(route({ url: '/api/query', headers: { 'X-Session-ID': 'remote-chat' } })).toBe('srv')
  expect(route({ url: '/api/agent-profiles/work/conversation', data: JSON.stringify({ conversation_key: 'remote-crew:chat:helper' }) })).toBe('srv')
  expect(route({ url: `/api/documents/${encodeURIComponent('Crew/shared-name/product.json')}` })).toBe('srv')
  expect(route({ url: '/api/sessions/teammate-chat/events' })).toBe('srv')
  // An upload to one of its folders names the folder in form data.
  const upload = new FormData(); upload.append('folder_path', 'Files/shared-name/inbox')
  expect(route({ url: '/api/upload', data: upload })).toBe('srv')
  expect(remoteSessionConnection('remote-chat')).toBe('srv')
  // Its Access page (co-owners, Users, Teams) names it by folder: it loaded from this Mac and failed.
  expect(route({ url: '/api/dashboards', data: JSON.stringify({ workspace: 'Crew/shared-name', action: 'share_status' }) })).toBe('srv')

  // This Mac's own work and app-wide reads stay here.
  expect(route({ url: '/api/agent-profiles/work/side-chats', params: { project_id: 'mac-crew' } })).toBeUndefined()
  expect(route({ url: '/api/sessions/mac-chat/events' })).toBeUndefined()
  // A Mac chat's background updates while a server chat is open went to that server and got 404.
  expect(route({ url: '/api/sessions/mac-chat/events', headers: { 'X-Session-ID': 'remote-chat' } })).toBeUndefined()
  // A server chat being open must not pull this Mac's own project with it (its X-Session-ID rides every request).
  expect(route({ url: '/api/agent-profiles/work/side-chats', params: { project_id: 'mac-crew' }, headers: { 'X-Session-ID': 'remote-chat' } })).toBeUndefined()
  // A list request never follows the open chat (this Mac's project list was read from the server).
  expect(route({ url: '/api/workspaces', headers: { 'X-Session-ID': 'remote-chat' } })).toBeUndefined()
  // ...while a request for that chat's own project still follows it.
  expect(route({ url: '/api/agent-profiles/work/side-chats', params: { project_id: 'remote-crew' }, headers: { 'X-Session-ID': 'remote-chat' } })).toBe('srv')
  expect(route({ url: '/api/header-summary' })).toBeUndefined()
  expect(route({ url: '/api/documents', params: { folder: 'Crew/other' } })).toBeUndefined()
  // Once a Mac project is open, the same-named Mac folder is read here again.
  open = 'mac-crew'
  expect(route({ url: `/api/documents/${encodeURIComponent('Crew/shared-name/product.json')}` })).toBeUndefined()
  // #6730: when an online chat tab is selected inside a Mac project, the right pane shows its remote project
  // and folder reads for that remote project route to its server until switching back to a Mac chat.
  setRemoteActivePaneProject('remote-crew')
  expect(route({ url: `/api/documents/${encodeURIComponent('Crew/shared-name/product.json')}` })).toBe('srv')
  setRemoteActivePaneProject(undefined)
  expect(route({ url: `/api/documents/${encodeURIComponent('Crew/shared-name/product.json')}` })).toBeUndefined()
})


// One rule (owner, 24 Nov): a project goes to the server whose own list has it; this window's own list always wins.
it('routes a project by the lists that contain it, the window list first', async () => {
  const { setServerProjectList, setWindowProjectList, remoteRequestConnection: route } = await import('./remoteSessions')
  setServerProjectList('example-server', ['server-crew', 'paired-crew'])
  setWindowProjectList(['mac-crew', 'paired-crew'])
  const request = (project_id: string) => route({ url: '/api/agent-profiles/work/side-chats', params: { project_id } })
  expect(request('server-crew')).toBe('example-server')
  expect(request('paired-crew')).toBeUndefined()
  expect(request('mac-crew')).toBeUndefined()
  // A teammate's server agent open in a Mac project: the project's own requests (its left-menu groups) stay here.
  const { registerRemoteSession, setRemoteSessionProjectLookup } = await import('./remoteSessions')
  registerRemoteSession('teammate-chat', 'example-server')
  setRemoteSessionProjectLookup(session => session === 'teammate-chat' ? 'mac-crew' : undefined)
  expect(route({ url: '/api/agent-profiles/work/side-chats/groups', data: { project_id: 'mac-crew' }, headers: { 'X-Session-ID': 'teammate-chat' } })).toBeUndefined()
  // A server's next list replaces what it said before.
  setServerProjectList('example-server', ['paired-crew'])
  expect(request('server-crew')).toBeUndefined()
})

// #6952: an online project is open, and one of its agents runs on this Mac. That chat's requests stay here even while one
// of the project's online chats is the open one, and the online chats' requests still go to the server.
it('keeps the chat of an online project that runs on this Mac on this Mac', () => {
  setRemoteOpenProjectLookup(() => 'host-crew')
  setRemoteSessionProjectLookup(session => session === 'host-chat' ? 'host-crew' : session === 'place-chat' ? 'place-crew' : undefined)
  registerRemoteProject('host-crew', 'srv')
  setPlaceProjects(['place-crew'])
  const conversation = { url: '/api/agent-profiles/work/conversation', headers: { 'X-Session-ID': 'host-chat' } }
  expect(remoteRequestConnection({ ...conversation, data: { conversation_key: 'place-crew:chat:a' } })).toBeUndefined()
  expect(remoteRequestConnection({ url: '/api/query', headers: { 'X-Session-ID': 'place-chat' }, params: { workspace_id: 'work:host-crew' } })).toBeUndefined()
  expect(remoteRequestConnection({ url: '/api/stop', headers: { 'X-Session-ID': 'host-chat' }, data: { session_id: 'place-chat' } })).toBeUndefined()
  expect(remoteRequestConnection({ ...conversation, data: { conversation_key: 'host-crew:chat:b' } })).toBe('srv')
  expect(remoteRequestConnection({ url: '/api/query', headers: { 'X-Session-ID': 'host-chat' } })).toBe('srv')
  setPlaceProjects([])
})

// #7033: signed out of a server and in again, its project's chats were still read through the removed sign-in.
it('sends nothing through a sign-in that was removed', () => {
  setRemoteSessionProjectLookup(session => session === 'crew-chat' ? 'again-crew' : undefined)
  registerRemoteProject('again-crew', 'old-sign-in')
  registerRemoteSession('crew-chat', 'old-sign-in')
  setServerProjectList('old-sign-in', ['again-crew'])
  expect(remoteSessionConnection('crew-chat')).toBe('old-sign-in')
  setSavedConnections(['local', 'new-sign-in'])
  expect(remoteSessionConnection('crew-chat')).toBeUndefined()
  setServerProjectList('new-sign-in', ['again-crew'])
  // A list read through the old sign-in comes back late.
  registerRemoteProject('again-crew', 'old-sign-in')
  registerRemoteSession('crew-chat', 'old-sign-in')
  expect(remoteSessionConnection('crew-chat')).toBe('new-sign-in')
  setSavedConnections()
})

// #8767 Decision 4A: a Mac-held claude.ai Remote Control tab living inside an SSH machine project keeps its chat
// queries and polling on this Mac while the project's files and git view still route to the SSH machine.
it('keeps Mac-held RC sessions inside an SSH machine project on this Mac while files route to the SSH machine', () => {
  setRemoteOpenProjectLookup(() => 'ssh-api-proj')
  setRemoteSessionProjectLookup(session => session === 'aw-rc-ssh-1' ? 'ssh-api-proj' : undefined)
  registerRemoteProject('ssh-api-proj', 'ssh-gpu', 'Crew/api-service', 'Files/api-service')
  registerLocalSession('aw-rc-ssh-1', 'ssh-api-proj:side:rc-abc')
  expect(remoteSessionConnection('aw-rc-ssh-1')).toBeUndefined()
  expect(remoteRequestConnection({ url: '/api/sessions/aw-rc-ssh-1/events' })).toBeUndefined()
  expect(remoteRequestConnection({ url: '/api/agent-profiles/work/query', headers: { 'X-Session-ID': 'aw-rc-ssh-1' }, data: { conversation_key: 'ssh-api-proj:side:rc-abc' } })).toBeUndefined()
  expect(remoteRequestConnection({ url: '/api/session/cancel-turn', headers: { 'X-Session-ID': 'aw-rc-ssh-1' } })).toBeUndefined()
  // Project files and side-chat list still route to the SSH machine.
  expect(remoteRequestConnection({ url: `/api/documents/${encodeURIComponent('Crew/api-service/README.md')}` })).toBe('ssh-gpu')
  expect(remoteRequestConnection({ url: '/api/agent-profiles/work/side-chats', params: { project_id: 'ssh-api-proj' } })).toBe('ssh-gpu')
})
