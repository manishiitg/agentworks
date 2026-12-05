import { create } from 'zustand'
import { onChatIdentityInvalidate } from './chatIdentity'

/** Per-tab open state for the zero-token /limits panel above the composer (#4859). */
export const useLimitsPanelStore = create<{ openByTab: Record<string, boolean> }>(() => ({ openByTab: {} }))
onChatIdentityInvalidate(() => { useLimitsPanelStore.setState({ openByTab: {} }) })

export function openLimitsPanel(tabId: string): void {
  useLimitsPanelStore.setState(state => ({ openByTab: { ...state.openByTab, [tabId]: true } }))
}

export function closeLimitsPanel(tabId: string): void {
  useLimitsPanelStore.setState(state => {
    if (!state.openByTab[tabId]) return state
    const next = { ...state.openByTab }
    delete next[tabId]
    return { openByTab: next }
  })
}

export function useLimitsPanelOpen(tabId: string | null): boolean {
  return useLimitsPanelStore(state => Boolean(tabId && state.openByTab[tabId]))
}
