import { memo, useEffect, useRef } from 'react'
import { useChatStore } from '../../stores/useChatStore'
import { parseProductInteraction } from '../../../shared/session/interactions'

/**
 * Leaf watcher for rare product config-refresh events (#7574).
 * Kept out of WorkSurfaceContent and returning a primitive string from the
 * selector so ordinary SSE events never re-render the workspace shell, header,
 * left menu, or right panel.
 */
export const WorkProjectConfigEventWatcher = memo(function WorkProjectConfigEventWatcher({
  tabId,
  profileId,
  refreshInteractionKinds,
  onRefresh,
}: {
  tabId: string | null
  profileId: string
  refreshInteractionKinds: Set<string>
  onRefresh: () => void | Promise<unknown>
}) {
  const token = useChatStore(state => {
    const sessionId = tabId ? state.chatTabs[tabId]?.sessionId : undefined
    const events = sessionId ? state.tabEvents[sessionId] : undefined
    if (!events || events.length === 0) return ''
    let out = ''
    for (const event of events) {
      const interaction = parseProductInteraction(event)
      if (
        (interaction?.product === profileId && refreshInteractionKinds.has(interaction.kind)) ||
        // Backward compatibility for events persisted before typed product interactions.
        event.type === 'work_workflow_references_updated'
      ) {
        const id = event.id || event.timestamp || ''
        out = out ? `${out}|${id}` : id
      }
    }
    return out
  })
  const handled = useRef('')
  useEffect(() => {
    if (!token || token === handled.current) return
    handled.current = token
    void onRefresh()
  }, [token, onRefresh])
  return null
})
