// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { MachineServerPicker } from './MachineServerPicker'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
const request = vi.hoisted(() => vi.fn())
vi.mock('../../services/desktopConnections', async importOriginal => ({
  ...(await importOriginal<typeof import('../../services/desktopConnections')>()),
  desktopMachineRequest: request,
}))

// #6753 (9 Dec): a machine added from a project on a company server asked which server to use.
it.each([
  ['signs in to the project server', [], 'Sign in'],
  ['asks nothing when already signed in to it', [{ server: 'https://team.example.com/' }], undefined],
  ['offers nothing on another company’s machine', [{ server: 'https://other.example.com' }], undefined],
])('%s', async (_name, connections, button) => {
  useConnectedWorkStore.setState({ connections: [
    { id: 'a', name: 'Other', server: 'https://other.example.com' },
    { id: 'b', name: 'Team', server: 'https://team.example.com' },
  ] })
  request.mockResolvedValue({ connections })
  const host = document.createElement('div')
  const root = createRoot(host)
  await act(async () => { root.render(<MachineServerPicker sshConnectionId="box" machineName="devbox" projectServer="https://team.example.com" />) })
  expect(host.querySelector('select')).toBeNull()
  expect(host.querySelector('button')?.textContent).toBe(button)
  await act(async () => { root.unmount() })
})
