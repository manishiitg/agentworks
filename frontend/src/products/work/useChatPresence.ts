import { useEffect, useState } from 'react'
import { crewChatPresence, teamFailure, type ChatPresencePerson, type TeamTarget } from './teamApi'

export function useChatPresence(target?: TeamTarget, agentId?: string, sessionId?: string) {
  const [people, setPeople] = useState<ChatPresencePerson[]>([])
  useEffect(() => {
    setPeople([])
    if (!target || !agentId) return
    let active = true
    let stopped = false
    let timer: number | undefined
    const stopPolling = () => {
      stopped = true
      if (timer !== undefined) {
        window.clearInterval(timer)
        timer = undefined
      }
    }
    const load = () => {
      if (!active || stopped || document.visibilityState === 'hidden') return
      void crewChatPresence(target, agentId)
        .then(res => { if (active && !stopped) setPeople(res.people || []) })
        .catch((cause) => {
          const status = teamFailure(cause).status
          if (status === 401 || status === 403 || status === 404) {
            if (active) setPeople([])
            stopPolling()
          }
          /* quiet: presence is advisory */
        })
    }
    load()
    const onPresence = (event: Event) => {
      const detail = (event as CustomEvent<{ sessionId?: string; people?: ChatPresencePerson[] }>).detail
      if (!active || stopped || !detail) return
      if (sessionId && detail.sessionId === sessionId && Array.isArray(detail.people)) {
        setPeople(detail.people)
      }
    }
    window.addEventListener('agentworks:chat-presence', onPresence)
    if (!stopped) {
      timer = window.setInterval(load, 20_000)
    }
    return () => {
      active = false
      window.removeEventListener('agentworks:chat-presence', onPresence)
      stopPolling()
    }
  }, [target?.project, target?.connection, agentId, sessionId])

  return target && agentId ? people : []
}
