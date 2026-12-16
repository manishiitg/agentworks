import { useDesktopSignIn } from '../../hooks/useDesktopSignIn'
import type { DesktopConnection } from '../../services/desktopConnections'
import type { SidebarInventory } from './useSidebarInventory'

// Inventory is the server's sign-in verdict. A network error, provider
// problem, or SSH tunnel outage is not a reason to ask for a browser login.
export function ServerSignInNotice({ model }: { model: Pick<SidebarInventory, 'desktop' | 'connections' | 'inventory'> }) {
  if (!model.desktop) return null
  return <>{model.connections.map(connection =>
    connection.id !== 'local' && connection.kind !== 'ssh' && connection.server && model.inventory[connection.id]?.status === 'sign_in'
      ? <SignInRow key={connection.id} connection={connection} />
      : null
  )}</>
}

function SignInRow({ connection }: { connection: DesktopConnection }) {
  const { busy, pending, error, connect } = useDesktopSignIn()
  const account = connection.user?.email || connection.user?.username
  return <div className="my-2 rounded-lg border border-border bg-card px-3 py-2 text-xs text-foreground">
    <div role="status">
      <div className="break-words font-medium">Signed out of {connection.name}</div>
      {account && <div className="mt-0.5 break-all text-muted-foreground">{account}</div>}
      {pending && <p className="mt-1">Finish signing in in your browser. Your projects will refresh here.</p>}
    </div>
    {error && <p role="alert" className="mt-1 text-destructive">{error}</p>}
    <button type="button" disabled={busy || !!pending} onClick={() => void connect(connection.server, connection.id)}
      className="mt-2 rounded-md bg-primary px-2.5 py-1.5 font-medium text-primary-foreground focus-visible:outline-ring disabled:opacity-70">
      {pending ? 'Waiting for sign-in…' : busy ? 'Opening…' : 'Sign in again'}
    </button>
  </div>
}
