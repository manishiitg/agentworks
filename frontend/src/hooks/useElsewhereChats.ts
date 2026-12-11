import { useEffect } from 'react'
import { connectedActivity, hasDesktopConnections, useConnectedWorkStore } from '../stores/useConnectedWorkStore'
import { getRawActiveWorkspaceId } from '../stores/useWorkspaceConnectionStore'
import { useChatStore } from '../stores/useChatStore'

/** The Mac app's chats that run on a machine or online get their left-menu marks (working, needs you, unread, Pick)
 * from that place's own activity: this Mac's session list doesn't have them (#7026). */
export function useElsewhereChats() {
  useEffect(() => {
    if (!hasDesktopConnections()) return
    let previous: ReturnType<typeof connectedActivity> = {}
    const follow = () => {
      const activity = connectedActivity(useConnectedWorkStore.getState())
      if (activity === previous) return
      const places = Object.entries(activity).filter(([id, place]) => id !== getRawActiveWorkspaceId() && place.status === 'connected')
      const changed = places.filter(([id, place]) => previous[id] !== place).map(([id]) => id)
      previous = activity
      useChatStore.getState().setElsewhereSessions(Object.fromEntries(places.map(([id, place]) => [id, place.sessions])), changed)
    }
    follow()
    return useConnectedWorkStore.subscribe(follow)
  }, [])
}
