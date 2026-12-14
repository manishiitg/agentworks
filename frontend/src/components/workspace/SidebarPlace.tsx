import { AgentPlaceMark } from '../chat/AgentIcon'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { isLocalDeployment } from '../../products/productSurfaceConfig'

export function SidebarPlace({ connection, space }: { connection?: string; space?: string }) {
  // An omitted connection means the current window, which may itself be remote.
  const id = connection ?? getRawActiveWorkspaceId()
  const target = useConnectedWorkStore(state => state.connections.find(item => item.id === id))
  if (id === 'local' && isLocalDeployment()) return null
  if (target?.kind === 'ssh') {
    return <AgentPlaceMark place="ssh" label={target.name} accentColor={target.accent_color} />
  }
  return <AgentPlaceMark place="server" space={space} />
}
