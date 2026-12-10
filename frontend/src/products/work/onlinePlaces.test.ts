// @vitest-environment happy-dom
import { expect, it } from 'vitest'
import { placeChats } from './onlinePlaces'

// A folder that already was a project of the person's keeps its other chats to itself (#6952).
it('lists only the chats started from the online project, and their forks, for a project the person already had', () => {
  const rows = [
    { conversation_key: 'l:chat:own' },
    { conversation_key: 'l:chat:fork-of-fork', forked_from: 'l:chat:fork' },
    { conversation_key: 'l:chat:fork', forked_from: 'l:chat:started' },
    { conversation_key: 'l:chat:started' },
  ]
  expect(placeChats({ chats: ['l:chat:started'] }, rows).map(row => row.conversation_key)).toEqual(['l:chat:fork-of-fork', 'l:chat:fork', 'l:chat:started'])
  expect(placeChats({ whole: true }, rows)).toEqual(rows)
})
