import { useMemo } from 'react'
import { connectedLocations, useConnectedWorkStore } from '../../../stores/useConnectedWorkStore'

/**
 * Returns true when the local Mac app has at least one connected non-SSH company network server.
 * Used by Organization to show Plugins, Bots, and MCP endpoint tabs on Mac.
 */
export function useHasConnectedNetwork(enabled: boolean): boolean {
  const allConnections = useConnectedWorkStore(connectedLocations)
  const inventory = useConnectedWorkStore(state => state.inventory)
  return useMemo(() => {
    if (!enabled) return false
    return allConnections.some(
      c => c.id !== 'local' && c.kind !== 'ssh' && !c.ssh && inventory[c.id]?.status === 'connected',
    )
  }, [enabled, allConnections, inventory])
}
