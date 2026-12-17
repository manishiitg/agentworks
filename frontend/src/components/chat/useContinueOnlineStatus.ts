import { useEffect } from 'react'
import { create } from 'zustand'

type Status = 'preparing' | 'proposed' | 'moving' | 'moved' | 'failed'
const useCards = create<ReadonlyMap<string, Status>>(() => new Map())

/** The mounted source card's phase, not a claim that destination setup passed. */
export function useContinueOnlineStatus(tabId: string): Status | undefined {
  return useCards(cards => cards.get(tabId))
}

/** @internal Only the visible plan card publishes. No plan details are retained. */
export function usePublishContinueOnlineStatus(tabId: string, status: Status | undefined) {
  useEffect(() => {
    if (!status) return
    useCards.setState(cards => new Map(cards).set(tabId, status), true)
    return () => {
      useCards.setState(cards => {
        const next = new Map(cards)
        next.delete(tabId)
        return next
      }, true)
    }
  }, [tabId, status])
}
