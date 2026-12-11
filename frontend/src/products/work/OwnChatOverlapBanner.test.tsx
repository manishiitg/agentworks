// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import { OwnChatOverlapBanner } from './OwnChatOverlapBanner'

const overlap = (peer_id: string, file: string) => ({ kind: 'file', repo: 'example/app', peer_id, peer_name: peer_id, peer_owner: 'Maya', peer_owner_id: 'maya', files: [file] })
let overlaps = [overlap('a1', 'auth.go')]
vi.mock('./teamApi', async original => ({ ...(await original<typeof import('./teamApi')>()), useTeamTab: () => ({ view: { agents: [] } }), teamAgentForTab: () => ({ overlaps }) }))

;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
let root: Root, box: HTMLElement
const open = () => {
  box = document.body.appendChild(document.createElement('div'))
  root = createRoot(box)
  act(() => root.render(<OwnChatOverlapBanner projectId="p1" chatKey="c1" />))
}
const leave = () => { act(() => root.unmount()); box.remove() }
afterEach(() => { leave(); localStorage.clear() })

// #7081: the closed notice came back on every chat switch and whenever the files changed.
it('stays closed for that agent in that chat, and shows a different agent', () => {
  open()
  act(() => box.querySelector<HTMLButtonElement>('[aria-label="Dismiss overlap notice"]')!.click())
  expect(box.textContent).toBe('')
  leave()

  overlaps = [overlap('a1', 'login.go')]
  open()
  expect(box.textContent).toBe('')
  leave()

  overlaps = [overlap('a1', 'login.go'), overlap('a2', 'auth.go')]
  open()
  expect(box.textContent).toContain('a2')
})
